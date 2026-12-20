package x

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

const (
	redirect = "https://zc.example/api/oauth/x/callback"
	authCode = "auth-code-SECRET"
)

// checkTokenAuth verifies a confidential-client token request.
func checkTokenAuth(t *testing.T, r *http.Request) {
	t.Helper()
	if r.Method != http.MethodPost || r.URL.Path != "/2/oauth2/token" {
		t.Errorf("token request %s %s", r.Method, r.URL)
	}
	if ct := r.Header.Get("Content-Type"); ct != "application/x-www-form-urlencoded" {
		t.Errorf("content type %q", ct)
	}
	id, secret, ok := r.BasicAuth()
	if !ok || id != "client-id" || secret != clientSecret {
		t.Errorf("basic auth %q %v", id, ok)
	}
	_ = r.ParseForm()
	if r.Form.Get("client_secret") != "" {
		t.Errorf("client secret in form")
	}
}

func TestPKCE(t *testing.T) {
	// RFC 7636 appendix B.
	if got := CodeChallenge("dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"); got != "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM" {
		t.Fatalf("challenge %s", got)
	}
	a, err := NewCodeVerifier()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := NewCodeVerifier()
	if len(a) != 43 || a == b || strings.ContainsAny(a, "+/=") {
		t.Fatalf("verifier %q %q", a, b)
	}
}

func TestBeginOAuth(t *testing.T) {
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) { t.Errorf("unexpected request") })
	b, err := f.c.BeginOAuth(context.Background(), nil, redirect, "state-1")
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(b.AuthorizeURL)
	q := u.Query()
	if u.Path != "/i/oauth2/authorize" || q.Get("response_type") != "code" || q.Get("client_id") != "client-id" ||
		q.Get("redirect_uri") != redirect || q.Get("state") != "state-1" ||
		q.Get("scope") != "tweet.read tweet.write users.read offline.access" || q.Get("code_challenge_method") != "S256" {
		t.Fatalf("authorize url %s", b.AuthorizeURL)
	}
	var p Pending
	if err := json.Unmarshal(b.Pending, &p); err != nil || p.CodeVerifier == "" {
		t.Fatalf("pending %s", b.Pending)
	}
	if q.Get("code_challenge") != CodeChallenge(p.CodeVerifier) {
		t.Fatalf("challenge mismatch")
	}
	if strings.Contains(b.AuthorizeURL, clientSecret) || strings.Contains(b.AuthorizeURL, p.CodeVerifier) {
		t.Fatalf("secret in authorize url")
	}
}

func TestBeginOAuthWithoutClient(t *testing.T) {
	c := New(Options{})
	if _, err := c.BeginOAuth(context.Background(), nil, redirect, "s"); publish.ErrorCode(err) != publish.CodeInvalidAccount {
		t.Fatalf("err %v", err)
	}
	c = New(Options{Client: func(context.Context) (ClientConfig, error) { return ClientConfig{}, context.Canceled }})
	if _, err := c.BeginOAuth(context.Background(), nil, redirect, "s"); publish.ErrorCode(err) != publish.CodeInvalidAccount {
		t.Fatalf("err %v", err)
	}
}

func TestCompleteOAuth(t *testing.T) {
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/2/oauth2/token":
			checkTokenAuth(t, r)
			if r.Form.Get("grant_type") != "authorization_code" || r.Form.Get("code") != authCode ||
				r.Form.Get("redirect_uri") != redirect || r.Form.Get("code_verifier") != "verifier-123" {
				t.Errorf("form %v", r.Form)
			}
			_, _ = w.Write([]byte(`{"token_type":"bearer","expires_in":7200,"access_token":"` + accessToken + `","scope":"tweet.read tweet.write users.read offline.access","refresh_token":"` + refreshToken + `"}`))
		case "/2/users/me":
			checkAuth(t, r, accessToken)
			_, _ = w.Write([]byte(`{"data":{"id":"42","name":"Zenit Hosting","username":"zenit"}}`))
		default:
			t.Errorf("unexpected %s", r.URL)
		}
	})
	res, err := f.c.CompleteOAuth(context.Background(), nil, json.RawMessage(`{"codeVerifier":"verifier-123"}`), redirect, authCode)
	if err != nil {
		t.Fatal(err)
	}
	var creds Credentials
	_ = json.Unmarshal(res.Credentials, &creds)
	if creds.AccessToken != accessToken || creds.RefreshToken != refreshToken || creds.Scope == "" ||
		creds.ExpiresAt == nil || !creds.ExpiresAt.Equal(fixedNow.Add(2*time.Hour)) {
		t.Fatalf("creds %+v", creds)
	}
	var st Settings
	_ = json.Unmarshal(res.Settings, &st)
	if st.UserID != "42" || st.Username != "zenit" || st.Name != "Zenit Hosting" || res.DisplayName != "@zenit" {
		t.Fatalf("settings %+v display %q", st, res.DisplayName)
	}
	if res.ExpiresAt == nil || strings.Contains(string(res.Settings), accessToken) {
		t.Fatalf("result %+v", res)
	}
}

func TestCompleteOAuthPublicClient(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/2/oauth2/token":
			_ = r.ParseForm()
			if _, _, ok := r.BasicAuth(); ok {
				t.Errorf("public client must not use basic auth")
			}
			if r.Form.Get("client_id") != "public-id" {
				t.Errorf("form %v", r.Form)
			}
			_, _ = w.Write([]byte(`{"access_token":"tok-public","expires_in":7200}`))
		case "/2/users/me":
			_, _ = w.Write([]byte(`{"data":{"id":"1","name":"N","username":"n"}}`))
		}
	}))
	defer srv.Close()
	c := New(Options{ClientID: "public-id", APIBaseURL: srv.URL, AuthBaseURL: srv.URL})
	if _, err := c.CompleteOAuth(context.Background(), nil, json.RawMessage(`{"codeVerifier":"v"}`), redirect, "code"); err != nil {
		t.Fatal(err)
	}
}

func TestCompleteOAuthErrors(t *testing.T) {
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"invalid_request","error_description":"Value passed for the authorization code was invalid."}`))
	})
	_, err := f.c.CompleteOAuth(context.Background(), nil, json.RawMessage(`{"codeVerifier":"v"}`), redirect, authCode)
	if publish.ErrorCode(err) != publish.CodeRejected || strings.Contains(err.Error(), authCode) {
		t.Fatalf("err %v", err)
	}
	noSecrets(t, err)

	if _, err := f.c.CompleteOAuth(context.Background(), nil, nil, redirect, authCode); publish.ErrorCode(err) != publish.CodeInvalidAccount {
		t.Fatalf("missing pending: %v", err)
	}
	if _, err := f.c.CompleteOAuth(context.Background(), nil, json.RawMessage(`{}`), redirect, authCode); publish.ErrorCode(err) != publish.CodeInvalidAccount {
		t.Fatalf("empty verifier: %v", err)
	}

	f = newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/2/oauth2/token" {
			_, _ = w.Write([]byte(`{"token_type":"bearer"}`))
		}
	})
	if _, err := f.c.CompleteOAuth(context.Background(), nil, json.RawMessage(`{"codeVerifier":"v"}`), redirect, authCode); publish.ErrorCode(err) != publish.CodeInvalidResponse {
		t.Fatalf("no token: %v", err)
	}

	f = newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/2/oauth2/token" {
			_, _ = w.Write([]byte(`{"access_token":"a-token-xyz","expires_in":7200}`))
			return
		}
		w.WriteHeader(http.StatusTooManyRequests)
	})
	_, err = f.c.CompleteOAuth(context.Background(), nil, json.RawMessage(`{"codeVerifier":"v"}`), redirect, authCode)
	if publish.ErrorCode(err) != publish.CodeRateLimit || !publish.IsTransient(err) {
		t.Fatalf("me 429: %v", err)
	}
}

func TestConcurrentRefreshSharesRotation(t *testing.T) {
	var tokenCalls int32
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/2/oauth2/token":
			_ = r.ParseForm()
			if n := atomic.AddInt32(&tokenCalls, 1); n > 1 {
				// The old refresh token was consumed by the first call.
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			time.Sleep(20 * time.Millisecond)
			_, _ = w.Write([]byte(`{"access_token":"access-new","expires_in":7200,"refresh_token":"refresh-new"}`))
		case "/2/tweets":
			checkAuth(t, r, "access-new")
			_, _ = w.Write([]byte(`{"data":{"id":"9"}}`))
		}
	})
	creds := validCreds()
	creds.ExpiresAt = &fixedNow
	acc := account(t, creds)
	var wg sync.WaitGroup
	errs := make(chan error, 5)
	for range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := f.c.Publish(context.Background(), acc, publish.PostContent{Text: "a"}, "")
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
		t.Fatalf("token calls %d", got)
	}
}

func TestTokenServerError(t *testing.T) {
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	})
	_, err := f.c.RefreshToken(context.Background(), validCreds())
	if publish.ErrorCode(err) != publish.CodeServer || !publish.IsTransient(err) {
		t.Fatalf("err %v", err)
	}
	if _, err := f.c.RefreshToken(context.Background(), Credentials{}); publish.ErrorCode(err) != publish.CodeAuth {
		t.Fatalf("err %v", err)
	}
}

func TestTokenRateLimitFallback(t *testing.T) {
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	})
	_, err := f.c.RefreshToken(context.Background(), validCreds())
	if publish.ErrorCode(err) != publish.CodeRateLimit || !publish.IsTransient(err) {
		t.Fatalf("err %v, want transient CodeRateLimit", err)
	}
	d, ok := publish.RetryAfter(err)
	if !ok || d != DefaultRateLimitWait {
		t.Fatalf("RetryAfter=(%v, %v), want %v", d, ok, DefaultRateLimitWait)
	}

	// Explicit Retry-After header must be preserved.
	f2 := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "42")
		w.WriteHeader(http.StatusTooManyRequests)
	})
	_, err = f2.c.RefreshToken(context.Background(), validCreds())
	if d, ok := publish.RetryAfter(err); !ok || d != 42*time.Second {
		t.Fatalf("explicit RetryAfter=(%v, %v), want 42s", d, ok)
	}
}
