package bluesky

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

func TestTokenErrorClassification(t *testing.T) {
	status := func(code int, msg string) error {
		return &publish.Error{Kind: publish.KindPermanent, Code: publish.CodeRejected, Status: code, Message: msg}
	}
	tests := []struct {
		name        string
		err         error
		expired     bool
		authFailure bool
	}{
		{"nil", nil, false, false},
		{"plain error", errors.New("ExpiredToken"), false, false},
		{"401", status(http.StatusUnauthorized, "whatever"), true, true},
		{"400 ExpiredToken", status(http.StatusBadRequest, "bsky.social: ExpiredToken: Token has expired"), true, true},
		{"400 InvalidToken", status(http.StatusBadRequest, "InvalidToken"), true, true},
		{"400 other", status(http.StatusBadRequest, "InvalidRequest: bad record"), false, false},
		{"403 ExpiredToken is not a renewal", status(http.StatusForbidden, "ExpiredToken"), false, false},
		{"wrapped 401", fmt.Errorf("call: %w", status(http.StatusUnauthorized, "")), true, true},
		{"auth code without status", publish.Permanent(publish.CodeAuth, "Konto deaktiviert", nil), false, true},
		{"transient server error", publish.Transient(publish.CodeServer, "502", nil), false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isExpiredToken(tt.err); got != tt.expired {
				t.Errorf("isExpiredToken = %v, want %v", got, tt.expired)
			}
			if got := isAuthFailure(tt.err); got != tt.authFailure {
				t.Errorf("isAuthFailure = %v, want %v", got, tt.authFailure)
			}
		})
	}
}

func TestJWTExpiryEdgeCases(t *testing.T) {
	enc := func(payload string) string {
		return "eyJhbGciOiJIUzI1NiJ9." + base64.RawURLEncoding.EncodeToString([]byte(payload)) + ".sig"
	}
	padded := "eyJhbGciOiJIUzI1NiJ9." + base64.URLEncoding.EncodeToString([]byte(`{"exp":1700000000}`)) + ".sig"
	tests := []struct {
		name string
		tok  string
		want time.Time
		ok   bool
	}{
		{"valid", enc(`{"exp":1700000000}`), time.Unix(1700000000, 0), true},
		{"padded base64", padded, time.Unix(1700000000, 0), true},
		{"two parts", "a.b", time.Time{}, false},
		{"four parts", "a.b.c.d", time.Time{}, false},
		{"bad base64", "a.!!!.c", time.Time{}, false},
		{"not json", enc(`exp`), time.Time{}, false},
		{"no exp", enc(`{"sub":"did:plc:x"}`), time.Time{}, false},
		{"zero exp", enc(`{"exp":0}`), time.Time{}, false},
		{"negative exp", enc(`{"exp":-5}`), time.Time{}, false},
		{"string exp", enc(`{"exp":"1700000000"}`), time.Time{}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := jwtExpiry(tt.tok)
			if ok != tt.ok || !got.Equal(tt.want) {
				t.Fatalf("got %v %v, want %v %v", got, ok, tt.want, tt.ok)
			}
		})
	}
}

type cancelOnCloseRT struct {
	next   http.RoundTripper
	cancel context.CancelFunc
}

func (rt cancelOnCloseRT) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := rt.next.RoundTrip(req)
	if err == nil && resp != nil && req.URL.Path == "/xrpc/com.atproto.server.refreshSession" {
		resp.Body = &cancelOnCloseBody{ReadCloser: resp.Body, cancel: rt.cancel}
	}
	return resp, err
}

type cancelOnCloseBody struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (b *cancelOnCloseBody) Close() error {
	err := b.ReadCloser.Close()
	b.cancel()
	return err
}

func TestOnSessionUpdateUsesDetachedContextWithTimeout(t *testing.T) {
	var (
		gotErr      error
		hasDeadline bool
		deadline    time.Time
		called      bool
	)
	opts := Options{OnSessionUpdate: func(ctx context.Context, _ uuid.UUID, _ json.RawMessage) {
		called = true
		gotErr = ctx.Err()
		deadline, hasDeadline = ctx.Deadline()
	}}
	creds := Credentials{Identifier: testHandle, AppPassword: appPassword, AccessJwt: jwt("old", now.Add(30*time.Second)), RefreshJwt: refreshStart, DID: testDID}
	c, acc, _, _ := setup(t, setupOpts{creds: &creds, opts: opts})
	ctx, cancel := context.WithCancel(context.Background())
	// Cancel ctx once the refreshSession response body has been fully read/closed,
	// so ctx is already canceled when renew invokes onUpdate.
	c.http = publish.NewHTTP(publish.HTTPOptions{Transport: cancelOnCloseRT{next: c.http.Options().Transport, cancel: cancel}})
	err := c.withSession(ctx, acc, mustConfig(t, c, acc), func(*authState) error { return nil })
	if err != nil {
		t.Fatalf("withSession: %v", err)
	}
	if ctx.Err() == nil {
		t.Fatal("expected parent ctx to be canceled before onUpdate")
	}
	if !called || gotErr != nil || !hasDeadline {
		t.Fatalf("called=%v ctxErr=%v hasDeadline=%v", called, gotErr, hasDeadline)
	}
	if remaining := time.Until(deadline); remaining <= 0 || remaining > onUpdateTimeout+time.Second {
		t.Fatalf("unexpected deadline remaining: %v", remaining)
	}
}

func mustConfig(t *testing.T, c *Connector, acc publish.Account) config {
	t.Helper()
	cfg, err := c.config(acc)
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	return cfg
}

type blockingPreviewer struct {
	entered chan struct{}
	release chan struct{}
	calls   int
	mu      sync.Mutex
}

func (p *blockingPreviewer) Preview(context.Context, string) (LinkCard, error) {
	p.mu.Lock()
	p.calls++
	p.mu.Unlock()
	if p.entered != nil {
		close(p.entered)
	}
	if p.release != nil {
		<-p.release
	}
	return LinkCard{Title: "Preview Title"}, nil
}

func TestPublishPreviewRunsOutsideSessionLockAndSkippedOnRetryHit(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	prev := &blockingPreviewer{entered: entered, release: release}
	c, acc, pds, _ := setup(t, setupOpts{opts: Options{Previewer: prev}})

	done := make(chan error, 1)
	go func() {
		_, err := c.Publish(context.Background(), acc, publish.PostContent{Text: "hi", LinkURL: "https://example.com"}, "k1")
		done <- err
	}()
	<-entered

	// Another call on the same account must be able to acquire the session lock
	// while Preview is still blocked.
	testDone := make(chan error, 1)
	go func() {
		_, err := c.TestConnection(context.Background(), acc)
		testDone <- err
	}()
	select {
	case err := <-testDone:
		if err != nil {
			t.Fatalf("TestConnection while preview blocked: %v", err)
		}
	case <-time.After(2 * time.Second):
		close(release)
		<-done
		t.Fatal("TestConnection blocked on session lock during Preview")
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("Publish: %v", err)
	}

	// On retry when listRecords finds an existing post, Preview must not be called.
	prev2 := &blockingPreviewer{}
	c.previewer = prev2
	pc := publish.PostContent{Text: "hi", LinkURL: "https://example.com"}
	createdAt := "2026-12-07T09:00:00.000Z"
	pds.mu.Lock()
	pds.records = []map[string]any{
		{"uri": postURI, "cid": "c1", "value": map[string]any{"text": BuildRichText(pc.Render(), true).Text, "createdAt": createdAt}},
	}
	pds.mu.Unlock()
	stJSON, _ := json.Marshal(attemptState{CreatedAt: createdAt})
	at := publish.Attempt{Number: 2, State: stJSON, SaveState: func(context.Context, json.RawMessage) error { return nil }}
	res, err := c.Publish(publish.WithAttempt(context.Background(), at), acc, pc, "k2")
	if err != nil || res.ExternalID != postURI {
		t.Fatalf("retry res=%+v err=%v", res, err)
	}
	prev2.mu.Lock()
	prev2Calls := prev2.calls
	prev2.mu.Unlock()
	if prev2Calls != 0 {
		t.Fatalf("Preview called %d times on retry hit, want 0", prev2Calls)
	}
}

func TestAttemptsMapEvictsLRU(t *testing.T) {
	c := New(Options{Now: func() time.Time { return now }})
	for i := 0; i < maxAttempts; i++ {
		if _, retry, err := c.beginAttempt(context.Background(), fmt.Sprintf("k-%d", i)); err != nil || retry {
			t.Fatalf("seed %d: retry=%v err=%v", i, retry, err)
		}
	}
	// Touch k-0 so k-1 becomes the oldest.
	if _, retry, err := c.beginAttempt(context.Background(), "k-0"); err != nil || !retry {
		t.Fatalf("touch k-0: retry=%v err=%v", retry, err)
	}
	// Insert one more: k-1 must be evicted, k-0 and k-2..k-(max-1) must remain.
	if _, retry, err := c.beginAttempt(context.Background(), "k-new"); err != nil || retry {
		t.Fatalf("insert k-new: retry=%v err=%v", retry, err)
	}
	if len(c.attempts) != maxAttempts {
		t.Fatalf("len(attempts) = %d, want %d", len(c.attempts), maxAttempts)
	}
	if _, ok := c.attempts["k-1"]; ok {
		t.Fatal("expected oldest entry k-1 to be evicted")
	}
	if _, ok := c.attempts["k-0"]; !ok {
		t.Fatal("expected recently used entry k-0 to stay")
	}
	if _, ok := c.attempts["k-2"]; !ok {
		t.Fatal("expected entry k-2 to stay")
	}
}

func TestSessionsMapBoundAndInUseSafety(t *testing.T) {
	c := New(Options{})
	activeID := uuid.New()
	active := c.acquireEntry(activeID)
	defer c.releaseEntry(active)

	var firstIdle uuid.UUID
	for i := 0; i < maxSessions; i++ {
		id := uuid.New()
		if i == 0 {
			firstIdle = id
		}
		e := c.acquireEntry(id)
		c.releaseEntry(e)
	}
	if _, ok := c.sessions[activeID]; !ok {
		t.Fatal("in-use session entry was evicted")
	}
	if _, ok := c.sessions[firstIdle]; ok {
		t.Fatal("oldest idle session entry was not evicted")
	}
	if len(c.sessions) != maxSessions {
		t.Fatalf("len(sessions) = %d, want %d", len(c.sessions), maxSessions)
	}
}

func TestDIDFallbackAndEmptyDIDRejected(t *testing.T) {
	// Empty creds.DID falls back to settings.DID without needing a session refresh.
	st := Settings{DID: testDID, Handle: testHandle}
	c, acc, pds, _ := setup(t, setupOpts{settings: &st})
	creds := Credentials{Identifier: testHandle, AppPassword: appPassword, AccessJwt: pds.access, RefreshJwt: pds.refresh}
	acc.Credentials, _ = json.Marshal(creds)
	if _, err := c.Publish(context.Background(), acc, publish.PostContent{Text: "hello"}, "k1"); err != nil {
		t.Fatalf("publish with settings DID fallback: %v", err)
	}
	pds.mu.Lock()
	refreshes, sessions, repo := pds.refreshes, pds.sessions, pds.createdBody.Repo
	pds.mu.Unlock()
	if refreshes != 0 || sessions != 0 {
		t.Fatalf("unexpected renewal: refreshes=%d sessions=%d", refreshes, sessions)
	}
	if repo != testDID {
		t.Fatalf("repo = %q, want %q", repo, testDID)
	}

	// Both creds.DID and settings.DID empty: reject cleanly without calling createRecord/listRecords.
	c2, acc2, pds2, _ := setup(t, setupOpts{settings: &Settings{}})
	creds2 := Credentials{Identifier: testHandle, AppPassword: appPassword, AccessJwt: pds2.access, RefreshJwt: pds2.refresh}
	acc2.Credentials, _ = json.Marshal(creds2)
	_, err := c2.Publish(context.Background(), acc2, publish.PostContent{Text: "hello"}, "k2")
	if publish.ErrorCode(err) != publish.CodeInvalidAccount || publish.IsTransient(err) {
		t.Fatalf("empty DID createRecord: err=%v, want permanent CodeInvalidAccount", err)
	}
	pds2.mu.Lock()
	createCalls := pds2.calls["com.atproto.repo.createRecord"]
	pds2.mu.Unlock()
	if createCalls != 0 {
		t.Fatalf("createRecord called %d times with empty DID", createCalls)
	}

	// Retry path with empty DID must also reject before listRecords.
	stJSON, _ := json.Marshal(attemptState{CreatedAt: "2026-12-07T09:00:00.000Z"})
	at := publish.Attempt{Number: 2, State: stJSON, SaveState: func(context.Context, json.RawMessage) error { return nil }}
	_, err = c2.Publish(publish.WithAttempt(context.Background(), at), acc2, publish.PostContent{Text: "hello"}, "k3")
	if publish.ErrorCode(err) != publish.CodeInvalidAccount || publish.IsTransient(err) {
		t.Fatalf("empty DID listRecords: err=%v, want permanent CodeInvalidAccount", err)
	}
	pds2.mu.Lock()
	listCalls := pds2.calls["com.atproto.repo.listRecords"]
	pds2.mu.Unlock()
	if listCalls != 0 {
		t.Fatalf("listRecords called %d times with empty DID", listCalls)
	}
}

func TestConcurrentSessionRefreshSerializesAndSharesToken(t *testing.T) {
	var (
		mu        sync.Mutex
		persisted int
	)
	opts := Options{OnSessionUpdate: func(_ context.Context, _ uuid.UUID, _ json.RawMessage) {
		mu.Lock()
		persisted++
		mu.Unlock()
	}}
	creds := Credentials{Identifier: testHandle, AppPassword: appPassword, AccessJwt: jwt("expired", now.Add(-time.Minute)), RefreshJwt: refreshStart, DID: testDID}
	c, acc, pds, _ := setup(t, setupOpts{creds: &creds, opts: opts})

	const workers = 10
	errs := make(chan error, workers)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := c.TestConnection(context.Background(), acc)
			errs <- err
		}()
	}
	close(start)
	wg.Wait()
	close(errs)

	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent TestConnection: %v", err)
		}
	}
	pds.mu.Lock()
	refreshes, sessions := pds.refreshes, pds.sessions
	pds.mu.Unlock()
	mu.Lock()
	gotPersisted := persisted
	mu.Unlock()
	if refreshes != 1 || sessions != 0 || gotPersisted != 1 {
		t.Fatalf("refreshes=%d sessions=%d persisted=%d, want 1/0/1", refreshes, sessions, gotPersisted)
	}
}

func TestWithSessionCanceledWhileWaitingOnLock(t *testing.T) {
	c, acc, pds, _ := setup(t, setupOpts{})
	cfg := mustConfig(t, c, acc)
	entered := make(chan struct{})
	release := make(chan struct{})

	done := make(chan error, 1)
	go func() {
		done <- c.withSession(context.Background(), acc, cfg, func(*authState) error {
			close(entered)
			<-release
			return nil
		})
	}()
	<-entered

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	fnCalled := false
	err := c.withSession(ctx, acc, cfg, func(*authState) error {
		fnCalled = true
		return nil
	})
	if !publish.IsTransient(err) || publish.ErrorCode(err) != publish.CodeNetwork || !errors.Is(err, context.Canceled) {
		close(release)
		<-done
		t.Fatalf("pre-canceled got err=%v, want transient CodeNetwork wrapping context.Canceled", err)
	}
	pds.mu.Lock()
	refreshes, sessions := pds.refreshes, pds.sessions
	pds.mu.Unlock()
	if fnCalled || refreshes != 0 || sessions != 0 {
		close(release)
		<-done
		t.Fatalf("pre-canceled fnCalled=%v refreshes=%d sessions=%d", fnCalled, refreshes, sessions)
	}

	// Context canceled while already blocked waiting for the session lock.
	ctxWait, cancelWait := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancelWait()
	err = c.withSession(ctxWait, acc, cfg, func(*authState) error {
		fnCalled = true
		return nil
	})
	close(release)
	if firstErr := <-done; firstErr != nil {
		t.Fatalf("first call: %v", firstErr)
	}
	if !publish.IsTransient(err) || publish.ErrorCode(err) != publish.CodeNetwork || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("waiting cancel got err=%v, want transient CodeNetwork wrapping context.DeadlineExceeded", err)
	}
	pds.mu.Lock()
	refreshes, sessions = pds.refreshes, pds.sessions
	pds.mu.Unlock()
	if fnCalled || refreshes != 0 || sessions != 0 {
		t.Fatalf("waiting cancel fnCalled=%v refreshes=%d sessions=%d", fnCalled, refreshes, sessions)
	}
}

func TestSecretRedactionAcrossEndpoints(t *testing.T) {
	c, acc, pds, base := setup(t, setupOpts{})
	access := pds.access
	secretPW := "super-secret-app-pw"
	secretRefresh := "super-secret-refresh-jwt"

	// createSession echoing password in 401 body.
	pds.mu.Lock()
	pds.override["com.atproto.server.createSession"] = func(w http.ResponseWriter, _ *http.Request) {
		xrpcError(w, http.StatusUnauthorized, fmt.Sprintf(`{"error":"AuthenticationRequired","message":"bad pw %s"}`, secretPW))
	}
	pds.mu.Unlock()
	settings, _ := json.Marshal(Settings{ServiceURL: base})
	_, err := c.Connect(context.Background(), settings, testHandle, secretPW)
	noLeak(t, err, secretPW)

	// createSession echoing password in inactive status.
	pds.mu.Lock()
	pds.override["com.atproto.server.createSession"] = func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{"accessJwt": "a", "refreshJwt": "r", "did": testDID, "handle": testHandle, "active": false, "status": "suspended-" + secretPW})
	}
	pds.mu.Unlock()
	_, err = c.Connect(context.Background(), settings, testHandle, secretPW)
	noLeak(t, err, secretPW)

	// refreshSession echoing refresh token in 400 body.
	pds.mu.Lock()
	pds.override["com.atproto.server.refreshSession"] = func(w http.ResponseWriter, _ *http.Request) {
		xrpcError(w, http.StatusBadRequest, fmt.Sprintf(`{"error":"InvalidRequest","message":"bad refresh %s"}`, secretRefresh))
	}
	pds.mu.Unlock()
	creds := Credentials{Identifier: testHandle, AppPassword: appPassword, AccessJwt: jwt("old", now.Add(-time.Minute)), RefreshJwt: secretRefresh, DID: testDID}
	accRefresh := acc
	accRefresh.ID = uuid.New()
	accRefresh.Credentials, _ = json.Marshal(creds)
	_, err = c.TestConnection(context.Background(), accRefresh)
	noLeak(t, err, secretRefresh, appPassword)

	// uploadBlob echoing access, refresh, and app password in 400 body.
	pds.mu.Lock()
	pds.override["com.atproto.repo.uploadBlob"] = func(w http.ResponseWriter, _ *http.Request) {
		xrpcError(w, http.StatusBadRequest, fmt.Sprintf(`{"error":"InvalidBlob","message":"%s %s %s"}`, access, refreshStart, appPassword))
	}
	pds.mu.Unlock()
	_, err = c.Publish(context.Background(), acc, publish.PostContent{
		Text:  "img",
		Media: []publish.MediaAttachment{{Kind: "image", MIMEType: "image/png", Data: []byte("png")}},
	}, "redact-blob")
	noLeak(t, err, access, refreshStart, appPassword)

	// createRecord echoing access, refresh, and app password in 400 body.
	pds.mu.Lock()
	pds.override["com.atproto.repo.createRecord"] = func(w http.ResponseWriter, _ *http.Request) {
		xrpcError(w, http.StatusBadRequest, fmt.Sprintf(`{"error":"InvalidRequest","message":"%s %s %s"}`, access, refreshStart, appPassword))
	}
	pds.mu.Unlock()
	_, err = c.Publish(context.Background(), acc, publish.PostContent{Text: "hello"}, "redact-create")
	noLeak(t, err, access, refreshStart, appPassword)

	// NormalizeServiceURL must not leak embedded user:secret credentials.
	_, err = NormalizeServiceURL("https://user:top-secret-url-pw@pds.example", DefaultService, false)
	noLeak(t, err, "top-secret-url-pw")
}

func TestResponseEdgeCasesAndSecretRedaction(t *testing.T) {
	cases := []struct {
		name      string
		status    int
		headers   map[string]string
		body      string
		wantCode  string
		transient bool
		wantWait  time.Duration
	}{
		{name: "empty 200", status: http.StatusOK, body: "", wantCode: publish.CodeInvalidResponse},
		{name: "truncated JSON 200", status: http.StatusOK, body: `{"uri":"at://did:plc:x/app.bsky.feed.post/1`, wantCode: publish.CodeInvalidResponse},
		{name: "HTML 502", status: http.StatusBadGateway, body: `<html><body>Bad Gateway</body></html>`, wantCode: publish.CodeServer, transient: true},
		{name: "HTML 503 with Retry-After", status: http.StatusServiceUnavailable, headers: map[string]string{"Retry-After": "18"}, body: `<html><body>Unavailable</body></html>`, wantCode: publish.CodeServer, transient: true, wantWait: 18 * time.Second},
		{name: "empty 429 with RateLimit-Reset", status: http.StatusTooManyRequests, headers: map[string]string{"RateLimit-Reset": "25"}, body: "", wantCode: publish.CodeRateLimit, transient: true, wantWait: 25 * time.Second},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, acc, pds, _ := setup(t, setupOpts{})
			access := pds.access
			body := tc.body
			if strings.HasPrefix(body, "<html>") {
				body = strings.Replace(body, "</body>", " "+access+" "+appPassword+"</body>", 1)
			}
			pds.mu.Lock()
			pds.override["com.atproto.repo.createRecord"] = func(w http.ResponseWriter, _ *http.Request) {
				for k, v := range tc.headers {
					w.Header().Set(k, v)
				}
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, body)
			}
			pds.mu.Unlock()
			_, err := c.Publish(context.Background(), acc, publish.PostContent{Text: "edge"}, "k-"+tc.name)
			if publish.ErrorCode(err) != tc.wantCode || publish.IsTransient(err) != tc.transient {
				t.Fatalf("err=%v code=%s transient=%v, want code=%s transient=%v",
					err, publish.ErrorCode(err), publish.IsTransient(err), tc.wantCode, tc.transient)
			}
			noLeak(t, err, access, appPassword, "<html>")
			if tc.wantWait > 0 {
				if d, ok := publish.RetryAfter(err); !ok || d != tc.wantWait {
					t.Fatalf("RetryAfter=(%v, %v), want %v", d, ok, tc.wantWait)
				}
			}
		})
	}
}
