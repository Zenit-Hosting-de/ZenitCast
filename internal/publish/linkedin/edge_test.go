package linkedin

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

func TestValidUploadURL(t *testing.T) {
	prod := New(Options{APIBaseURL: DefaultAPIBaseURL})
	cases := []struct {
		url  string
		want bool
	}{
		{"https://api.linkedin.com/dms-uploads/sp/v2/test", true},
		{"https://www.linkedin.com/upload/1", true},
		{"https://dms.licdn.com/playlist/image/1", true},
		{"https://licdn.com/upload", true},
		{"http://api.linkedin.com/dms-uploads/sp/v2/test", false},
		{"https://evil.example/steal", false},
		{"https://notlinkedin.com/upload", false},
		{"https://linkedin.com.evil.example/upload", false},
		{"https://user:pass@api.linkedin.com/upload", false},
		{"file:///etc/passwd", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := prod.validUploadURL(tc.url); got != tc.want {
			t.Errorf("validUploadURL(%q) = %v, want %v", tc.url, got, tc.want)
		}
	}

	// Custom HTTP test base allows matching host over HTTP, but still blocks HTTP to LinkedIn hosts.
	testConn := New(Options{APIBaseURL: "http://127.0.0.1:18080"})
	if !testConn.validUploadURL("http://127.0.0.1:18080/upload/1") {
		t.Fatal("expected matching loopback base URL to be allowed")
	}
	if testConn.validUploadURL("http://api.linkedin.com/upload/1") {
		t.Fatal("expected HTTP downgrade to api.linkedin.com to be rejected")
	}
	if testConn.validUploadURL("http://127.0.0.1:18080.evil.example/upload/1") {
		t.Fatal("expected lookalike host to be rejected")
	}
}

func TestUploadImageRejectsUnsafeUploadURL(t *testing.T) {
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/rest/images" {
			_, _ = w.Write([]byte(`{"value":{"uploadUrl":"https://evil.example/steal?token=edge-secret","image":"urn:li:image:abc123"}}`))
			return
		}
		t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
	})
	_, err := f.c.Publish(context.Background(), account(t, validCreds()), publish.PostContent{
		Text:  "Img",
		Media: []publish.MediaAttachment{{Kind: "image", MIMEType: "image/png", Data: []byte("PNG")}},
	}, "")
	if publish.ErrorCode(err) != publish.CodeInvalidResponse || publish.IsTransient(err) {
		t.Fatalf("err = %v, want permanent CodeInvalidResponse", err)
	}
	if strings.Contains(err.Error(), "evil.example") || strings.Contains(err.Error(), "edge-secret") {
		t.Fatalf("upload URL leaked in error: %v", err)
	}
}

func TestUploadImageEdgeCases(t *testing.T) {
	dir := t.TempDir()
	emptyPath := filepath.Join(dir, "empty.png")
	if err := os.WriteFile(emptyPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	missingPath := filepath.Join(dir, "does-not-exist-secret-dir.png")

	noHTTP := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected HTTP request %s %s", r.Method, r.URL.Path)
	})

	// Empty file rejected locally.
	_, err := noHTTP.c.Publish(context.Background(), account(t, validCreds()), publish.PostContent{
		Text:  "Img",
		Media: []publish.MediaAttachment{{Kind: "image", MIMEType: "image/png", Path: emptyPath}},
	}, "")
	if publish.ErrorCode(err) != publish.CodeInvalidContent {
		t.Fatalf("empty file err = %v, want CodeInvalidContent", err)
	}

	// Missing file rejected locally WITHOUT leaking filesystem path.
	_, err = noHTTP.c.Publish(context.Background(), account(t, validCreds()), publish.PostContent{
		Text:  "Img",
		Media: []publish.MediaAttachment{{Kind: "image", MIMEType: "image/png", Path: missingPath}},
	}, "")
	if publish.ErrorCode(err) != publish.CodeInvalidContent {
		t.Fatalf("missing file err = %v, want CodeInvalidContent", err)
	}
	if strings.Contains(err.Error(), "does-not-exist-secret-dir") || strings.Contains(err.Error(), dir) {
		t.Fatalf("local path leaked in error: %v", err)
	}

	// Non-image MIME type on image kind rejected locally.
	_, err = noHTTP.c.Publish(context.Background(), account(t, validCreds()), publish.PostContent{
		Text:  "Img",
		Media: []publish.MediaAttachment{{Kind: "image", MIMEType: "text/html", Data: []byte("<x>")}},
	}, "")
	if publish.ErrorCode(err) != publish.CodeInvalidContent {
		t.Fatalf("bad mime err = %v, want CodeInvalidContent", err)
	}

	// Missing uploadUrl / image in initializeUpload response.
	fMissing := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"value":{"uploadUrl":"","image":""}}`))
	})
	_, err = fMissing.c.Publish(context.Background(), account(t, validCreds()), publish.PostContent{
		Text:  "Img",
		Media: []publish.MediaAttachment{{Kind: "image", MIMEType: "image/png", Data: []byte("PNG")}},
	}, "")
	if publish.ErrorCode(err) != publish.CodeInvalidResponse {
		t.Fatalf("missing init fields err = %v", err)
	}

	// Malformed image URN in initializeUpload response.
	var fBadURN *fixture
	fBadURN = newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"value":{"uploadUrl":"` + fBadURN.srv.URL + `/upload/1","image":"../bad-urn"}}`))
	})
	_, err = fBadURN.c.Publish(context.Background(), account(t, validCreds()), publish.PostContent{
		Text:  "Img",
		Media: []publish.MediaAttachment{{Kind: "image", MIMEType: "image/png", Data: []byte("PNG")}},
	}, "")
	if publish.ErrorCode(err) != publish.CodeInvalidResponse {
		t.Fatalf("bad image urn err = %v", err)
	}

	// PUT failure with 429 and echoed signed query + token redacts secrets.
	var fPut429 *fixture
	fPut429 = newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			_, _ = w.Write([]byte(`{"value":{"uploadUrl":"` + fPut429.srv.URL + `/upload/1?sig=edge-upload-sig","image":"urn:li:image:C4D"}}`))
			return
		}
		w.Header().Set("Retry-After", "15")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"message":"throttled ` + accessToken + ` sig=edge-upload-sig"}`))
	})
	_, err = fPut429.c.Publish(context.Background(), account(t, validCreds()), publish.PostContent{
		Text:  "Img",
		Media: []publish.MediaAttachment{{Kind: "image", MIMEType: "image/png", Data: []byte("PNG")}},
	}, "")
	if publish.ErrorCode(err) != publish.CodeRateLimit || !publish.IsTransient(err) {
		t.Fatalf("put 429 err = %v", err)
	}
	if d, _ := publish.RetryAfter(err); d != 15*time.Second {
		t.Fatalf("put 429 retry-after = %v, want 15s", d)
	}
	if strings.Contains(err.Error(), accessToken) || strings.Contains(err.Error(), "edge-upload-sig") {
		t.Fatalf("secret leaked in upload error: %v", err)
	}
}

func TestTokenExpiresInOverflowCapped(t *testing.T) {
	tok := Token{
		AccessToken:           "edge-access-1",
		ExpiresIn:             1 << 60,
		RefreshToken:          "edge-rt-1",
		RefreshTokenExpiresIn: 1 << 60,
	}
	creds := tok.credentials(testNow, Credentials{})
	wantMax := testNow.Add(time.Duration(maxExpiresInSeconds) * time.Second).UTC()
	if creds.ExpiresAt == nil || !creds.ExpiresAt.Equal(wantMax) {
		t.Fatalf("ExpiresAt = %v, want %v", creds.ExpiresAt, wantMax)
	}
	if creds.RefreshTokenExpiresAt == nil || !creds.RefreshTokenExpiresAt.Equal(wantMax) {
		t.Fatalf("RefreshTokenExpiresAt = %v, want %v", creds.RefreshTokenExpiresAt, wantMax)
	}
}

func TestTokenSecretRedactionEncoded(t *testing.T) {
	specialSecret := "edge-cs-a+b/c=d&e f"
	specialCode := "edge-code-x+y/z=1"
	encSecret := url.QueryEscape(specialSecret)
	encCode := url.QueryEscape(specialCode)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"invalid_request","error_description":"` +
			specialSecret + ` ` + encSecret + ` ` + specialCode + ` ` + encCode + `"}`))
	}))
	defer srv.Close()

	c := New(Options{
		ClientID:     "client-id",
		ClientSecret: specialSecret,
		APIBaseURL:   srv.URL,
		AuthBaseURL:  srv.URL,
		Now:          func() time.Time { return testNow },
	})
	_, err := c.ExchangeCode(context.Background(), redirect, specialCode)
	if publish.ErrorCode(err) != publish.CodeRejected {
		t.Fatalf("err = %v, want CodeRejected", err)
	}
	for _, secret := range []string{specialSecret, encSecret, specialCode, encCode} {
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("secret %q leaked in error: %v", secret, err)
		}
	}
}

func TestConcurrentRefreshSharesRotation(t *testing.T) {
	var tokenCalls int32
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth/v2/accessToken":
			if atomic.AddInt32(&tokenCalls, 1) > 1 {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			time.Sleep(20 * time.Millisecond)
			_, _ = w.Write([]byte(`{"access_token":"edge-acc-new","expires_in":3600,"refresh_token":"edge-rt-new"}`))
		case "/rest/posts":
			checkHeaders(t, r, "edge-acc-new")
			w.Header().Set("X-RestLi-Id", "urn:li:share:88")
			w.WriteHeader(http.StatusCreated)
		}
	})
	exp := testNow
	acc := account(t, Credentials{AccessToken: accessToken, ExpiresAt: &exp, RefreshToken: refreshToken})
	var wg sync.WaitGroup
	errs := make(chan error, 5)
	for range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := f.c.Publish(context.Background(), acc, publish.PostContent{Text: "hi"}, "")
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if got := atomic.LoadInt32(&tokenCalls); got != 1 {
		t.Fatalf("tokenCalls = %d, want 1", got)
	}
	f.c.refreshLocksMu.Lock()
	left := len(f.c.refreshLocks)
	f.c.refreshLocksMu.Unlock()
	if left != 0 {
		t.Fatalf("refreshLocks leaked %d entries", left)
	}
}

func TestRefreshOn401BypassesSameTokenInRotationCache(t *testing.T) {
	var tokenCalls int32
	var postCalls int32
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth/v2/accessToken":
			atomic.AddInt32(&tokenCalls, 1)
			_, _ = w.Write([]byte(`{"access_token":"edge-acc-fresh","expires_in":3600,"refresh_token":"edge-rt-fresh"}`))
		case "/rest/posts":
			if atomic.AddInt32(&postCalls, 1) == 1 {
				checkHeaders(t, r, "edge-acc-cached")
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			checkHeaders(t, r, "edge-acc-fresh")
			w.Header().Set("X-RestLi-Id", "urn:li:share:91")
			w.WriteHeader(http.StatusCreated)
		}
	})
	later := testNow.Add(time.Hour)
	f.c.storeRotated(refreshToken, Credentials{
		AccessToken:  "edge-acc-cached",
		RefreshToken: refreshToken,
		ExpiresAt:    &later,
	}, testNow)
	acc := account(t, Credentials{
		AccessToken:  "edge-acc-cached",
		RefreshToken: refreshToken,
		ExpiresAt:    &later,
	})
	res, err := f.c.Publish(context.Background(), acc, publish.PostContent{Text: "hi"}, "")
	if err != nil || res.ExternalID != "urn:li:share:91" {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if tc, pc := atomic.LoadInt32(&tokenCalls), atomic.LoadInt32(&postCalls); tc != 1 || pc != 2 {
		t.Fatalf("tokenCalls=%d postCalls=%d, want 1 and 2", tc, pc)
	}
}

type cancelOnCloseBody struct {
	rc interface {
		Read([]byte) (int, error)
		Close() error
	}
	cancel func()
}

func (b *cancelOnCloseBody) Read(p []byte) (int, error) { return b.rc.Read(p) }
func (b *cancelOnCloseBody) Close() error {
	err := b.rc.Close()
	b.cancel()
	return err
}

type cancelAfterTokenTransport struct {
	base   http.RoundTripper
	cancel func()
}

func (t cancelAfterTokenTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	if err == nil && req.URL.Path == "/oauth/v2/accessToken" {
		resp.Body = &cancelOnCloseBody{rc: resp.Body, cancel: t.cancel}
	}
	return resp, err
}

func TestOnRefreshDetachedContext(t *testing.T) {
	var ctxErr error
	var hasDeadline bool
	ctx, cancel := context.WithCancel(context.Background())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"access_token":"edge-acc-new","expires_in":3600,"refresh_token":"edge-rt-new"}`))
	}))
	defer srv.Close()

	c := New(Options{
		HTTP: publish.NewHTTP(publish.HTTPOptions{
			Now:       func() time.Time { return testNow },
			Transport: cancelAfterTokenTransport{base: http.DefaultTransport, cancel: cancel},
		}),
		ClientID:     "client-id",
		ClientSecret: clientSecret,
		APIBaseURL:   srv.URL,
		AuthBaseURL:  srv.URL,
		Now:          func() time.Time { return testNow },
		OnRefresh: func(rctx context.Context, _ publish.Account, _ publish.OAuthResult) error {
			ctxErr = rctx.Err()
			_, hasDeadline = rctx.Deadline()
			return nil
		},
	})
	exp := testNow
	s := &session{acc: account(t, Credentials{AccessToken: accessToken, ExpiresAt: &exp, RefreshToken: refreshToken}), creds: Credentials{AccessToken: accessToken, ExpiresAt: &exp, RefreshToken: refreshToken}}
	if err := c.refreshSession(ctx, s); err != nil {
		t.Fatal(err)
	}
	if ctx.Err() == nil || ctxErr != nil || !hasDeadline {
		t.Fatalf("onRefresh context must be detached with timeout: parentErr=%v ctxErr=%v hasDeadline=%v", ctx.Err(), ctxErr, hasDeadline)
	}
}

func TestPublishInvalidURNRejectedAndBodyIDTrimmed(t *testing.T) {
	fBad := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-RestLi-Id", "../evil")
		w.WriteHeader(http.StatusCreated)
	})
	_, err := fBad.c.Publish(context.Background(), account(t, validCreds()), publish.PostContent{Text: "hi"}, "")
	if publish.ErrorCode(err) != publish.CodeInvalidResponse {
		t.Fatalf("bad urn err = %v, want CodeInvalidResponse", err)
	}

	fBody := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":" urn:li:share:99 "}`))
	})
	res, err := fBody.c.Publish(context.Background(), account(t, validCreds()), publish.PostContent{Text: "hi"}, "")
	if err != nil || res.ExternalID != "urn:li:share:99" {
		t.Fatalf("res=%+v err=%v", res, err)
	}
}

func TestAdminOrganizationsEmptyTokenAndCompleteOAuthEmptyCode(t *testing.T) {
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request %s %s", r.Method, r.URL)
	})
	if _, err := f.c.AdminOrganizations(context.Background(), "   "); publish.ErrorCode(err) != publish.CodeAuth {
		t.Fatalf("empty token err = %v, want CodeAuth", err)
	}
	if _, err := f.c.CompleteOAuth(context.Background(), nil, nil, redirect, "   "); publish.ErrorCode(err) != publish.CodeInvalidAccount {
		t.Fatalf("empty code err = %v, want CodeInvalidAccount", err)
	}
}

func TestPublishErrorRedactsOldAccessTokenAfter401Refresh(t *testing.T) {
	var posts int32
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth/v2/accessToken":
			_, _ = w.Write([]byte(`{"access_token":"edge-acc-new","expires_in":3600}`))
		case "/rest/posts":
			if atomic.AddInt32(&posts, 1) == 1 {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"message":"old=` + accessToken + ` new=edge-acc-new"}`))
		}
	})
	creds := validCreds()
	creds.RefreshToken = refreshToken
	_, err := f.c.Publish(context.Background(), account(t, creds), publish.PostContent{Text: "hi"}, "")
	if publish.ErrorCode(err) != publish.CodeServer {
		t.Fatalf("err = %v, want CodeServer", err)
	}
	if strings.Contains(err.Error(), accessToken) || strings.Contains(err.Error(), "edge-acc-new") {
		t.Fatalf("token leaked after refresh retry: %v", err)
	}
}

func TestExtraHeadersCannotOverrideAuthorization(t *testing.T) {
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		checkHeaders(t, r, accessToken)
		if got := r.Header.Get("X-Restli-Method"); got != "FINDER" {
			t.Errorf("X-Restli-Method = %q, want FINDER", got)
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	extra := http.Header{
		"authorization":   {"Bearer attacker"},
		"X-Restli-Method": {"FINDER"},
	}
	s := &session{creds: validCreds()}
	if _, err := f.c.do(context.Background(), s, http.MethodGet, "/rest/posts", nil, nil, extra); err != nil {
		t.Fatal(err)
	}
}

func TestMarshalErrorInDo(t *testing.T) {
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request")
	})
	s := &session{creds: validCreds()}
	_, err := f.c.do(context.Background(), s, http.MethodPost, "/rest/posts", make(chan int), nil, nil)
	if publish.ErrorCode(err) != publish.CodeInvalidContent || publish.IsTransient(err) {
		t.Fatalf("err = %v, want permanent CodeInvalidContent", err)
	}
}

func TestRotatedCacheCapped(t *testing.T) {
	c := New(Options{})
	for i := 0; i < maxRotatedEntries+25; i++ {
		c.storeRotated("rt-"+strconv.Itoa(i), Credentials{AccessToken: "a"}, testNow.Add(time.Duration(i)*time.Second))
	}
	c.rotatedMu.Lock()
	n := len(c.rotated)
	_, hasOldest := c.rotated["rt-0"]
	_, hasNewest := c.rotated["rt-"+strconv.Itoa(maxRotatedEntries+24)]
	c.rotatedMu.Unlock()
	if n != maxRotatedEntries || hasOldest || !hasNewest {
		t.Fatalf("rotated cache cap broken: len=%d hasOldest=%v hasNewest=%v", n, hasOldest, hasNewest)
	}
}

func TestResponseEdgeCases(t *testing.T) {
	cases := []struct {
		name      string
		status    int
		headers   map[string]string
		body      string
		metrics   bool
		wantCode  string
		transient bool
		wantWait  time.Duration
	}{
		{name: "empty 201 without header", status: http.StatusCreated, body: "", wantCode: publish.CodeInvalidResponse},
		{name: "truncated JSON 201 without header", status: http.StatusCreated, body: `{"id":"urn:li:share:1`, wantCode: publish.CodeInvalidResponse},
		{name: "empty 200 metrics", status: http.StatusOK, body: "", metrics: true, wantCode: publish.CodeInvalidResponse},
		{name: "truncated JSON 200 metrics", status: http.StatusOK, body: `{"elements":[{"total`, metrics: true, wantCode: publish.CodeInvalidResponse},
		{name: "HTML 502", status: http.StatusBadGateway, body: `<html><body>Bad Gateway ` + accessToken + `</body></html>`, wantCode: publish.CodeServer, transient: true},
		{name: "HTML 503 with Retry-After", status: http.StatusServiceUnavailable, headers: map[string]string{"Retry-After": "13"}, body: `<html><body>Unavailable ` + accessToken + `</body></html>`, wantCode: publish.CodeServer, transient: true, wantWait: 13 * time.Second},
		{name: "empty 429 with Retry-After", status: http.StatusTooManyRequests, headers: map[string]string{"Retry-After": "27"}, body: "", wantCode: publish.CodeRateLimit, transient: true, wantWait: 27 * time.Second},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
				for k, v := range tc.headers {
					w.Header().Set(k, v)
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			})
			var err error
			if tc.metrics {
				_, err = f.c.FetchMetrics(context.Background(), account(t, validCreds()), "urn:li:share:123")
			} else {
				_, err = f.c.Publish(context.Background(), account(t, validCreds()), publish.PostContent{Text: "edge"}, "")
			}
			if publish.ErrorCode(err) != tc.wantCode || publish.IsTransient(err) != tc.transient {
				t.Fatalf("err=%v code=%s transient=%v, want code=%s transient=%v",
					err, publish.ErrorCode(err), publish.IsTransient(err), tc.wantCode, tc.transient)
			}
			if strings.Contains(err.Error(), accessToken) || strings.Contains(err.Error(), "<html>") {
				t.Fatalf("leaked sensitive or HTML content: %v", err)
			}
			if tc.wantWait > 0 {
				if d, ok := publish.RetryAfter(err); !ok || d != tc.wantWait {
					t.Fatalf("RetryAfter=(%v, %v), want %v", d, ok, tc.wantWait)
				}
			}
		})
	}
}

func TestLookupRotatedFollowsChainAndPreventsCycles(t *testing.T) {
	c := New(Options{Now: func() time.Time { return testNow }})
	expired := testNow.Add(-time.Minute)
	valid := testNow.Add(time.Hour)

	// Chain: rt-1 -> rt-2 -> rt-3 (terminal entry is valid even though intermediate is expired).
	c.storeRotated("rt-1", Credentials{AccessToken: "at-1", RefreshToken: "rt-2", ExpiresAt: &expired}, testNow)
	c.storeRotated("rt-2", Credentials{AccessToken: "at-2", RefreshToken: "rt-3", ExpiresAt: &valid}, testNow)
	got, ok := c.lookupRotated("rt-1", testNow)
	if !ok || got.AccessToken != "at-2" || got.RefreshToken != "rt-3" {
		t.Fatalf("chain lookup got (%+v, %v), want at-2/rt-3", got, ok)
	}

	// Cycle: rt-a -> rt-b -> rt-a terminates and returns terminal valid entry.
	c.storeRotated("rt-a", Credentials{AccessToken: "at-a", RefreshToken: "rt-b", ExpiresAt: &valid}, testNow)
	c.storeRotated("rt-b", Credentials{AccessToken: "at-b", RefreshToken: "rt-a", ExpiresAt: &valid}, testNow)
	got, ok = c.lookupRotated("rt-a", testNow)
	if !ok || got.AccessToken != "at-b" {
		t.Fatalf("cycle lookup got (%+v, %v), want at-b", got, ok)
	}

	// Expired terminal entry returns ok=false even when intermediate entry is still valid.
	c.storeRotated("rt-x", Credentials{AccessToken: "at-x", RefreshToken: "rt-y", ExpiresAt: &valid}, testNow)
	c.storeRotated("rt-y", Credentials{AccessToken: "at-y", RefreshToken: "rt-z", ExpiresAt: &expired}, testNow)
	if got, ok = c.lookupRotated("rt-x", testNow); ok {
		t.Fatalf("expected false for expired terminal entry, got %+v", got)
	}

	// refreshToken checks staleAccess against the terminal entry.
	var tokenCalls atomic.Int32
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		tokenCalls.Add(1)
		_, _ = w.Write([]byte(`{"access_token":"at-fresh","expires_in":3600,"refresh_token":"rt-fresh"}`))
	})
	f.c.storeRotated("rt-s1", Credentials{AccessToken: "at-s1", RefreshToken: "rt-s2", ExpiresAt: &valid}, testNow)
	f.c.storeRotated("rt-s2", Credentials{AccessToken: "at-s2", RefreshToken: "rt-s3", ExpiresAt: &valid}, testNow)
	// When staleAccess matches intermediate ("at-s1"), terminal ("at-s2") is returned without calling token endpoint.
	nc, err := f.c.refreshToken(context.Background(), Credentials{AccessToken: "at-s1", RefreshToken: "rt-s1"}, "at-s1")
	if err != nil || nc.AccessToken != "at-s2" || tokenCalls.Load() != 0 {
		t.Fatalf("expected cached terminal at-s2, got %+v err=%v calls=%d", nc, err, tokenCalls.Load())
	}
	// When staleAccess matches terminal ("at-s2"), it must bypass cache and refresh.
	nc, err = f.c.refreshToken(context.Background(), Credentials{AccessToken: "at-s2", RefreshToken: "rt-s1"}, "at-s2")
	if err != nil || nc.AccessToken != "at-fresh" || tokenCalls.Load() != 1 {
		t.Fatalf("expected refresh to at-fresh, got %+v err=%v calls=%d", nc, err, tokenCalls.Load())
	}
}

func TestLockRefreshTokenRespectsContext(t *testing.T) {
	c := New(Options{})
	unlock, err := c.lockRefreshToken(context.Background(), "rt-lock")
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := c.lockRefreshToken(ctx, "rt-lock"); !publish.IsTransient(err) || publish.ErrorCode(err) != publish.CodeNetwork || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected transient CodeNetwork wrapping DeadlineExceeded, got %v", err)
	}

	// Pre-canceled context fails immediately without acquiring lock.
	pc, pcancel := context.WithCancel(context.Background())
	pcancel()
	if _, err := c.lockRefreshToken(pc, "rt-other"); !publish.IsTransient(err) || !errors.Is(err, context.Canceled) {
		t.Fatalf("expected transient wrapping Canceled, got %v", err)
	}

	unlock()
	c.refreshLocksMu.Lock()
	left := len(c.refreshLocks)
	c.refreshLocksMu.Unlock()
	if left != 0 {
		t.Fatalf("refreshLocks leaked %d entries", left)
	}
}
