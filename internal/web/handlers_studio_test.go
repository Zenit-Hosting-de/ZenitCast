package web

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/audit"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/brandstyle"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/crypto"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs/jobstest"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media/provider"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/meta"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/settings"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
)

type fakeBrandStyleService struct {
	mu             sync.Mutex
	accounts       []domain.StyleImportAccount
	profile        domain.BrandStyleProfile
	err            error
	listErr        error
	lastReq        brandstyle.ImportRequest
	imports        int
	visionReady    bool
	visionProvider string
}

func (f *fakeBrandStyleService) VisionStatus(context.Context) (bool, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.visionReady, f.visionProvider
}

func (f *fakeBrandStyleService) ListEligibleAccounts(context.Context) ([]domain.StyleImportAccount, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listErr != nil {
		return nil, f.listErr
	}
	return f.accounts, nil
}

func (f *fakeBrandStyleService) ImportFromAccount(_ context.Context, req brandstyle.ImportRequest) (domain.BrandStyleProfile, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.imports++
	f.lastReq = req
	if f.err != nil {
		return domain.BrandStyleProfile{}, f.err
	}
	return f.profile, nil
}

func newTestStudioServer(style BrandStyleService, gf GoogleFlowService, storage MediaStorageService, aud *memAuditInserter, optsFn func(*Options)) *Server {
	var audLogger *audit.Logger
	if aud != nil {
		audLogger = audit.New(aud, slog.New(slog.NewTextHandler(io.Discard, nil)))
	}
	key := make([]byte, 32)
	kr, _ := crypto.NewKeyring(key, nil)
	opts := Options{
		Keyring:      kr,
		Audit:        audLogger,
		BrandStyle:   style,
		GoogleFlow:   gf,
		MediaStorage: storage,
		PublicURL:    "https://cast.example.org",
		DataDir:      "/var/lib/zenitcast",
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

func newStudioSettingsEnv(t *testing.T, style BrandStyleService, gf GoogleFlowService, storage MediaStorageService) (*Server, *settings.Service, *memAuditInserter) {
	t.Helper()
	st := storetest.New(t)
	rdb, prefix := jobstest.Redis(t)
	ctx := context.Background()
	aud := &memAuditInserter{}
	audLogger := audit.New(aud, slog.New(slog.NewTextHandler(io.Discard, nil)))
	cfg, err := settings.New(settings.Options{
		Store:           st,
		Redis:           rdb,
		RedisPrefix:     prefix,
		Audit:           audLogger,
		RefreshInterval: -1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.Seed(ctx); err != nil {
		t.Fatal(err)
	}
	if err := cfg.Load(ctx); err != nil {
		t.Fatal(err)
	}
	key, err := crypto.RandomBytes(32)
	if err != nil {
		t.Fatal(err)
	}
	kr, err := crypto.NewKeyring(key, nil)
	if err != nil {
		t.Fatal(err)
	}
	vault := NewVault(st, kr)
	s := &Server{
		opts: Options{
			Store:        st,
			Redis:        rdb,
			Prefix:       prefix,
			Settings:     cfg,
			Keyring:      kr,
			Audit:        audLogger,
			BrandStyle:   style,
			GoogleFlow:   gf,
			MediaStorage: storage,
			Vault:        vault,
			PublicURL:    "https://cast.example.org",
			DataDir:      "/var/lib/zenitcast",
			MaxBodyBytes: DefaultMaxBodyBytes,
			Now:          time.Now,
		},
		st:    st,
		vault: vault,
		log:   slog.New(slog.NewTextHandler(io.Discard, nil)),
		mux:   http.NewServeMux(),
	}
	s.routes()
	return s, cfg, aud
}

func TestStudioRBACAndUnavailable(t *testing.T) {
	style := &fakeBrandStyleService{
		profile: domain.BrandStyleProfile{
			SourcePlatform: "meta",
			VisualStyle:    "Klar und modern",
			ColorPalette:   []string{"#112233"},
		},
	}
	s := newTestStudioServer(style, nil, nil, &memAuditInserter{}, nil)

	// Unauthenticated -> 401 on all 6 routes.
	for _, tc := range []struct{ method, path string }{
		{"GET", "/api/media/setup-guide"},
		{"GET", "/api/media/style"},
		{"POST", "/api/media/style/import"},
		{"PUT", "/api/media/style"},
		{"GET", "/api/media/settings"},
		{"PUT", "/api/media/settings"},
	} {
		rec := httptest.NewRecorder()
		s.mux.ServeHTTP(rec, reqWithRole(tc.method, tc.path, nil, ""))
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("unauth %s %s = %d, want 401", tc.method, tc.path, rec.Code)
		}
	}

	// REVIEWER can read setup-guide and style, gets 403 on import/put style/put settings.
	for _, path := range []string{"/api/media/setup-guide", "/api/media/style"} {
		rec := httptest.NewRecorder()
		s.mux.ServeHTTP(rec, reqWithRole("GET", path, nil, domain.RoleReviewer))
		if rec.Code != http.StatusOK {
			t.Errorf("reviewer GET %s = %d %s, want 200", path, rec.Code, rec.Body.String())
		}
	}
	for _, tc := range []struct{ method, path, body string }{
		{"POST", "/api/media/style/import", `{"manualCaptions":["Hallo Welt"]}`},
		{"PUT", "/api/media/style", `{"profile":{"visualStyle":"test"}}`},
		{"PUT", "/api/media/settings", `{"version":1,"resetToOptimal":true}`},
	} {
		rec := httptest.NewRecorder()
		s.mux.ServeHTTP(rec, reqWithRole(tc.method, tc.path, strings.NewReader(tc.body), domain.RoleReviewer))
		if rec.Code != http.StatusForbidden {
			t.Errorf("reviewer %s %s = %d, want 403", tc.method, tc.path, rec.Code)
		}
	}

	// EDITOR can preview style import, gets 403 on ADMIN-only PUT routes.
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("POST", "/api/media/style/import", strings.NewReader(`{"manualCaptions":["Hallo #test"]}`), domain.RoleEditor))
	if rec.Code != http.StatusOK {
		t.Fatalf("editor POST /api/media/style/import = %d %s, want 200", rec.Code, rec.Body.String())
	}
	for _, tc := range []struct{ method, path, body string }{
		{"PUT", "/api/media/style", `{"profile":{"visualStyle":"test"}}`},
		{"PUT", "/api/media/settings", `{"version":1,"resetToOptimal":true}`},
	} {
		r := httptest.NewRecorder()
		s.mux.ServeHTTP(r, reqWithRole(tc.method, tc.path, strings.NewReader(tc.body), domain.RoleEditor))
		if r.Code != http.StatusForbidden {
			t.Errorf("editor %s %s = %d, want 403", tc.method, tc.path, r.Code)
		}
	}

	// Missing BrandStyle -> 503 on style/import; missing Settings -> 503 on GET/PUT media/settings & PUT media/style.
	sNil := newTestStudioServer(nil, nil, nil, nil, nil)
	for _, tc := range []struct{ method, path, body string }{
		{"POST", "/api/media/style/import", `{"manualCaptions":["abc"]}`},
		{"PUT", "/api/media/style", `{"profile":{"visualStyle":"test"}}`},
		{"GET", "/api/media/settings", ""},
		{"PUT", "/api/media/settings", `{"version":1,"resetToOptimal":true}`},
	} {
		var body io.Reader
		if tc.body != "" {
			body = strings.NewReader(tc.body)
		}
		r := httptest.NewRecorder()
		sNil.mux.ServeHTTP(r, reqWithRole(tc.method, tc.path, body, domain.RoleAdmin))
		if r.Code != http.StatusServiceUnavailable {
			t.Errorf("nil deps %s %s = %d, want 503", tc.method, tc.path, r.Code)
		}
	}
}

func TestSetupGuideReadinessCallbacksAndScopes(t *testing.T) {
	style := &fakeBrandStyleService{
		accounts: []domain.StyleImportAccount{
			{ID: uuid.New(), Platform: domain.PlatformMeta, Target: meta.TargetInstagram, DisplayName: "Brand IG", Status: AccountConnected, Recommended: true},
		},
	}
	gf := &fakeGoogleFlowService{
		status: domain.GoogleOAuthStatus{
			Connected:        true,
			ClientConfigured: true,
			AuthMode:         "oauth",
		},
	}
	storage := &fakeMediaStorageService{
		status: domain.StorageStatus{
			Backend:       settings.StorageBackendHybrid,
			Configured:    true,
			RetentionDays: 60,
		},
	}
	s := newTestStudioServer(style, gf, storage, nil, nil)

	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("GET", "/api/media/setup-guide", nil, domain.RoleReviewer))
	if rec.Code != http.StatusOK {
		t.Fatalf("setup-guide = %d %s, want 200", rec.Code, rec.Body.String())
	}

	var guide domain.SetupGuideResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &guide); err != nil {
		t.Fatalf("decode guide: %v", err)
	}
	if guide.TotalSteps != 4 {
		t.Fatalf("TotalSteps = %d, want 4", guide.TotalSteps)
	}
	// account + google ready; style not imported; autopilot disabled -> 2/4 = 50%
	if guide.CompletedSteps != 2 || guide.ReadinessPercent != 50 {
		t.Fatalf("readiness = %d/%d (%d%%), want 2/4 (50%%)", guide.CompletedSteps, guide.TotalSteps, guide.ReadinessPercent)
	}
	if guide.AutonomousReady {
		t.Fatalf("AutonomousReady = true, want false when autopilot disabled")
	}

	cats := map[string]bool{}
	var foundMetaCallback, foundGoogleCallback, foundMetaScopes, foundGoogleScopes bool
	wantMetaScopes := strings.Split(meta.DefaultScopes, ",")
	for _, req := range guide.Requirements {
		cats[req.Category] = true
		if req.CallbackURL == "https://cast.example.org/api/oauth/meta/callback" {
			foundMetaCallback = true
		}
		if req.CallbackURL == "https://cast.example.org/api/media/google/oauth/callback" {
			foundGoogleCallback = true
		}
		if req.ID == "meta_oauth_client" && len(req.Scopes) == len(wantMetaScopes) {
			foundMetaScopes = true
		}
		if req.ID == "google_oauth_client" && len(req.Scopes) == len(provider.DefaultGoogleOAuthScopes) {
			foundGoogleScopes = true
		}
	}
	for _, cat := range []string{"infrastructure", "instagram", "google_flow", "s3_storage", "providers_mcp", "autopilot"} {
		if !cats[cat] {
			t.Errorf("missing requirement category %q", cat)
		}
	}
	if !foundMetaCallback || !foundGoogleCallback {
		t.Errorf("missing callbacks: meta=%v google=%v", foundMetaCallback, foundGoogleCallback)
	}
	if !foundMetaScopes || !foundGoogleScopes {
		t.Errorf("missing scopes: meta=%v google=%v", foundMetaScopes, foundGoogleScopes)
	}
}

func TestStyleImportValidationAndRateLimit(t *testing.T) {
	style := &fakeBrandStyleService{
		profile: domain.BrandStyleProfile{
			SourcePlatform: "meta",
			SampleCount:    2,
			AnalyzedImages: 1,
			VisualStyle:    "Warmes Tageslicht",
		},
	}
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	aud := &memAuditInserter{}
	s := newTestStudioServer(style, nil, nil, aud, func(o *Options) {
		o.Now = func() time.Time { return now }
	})

	// Validation errors -> 422 (separate server so invalid requests do not
	// consume the burst limiter bucket tested below).
	sVal := newTestStudioServer(style, nil, nil, nil, func(o *Options) {
		o.DisableMediaRateLimit = true
	})
	for _, body := range []string{
		`{}`,
		`{"accountId":"not-a-uuid"}`,
		`{"limit":26,"manualCaptions":["ok"]}`,
		`{"limit":-1,"manualCaptions":["ok"]}`,
	} {
		r := httptest.NewRecorder()
		sVal.mux.ServeHTTP(r, reqWithRole("POST", "/api/media/style/import", strings.NewReader(body), domain.RoleEditor))
		if r.Code != http.StatusUnprocessableEntity {
			t.Errorf("bad import body %s = %d %s, want 422", body, r.Code, r.Body.String())
		}
	}

	// Burst = 3 succeeds; 4th returns 429 with Retry-After.
	for i := 0; i < styleImportBurst; i++ {
		r := httptest.NewRecorder()
		s.mux.ServeHTTP(r, reqWithRole("POST", "/api/media/style/import", strings.NewReader(`{"manualCaptions":["Geheimer Entwurfstext"],"styleNotes":"Minimal"}`), domain.RoleEditor))
		if r.Code != http.StatusOK {
			t.Fatalf("import %d = %d %s, want 200", i, r.Code, r.Body.String())
		}
	}
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("POST", "/api/media/style/import", strings.NewReader(`{"manualCaptions":["zuviel"]}`), domain.RoleEditor))
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("import burst+1 = %d, want 429", rec.Code)
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Fatalf("missing Retry-After header on 429")
	}

	// Audit log must NOT contain raw caption text.
	if len(aud.entries) != styleImportBurst {
		t.Fatalf("expected %d audit entries, got %d", styleImportBurst, len(aud.entries))
	}
	if strings.Contains(string(aud.entries[0].Details), "Geheimer Entwurfstext") {
		t.Fatalf("audit leaked raw caption: %s", string(aud.entries[0].Details))
	}

	// Different actor still allowed.
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("POST", "/api/media/style/import", strings.NewReader(`{"manualCaptions":["ok"]}`), domain.RoleAdmin))
	if rec.Code != http.StatusOK {
		t.Fatalf("other actor import = %d, want 200", rec.Code)
	}

	// Service error -> 422 with style_import_failed.
	style.err = errors.New("Instagram-Token abgelaufen")
	sErr := newTestStudioServer(style, nil, nil, nil, func(o *Options) { o.DisableMediaRateLimit = true })
	rec = httptest.NewRecorder()
	sErr.mux.ServeHTTP(rec, reqWithRole("POST", "/api/media/style/import", strings.NewReader(`{"manualCaptions":["ok"]}`), domain.RoleEditor))
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "style_import_failed") {
		t.Fatalf("service error = %d %s, want 422 style_import_failed", rec.Code, rec.Body.String())
	}

	// DisableMediaRateLimit bypasses limiter.
	style.err = nil
	for i := 0; i < styleImportBurst+3; i++ {
		r := httptest.NewRecorder()
		sErr.mux.ServeHTTP(r, reqWithRole("POST", "/api/media/style/import", strings.NewReader(`{"manualCaptions":["ok"]}`), domain.RoleEditor))
		if r.Code != http.StatusOK {
			t.Fatalf("disabled limiter import %d = %d, want 200", i, r.Code)
		}
	}
}

func TestStylePreviewVsPersistAndMediaSettings(t *testing.T) {
	style := &fakeBrandStyleService{
		accounts: []domain.StyleImportAccount{
			{ID: uuid.New(), Platform: domain.PlatformMeta, Target: meta.TargetInstagram, DisplayName: "Brand", Status: AccountConnected, Recommended: true},
		},
		profile: domain.BrandStyleProfile{
			SourcePlatform:       "meta",
			SourceHandle:         "@brand",
			SampleCount:          12,
			AnalyzedImages:       10,
			VisualStyle:          "Redaktionell, warme Kontraste, ruhige Bildaufteilung",
			ColorPalette:         []string{"#1A2B3C", "#E07A5F"},
			PreferredAspectRatio: "4:5",
			PreferredMediaKind:   "video",
			Tone:                 "Du-Ansprache",
			SignatureHashtags:    []string{"#zenitcast"},
			ImportedAt:           time.Now().UTC().Truncate(time.Second),
		},
	}
	s, cfg, aud := newStudioSettingsEnv(t, style, nil, nil)

	// 1. Preview import does NOT persist.
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("POST", "/api/media/style/import", strings.NewReader(`{"manualCaptions":["Hallo Welt #zenitcast"]}`), domain.RoleEditor))
	if rec.Code != http.StatusOK {
		t.Fatalf("import preview = %d %s, want 200", rec.Code, rec.Body.String())
	}
	if cfg.Media().BrandStyle != nil {
		t.Fatalf("preview import must NOT persist BrandStyle")
	}

	// 2. GET /api/media/style returns empty profile + accounts.
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("GET", "/api/media/style", nil, domain.RoleReviewer))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET style = %d %s, want 200", rec.Code, rec.Body.String())
	}
	var styleState domain.BrandStyleState
	if err := json.Unmarshal(rec.Body.Bytes(), &styleState); err != nil {
		t.Fatalf("decode styleState: %v", err)
	}
	if styleState.Profile != nil || len(styleState.Accounts) != 1 {
		t.Fatalf("unexpected styleState before save: %+v", styleState)
	}

	// 3. PUT /api/media/style persists and applies to defaults + autopilot.
	putBody, _ := json.Marshal(map[string]any{
		"profile":          style.profile,
		"applyToAutopilot": true,
	})
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("PUT", "/api/media/style", strings.NewReader(string(putBody)), domain.RoleAdmin))
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT style = %d %s, want 200", rec.Code, rec.Body.String())
	}
	var putResp struct {
		Profile       domain.BrandStyleProfile `json:"profile"`
		ConfigVersion int                      `json:"configVersion"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &putResp); err != nil {
		t.Fatalf("decode put style resp: %v", err)
	}
	if putResp.ConfigVersion < 2 {
		t.Fatalf("expected bumped configVersion >= 2, got %d", putResp.ConfigVersion)
	}
	gotCfg := cfg.Media()
	if gotCfg.BrandStyle == nil || gotCfg.Defaults.BrandVisualStyle != style.profile.VisualStyle {
		t.Fatalf("brand style not persisted to defaults: %+v", gotCfg.Defaults)
	}
	if gotCfg.Defaults.AspectRatios["instagram"] != "4:5" || gotCfg.Defaults.AspectRatios["meta"] != "4:5" {
		t.Fatalf("expected meta/instagram aspect ratio 4:5, got %+v", gotCfg.Defaults.AspectRatios)
	}
	if gotCfg.Autopilot.PreferredMediaKind != "video" || !gotCfg.Autopilot.UseImportedStyle {
		t.Fatalf("expected autopilot video + useImportedStyle, got %+v", gotCfg.Autopilot)
	}

	// 4. GET /api/media/settings returns version, config, optimalDefaults.
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("GET", "/api/media/settings", nil, domain.RoleReviewer))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET media/settings = %d %s, want 200", rec.Code, rec.Body.String())
	}
	var settingsResp struct {
		Version         int                  `json:"version"`
		Config          settings.MediaConfig `json:"config"`
		OptimalDefaults settings.MediaConfig `json:"optimalDefaults"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &settingsResp); err != nil {
		t.Fatalf("decode media settings: %v", err)
	}
	if settingsResp.Version != putResp.ConfigVersion {
		t.Fatalf("settings version = %d, want %d", settingsResp.Version, putResp.ConfigVersion)
	}
	if settingsResp.OptimalDefaults.Storage.RetentionDays != 60 || !settingsResp.OptimalDefaults.Autopilot.UseImportedStyle {
		t.Fatalf("unexpected optimalDefaults: %+v", settingsResp.OptimalDefaults)
	}

	// 5. PUT /api/media/settings version conflict -> 409.
	staleBody, _ := json.Marshal(map[string]any{
		"version":        settingsResp.Version - 1,
		"resetToOptimal": true,
	})
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("PUT", "/api/media/settings", strings.NewReader(string(staleBody)), domain.RoleAdmin))
	if rec.Code != http.StatusConflict {
		t.Fatalf("stale PUT media/settings = %d %s, want 409", rec.Code, rec.Body.String())
	}

	// 6. PUT /api/media/settings resetToOptimal preserves BrandStyle!
	resetBody, _ := json.Marshal(map[string]any{
		"version":        settingsResp.Version,
		"resetToOptimal": true,
	})
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("PUT", "/api/media/settings", strings.NewReader(string(resetBody)), domain.RoleAdmin))
	if rec.Code != http.StatusOK {
		t.Fatalf("reset PUT media/settings = %d %s, want 200", rec.Code, rec.Body.String())
	}
	var resetResp struct {
		Version int                  `json:"version"`
		Config  settings.MediaConfig `json:"config"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resetResp); err != nil {
		t.Fatalf("decode reset resp: %v", err)
	}
	if resetResp.Version != settingsResp.Version+1 {
		t.Fatalf("reset version = %d, want %d", resetResp.Version, settingsResp.Version+1)
	}
	if resetResp.Config.BrandStyle == nil || resetResp.Config.BrandStyle.SourceHandle != "@brand" {
		t.Fatalf("resetToOptimal wiped BrandStyle: %+v", resetResp.Config.BrandStyle)
	}
	if resetResp.Config.Autopilot.PreferredMediaKind != settings.AutopilotMediaKindAuto {
		t.Fatalf("resetToOptimal did not reset autopilot media kind: %+v", resetResp.Config.Autopilot)
	}

	// 7. PUT /api/media/settings validation error -> 422.
	badCfg := resetResp.Config
	badCfg.Autopilot.DailyTime = "99:99"
	badBody, _ := json.Marshal(map[string]any{
		"version": resetResp.Version,
		"config":  badCfg,
	})
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("PUT", "/api/media/settings", strings.NewReader(string(badBody)), domain.RoleAdmin))
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid PUT media/settings = %d %s, want 422", rec.Code, rec.Body.String())
	}

	if len(aud.entries) < 3 {
		t.Fatalf("expected audit entries for style import, style update, and settings reset, got %d", len(aud.entries))
	}
}

func TestStyleImportVisionAndV2Fields(t *testing.T) {
	style := &fakeBrandStyleService{
		visionReady:    true,
		visionProvider: "gemini",
		profile: domain.BrandStyleProfile{
			SourcePlatform:       "meta",
			SourceHandle:         "@brand2",
			SampleCount:          10,
			AnalyzedImages:       8,
			VisionAnalyzedImages: 6,
			VisionProvider:       "gemini",
			VisualStyle:          "Editorial Studio",
			ColorPalette:         []string{"#111827", "#F59E0B"},
			ColorRoles: &domain.BrandColorRoles{
				Background: "#FFFFFF",
				Surface:    "#F3F4F6",
				Accent:     "#F59E0B",
				Text:       "#111827",
			},
			LayoutPattern:    "Zentriertes Hero-Motiv mit großzügigem Weißraum",
			ImagePromptGuide: "Natural studio light, clean background, minimal props",
			VideoPromptGuide: "Slow dolly-in, warm grading, crisp cuts",
			VisualElements:   []string{"Serif-Logo", "Warmes Papier-Texture"},
			ImageCount:       5,
			VideoCount:       3,
			CarouselCount:    2,
			ImportedAt:       time.Now().UTC().Truncate(time.Second),
		},
	}
	s, cfg, aud := newStudioSettingsEnv(t, style, nil, nil)

	// 1. GET /api/media/style exposes visionReady and visionProvider.
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("GET", "/api/media/style", nil, domain.RoleReviewer))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET style = %d %s, want 200", rec.Code, rec.Body.String())
	}
	var state domain.BrandStyleState
	if err := json.Unmarshal(rec.Body.Bytes(), &state); err != nil {
		t.Fatalf("decode styleState: %v", err)
	}
	if !state.VisionReady || state.VisionProvider != "gemini" {
		t.Fatalf("unexpected vision state: ready=%v provider=%q", state.VisionReady, state.VisionProvider)
	}

	// 2. POST /api/media/style/import forwards useVision: false and useVision: true.
	for _, want := range []bool{false, true} {
		body, _ := json.Marshal(map[string]any{
			"manualCaptions": []string{"Test #brand"},
			"useVision":      want,
		})
		r := httptest.NewRecorder()
		s.mux.ServeHTTP(r, reqWithRole("POST", "/api/media/style/import", strings.NewReader(string(body)), domain.RoleEditor))
		if r.Code != http.StatusOK {
			t.Fatalf("POST import useVision=%v = %d %s, want 200", want, r.Code, r.Body.String())
		}
		style.mu.Lock()
		got := style.lastReq.UseVision
		style.mu.Unlock()
		if got == nil || *got != want {
			t.Fatalf("forwarded UseVision = %v, want %v", got, want)
		}
	}

	// Audit log includes visionAnalyzedImages and visionProvider.
	if len(aud.entries) < 2 {
		t.Fatalf("expected >= 2 audit entries, got %d", len(aud.entries))
	}
	var details map[string]any
	if err := json.Unmarshal(aud.entries[0].Details, &details); err != nil {
		t.Fatalf("decode audit details: %v", err)
	}
	if details["visionAnalyzedImages"] != float64(6) || details["visionProvider"] != "gemini" {
		t.Fatalf("unexpected vision audit metadata: %+v", details)
	}

	// 3. PUT /api/media/style persists and echoes back new 2.0 fields.
	putBody, _ := json.Marshal(map[string]any{
		"profile": style.profile,
	})
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("PUT", "/api/media/style", strings.NewReader(string(putBody)), domain.RoleAdmin))
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT style = %d %s, want 200", rec.Code, rec.Body.String())
	}
	var putResp struct {
		Profile domain.BrandStyleProfile `json:"profile"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &putResp); err != nil {
		t.Fatalf("decode putResp: %v", err)
	}
	got := putResp.Profile
	if got.ColorRoles == nil || got.ColorRoles.Background != "#FFFFFF" || got.ColorRoles.Surface != "#F3F4F6" || got.ColorRoles.Accent != "#F59E0B" || got.ColorRoles.Text != "#111827" {
		t.Fatalf("colorRoles mismatch: %+v", got.ColorRoles)
	}
	if got.LayoutPattern != style.profile.LayoutPattern ||
		got.ImagePromptGuide != style.profile.ImagePromptGuide ||
		got.VideoPromptGuide != style.profile.VideoPromptGuide ||
		len(got.VisualElements) != 2 ||
		got.ImageCount != 5 ||
		got.VideoCount != 3 ||
		got.CarouselCount != 2 ||
		got.VisionProvider != "gemini" {
		t.Fatalf("v2 fields not echoed back: %+v", got)
	}

	saved := cfg.Media().BrandStyle
	if saved == nil || saved.LayoutPattern != style.profile.LayoutPattern || saved.VisionProvider != "gemini" || saved.ImageCount != 5 {
		t.Fatalf("v2 fields not persisted: %+v", saved)
	}
}

func TestSetupGuideAntigravityCLI(t *testing.T) {
	for _, tc := range []struct {
		name           string
		enabled        bool
		configured     bool
		wantConfigured bool
		wantStepStatus string
	}{
		{
			name:           "enabled and configured",
			enabled:        true,
			configured:     true,
			wantConfigured: true,
			wantStepStatus: "ready",
		},
		{
			name:           "enabled but not configured",
			enabled:        true,
			configured:     false,
			wantConfigured: false,
			wantStepStatus: "action_needed",
		},
		{
			name:           "configured but disabled",
			enabled:        false,
			configured:     true,
			wantConfigured: false,
			wantStepStatus: "action_needed",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fakeMedia := &fakeMediaService{
				caps: media.CapabilitiesResponse{
					Providers: []domain.MediaProviderInfo{
						{
							ID:         "antigravity",
							Enabled:    tc.enabled,
							Configured: tc.configured,
							AuthType:   "cli",
						},
					},
				},
			}
			s := newTestStudioServer(nil, nil, nil, nil, func(o *Options) {
				o.Media = fakeMedia
			})
			rec := httptest.NewRecorder()
			s.mux.ServeHTTP(rec, reqWithRole("GET", "/api/media/setup-guide", nil, domain.RoleReviewer))
			if rec.Code != http.StatusOK {
				t.Fatalf("setup-guide = %d %s, want 200", rec.Code, rec.Body.String())
			}
			var guide domain.SetupGuideResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &guide); err != nil {
				t.Fatalf("decode guide: %v", err)
			}
			var found *domain.BackendDataRequirement
			for i := range guide.Requirements {
				if guide.Requirements[i].ID == "antigravity_cli" {
					found = &guide.Requirements[i]
					break
				}
			}
			if found == nil {
				t.Fatal("missing antigravity_cli requirement in setup guide")
			}
			if found.Category != "providers_mcp" || found.Source != "cli" || found.Required || found.Configured != tc.wantConfigured {
				t.Fatalf("unexpected antigravity_cli requirement: %+v", *found)
			}
			var googleStep *domain.SetupGuideStep
			for i := range guide.Steps {
				if guide.Steps[i].ID == "google" {
					googleStep = &guide.Steps[i]
					break
				}
			}
			if googleStep == nil {
				t.Fatal("missing google step in setup guide")
			}
			if googleStep.Status != tc.wantStepStatus {
				t.Fatalf("google step status = %q, want %q", googleStep.Status, tc.wantStepStatus)
			}
		})
	}
}
