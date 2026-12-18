package bluesky

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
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
	pds.records = []map[string]any{
		{"uri": postURI, "cid": "c1", "value": map[string]any{"text": BuildRichText(pc.Render(), true).Text, "createdAt": createdAt}},
	}
	stJSON, _ := json.Marshal(attemptState{CreatedAt: createdAt})
	at := publish.Attempt{Number: 2, State: stJSON, SaveState: func(context.Context, json.RawMessage) error { return nil }}
	res, err := c.Publish(publish.WithAttempt(context.Background(), at), acc, pc, "k2")
	if err != nil || res.ExternalID != postURI {
		t.Fatalf("retry res=%+v err=%v", res, err)
	}
	if prev2.calls != 0 {
		t.Fatalf("Preview called %d times on retry hit, want 0", prev2.calls)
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
	if pds.refreshes != 0 || pds.sessions != 0 {
		t.Fatalf("unexpected renewal: refreshes=%d sessions=%d", pds.refreshes, pds.sessions)
	}
	if pds.createdBody.Repo != testDID {
		t.Fatalf("repo = %q, want %q", pds.createdBody.Repo, testDID)
	}

	// Both creds.DID and settings.DID empty: reject cleanly without calling createRecord/listRecords.
	c2, acc2, pds2, _ := setup(t, setupOpts{settings: &Settings{}})
	creds2 := Credentials{Identifier: testHandle, AppPassword: appPassword, AccessJwt: pds2.access, RefreshJwt: pds2.refresh}
	acc2.Credentials, _ = json.Marshal(creds2)
	_, err := c2.Publish(context.Background(), acc2, publish.PostContent{Text: "hello"}, "k2")
	if publish.ErrorCode(err) != publish.CodeInvalidAccount || publish.IsTransient(err) {
		t.Fatalf("empty DID createRecord: err=%v, want permanent CodeInvalidAccount", err)
	}
	if pds2.calls["com.atproto.repo.createRecord"] != 0 {
		t.Fatalf("createRecord called %d times with empty DID", pds2.calls["com.atproto.repo.createRecord"])
	}

	// Retry path with empty DID must also reject before listRecords.
	stJSON, _ := json.Marshal(attemptState{CreatedAt: "2026-12-07T09:00:00.000Z"})
	at := publish.Attempt{Number: 2, State: stJSON, SaveState: func(context.Context, json.RawMessage) error { return nil }}
	_, err = c2.Publish(publish.WithAttempt(context.Background(), at), acc2, publish.PostContent{Text: "hello"}, "k3")
	if publish.ErrorCode(err) != publish.CodeInvalidAccount || publish.IsTransient(err) {
		t.Fatalf("empty DID listRecords: err=%v, want permanent CodeInvalidAccount", err)
	}
	if pds2.calls["com.atproto.repo.listRecords"] != 0 {
		t.Fatalf("listRecords called %d times with empty DID", pds2.calls["com.atproto.repo.listRecords"])
	}
}
