package web

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/audit"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/crypto"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media/provider"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
)

type fakeGoogleFlowService struct {
	mu          sync.Mutex
	status      domain.GoogleOAuthStatus
	resp        domain.GoogleFlowResponse
	err         error
	lastDraftID uuid.UUID
	lastReq     domain.GoogleFlowRequest
	lastActor   string
	lastRedir   string
	calls       int
}

func (f *fakeGoogleFlowService) StartGoogleFlow(_ context.Context, draftID uuid.UUID, req domain.GoogleFlowRequest, createdBy string) (domain.GoogleFlowResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.lastDraftID = draftID
	f.lastReq = req
	f.lastActor = createdBy
	return f.resp, f.err
}

func (f *fakeGoogleFlowService) GoogleOAuthStatus(_ context.Context, redirectURI string) domain.GoogleOAuthStatus {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastRedir = redirectURI
	return f.status
}

func newTestGoogleFlowServer(t *testing.T, svc GoogleFlowService, aud *memAuditInserter, optsFn func(*Options)) *Server {
	t.Helper()
	var audLogger *audit.Logger
	if aud != nil {
		audLogger = audit.New(aud, slog.New(slog.NewTextHandler(io.Discard, nil)))
	}
	key, err := crypto.RandomBytes(32)
	if err != nil {
		t.Fatal(err)
	}
	kr, err := crypto.NewKeyring(key, nil)
	if err != nil {
		t.Fatal(err)
	}
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	opts := Options{
		Redis:        rdb,
		Prefix:       "zc:",
		Keyring:      kr,
		Audit:        audLogger,
		GoogleFlow:   svc,
		PublicURL:    "https://zc.example.org",
		MaxBodyBytes: DefaultMaxBodyBytes,
		Now:          time.Now,
	}
	if optsFn != nil {
		optsFn(&opts)
	}
	s := &Server{
		opts:  opts,
		vault: opts.Vault,
		log:   slog.New(slog.NewTextHandler(io.Discard, nil)),
		mux:   http.NewServeMux(),
	}
	s.routes()
	return s
}

func reqWithSession(method, path string, body io.Reader, role domain.Role, userID, sessionID uuid.UUID) *http.Request {
	r := httptest.NewRequest(method, path, body)
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	r = r.WithContext(auth.WithPrincipal(r.Context(), &auth.Principal{
		SessionID: sessionID,
		User:      domain.User{ID: userID, Username: strings.ToLower(string(role)), Role: role},
	}))
	return r
}

func TestGoogleFlowUnavailable503(t *testing.T) {
	s := newTestGoogleFlowServer(t, nil, nil, nil)
	for _, tc := range []struct{ method, path, body string }{
		{"GET", "/api/media/google/oauth/status", ""},
		{"PUT", "/api/media/google/oauth/client", `{"clientId":"cid","clientSecret":"sec"}`},
		{"POST", "/api/media/google/oauth/start", ""},
		{"DELETE", "/api/media/google/oauth", ""},
		{"POST", "/api/drafts/" + uuid.New().String() + "/media/google-flow", `{"imagePrompt":"a","videoPrompt":"b"}`},
	} {
		var body io.Reader
		if tc.body != "" {
			body = strings.NewReader(tc.body)
		}
		rec := httptest.NewRecorder()
		s.mux.ServeHTTP(rec, reqWithRole(tc.method, tc.path, body, domain.RoleAdmin))
		if rec.Code != http.StatusServiceUnavailable {
			t.Errorf("%s %s = %d %s, want 503", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}
}

func TestGoogleFlowRBAC(t *testing.T) {
	svc := &fakeGoogleFlowService{
		status: domain.GoogleOAuthStatus{AuthMode: "none"},
		resp: domain.GoogleFlowResponse{
			JobID:         "job-1",
			KeyframeAsset: domain.MediaAsset{ID: uuid.New(), Kind: domain.MediaKindImage, Status: domain.MediaStatusGenerating},
			VideoAsset:    domain.MediaAsset{ID: uuid.New(), Kind: domain.MediaKindVideo, Status: domain.MediaStatusQueued},
		},
	}
	s := newTestGoogleFlowServer(t, svc, &memAuditInserter{}, func(o *Options) {
		o.Vault = NewVault(nil, o.Keyring)
	})
	flowPath := "/api/drafts/" + uuid.New().String() + "/media/google-flow"

	// Unauthenticated -> 401 on protected routes.
	for _, tc := range []struct{ method, path string }{
		{"GET", "/api/media/google/oauth/status"},
		{"PUT", "/api/media/google/oauth/client"},
		{"POST", "/api/media/google/oauth/start"},
		{"DELETE", "/api/media/google/oauth"},
		{"POST", flowPath},
	} {
		rec := httptest.NewRecorder()
		s.mux.ServeHTTP(rec, reqWithRole(tc.method, tc.path, nil, ""))
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("unauth %s %s = %d, want 401", tc.method, tc.path, rec.Code)
		}
	}

	// Callback is public and redirects cleanly on invalid/missing state.
	cbRec := httptest.NewRecorder()
	s.mux.ServeHTTP(cbRec, httptest.NewRequest("GET", "/api/media/google/oauth/callback?state=missing", nil))
	if cbRec.Code != http.StatusFound || !strings.Contains(cbRec.Header().Get("Location"), "/media-ai?google=error&reason=invalid_state") {
		t.Errorf("public callback = %d loc=%q, want 302 invalid_state", cbRec.Code, cbRec.Header().Get("Location"))
	}

	// REVIEWER can read status, gets 403 on write/admin endpoints.
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("GET", "/api/media/google/oauth/status", nil, domain.RoleReviewer))
	if rec.Code != http.StatusOK {
		t.Fatalf("reviewer status = %d %s, want 200", rec.Code, rec.Body.String())
	}
	if svc.lastRedir != "https://zc.example.org/api/media/google/oauth/callback" {
		t.Fatalf("unexpected redirectURI passed to status: %q", svc.lastRedir)
	}
	for _, tc := range []struct{ method, path, body string }{
		{"PUT", "/api/media/google/oauth/client", `{"clientId":"cid"}`},
		{"POST", "/api/media/google/oauth/start", ""},
		{"DELETE", "/api/media/google/oauth", ""},
		{"POST", flowPath, `{"imagePrompt":"a","videoPrompt":"b"}`},
	} {
		var body io.Reader
		if tc.body != "" {
			body = strings.NewReader(tc.body)
		}
		r := httptest.NewRecorder()
		s.mux.ServeHTTP(r, reqWithRole(tc.method, tc.path, body, domain.RoleReviewer))
		if r.Code != http.StatusForbidden {
			t.Errorf("reviewer %s %s = %d, want 403", tc.method, tc.path, r.Code)
		}
	}

	// EDITOR can start google-flow (202), gets 403 on admin OAuth routes.
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("POST", flowPath, strings.NewReader(`{"imagePrompt":"hero","videoPrompt":"zoom"}`), domain.RoleEditor))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("editor google-flow = %d %s, want 202", rec.Code, rec.Body.String())
	}
	for _, tc := range []struct{ method, path, body string }{
		{"PUT", "/api/media/google/oauth/client", `{"clientId":"cid"}`},
		{"POST", "/api/media/google/oauth/start", ""},
		{"DELETE", "/api/media/google/oauth", ""},
	} {
		var body io.Reader
		if tc.body != "" {
			body = strings.NewReader(tc.body)
		}
		r := httptest.NewRecorder()
		s.mux.ServeHTTP(r, reqWithRole(tc.method, tc.path, body, domain.RoleEditor))
		if r.Code != http.StatusForbidden {
			t.Errorf("editor %s %s = %d, want 403", tc.method, tc.path, r.Code)
		}
	}
}

func TestGoogleOAuthClientWriteOnly(t *testing.T) {
	ctx := context.Background()
	st := storetest.New(t)
	key, err := crypto.RandomBytes(32)
	if err != nil {
		t.Fatal(err)
	}
	kr, err := crypto.NewKeyring(key, nil)
	if err != nil {
		t.Fatal(err)
	}
	aud := &memAuditInserter{}
	s := newTestGoogleFlowServer(t, &fakeGoogleFlowService{}, aud, func(o *Options) {
		o.Store = st
		o.Keyring = kr
		o.Vault = NewVault(st, kr)
	})

	const secretVal = "GOCSPX-must-never-leak-123"
	body := `{"clientId":"123.apps.googleusercontent.com","clientSecret":"` + secretVal + `","gcpProjectId":"my-proj","gcpLocation":"us-central1"}`
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("PUT", "/api/media/google/oauth/client", strings.NewReader(body), domain.RoleAdmin))
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT client = %d %s, want 200", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), secretVal) {
		t.Fatalf("response leaks client secret: %s", rec.Body.String())
	}
	var resp struct {
		ClientID    string `json:"clientId"`
		Configured  bool   `json:"configured"`
		RedirectURI string `json:"redirectUri"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.ClientID != "123.apps.googleusercontent.com" || !resp.Configured || resp.RedirectURI != "https://zc.example.org/api/media/google/oauth/callback" {
		t.Fatalf("unexpected PUT client response: %+v", resp)
	}
	if len(aud.entries) != 1 || aud.entries[0].Action != auditActionGoogleOAuthClient || strings.Contains(string(aud.entries[0].Details), secretVal) {
		t.Fatalf("bad audit log for PUT client: %+v", aud.entries)
	}

	// Update clientId & gcpLocation while omitting clientSecret -> existing secret preserved.
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("PUT", "/api/media/google/oauth/client", strings.NewReader(`{"clientId":"456.apps.googleusercontent.com","gcpLocation":"europe-west4"}`), domain.RoleAdmin))
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT client without secret = %d %s, want 200", rec.Code, rec.Body.String())
	}
	stored, err := s.vault.GoogleOAuthClient(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if stored.ClientID != "456.apps.googleusercontent.com" || stored.ClientSecret != secretVal ||
		stored.GCPProjectID != "my-proj" || stored.GCPLocation != "europe-west4" {
		t.Fatalf("expected existing secret & project preserved, got %+v", stored)
	}
	if len(aud.entries) != 2 || !strings.Contains(string(aud.entries[1].Details), `"secretChanged":false`) {
		t.Fatalf("expected secretChanged:false in audit, got %s", aud.entries[1].Details)
	}

	// Invalid clientId rejected.
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("PUT", "/api/media/google/oauth/client", strings.NewReader(`{"clientId":"   "}`), domain.RoleAdmin))
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("empty clientId = %d %s, want 422", rec.Code, rec.Body.String())
	}
}

func TestGoogleOAuthStartCallbackAndDeleteFlow(t *testing.T) {
	ctx := context.Background()
	st := storetest.New(t)
	key, err := crypto.RandomBytes(32)
	if err != nil {
		t.Fatal(err)
	}
	kr, err := crypto.NewKeyring(key, nil)
	if err != nil {
		t.Fatal(err)
	}
	var oauthMu sync.Mutex
	var gotVerifier string
	var gotChallenge string
	const (
		clientSecret = "GOCSPX-exchange-secret"
		accessTok    = "ya29.cb-access-token"
		refreshTok   = "1//cb-refresh-token"
	)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/token":
			if err := r.ParseForm(); err != nil {
				http.Error(w, "bad form", http.StatusBadRequest)
				return
			}
			v := r.FormValue("code_verifier")
			oauthMu.Lock()
			gotVerifier = v
			challenge := gotChallenge
			oauthMu.Unlock()
			sum := sha256.Sum256([]byte(v))
			if base64.RawURLEncoding.EncodeToString(sum[:]) != challenge {
				http.Error(w, `{"error":"invalid_grant","error_description":"pkce mismatch"}`, http.StatusBadRequest)
				return
			}
			if r.FormValue("client_secret") != clientSecret || r.FormValue("code") != "auth-code-123" ||
				r.FormValue("redirect_uri") != "https://zc.example.org/api/media/google/oauth/callback" {
				http.Error(w, `{"error":"invalid_request"}`, http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(`{"access_token":"` + accessTok + `","refresh_token":"` + refreshTok + `","token_type":"Bearer","expires_in":3600,"scope":"openid email profile"}`))
		case "/userinfo":
			if r.Header.Get("Authorization") != "Bearer "+accessTok {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{"email":"flow@zenitcast.de","name":"Zenit Flow"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	aud := &memAuditInserter{}
	s := newTestGoogleFlowServer(t, &fakeGoogleFlowService{}, aud, func(o *Options) {
		o.Store = st
		o.Keyring = kr
		o.Vault = NewVault(st, kr)
		o.GoogleOAuthOptions = []provider.Option{
			provider.WithHTTPClient(ts.Client()),
			provider.WithGoogleOAuthEndpoints(provider.GoogleOAuthEndpoints{
				TokenURL:    ts.URL + "/token",
				UserInfoURL: ts.URL + "/userinfo",
			}),
		}
	})

	if err := s.vault.SetGoogleOAuthClient(ctx, provider.GoogleOAuthClient{
		ClientID:     "client-id-123",
		ClientSecret: clientSecret,
	}); err != nil {
		t.Fatal(err)
	}

	adminID := uuid.New()
	sessionID := uuid.New()

	// Start OAuth.
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithSession("POST", "/api/media/google/oauth/start", nil, domain.RoleAdmin, adminID, sessionID))
	if rec.Code != http.StatusOK {
		t.Fatalf("start = %d %s, want 200", rec.Code, rec.Body.String())
	}
	var startResp struct {
		AuthorizeURL string `json:"authorizeUrl"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &startResp); err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(startResp.AuthorizeURL)
	if err != nil {
		t.Fatal(err)
	}
	state := parsed.Query().Get("state")
	challenge := parsed.Query().Get("code_challenge")
	oauthMu.Lock()
	gotChallenge = challenge
	oauthMu.Unlock()
	if state == "" || challenge == "" || parsed.Query().Get("code_challenge_method") != "S256" ||
		parsed.Query().Get("redirect_uri") != "https://zc.example.org/api/media/google/oauth/callback" {
		t.Fatalf("unexpected authorizeUrl query: %s", startResp.AuthorizeURL)
	}
	// Verify state is stored in Redis with TTL.
	ttl, err := s.opts.Redis.TTL(ctx, s.googleOAuthKey(state)).Result()
	if err != nil || ttl <= 0 || ttl > OAuthStateTTL {
		t.Fatalf("unexpected redis state TTL: %s %v", ttl, err)
	}

	// Callback without matching session must fail with session_mismatch (and consumes state).
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/media/google/oauth/callback?state="+url.QueryEscape(state)+"&code=auth-code-123", nil))
	if rec.Code != http.StatusFound || !strings.Contains(rec.Header().Get("Location"), "google=error&reason=session_mismatch") {
		t.Fatalf("session mismatch callback = %d loc=%q", rec.Code, rec.Header().Get("Location"))
	}

	// Start a fresh flow for happy path.
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithSession("POST", "/api/media/google/oauth/start", nil, domain.RoleAdmin, adminID, sessionID))
	if rec.Code != http.StatusOK {
		t.Fatalf("second start = %d %s", rec.Code, rec.Body.String())
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &startResp)
	parsed, _ = url.Parse(startResp.AuthorizeURL)
	state = parsed.Query().Get("state")
	oauthMu.Lock()
	gotChallenge = parsed.Query().Get("code_challenge")
	oauthMu.Unlock()

	// Valid callback exchanges code + PKCE verifier, fetches userinfo, stores token, redirects 302.
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithSession("GET", "/api/media/google/oauth/callback?state="+url.QueryEscape(state)+"&code=auth-code-123", nil, domain.RoleAdmin, adminID, sessionID))
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "https://zc.example.org/media-ai?google=connected" {
		t.Fatalf("callback = %d loc=%q, want 302 /media-ai?google=connected", rec.Code, rec.Header().Get("Location"))
	}
	oauthMu.Lock()
	verifier := gotVerifier
	oauthMu.Unlock()
	if verifier == "" {
		t.Fatal("expected PKCE code_verifier sent to token endpoint")
	}
	storedTok, err := s.vault.GoogleOAuthToken(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if storedTok.AccessToken != accessTok || storedTok.RefreshToken != refreshTok ||
		storedTok.Email != "flow@zenitcast.de" || storedTok.DisplayName != "Zenit Flow" {
		t.Fatalf("unexpected stored token: %+v", storedTok)
	}
	for _, e := range aud.entries {
		if strings.Contains(string(e.Details), accessTok) || strings.Contains(string(e.Details), refreshTok) || strings.Contains(string(e.Details), clientSecret) {
			t.Fatalf("audit entry leaks secret: %s", e.Details)
		}
	}

	// Reused state must fail as invalid_state (single-use GetDel).
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithSession("GET", "/api/media/google/oauth/callback?state="+url.QueryEscape(state)+"&code=auth-code-123", nil, domain.RoleAdmin, adminID, sessionID))
	if rec.Code != http.StatusFound || !strings.Contains(rec.Header().Get("Location"), "google=error&reason=invalid_state") {
		t.Fatalf("reused state callback = %d loc=%q, want invalid_state", rec.Code, rec.Header().Get("Location"))
	}

	// Provider error redirects with safe reason code only (no raw error_description).
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithSession("POST", "/api/media/google/oauth/start", nil, domain.RoleAdmin, adminID, sessionID))
	_ = json.Unmarshal(rec.Body.Bytes(), &startResp)
	parsed, _ = url.Parse(startResp.AuthorizeURL)
	errState := parsed.Query().Get("state")

	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithSession("GET", "/api/media/google/oauth/callback?state="+url.QueryEscape(errState)+"&error=access_denied&error_description=sensitive-leak", nil, domain.RoleAdmin, adminID, sessionID))
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "https://zc.example.org/media-ai?google=error&reason=access_denied" {
		t.Fatalf("error callback = %d loc=%q", rec.Code, rec.Header().Get("Location"))
	}

	// DELETE /api/media/google/oauth removes token and returns 204.
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("DELETE", "/api/media/google/oauth", nil, domain.RoleAdmin))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE oauth = %d %s, want 204", rec.Code, rec.Body.String())
	}
	if has, err := s.vault.HasGoogleOAuthToken(ctx); err != nil || has {
		t.Fatalf("expected token deleted: %v %v", has, err)
	}
}

func TestStartGoogleFlowValidationAndRateLimit(t *testing.T) {
	aud := &memAuditInserter{}
	draftID := uuid.New()
	svc := &fakeGoogleFlowService{
		resp: domain.GoogleFlowResponse{
			JobID:         "flow-job-42",
			KeyframeAsset: domain.MediaAsset{ID: uuid.New(), DraftID: draftID, Kind: domain.MediaKindImage, Status: domain.MediaStatusGenerating},
			VideoAsset:    domain.MediaAsset{ID: uuid.New(), DraftID: draftID, Kind: domain.MediaKindVideo, Status: domain.MediaStatusQueued},
		},
	}
	fixedNow := time.Date(2026, 12, 18, 21, 0, 0, 0, time.UTC)
	s := newTestGoogleFlowServer(t, svc, aud, func(o *Options) {
		o.Now = func() time.Time { return fixedNow }
	})
	path := "/api/drafts/" + draftID.String() + "/media/google-flow"

	// Validation: empty prompts rejected (separate server so invalid requests
	// do not consume the burst limiter bucket tested below).
	sVal := newTestGoogleFlowServer(t, svc, nil, func(o *Options) {
		o.DisableMediaRateLimit = true
	})
	for _, body := range []string{
		`{"imagePrompt":"","videoPrompt":"zoom"}`,
		`{"imagePrompt":"hero","videoPrompt":"   "}`,
	} {
		rec := httptest.NewRecorder()
		sVal.mux.ServeHTTP(rec, reqWithRole("POST", path, strings.NewReader(body), domain.RoleEditor))
		if rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("invalid body %s = %d %s, want 422", body, rec.Code, rec.Body.String())
		}
	}

	// Burst of 3 succeeds with 202, 4th returns 429 + Retry-After.
	validBody := `{"imagePrompt":"  neon city  ","videoPrompt":"  slow drone pan  ","generateAudio":true}`
	for i := range googleFlowBurst {
		rec := httptest.NewRecorder()
		s.mux.ServeHTTP(rec, reqWithRole("POST", path, strings.NewReader(validBody), domain.RoleEditor))
		if rec.Code != http.StatusAccepted {
			t.Fatalf("burst call %d = %d %s, want 202", i+1, rec.Code, rec.Body.String())
		}
	}
	if svc.lastDraftID != draftID || svc.lastReq.ImagePrompt != "neon city" || svc.lastReq.VideoPrompt != "slow drone pan" || !svc.lastReq.GenerateAudio {
		t.Fatalf("unexpected forwarded request: draft=%s req=%+v", svc.lastDraftID, svc.lastReq)
	}
	if len(aud.entries) != googleFlowBurst || aud.entries[0].Action != auditActionGoogleFlowStart {
		t.Fatalf("expected %d audit entries, got %+v", googleFlowBurst, aud.entries)
	}

	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("POST", path, strings.NewReader(validBody), domain.RoleEditor))
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("4th call = %d Retry-After=%q, want 429 with Retry-After", rec.Code, rec.Header().Get("Retry-After"))
	}

	// DisableMediaRateLimit bypasses the limiter.
	sUnlimited := newTestGoogleFlowServer(t, svc, nil, func(o *Options) {
		o.DisableMediaRateLimit = true
	})
	for i := range googleFlowBurst + 2 {
		r := httptest.NewRecorder()
		sUnlimited.mux.ServeHTTP(r, reqWithRole("POST", path, strings.NewReader(validBody), domain.RoleEditor))
		if r.Code != http.StatusAccepted {
			t.Fatalf("unlimited call %d = %d, want 202", i+1, r.Code)
		}
	}
}
