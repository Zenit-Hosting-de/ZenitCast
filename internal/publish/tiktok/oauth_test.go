package tiktok

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

var testNow = time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)

type fixture struct {
	srv       *httptest.Server
	c         *Connector
	refreshed []publish.OAuthResult
}

func newFixture(t *testing.T, handler http.HandlerFunc) *fixture {
	t.Helper()
	f := &fixture{}
	f.srv = httptest.NewServer(handler)
	t.Cleanup(f.srv.Close)
	f.c = New(Options{
		ClientID:     "tt-client-key",
		ClientSecret: "tt-client-secret",
		AuthBaseURL:  f.srv.URL,
		APIBaseURL:   f.srv.URL,
		PollInterval: time.Millisecond,
		PollAttempts: 4,
		ChunkSize:    5,
		Sleep:        func(context.Context, time.Duration) error { return nil },
		Now:          func() time.Time { return testNow },
		OnRefresh: func(_ context.Context, _ publish.Account, res publish.OAuthResult) error {
			f.refreshed = append(f.refreshed, res)
			return nil
		},
	})
	return f
}

func testAccount(t *testing.T, st Settings, creds Credentials) publish.Account {
	t.Helper()
	sj, _ := json.Marshal(st)
	cj, _ := json.Marshal(creds)
	return publish.Account{
		ID:          uuid.New(),
		Platform:    "tiktok",
		DisplayName: "@zenit",
		Settings:    sj,
		Credentials: cj,
	}
}

func validCreds() Credentials {
	exp := testNow.Add(24 * time.Hour)
	rexp := testNow.Add(365 * 24 * time.Hour)
	return Credentials{
		AccessToken:      "tt-access-token",
		ExpiresAt:        &exp,
		RefreshToken:     "tt-refresh-token",
		RefreshExpiresAt: &rexp,
		OpenID:           "open-123",
		Scope:            DefaultScopes,
	}
}

func TestBeginAndCompleteOAuth(t *testing.T) {
	var seenCode, seenVerifier, seenClientKey, seenClientSecret string
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/oauth/token/":
			_ = r.ParseForm()
			seenCode = r.FormValue("code")
			seenVerifier = r.FormValue("code_verifier")
			seenClientKey = r.FormValue("client_key")
			seenClientSecret = r.FormValue("client_secret")
			if r.FormValue("grant_type") != "authorization_code" {
				t.Errorf("grant_type = %q", r.FormValue("grant_type"))
			}
			_, _ = w.Write([]byte(`{
				"open_id":"open-999",
				"scope":"user.info.basic,video.publish",
				"access_token":"tok-new",
				"expires_in":86400,
				"refresh_token":"ref-new",
				"refresh_expires_in":31536000,
				"token_type":"Bearer"
			}`))
		case "/v2/user/info/":
			if r.Header.Get("Authorization") != "Bearer tok-new" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{
				"data":{"user":{"open_id":"open-999","username":"zenit_de","display_name":"Zenit Hosting"}},
				"error":{"code":"ok","message":""}
			}`))
		default:
			http.NotFound(w, r)
		}
	})

	begin, err := f.c.BeginOAuth(context.Background(), json.RawMessage(`{"privacyLevel":"SELF_ONLY"}`),
		"https://zenitcast.example/api/oauth/tiktok/callback", "state-123")
	if err != nil {
		t.Fatalf("BeginOAuth: %v", err)
	}
	u, err := url.Parse(begin.AuthorizeURL)
	if err != nil {
		t.Fatalf("parse url: %v", err)
	}
	q := u.Query()
	if q.Get("client_key") != "tt-client-key" || q.Get("state") != "state-123" ||
		q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" {
		t.Fatalf("authorize query = %v", q)
	}
	var p Pending
	if err := json.Unmarshal(begin.Pending, &p); err != nil || p.CodeVerifier == "" {
		t.Fatalf("pending = %s", begin.Pending)
	}
	if CodeChallenge(p.CodeVerifier) != q.Get("code_challenge") {
		t.Fatal("PKCE challenge mismatch")
	}

	res, err := f.c.CompleteOAuth(context.Background(), begin.Settings, begin.Pending,
		"https://zenitcast.example/api/oauth/tiktok/callback", "auth-code-1")
	if err != nil {
		t.Fatalf("CompleteOAuth: %v", err)
	}
	if seenCode != "auth-code-1" || seenVerifier != p.CodeVerifier || seenClientKey != "tt-client-key" || seenClientSecret != "tt-client-secret" {
		t.Fatalf("token form mismatch: code=%q verifier=%q key=%q", seenCode, seenVerifier, seenClientKey)
	}
	if res.DisplayName != "@zenit_de" || res.ExpiresAt == nil || !res.ExpiresAt.Equal(testNow.Add(24*time.Hour)) {
		t.Fatalf("res = %+v", res)
	}
	var st Settings
	_ = json.Unmarshal(res.Settings, &st)
	if st.OpenID != "open-999" || st.Username != "zenit_de" || st.PrivacyLevel != "SELF_ONLY" {
		t.Fatalf("settings = %+v", st)
	}
	var creds Credentials
	_ = json.Unmarshal(res.Credentials, &creds)
	if creds.AccessToken != "tok-new" || creds.RefreshToken != "ref-new" || creds.RefreshExpiresAt == nil {
		t.Fatalf("creds = %+v", creds)
	}
}

func TestBeginOAuthErrors(t *testing.T) {
	c := New(Options{})
	if _, err := c.BeginOAuth(context.Background(), nil, "https://x/cb", "s"); publish.ErrorCode(err) != publish.CodeInvalidAccount {
		t.Fatalf("missing client err = %v", err)
	}
	c2 := New(Options{ClientID: "k", ClientSecret: "s"})
	if _, err := c2.BeginOAuth(context.Background(), json.RawMessage(`{"privacyLevel":"BAD"}`), "https://x/cb", "s"); publish.ErrorCode(err) != publish.CodeInvalidAccount {
		t.Fatalf("bad privacy err = %v", err)
	}
}

func TestRefreshTokenAndAutoRefresh(t *testing.T) {
	refreshCalls := 0
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/oauth/token/":
			refreshCalls++
			_ = r.ParseForm()
			if r.FormValue("grant_type") != "refresh_token" || r.FormValue("refresh_token") != "tt-refresh-token" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(`{
				"open_id":"open-123",
				"access_token":"tt-access-renewed",
				"expires_in":3600,
				"refresh_token":"tt-refresh-rotated",
				"refresh_expires_in":86400
			}`))
		case "/v2/user/info/":
			if r.Header.Get("Authorization") != "Bearer tt-access-renewed" {
				_, _ = w.Write([]byte(`{"error":{"code":"access_token_invalid","message":"expired"}}`))
				return
			}
			_, _ = w.Write([]byte(`{"data":{"user":{"open_id":"open-123","username":"zenit"}},"error":{"code":"ok"}}`))
		default:
			http.NotFound(w, r)
		}
	})

	// Explicit RefreshToken
	acc := testAccount(t, Settings{OpenID: "open-123"}, validCreds())
	res, err := f.c.RefreshToken(context.Background(), acc)
	if err != nil {
		t.Fatalf("RefreshToken: %v", err)
	}
	var nc Credentials
	_ = json.Unmarshal(res.Credentials, &nc)
	if nc.AccessToken != "tt-access-renewed" || nc.RefreshToken != "tt-refresh-rotated" || res.ExpiresAt == nil {
		t.Fatalf("refreshed creds = %+v", nc)
	}

	// Proactive refresh when expired during VerifyConnection
	expired := testNow.Add(-time.Minute)
	cExpired := validCreds()
	cExpired.ExpiresAt = &expired
	accExp := testAccount(t, Settings{OpenID: "open-123"}, cExpired)
	vr, err := f.c.VerifyConnection(context.Background(), accExp)
	if err != nil || !vr.OK || vr.Status != publish.StatusConnected {
		t.Fatalf("VerifyConnection after proactive refresh: vr=%+v err=%v", vr, err)
	}
	if len(f.refreshed) != 1 || refreshCalls != 2 {
		t.Fatalf("expected OnRefresh called once and 2 refresh calls, got %d / %d", len(f.refreshed), refreshCalls)
	}

	// Reactive refresh on access_token_invalid
	vr2, err := f.c.VerifyConnection(context.Background(), acc)
	if err != nil || !vr2.OK {
		t.Fatalf("VerifyConnection reactive refresh: vr=%+v err=%v", vr2, err)
	}
	if len(f.refreshed) != 2 {
		t.Fatalf("expected OnRefresh called twice, got %d", len(f.refreshed))
	}
}

func TestRefreshTokenFailures(t *testing.T) {
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"invalid_grant","error_description":"refresh token revoked"}`))
	})
	acc := testAccount(t, Settings{}, validCreds())
	if _, err := f.c.RefreshToken(context.Background(), acc); publish.ErrorCode(err) != publish.CodeAuth {
		t.Fatalf("rejected refresh err = %v", err)
	}
	// Missing refresh token
	noRef := testAccount(t, Settings{}, Credentials{AccessToken: "a"})
	if _, err := f.c.RefreshToken(context.Background(), noRef); publish.ErrorCode(err) != publish.CodeAuth {
		t.Fatalf("missing refresh err = %v", err)
	}
	// Expired refresh token
	past := testNow.Add(-time.Hour)
	expRef := validCreds()
	expRef.RefreshExpiresAt = &past
	if _, err := f.c.RefreshToken(context.Background(), testAccount(t, Settings{}, expRef)); publish.ErrorCode(err) != publish.CodeAuth {
		t.Fatalf("expired refresh err = %v", err)
	}
	// Redaction check: ensure secret is never leaked
	_, err := f.c.RefreshToken(context.Background(), acc)
	if strings.Contains(err.Error(), "tt-client-secret") || strings.Contains(err.Error(), "tt-refresh-token") {
		t.Fatalf("secret leaked in error: %v", err)
	}
}
