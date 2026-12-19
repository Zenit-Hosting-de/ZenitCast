package reddit

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

const authCode = "auth-CODE-secret"

func TestBeginOAuth(t *testing.T) {
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) { t.Errorf("unexpected request") })
	ctx := context.Background()
	b, err := f.c.BeginOAuth(ctx, json.RawMessage(`{"subreddit":"https://www.reddit.com/r/zenit/","userAgent":" `+userAgent+` "}`), redirect, "state-1")
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(b.AuthorizeURL)
	q := u.Query()
	if u.Path != "/auth/api/v1/authorize" || q.Get("response_type") != "code" || q.Get("client_id") != "client-id" ||
		q.Get("redirect_uri") != redirect || q.Get("state") != "state-1" || q.Get("duration") != "permanent" ||
		q.Get("scope") != "submit identity read" {
		t.Fatalf("authorize url %s", b.AuthorizeURL)
	}
	if strings.Contains(b.AuthorizeURL, clientSecret) || len(b.Pending) != 0 {
		t.Fatal("secret in begin result")
	}
	var st Settings
	_ = json.Unmarshal(b.Settings, &st)
	if st.Subreddit != "zenit" || st.UserAgent != userAgent {
		t.Fatalf("settings %s", b.Settings)
	}
	if _, err := f.c.BeginOAuth(ctx, json.RawMessage(`{"subreddit":"bad name","userAgent":"x"}`), redirect, "s"); publish.ErrorCode(err) != publish.CodeInvalidAccount {
		t.Fatalf("err %v", err)
	}
	if _, err := f.c.BeginOAuth(ctx, json.RawMessage(`{"subreddit":"zenit"}`), redirect, "s"); publish.ErrorCode(err) != publish.CodeInvalidAccount {
		t.Fatalf("missing ua: %v", err)
	}
	if _, err := f.c.BeginOAuth(ctx, json.RawMessage(`{"userAgent":"x"}`), redirect, "s"); err != nil {
		t.Fatalf("empty subreddit: %v", err)
	}
}

func TestBeginOAuthWithoutClient(t *testing.T) {
	c := New(Options{})
	_, err := c.BeginOAuth(context.Background(), json.RawMessage(`{"userAgent":"x"}`), redirect, "s")
	if publish.ErrorCode(err) != publish.CodeInvalidAccount {
		t.Fatalf("err %v", err)
	}
	c = New(Options{Client: func(context.Context) (ClientConfig, error) { return ClientConfig{}, errors.New("db down") }})
	_, err = c.BeginOAuth(context.Background(), json.RawMessage(`{"userAgent":"x"}`), redirect, "s")
	if publish.ErrorCode(err) != publish.CodeInvalidAccount || strings.Contains(err.Error(), "db down") {
		t.Fatalf("err %v", err)
	}
}

func oauthHandler(t *testing.T, token string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/auth/api/v1/access_token":
			checkTokenRequest(t, r)
			_ = r.ParseForm()
			if r.PostForm.Get("grant_type") != "authorization_code" || r.PostForm.Get("code") != authCode ||
				r.PostForm.Get("redirect_uri") != redirect || r.PostForm.Has("client_secret") {
				t.Errorf("token form %v", r.PostForm)
			}
			_, _ = w.Write([]byte(token))
		case "/api/v1/me":
			checkAPIHeaders(t, r, accessToken)
			_, _ = w.Write([]byte(`{"id":"u1","name":"zenit"}`))
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
		}
	}
}

const goodToken = `{"access_token":"` + accessToken + `","token_type":"bearer","expires_in":86400,"refresh_token":"` + refreshToken + `","scope":"identity read submit"}`

func TestCompleteOAuth(t *testing.T) {
	f := newFixture(t, oauthHandler(t, goodToken))
	res, err := f.c.CompleteOAuth(context.Background(), json.RawMessage(`{"subreddit":"zenit","userAgent":"`+userAgent+`"}`), nil, redirect, authCode)
	if err != nil {
		t.Fatal(err)
	}
	var creds Credentials
	_ = json.Unmarshal(res.Credentials, &creds)
	if creds.AccessToken != accessToken || creds.RefreshToken != refreshToken || creds.Scope != "identity read submit" ||
		creds.ExpiresAt == nil || !creds.ExpiresAt.Equal(t0.Add(24*time.Hour)) {
		t.Fatalf("creds %+v", creds)
	}
	if res.ExpiresAt == nil || !res.ExpiresAt.Equal(*creds.ExpiresAt) {
		t.Fatalf("expires %v", res.ExpiresAt)
	}
	var st Settings
	_ = json.Unmarshal(res.Settings, &st)
	if st.Username != "zenit" || st.Subreddit != "zenit" || st.UserAgent != userAgent {
		t.Fatalf("settings %s", res.Settings)
	}
	if res.DisplayName != "u/zenit → r/zenit" {
		t.Fatalf("display %q", res.DisplayName)
	}
}

func TestCompleteOAuthProfileDefault(t *testing.T) {
	f := newFixture(t, oauthHandler(t, goodToken))
	res, err := f.c.CompleteOAuth(context.Background(), json.RawMessage(`{"userAgent":"`+userAgent+`"}`), nil, redirect, authCode)
	if err != nil {
		t.Fatal(err)
	}
	var st Settings
	_ = json.Unmarshal(res.Settings, &st)
	if st.Subreddit != "u_zenit" || res.DisplayName != "u/zenit → u/zenit" {
		t.Fatalf("settings %s %q", res.Settings, res.DisplayName)
	}
}

func TestCompleteOAuthErrors(t *testing.T) {
	settings := json.RawMessage(`{"subreddit":"zenit","userAgent":"` + userAgent + `"}`)
	tests := []struct {
		name  string
		token string
		code  string
	}{
		{"invalid grant", `{"error":"invalid_grant"}`, publish.CodeAuth},
		{"no refresh token", `{"access_token":"` + accessToken + `","expires_in":3600,"scope":"submit"}`, publish.CodeAuth},
		{"no submit scope", `{"access_token":"` + accessToken + `","refresh_token":"r","scope":"identity read"}`, publish.CodeAuth},
		{"no access token", `{"token_type":"bearer"}`, publish.CodeInvalidResponse},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t, oauthHandler(t, tt.token))
			_, err := f.c.CompleteOAuth(context.Background(), settings, nil, redirect, authCode)
			if publish.ErrorCode(err) != tt.code {
				t.Fatalf("err %v", err)
			}
			assertNoSecret(t, err)
			if err != nil && strings.Contains(err.Error(), authCode) {
				t.Fatal("code leaked")
			}
		})
	}
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"message":"Unauthorized ` + clientSecret + `","error":401}`))
	})
	_, err := f.c.CompleteOAuth(context.Background(), settings, nil, redirect, authCode)
	if publish.ErrorCode(err) != publish.CodeAuth {
		t.Fatalf("err %v", err)
	}
	assertNoSecret(t, err)
	if _, err := f.c.CompleteOAuth(context.Background(), json.RawMessage(`{}`), nil, redirect, authCode); publish.ErrorCode(err) != publish.CodeInvalidAccount {
		t.Fatalf("missing ua: %v", err)
	}
}

func TestTestConnection(t *testing.T) {
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		checkAPIHeaders(t, r, accessToken)
		if r.URL.Path != "/api/v1/me" {
			t.Errorf("unexpected %s", r.URL)
		}
		_, _ = w.Write([]byte(`{"name":"zenit"}`))
	})
	msg, err := f.c.TestConnection(context.Background(), defaultAccount(t))
	if err != nil || msg != "Verbunden als u/zenit (r/zenit)" {
		t.Fatalf("%q %v", msg, err)
	}
}

func TestHasScope(t *testing.T) {
	for scope, want := range map[string]bool{"": true, "submit": true, "identity,submit": true, "*": true, "identity read": false} {
		if hasScope(scope, "submit") != want {
			t.Errorf("%q", scope)
		}
	}
}

// With the installation-wide default User-Agent (set from
// ZENITCAST_PUBLIC_URL by the app) an account may leave its own empty.
func TestBeginOAuthDefaultUserAgent(t *testing.T) {
	ua := DefaultUserAgent("https://cast.example.org:8443/", "1.2.3")
	if ua != "web:cast.example.org:zenitcast:1.2.3" {
		t.Fatalf("default ua %q", ua)
	}
	c := New(Options{ClientID: "client-id", ClientSecret: clientSecret, UserAgent: ua})
	b, err := c.BeginOAuth(context.Background(), json.RawMessage(`{"subreddit":"zenit","userAgent":""}`), redirect, "s")
	if err != nil {
		t.Fatalf("BeginOAuth with empty per-account UA: %v", err)
	}
	var st Settings
	_ = json.Unmarshal(b.Settings, &st)
	if st.UserAgent != "" || st.Subreddit != "zenit" {
		t.Fatalf("settings %s (the default must not be stored per account)", b.Settings)
	}
}

func TestDefaultUserAgent(t *testing.T) {
	for _, tc := range []struct{ url, version, want string }{
		{"", "", "web:localhost:zenitcast:dev"},
		{"http://localhost:8080", "dev", "web:localhost:zenitcast:dev"},
		{"https://[::1]:8443", "v1.0.0+meta", "web:__1:zenitcast:v1.0.0_meta"},
		{"::not a url", "1", "web:localhost:zenitcast:1"},
	} {
		if got := DefaultUserAgent(tc.url, tc.version); got != tc.want {
			t.Errorf("DefaultUserAgent(%q, %q) = %q, want %q", tc.url, tc.version, got, tc.want)
		}
	}
}

func TestOAuthHardening(t *testing.T) {
	// Token error echoing returned access/refresh tokens is redacted and sanitized.
	f := newFixture(t, oauthHandler(t, `{"error":"bad\n`+accessToken+` `+refreshToken+` `+clientSecret+` `+authCode+`","access_token":"`+accessToken+`","refresh_token":"`+refreshToken+`"}`))
	settings := json.RawMessage(`{"subreddit":"zenit","userAgent":"` + userAgent + `"}`)
	_, err := f.c.CompleteOAuth(context.Background(), settings, nil, redirect, authCode)
	if publish.ErrorCode(err) != publish.CodeAuth {
		t.Fatalf("err = %v, want CodeAuth", err)
	}
	assertNoSecret(t, err)
	if strings.Contains(err.Error(), authCode) || strings.ContainsAny(err.Error(), "\r\n") {
		t.Fatalf("unsanitized error: %q", err.Error())
	}

	// ExchangeCode rejects invalid User-Agent before hitting network.
	fNoNet := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected HTTP request with bad UA")
	})
	if _, err := fNoNet.c.ExchangeCode(context.Background(), "bad\nua", redirect, authCode); publish.ErrorCode(err) != publish.CodeInvalidAccount {
		t.Fatalf("ExchangeCode bad UA: err = %v", err)
	}

	// BeginOAuth rejects invalid flair and trims valid flair.
	if _, err := fNoNet.c.BeginOAuth(context.Background(), json.RawMessage(`{"subreddit":"zenit","userAgent":"`+userAgent+`","flairId":"bad id"}`), redirect, "s"); publish.ErrorCode(err) != publish.CodeInvalidAccount {
		t.Fatalf("BeginOAuth bad flairId: err = %v", err)
	}
	b, err := fNoNet.c.BeginOAuth(context.Background(), json.RawMessage(`{"subreddit":"zenit","userAgent":"`+userAgent+`","flairId":" fl-1 ","flairText":" News "}`), redirect, "s")
	if err != nil {
		t.Fatalf("BeginOAuth valid flair: %v", err)
	}
	var st Settings
	_ = json.Unmarshal(b.Settings, &st)
	if st.FlairID != "fl-1" || st.FlairText != "News" {
		t.Fatalf("flair not trimmed: %+v", st)
	}

	// CompleteOAuth rejects invalid flair before hitting network.
	if _, err := fNoNet.c.CompleteOAuth(context.Background(), json.RawMessage(`{"subreddit":"zenit","userAgent":"`+userAgent+`","flairText":"bad\ntext"}`), nil, redirect, authCode); publish.ErrorCode(err) != publish.CodeInvalidAccount {
		t.Fatalf("CompleteOAuth bad flairText: err = %v", err)
	}

	// Huge expires_in does not overflow into a past timestamp.
	creds := Token{AccessToken: accessToken, ExpiresIn: 1 << 62}.credentials(t0, Credentials{})
	if creds.ExpiresAt == nil || !creds.ExpiresAt.Equal(t0.Add(maxExpiresInSeconds*time.Second)) {
		t.Fatalf("expires_in overflow: %v", creds.ExpiresAt)
	}
}
