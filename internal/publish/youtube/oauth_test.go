package youtube

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

func TestBeginAndCompleteOAuth(t *testing.T) {
	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	var gotGrant, gotCode, gotVerifier, gotClientID, gotClientSecret, gotRedirect string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/token":
			if err := r.ParseForm(); err != nil {
				t.Fatalf("parse form: %v", err)
			}
			gotGrant = r.FormValue("grant_type")
			gotCode = r.FormValue("code")
			gotVerifier = r.FormValue("code_verifier")
			gotClientID = r.FormValue("client_id")
			gotClientSecret = r.FormValue("client_secret")
			gotRedirect = r.FormValue("redirect_uri")
			_, _ = w.Write([]byte(`{"access_token":"ya29.fresh","refresh_token":"1//ref-tok","expires_in":3600,"scope":"https://www.googleapis.com/auth/youtube.upload","token_type":"Bearer"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/youtube/v3/channels":
			if r.Header.Get("Authorization") != "Bearer ya29.fresh" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			if r.URL.Query().Get("mine") != "true" || r.URL.Query().Get("part") != "snippet" {
				t.Errorf("unexpected channels query: %s", r.URL.RawQuery)
			}
			_, _ = w.Write([]byte(`{"items":[{"id":"UC12345","snippet":{"title":"ZenitCast Kanal","customUrl":"@zenitcast"}}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	conn := New(Options{
		ClientID:     "google-cid",
		ClientSecret: "google-csec",
		AuthBaseURL:  "https://accounts.example.test",
		TokenBaseURL: srv.URL,
		APIBaseURL:   srv.URL,
		Now:          func() time.Time { return now },
	})

	begin, err := conn.BeginOAuth(context.Background(), json.RawMessage(`{"visibility":"unlisted","categoryId":"28"}`),
		"https://app.example/api/oauth/youtube/callback", "state-xyz")
	if err != nil {
		t.Fatalf("BeginOAuth: %v", err)
	}
	u, err := url.Parse(begin.AuthorizeURL)
	if err != nil {
		t.Fatalf("parse authorizeUrl: %v", err)
	}
	q := u.Query()
	if q.Get("client_id") != "google-cid" ||
		q.Get("response_type") != "code" ||
		q.Get("state") != "state-xyz" ||
		q.Get("code_challenge_method") != "S256" ||
		q.Get("code_challenge") == "" ||
		q.Get("access_type") != "offline" ||
		q.Get("prompt") != "consent" {
		t.Fatalf("unexpected authorize query: %v", q)
	}
	if !strings.Contains(q.Get("scope"), "youtube.upload") || !strings.Contains(q.Get("scope"), "youtube.readonly") {
		t.Fatalf("unexpected scopes: %q", q.Get("scope"))
	}

	var p Pending
	if err := json.Unmarshal(begin.Pending, &p); err != nil || p.CodeVerifier == "" {
		t.Fatalf("pending = %s, err = %v", begin.Pending, err)
	}
	if CodeChallenge(p.CodeVerifier) != q.Get("code_challenge") {
		t.Fatalf("PKCE challenge mismatch")
	}

	res, err := conn.CompleteOAuth(context.Background(), begin.Settings, begin.Pending,
		"https://app.example/api/oauth/youtube/callback", "auth-code-1")
	if err != nil {
		t.Fatalf("CompleteOAuth: %v", err)
	}
	if gotGrant != "authorization_code" || gotCode != "auth-code-1" || gotVerifier != p.CodeVerifier ||
		gotClientID != "google-cid" || gotClientSecret != "google-csec" ||
		gotRedirect != "https://app.example/api/oauth/youtube/callback" {
		t.Fatalf("unexpected token request fields: grant=%q code=%q cid=%q", gotGrant, gotCode, gotClientID)
	}
	if res.DisplayName != "ZenitCast Kanal" {
		t.Fatalf("DisplayName = %q, want ZenitCast Kanal", res.DisplayName)
	}
	if res.ExpiresAt == nil || !res.ExpiresAt.Equal(now.Add(time.Hour)) {
		t.Fatalf("ExpiresAt = %v", res.ExpiresAt)
	}
	var st Settings
	if err := json.Unmarshal(res.Settings, &st); err != nil {
		t.Fatal(err)
	}
	if st.ChannelID != "UC12345" || st.ChannelTitle != "ZenitCast Kanal" || st.Visibility != "unlisted" || st.CategoryID != "28" {
		t.Fatalf("Settings = %+v", st)
	}
	var creds Credentials
	if err := json.Unmarshal(res.Credentials, &creds); err != nil {
		t.Fatal(err)
	}
	if creds.AccessToken != "ya29.fresh" || creds.RefreshToken != "1//ref-tok" {
		t.Fatalf("Credentials = %+v", creds)
	}
}

func TestBeginOAuthValidation(t *testing.T) {
	conn := New(Options{})
	if _, err := conn.BeginOAuth(context.Background(), nil, "https://app.example/cb", "s"); publish.ErrorCode(err) != publish.CodeInvalidAccount {
		t.Fatalf("missing client id: err = %v", err)
	}
	conn = New(Options{ClientID: "cid"})
	if _, err := conn.BeginOAuth(context.Background(), json.RawMessage(`{"visibility":"friends"}`), "https://app.example/cb", "s"); publish.ErrorCode(err) != publish.CodeInvalidAccount {
		t.Fatalf("invalid visibility: err = %v", err)
	}
}

func TestTokenRefresherAndAutoRefresh(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	var tokenCalls atomic.Int32
	var persisted atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/token":
			tokenCalls.Add(1)
			_ = r.ParseForm()
			if r.FormValue("grant_type") != "refresh_token" || r.FormValue("refresh_token") != "ref-1" {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
				return
			}
			// Google usually omits refresh_token on refresh responses; old one must be kept.
			_, _ = w.Write([]byte(`{"access_token":"ya29.renewed","expires_in":3600}`))
		case "/youtube/v3/channels":
			if r.Header.Get("Authorization") != "Bearer ya29.renewed" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{"items":[{"id":"UC999","snippet":{"title":"Mein Shorts Kanal"}}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	conn := New(Options{
		ClientID:     "cid",
		ClientSecret: "csec",
		TokenBaseURL: srv.URL,
		APIBaseURL:   srv.URL,
		Now:          func() time.Time { return now },
		OnRefresh: func(_ context.Context, _ publish.Account, res publish.OAuthResult) error {
			persisted.Add(1)
			var c Credentials
			if err := json.Unmarshal(res.Credentials, &c); err != nil || c.AccessToken != "ya29.renewed" || c.RefreshToken != "ref-1" {
				t.Errorf("OnRefresh got unexpected creds: %s", res.Credentials)
			}
			return nil
		},
	})

	expSoon := now.Add(2 * time.Minute)
	acc := publish.Account{
		ID:          uuid.New(),
		Platform:    "youtube",
		DisplayName: "Mein Shorts Kanal",
		Credentials: mustJSON(Credentials{AccessToken: "ya29.old", RefreshToken: "ref-1", ExpiresAt: &expSoon}),
	}

	// Explicit publish.TokenRefresher call.
	res, err := conn.RefreshToken(context.Background(), acc)
	if err != nil {
		t.Fatalf("RefreshToken: %v", err)
	}
	if res.ExpiresAt == nil || !res.ExpiresAt.Equal(now.Add(time.Hour)) {
		t.Fatalf("unexpected ExpiresAt: %v", res.ExpiresAt)
	}

	// TestConnection triggers automatic refresh (reuses rotation cache) and OnRefresh callback.
	msg, err := conn.TestConnection(context.Background(), acc)
	if err != nil {
		t.Fatalf("TestConnection: %v", err)
	}
	if !strings.Contains(msg, "Mein Shorts Kanal") {
		t.Fatalf("TestConnection msg = %q", msg)
	}
	if tokenCalls.Load() != 1 {
		t.Fatalf("expected rotation cache to avoid second token call, got %d", tokenCalls.Load())
	}
	if persisted.Load() != 1 {
		t.Fatalf("expected OnRefresh called once, got %d", persisted.Load())
	}
}

func TestRefreshReloadFallback(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/token" {
			_ = r.ParseForm()
			if r.FormValue("refresh_token") == "stale-ref" {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
				return
			}
			_, _ = w.Write([]byte(`{"access_token":"ya29.from-reload","expires_in":3600}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	future := now.Add(30 * time.Minute)
	conn := New(Options{
		ClientID:     "cid",
		TokenBaseURL: srv.URL,
		Now:          func() time.Time { return now },
		Reload: func(_ context.Context, acc publish.Account) (publish.Account, error) {
			acc.Credentials = mustJSON(Credentials{
				AccessToken:  "ya29.already-fresh",
				RefreshToken: "newer-ref",
				ExpiresAt:    &future,
			})
			return acc, nil
		},
	})

	acc := publish.Account{
		ID:          uuid.New(),
		Platform:    "youtube",
		Credentials: mustJSON(Credentials{AccessToken: "old", RefreshToken: "stale-ref"}),
	}
	res, err := conn.RefreshToken(context.Background(), acc)
	if err != nil {
		t.Fatalf("RefreshToken with reload fallback: %v", err)
	}
	var c Credentials
	if err := json.Unmarshal(res.Credentials, &c); err != nil || c.AccessToken != "ya29.already-fresh" {
		t.Fatalf("unexpected credentials after reload: %s", res.Credentials)
	}
}

func TestRefreshBypassesCacheWhenCachedTokenGets401(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	var tokenCalls atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/token":
			n := tokenCalls.Add(1)
			if n == 1 {
				_, _ = w.Write([]byte(`{"access_token":"ya29.first","expires_in":3600}`))
			} else {
				_, _ = w.Write([]byte(`{"access_token":"ya29.second","expires_in":3600}`))
			}
		case "/youtube/v3/channels":
			if r.Header.Get("Authorization") != "Bearer ya29.second" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{"items":[{"id":"UC1","snippet":{"title":"Kanal 2"}}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	conn := New(Options{
		ClientID:     "cid",
		TokenBaseURL: srv.URL,
		APIBaseURL:   srv.URL,
		Now:          func() time.Time { return now },
	})

	expSoon := now.Add(time.Minute)
	acc := publish.Account{
		ID:          uuid.New(),
		Platform:    "youtube",
		Credentials: mustJSON(Credentials{AccessToken: "ya29.old", RefreshToken: "ref-same", ExpiresAt: &expSoon}),
	}
	// First refresh caches ya29.first under ref-same.
	res, err := conn.RefreshToken(context.Background(), acc)
	if err != nil {
		t.Fatalf("RefreshToken: %v", err)
	}
	acc.Credentials = res.Credentials

	// TestConnection sends ya29.first -> gets 401 -> must NOT reuse cached ya29.first, must call /token again!
	msg, err := conn.TestConnection(context.Background(), acc)
	if err != nil {
		t.Fatalf("TestConnection after 401: %v", err)
	}
	if !strings.Contains(msg, "Kanal 2") || tokenCalls.Load() != 2 {
		t.Fatalf("msg=%q tokenCalls=%d want 2", msg, tokenCalls.Load())
	}
}
