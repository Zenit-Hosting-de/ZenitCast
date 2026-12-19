package provider

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestGoogleOAuthRedactionTypes(t *testing.T) {
	client := GoogleOAuthClient{
		ClientID:     "client-id-123",
		ClientSecret: "super-secret-client-xyz",
		GCPProjectID: "my-proj",
		GCPLocation:  "us-central1",
	}
	if client.String() != "[REDACTED]" || client.GoString() != "[REDACTED]" {
		t.Fatalf("expected GoogleOAuthClient String/GoString to return [REDACTED], got %q / %q", client.String(), client.GoString())
	}

	tok := GoogleOAuthToken{
		AccessToken:  "ya29.super-secret-access",
		RefreshToken: "1//super-secret-refresh",
		Email:        "user@example.com",
	}
	if tok.String() != "[REDACTED]" || tok.GoString() != "[REDACTED]" {
		t.Fatalf("expected GoogleOAuthToken String/GoString to return [REDACTED], got %q / %q", tok.String(), tok.GoString())
	}

	cfg := ProviderConfig{
		ID:           "gemini",
		AccessToken:  "ya29.config-secret-access",
		GCPProjectID: "proj-1",
		GCPLocation:  "us-central1",
	}
	if strings.Contains(cfg.String(), cfg.AccessToken) || strings.Contains(cfg.GoString(), cfg.AccessToken) {
		t.Fatalf("ProviderConfig leaked AccessToken in String/GoString")
	}
	found := false
	for _, s := range cfg.secrets() {
		if s == cfg.AccessToken {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("ProviderConfig.secrets() did not include AccessToken")
	}
}

func TestGeneratePKCEAndBuildAuthURL(t *testing.T) {
	v1, c1, err := GeneratePKCE()
	if err != nil {
		t.Fatalf("GeneratePKCE() error: %v", err)
	}
	if len(v1) != 43 {
		t.Fatalf("expected 43-char base64url verifier for 32 random bytes, got %d (%q)", len(v1), v1)
	}
	if strings.ContainsAny(v1, "+/=") || strings.ContainsAny(c1, "+/=") {
		t.Fatalf("PKCE values must be unpadded base64url: verifier=%q challenge=%q", v1, c1)
	}
	sum := sha256.Sum256([]byte(v1))
	wantChallenge := base64.RawURLEncoding.EncodeToString(sum[:])
	if c1 != wantChallenge {
		t.Fatalf("PKCE challenge mismatch: got %q, want %q", c1, wantChallenge)
	}

	v2, _, err := GeneratePKCE()
	if err != nil {
		t.Fatalf("second GeneratePKCE() error: %v", err)
	}
	if v1 == v2 {
		t.Fatalf("expected distinct PKCE verifiers")
	}

	authURL := BuildGoogleAuthURL("my-client-id", "https://app.example.com/callback", "state-abc", c1, nil)
	u, err := url.Parse(authURL)
	if err != nil {
		t.Fatalf("parse authURL: %v", err)
	}
	if u.Scheme != "https" || u.Host != "accounts.google.com" || u.Path != "/o/oauth2/v2/auth" {
		t.Fatalf("unexpected default auth URL: %s", authURL)
	}
	q := u.Query()
	checks := map[string]string{
		"client_id":             "my-client-id",
		"redirect_uri":          "https://app.example.com/callback",
		"response_type":         "code",
		"state":                 "state-abc",
		"access_type":           "offline",
		"prompt":                "consent",
		"code_challenge":        c1,
		"code_challenge_method": "S256",
		"scope":                 strings.Join(DefaultGoogleOAuthScopes, " "),
	}
	for k, want := range checks {
		if got := q.Get(k); got != want {
			t.Errorf("query param %q = %q, want %q", k, got, want)
		}
	}

	custom := BuildGoogleAuthURL("id", "https://app.example.com/cb", "s", c1, []string{"openid"}, GoogleOAuthEndpoints{AuthURL: "http://127.0.0.1:9999/auth"})
	if !strings.HasPrefix(custom, "http://127.0.0.1:9999/auth?") {
		t.Fatalf("expected custom auth URL prefix, got %s", custom)
	}
}

func TestExchangeRefreshAndUserInfo(t *testing.T) {
	const (
		clientID     = "cid.apps.googleusercontent.com"
		clientSecret = "GOCSPX-secret-value-123"
		authCode     = "4/0Asecret-code-value"
		verifier     = "pkce-verifier-secret-value"
		accessTok    = "ya29.access-token-value"
		refreshTok   = "1//refresh-token-original"
		newAccessTok = "ya29.access-token-renewed"
	)

	var refreshReturnsNew atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/x-www-form-urlencoded") {
				t.Errorf("expected form-urlencoded content-type, got %q", ct)
			}
			if err := r.ParseForm(); err != nil {
				http.Error(w, "parse form: "+err.Error(), http.StatusBadRequest)
				return
			}
			switch r.Form.Get("grant_type") {
			case "authorization_code":
				if r.Form.Get("client_id") != clientID ||
					r.Form.Get("client_secret") != clientSecret ||
					r.Form.Get("code") != authCode ||
					r.Form.Get("redirect_uri") != "https://app.example.com/cb" ||
					r.Form.Get("code_verifier") != verifier {
					t.Errorf("unexpected exchange form: %v", r.Form)
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"access_token":  accessTok,
					"refresh_token": refreshTok,
					"token_type":    "Bearer",
					"scope":         "openid email profile",
					"expires_in":    3600,
				})
			case "refresh_token":
				if r.Form.Get("client_id") != clientID ||
					r.Form.Get("client_secret") != clientSecret ||
					r.Form.Get("refresh_token") != refreshTok {
					t.Errorf("unexpected refresh form: %v", r.Form)
				}
				resp := map[string]any{
					"access_token": newAccessTok,
					"token_type":   "Bearer",
					"expires_in":   1800,
				}
				if refreshReturnsNew.Load() {
					resp["refresh_token"] = "1//refresh-token-rotated"
				}
				_ = json.NewEncoder(w).Encode(resp)
			default:
				t.Errorf("unexpected grant_type: %q", r.Form.Get("grant_type"))
				w.WriteHeader(http.StatusBadRequest)
			}
		case "/userinfo":
			if r.Header.Get("Authorization") != "Bearer "+accessTok {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":"invalid_token"}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"email": "alice@example.com",
				"name":  "Alice Example",
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	ep := GoogleOAuthEndpoints{
		TokenURL:    srv.URL + "/token",
		UserInfoURL: srv.URL + "/userinfo",
	}
	opts := []Option{WithHTTPClient(srv.Client()), WithGoogleOAuthEndpoints(ep)}
	client := GoogleOAuthClient{ClientID: clientID, ClientSecret: clientSecret}

	// Exchange
	before := time.Now().UTC()
	tok, err := ExchangeGoogleCode(context.Background(), client, authCode, "https://app.example.com/cb", verifier, opts...)
	if err != nil {
		t.Fatalf("ExchangeGoogleCode error: %v", err)
	}
	if tok.AccessToken != accessTok || tok.RefreshToken != refreshTok || tok.TokenType != "Bearer" || tok.Scope != "openid email profile" {
		t.Fatalf("unexpected exchanged token fields")
	}
	if tok.ExpiresAt.Before(before.Add(59 * time.Minute)) {
		t.Fatalf("expected ExpiresAt ~1h from now, got %v", tok.ExpiresAt)
	}

	// Refresh preserving existing refresh token when omitted
	refreshReturnsNew.Store(false)
	refreshed, err := RefreshGoogleToken(context.Background(), client, refreshTok, opts...)
	if err != nil {
		t.Fatalf("RefreshGoogleToken error: %v", err)
	}
	if refreshed.AccessToken != newAccessTok || refreshed.RefreshToken != refreshTok {
		t.Fatalf("expected preserved refresh token and new access token")
	}

	// Refresh replacing refresh token when Google rotates it
	refreshReturnsNew.Store(true)
	rotated, err := RefreshGoogleToken(context.Background(), client, refreshTok, opts...)
	if err != nil {
		t.Fatalf("RefreshGoogleToken (rotate) error: %v", err)
	}
	if rotated.RefreshToken != "1//refresh-token-rotated" {
		t.Fatalf("expected rotated refresh token, got unexpected value")
	}

	// UserInfo
	email, name, err := FetchGoogleUserInfo(context.Background(), accessTok, opts...)
	if err != nil {
		t.Fatalf("FetchGoogleUserInfo error: %v", err)
	}
	if email != "alice@example.com" || name != "Alice Example" {
		t.Fatalf("unexpected userinfo: email=%q name=%q", email, name)
	}
}

func TestGoogleOAuthErrorRedaction(t *testing.T) {
	const (
		clientSecret = "GOCSPX-ultra-secret"
		code         = "4/0A-ultra-code"
		verifier     = "ultra-verifier"
		refreshTok   = "1//ultra-refresh"
		accessTok    = "ya29.ultra-access"
	)

	var mode atomic.Value
	mode.Store("")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		curMode, _ := mode.Load().(string)
		switch curMode {
		case "oauth_err":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_grant","error_description":"bad ` + clientSecret + ` ` + code + ` ` + verifier + ` ` + refreshTok + `"}`))
		case "userinfo_429":
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"message":"rate limit for ` + accessTok + `"}}`))
		case "bad_json":
			_, _ = w.Write([]byte(`not-json ` + clientSecret + ` ` + refreshTok))
		}
	}))
	defer srv.Close()

	ep := GoogleOAuthEndpoints{
		TokenURL:    srv.URL + "/token",
		UserInfoURL: srv.URL + "/userinfo",
	}
	opts := []Option{WithHTTPClient(srv.Client()), WithGoogleOAuthEndpoints(ep)}
	client := GoogleOAuthClient{ClientID: "cid", ClientSecret: clientSecret}

	mode.Store("oauth_err")
	_, err := ExchangeGoogleCode(context.Background(), client, code, "https://app.example.com/cb", verifier, opts...)
	if err == nil {
		t.Fatal("expected error from ExchangeGoogleCode")
	}
	for _, leak := range []string{clientSecret, code, verifier} {
		if strings.Contains(err.Error(), leak) {
			t.Fatalf("ExchangeGoogleCode error leaked %q: %v", leak, err)
		}
	}

	_, err = RefreshGoogleToken(context.Background(), client, refreshTok, opts...)
	if err == nil {
		t.Fatal("expected error from RefreshGoogleToken")
	}
	for _, leak := range []string{clientSecret, refreshTok} {
		if strings.Contains(err.Error(), leak) {
			t.Fatalf("RefreshGoogleToken error leaked %q: %v", leak, err)
		}
	}

	mode.Store("userinfo_429")
	_, _, err = FetchGoogleUserInfo(context.Background(), accessTok, opts...)
	if !errors.Is(err, ErrRateLimited) || strings.Contains(err.Error(), accessTok) {
		t.Fatalf("expected redacted ErrRateLimited from FetchGoogleUserInfo, got: %v", err)
	}

	mode.Store("bad_json")
	_, err = RefreshGoogleToken(context.Background(), client, refreshTok, opts...)
	if !errors.Is(err, ErrInvalidResponse) || strings.Contains(err.Error(), clientSecret) || strings.Contains(err.Error(), refreshTok) {
		t.Fatalf("expected redacted ErrInvalidResponse on bad JSON, got: %v", err)
	}

	// Missing required credentials -> ErrNotConfigured
	if _, err := ExchangeGoogleCode(context.Background(), GoogleOAuthClient{}, code, "https://cb", verifier, opts...); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("expected ErrNotConfigured for missing clientID, got: %v", err)
	}
	if _, err := RefreshGoogleToken(context.Background(), client, "", opts...); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("expected ErrNotConfigured for missing refreshToken, got: %v", err)
	}
	if _, _, err := FetchGoogleUserInfo(context.Background(), "", opts...); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("expected ErrNotConfigured for missing accessToken, got: %v", err)
	}
}
