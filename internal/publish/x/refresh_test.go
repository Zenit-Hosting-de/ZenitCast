package x

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

// TestRefreshAccountReload covers the decision after X rejected the refresh
// token: only credentials with a different refresh token, as stored by
// another process, may be used; anything else keeps the auth error.
func TestRefreshAccountReload(t *testing.T) {
	soon := fixedNow.Add(refreshLeeway - time.Second)
	later := fixedNow.Add(time.Hour)
	stored := func(c Credentials) json.RawMessage { b, _ := json.Marshal(c); return b }
	tests := []struct {
		name       string
		tokenErr   int // status for the first token request
		reload     func() (json.RawMessage, error)
		noReload   bool
		wantAccess string
		wantCode   string
		transient  bool
		wantCalls  int // token requests
	}{
		{name: "server error is not an auth failure", tokenErr: 503, noReload: true,
			wantCode: publish.CodeServer, transient: true, wantCalls: 1},
		{name: "reload fails", tokenErr: 400,
			reload:   func() (json.RawMessage, error) { return nil, errors.New("db down") },
			wantCode: publish.CodeAuth, wantCalls: 1},
		{name: "stored credentials unreadable", tokenErr: 400,
			reload:   func() (json.RawMessage, error) { return json.RawMessage(`{`), nil },
			wantCode: publish.CodeAuth, wantCalls: 1},
		{name: "stored without refresh token", tokenErr: 400,
			reload: func() (json.RawMessage, error) {
				return stored(Credentials{AccessToken: "other", ExpiresAt: &later}), nil
			},
			wantCode: publish.CodeAuth, wantCalls: 1},
		{name: "stored token unchanged", tokenErr: 400,
			reload: func() (json.RawMessage, error) {
				return stored(Credentials{AccessToken: "other", ExpiresAt: &later, RefreshToken: refreshToken}), nil
			},
			wantCode: publish.CodeAuth, wantCalls: 1},
		{name: "rotated and still valid", tokenErr: 400,
			reload: func() (json.RawMessage, error) {
				return stored(Credentials{AccessToken: "rotated", ExpiresAt: &later, RefreshToken: "refresh-2"}), nil
			},
			wantAccess: "rotated", wantCalls: 1},
		{name: "rotated without expiry", tokenErr: 400,
			reload: func() (json.RawMessage, error) {
				return stored(Credentials{AccessToken: "rotated", RefreshToken: "refresh-2"}), nil
			},
			wantAccess: "rotated", wantCalls: 1},
		{name: "rotated but expiring within leeway", tokenErr: 400,
			reload: func() (json.RawMessage, error) {
				return stored(Credentials{AccessToken: "rotated", ExpiresAt: &soon, RefreshToken: "refresh-2"}), nil
			},
			wantAccess: "fresh", wantCalls: 2},
		{name: "rotated without access token", tokenErr: 400,
			reload: func() (json.RawMessage, error) {
				return stored(Credentials{RefreshToken: "refresh-2"}), nil
			},
			wantAccess: "fresh", wantCalls: 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/2/oauth2/token" {
					t.Errorf("unexpected %s", r.URL.Path)
					return
				}
				_ = r.ParseForm()
				calls.Add(1)
				switch r.PostForm.Get("refresh_token") {
				case refreshToken:
					w.WriteHeader(tt.tokenErr)
					_, _ = w.Write([]byte(`{"error":"invalid_request"}`))
				case "refresh-2":
					_, _ = w.Write([]byte(`{"access_token":"fresh","expires_in":7200,"refresh_token":"refresh-3"}`))
				default:
					t.Errorf("refresh_token %q", r.PostForm.Get("refresh_token"))
				}
			}))
			t.Cleanup(srv.Close)
			reloads := 0
			c := New(Options{
				HTTP:     publish.NewHTTP(publish.HTTPOptions{Now: func() time.Time { return fixedNow }}),
				ClientID: "client-id", ClientSecret: clientSecret,
				APIBaseURL: srv.URL, AuthBaseURL: srv.URL,
				Now: func() time.Time { return fixedNow },
				Reload: func(_ context.Context, acc publish.Account) (publish.Account, error) {
					reloads++
					if tt.reload == nil {
						return acc, nil
					}
					cr, err := tt.reload()
					acc.Credentials = cr
					return acc, err
				},
			})
			creds := validCreds()
			creds.ExpiresAt = &fixedNow
			res, err := c.RefreshCredentials(context.Background(), account(t, creds))
			noSecrets(t, err)
			if int(calls.Load()) != tt.wantCalls {
				t.Fatalf("token calls %d, want %d", calls.Load(), tt.wantCalls)
			}
			if tt.noReload && reloads != 0 {
				t.Fatalf("reload called %d times", reloads)
			}
			if tt.wantCode != "" {
				if publish.ErrorCode(err) != tt.wantCode || publish.IsTransient(err) != tt.transient {
					t.Fatalf("err %v, want %s transient %v", err, tt.wantCode, tt.transient)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var got Credentials
			if err := json.Unmarshal(res.Credentials, &got); err != nil || got.AccessToken != tt.wantAccess {
				t.Fatalf("credentials %s err %v, want access %s", res.Credentials, err, tt.wantAccess)
			}
		})
	}
}

func TestRateLimitWait(t *testing.T) {
	unix := func(d time.Duration) string { return strconv.FormatInt(fixedNow.Add(d).Unix(), 10) }
	tests := []struct {
		name   string
		header map[string]string
		want   time.Duration
		ok     bool
	}{
		{"no headers", nil, 0, false},
		{"daily remaining but no reset", map[string]string{"X-User-Limit-24hour-Remaining": "3", "X-User-Limit-24hour-Reset": unix(time.Hour)}, 0, false},
		{"daily exhausted without reset falls back to window", map[string]string{
			"X-User-Limit-24hour-Remaining": " 0 ", "X-Rate-Limit-Reset": unix(time.Minute)}, time.Minute, true},
		{"daily exhausted with garbage reset falls back to window", map[string]string{
			"X-User-Limit-24hour-Remaining": "0", "X-User-Limit-24hour-Reset": "soon", "X-Rate-Limit-Reset": unix(2 * time.Minute)}, 2 * time.Minute, true},
		{"reset in milliseconds or seconds-from-now rejected", map[string]string{"X-Rate-Limit-Reset": "900"}, 0, false},
		{"negative reset rejected", map[string]string{"X-Rate-Limit-Reset": "-1700000000"}, 0, false},
		{"reset now clamps to one second", map[string]string{"X-Rate-Limit-Reset": unix(0)}, time.Second, true},
		{"whitespace tolerated", map[string]string{"X-Rate-Limit-Reset": " " + unix(30*time.Second) + " "}, 30 * time.Second, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := http.Header{}
			for k, v := range tt.header {
				h.Set(k, v)
			}
			got, ok := rateLimitWait(h, fixedNow)
			if got != tt.want || ok != tt.ok {
				t.Fatalf("got %v %v, want %v %v", got, ok, tt.want, tt.ok)
			}
		})
	}
}

func TestRateLimitTransportDefaultBlocksLoopback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	publish.TestingAllowInternalAddresses.Store(false)
	t.Cleanup(func() { publish.TestingAllowInternalAddresses.Store(true) })

	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL, nil)
	if _, err := (&RateLimitTransport{}).RoundTrip(req); err == nil {
		t.Fatal("expected loopback request to be blocked by default transport")
	}
	if defaultTransport() != defaultTransport() {
		t.Fatal("defaultTransport must return a cached shared instance")
	}
}

func TestRefreshTokenConcurrentDifferentAccounts(t *testing.T) {
	entered := make(chan string, 2)
	release := make(chan struct{})
	var once sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		rt := r.PostForm.Get("refresh_token")
		entered <- rt
		select {
		case <-release:
		case <-time.After(3 * time.Second):
			t.Errorf("refresh for %s blocked waiting for another account", rt)
		}
		_, _ = fmt.Fprintf(w, `{"access_token":"acc-%s","expires_in":7200,"refresh_token":"next-%s"}`, rt, rt)
	}))
	defer srv.Close()

	c := New(Options{
		HTTP:       publish.NewHTTP(publish.HTTPOptions{Now: func() time.Time { return fixedNow }}),
		ClientID:   "client-id",
		APIBaseURL: srv.URL,
		Now:        func() time.Time { return fixedNow },
	})

	errs := make(chan error, 2)
	for _, rt := range []string{"rt-a", "rt-b"} {
		go func(tok string) {
			_, err := c.RefreshToken(context.Background(), Credentials{RefreshToken: tok})
			errs <- err
		}(rt)
	}

	seen := map[string]bool{}
	for i := 0; i < 2; i++ {
		select {
		case tok := <-entered:
			seen[tok] = true
		case <-time.After(2 * time.Second):
			once.Do(func() { close(release) })
			t.Fatalf("expected both accounts to refresh concurrently, saw %v", seen)
		}
	}
	once.Do(func() { close(release) })
	for i := 0; i < 2; i++ {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	c.refreshLocksMu.Lock()
	left := len(c.refreshLocks)
	c.refreshLocksMu.Unlock()
	if left != 0 {
		t.Fatalf("expected refreshLocks map cleaned up, got %d entries", left)
	}
}

func TestRotatedCacheCapped(t *testing.T) {
	c := New(Options{})
	base := fixedNow
	for i := 0; i < maxRotatedEntries+50; i++ {
		c.storeRotated(fmt.Sprintf("tok-%d", i), Credentials{AccessToken: "a"}, base.Add(time.Duration(i)*time.Second))
	}
	c.rotatedMu.Lock()
	n := len(c.rotated)
	_, hasOldest := c.rotated["tok-0"]
	_, hasNewest := c.rotated[fmt.Sprintf("tok-%d", maxRotatedEntries+49)]
	c.rotatedMu.Unlock()
	if n != maxRotatedEntries || hasOldest || !hasNewest {
		t.Fatalf("rotated cache cap broken: len=%d hasOldest=%v hasNewest=%v", n, hasOldest, hasNewest)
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

type cancelAfterResponseTransport struct {
	base   http.RoundTripper
	cancel func()
}

func (t cancelAfterResponseTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	if err == nil && req.URL.Path == "/2/oauth2/token" {
		resp.Body = &cancelOnCloseBody{rc: resp.Body, cancel: t.cancel}
	}
	return resp, err
}

func TestOnRefreshDetachedContextAndFallbackRetryAt(t *testing.T) {
	var ctxErr error
	var hasDeadline bool
	ctx, cancel := context.WithCancel(context.Background())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/2/oauth2/token":
			_, _ = w.Write([]byte(`{"access_token":"new-acc","expires_in":7200,"refresh_token":"new-rt"}`))
		case "/2/tweets":
			w.WriteHeader(http.StatusTooManyRequests)
		}
	}))
	defer srv.Close()

	c := New(Options{
		HTTP: publish.NewHTTP(publish.HTTPOptions{
			Now:       func() time.Time { return fixedNow },
			Transport: cancelAfterResponseTransport{base: http.DefaultTransport, cancel: cancel},
		}),
		ClientID:   "client-id",
		APIBaseURL: srv.URL,
		Now:        func() time.Time { return fixedNow },
		OnRefresh: func(rctx context.Context, _ publish.Account, _ publish.OAuthResult) error {
			ctxErr = rctx.Err()
			_, hasDeadline = rctx.Deadline()
			return nil
		},
	})
	expired := fixedNow
	creds := validCreds()
	creds.ExpiresAt = &expired
	s := &session{acc: account(t, creds), creds: creds}
	if err := c.refreshSession(ctx, s); err != nil {
		t.Fatal(err)
	}
	if ctx.Err() == nil || ctxErr != nil || !hasDeadline {
		t.Fatalf("onRefresh context must be detached with timeout: parentErr=%v ctxErr=%v hasDeadline=%v", ctx.Err(), ctxErr, hasDeadline)
	}

	_, err := c.Publish(context.Background(), account(t, validCreds()), publish.PostContent{Text: "hi"}, "")
	var pe *publish.Error
	if !errors.As(err, &pe) || pe.RetryAfter != DefaultRateLimitWait || !pe.RetryAt.Equal(fixedNow.Add(DefaultRateLimitWait)) {
		t.Fatalf("fallback RetryAt not set: %+v", pe)
	}
}

func TestLockRefreshTokenRespectsContextCancel(t *testing.T) {
	c := New(Options{})
	const tok = "rt-cancel-test"

	// Pre-cancelled context fails immediately without leaving an entry.
	cancelledCtx, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	if _, err := c.lockRefreshToken(cancelledCtx, tok); err == nil || !publish.IsTransient(err) || publish.ErrorCode(err) != publish.CodeNetwork || !errors.Is(err, context.Canceled) {
		t.Fatalf("pre-cancelled lockRefreshToken err = %v, want transient CodeNetwork wrapping context.Canceled", err)
	}
	c.refreshLocksMu.Lock()
	if len(c.refreshLocks) != 0 {
		c.refreshLocksMu.Unlock()
		t.Fatalf("expected empty refreshLocks after pre-cancelled context")
	}
	c.refreshLocksMu.Unlock()

	// Waiting waiter exits cleanly when its context is cancelled and ref count is cleaned up.
	unlock, err := c.lockRefreshToken(context.Background(), tok)
	if err != nil {
		t.Fatalf("initial lockRefreshToken failed: %v", err)
	}

	waitCtx, cancelWait := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		_, lerr := c.lockRefreshToken(waitCtx, tok)
		errCh <- lerr
	}()

	// Wait until the waiter increments refs to 2.
	deadline := time.Now().Add(2 * time.Second)
	for {
		c.refreshLocksMu.Lock()
		tl := c.refreshLocks[tok]
		refs := 0
		if tl != nil {
			refs = tl.refs
		}
		c.refreshLocksMu.Unlock()
		if refs == 2 {
			break
		}
		if time.Now().After(deadline) {
			cancelWait()
			unlock()
			t.Fatal("timed out waiting for second lock waiter")
		}
		time.Sleep(time.Millisecond)
	}

	cancelWait()
	select {
	case lerr := <-errCh:
		if lerr == nil || !publish.IsTransient(lerr) || publish.ErrorCode(lerr) != publish.CodeNetwork || !errors.Is(lerr, context.Canceled) {
			t.Fatalf("waiter lockRefreshToken err = %v, want transient CodeNetwork wrapping context.Canceled", lerr)
		}
	case <-time.After(2 * time.Second):
		unlock()
		t.Fatal("waiter did not abort on context cancellation")
	}

	c.refreshLocksMu.Lock()
	if tl := c.refreshLocks[tok]; tl == nil || tl.refs != 1 {
		c.refreshLocksMu.Unlock()
		t.Fatalf("expected refs decremented to 1 after waiter cancel, got %+v", tl)
	}
	c.refreshLocksMu.Unlock()

	unlock()
	c.refreshLocksMu.Lock()
	left := len(c.refreshLocks)
	c.refreshLocksMu.Unlock()
	if left != 0 {
		t.Fatalf("expected refreshLocks cleaned up, got %d entries", left)
	}
}
