package web

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/audit"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/crypto"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/mcpclient"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/pipeline"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/settings"
)

type encryptedMediaSecrets struct {
	mu     sync.Mutex
	kr     *crypto.Keyring
	sealed map[string]crypto.Sealed
}

func newEncryptedMediaSecrets(t *testing.T) *encryptedMediaSecrets {
	t.Helper()
	key, err := crypto.RandomBytes(32)
	if err != nil {
		t.Fatal(err)
	}
	kr, err := crypto.NewKeyring(key, nil)
	if err != nil {
		t.Fatal(err)
	}
	return &encryptedMediaSecrets{kr: kr, sealed: map[string]crypto.Sealed{}}
}

func (e *encryptedMediaSecrets) PutMediaAPIKey(_ context.Context, providerID, apiKey string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if apiKey == "" {
		delete(e.sealed, providerID)
		return nil
	}
	s, err := e.kr.Seal([]byte(apiKey), secretAAD(ScopeMediaAPIKey, providerID))
	if err != nil {
		return err
	}
	e.sealed[providerID] = s
	return nil
}

func (e *encryptedMediaSecrets) MediaAPIKey(_ context.Context, providerID string) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	s, ok := e.sealed[providerID]
	if !ok {
		return "", nil
	}
	pt, err := e.kr.Open(s, secretAAD(ScopeMediaAPIKey, providerID))
	if err != nil {
		return "", err
	}
	return string(pt), nil
}

func (e *encryptedMediaSecrets) DeleteMediaAPIKey(_ context.Context, providerID string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.sealed, providerID)
	return nil
}

func (e *encryptedMediaSecrets) MediaProvidersWithAPIKey(_ context.Context) (map[string]bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make(map[string]bool, len(e.sealed))
	for id := range e.sealed {
		out[id] = true
	}
	return out, nil
}

type mediaProviderHarness struct {
	srv          *Server
	cfg          *memMCPConfigStore
	mcpSecrets   *encryptedMemSecrets
	mediaSecrets *encryptedMediaSecrets
	audit        *memAuditInserter
	budget       *media.BudgetGuard
	router       *media.Router
	mux          *http.ServeMux
}

func newMediaProviderHarness(t *testing.T, envGeminiKey string) *mediaProviderHarness {
	t.Helper()
	cfg := newMemMCPConfigStore(t, false)
	mcpSecrets := newEncryptedMemSecrets(t)
	mediaSecrets := newEncryptedMediaSecrets(t)
	aud := &memAuditInserter{}
	reg := media.NewRegistry()
	nowFn := func() time.Time { return time.Date(2026, 12, 13, 1, 0, 0, 0, time.UTC) }
	budget := media.NewBudgetGuard(media.BudgetGuardOptions{
		Store: media.NewMemoryBudgetStore(),
		Now:   nowFn,
	})
	router := media.NewRouter(media.RouterOptions{
		Registry: reg,
		Budget:   budget,
		Now:      nowFn,
	})
	assetStore, err := media.NewLocalAssetStore(media.LocalAssetStoreOptions{
		Dir: filepath.Join(t.TempDir(), "assets"),
	})
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{
		opts: Options{
			Audit:             audit.New(aud, slog.New(slog.NewTextHandler(io.Discard, nil))),
			AllowLocalhostMCP: true,
			MaxBodyBytes:      DefaultMaxBodyBytes,
			GeminiAPIKey:      envGeminiKey,
			Now:               nowFn,
		},
		log:          slog.New(slog.NewTextHandler(io.Discard, nil)),
		mcpCfg:       cfg,
		mcpSecrets:   mcpSecrets,
		mediaSecrets: mediaSecrets,
		mcpPresets:   media.DefaultPresetRegistry(),
		mcpDial:      mcpclient.Dial,
		mediaReg:     reg,
		mediaRouter:  router,
		budgetGuard:  budget,
		assetStore:   assetStore,
		mediaGen: pipeline.NewMediaOrchestrator(pipeline.MediaOrchestratorOptions{
			Registry: reg,
			Router:   router,
			Store:    assetStore,
			Now:      nowFn,
		}),
		mux: http.NewServeMux(),
	}
	s.handle("GET /api/media/settings", anyUser, s.getMediaSettings)
	s.handle("PATCH /api/media/providers/gemini", admin, s.patchGeminiProvider)
	s.handle("POST /api/media/providers/gemini/test", admin, s.testGeminiProvider)
	s.handle("PUT /api/media/routing", admin, s.putMediaRouting)
	s.handle("GET /api/media/budgets", anyUser, s.listMediaBudgets)
	s.handle("PUT /api/media/budgets/{providerId}", admin, s.putMediaBudget)
	s.handle("POST /api/media/budgets/{providerId}/reset", admin, s.resetMediaBudget)
	s.handle("POST /api/mcp/servers", admin, s.createMCPServer)
	s.handle("DELETE /api/mcp/servers/{id}", admin, s.deleteMCPServer)
	s.handle("POST /api/drafts/{id}/media/regenerate", editor, s.regenerateDraftMedia)

	return &mediaProviderHarness{
		srv:          s,
		cfg:          cfg,
		mcpSecrets:   mcpSecrets,
		mediaSecrets: mediaSecrets,
		audit:        aud,
		budget:       budget,
		router:       router,
		mux:          s.mux,
	}
}

func TestMediaSettingsGeminiVaultEnvRoutingAndBudgets(t *testing.T) {
	const envKey = "gemini-env-fallback-fixture-11"
	const vaultKey = "gemini-vault-secret-fixture-22"

	mockGemini := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		k := r.Header.Get("x-goog-api-key")
		if k != envKey && k != vaultKey {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"code":401,"message":"Bad key ` + k + `"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"models": []map[string]any{
				{"name": "models/" + media.GeminiModelImagen4, "displayName": "Imagen 4"},
				{"name": "models/" + media.GeminiModelVeo31Fast, "displayName": "Veo 3.1 Fast"},
			},
		})
	}))
	defer mockGemini.Close()

	h := newMediaProviderHarness(t, envKey)

	// 1. RBAC: editor can read settings and budgets, but cannot mutate Gemini/routing/budgets.
	rec := h.do(http.MethodGet, "/api/media/settings", domain.RoleEditor, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/media/settings editor status=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), envKey) {
		t.Fatalf("env GEMINI_API_KEY leaked into GET /api/media/settings: %s", rec.Body.String())
	}
	var initial MediaSettingsView
	if err := json.Unmarshal(rec.Body.Bytes(), &initial); err != nil {
		t.Fatal(err)
	}
	if !initial.Gemini.HasAPIKey || initial.Gemini.APIKeySource != "env" {
		t.Fatalf("expected env apiKeySource, got %+v", initial.Gemini)
	}
	// Verify empty routing arrays are always serialized as explicit JSON arrays for the frontend.
	var rawSettings map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &rawSettings); err != nil {
		t.Fatal(err)
	}
	rawRouting, _ := rawSettings["routing"].(map[string]any)
	for _, k := range []string{"image", "video", "audio"} {
		if _, ok := rawRouting[k].([]any); !ok {
			t.Fatalf("expected GET /api/media/settings routing.%s to be JSON array, got %#v (%s)", k, rawRouting[k], rec.Body.String())
		}
	}

	for _, tc := range []struct {
		method, path, body string
	}{
		{http.MethodPatch, "/api/media/providers/gemini", `{"enabled":true}`},
		{http.MethodPost, "/api/media/providers/gemini/test", `{}`},
		{http.MethodPut, "/api/media/routing", `{"video":["gemini"]}`},
		{http.MethodPut, "/api/media/budgets/gemini", `{"monthlyCostLimitUsd":25}`},
		{http.MethodPost, "/api/media/budgets/gemini/reset", `{}`},
	} {
		r := h.do(tc.method, tc.path, domain.RoleEditor, tc.body)
		if r.Code != http.StatusForbidden {
			t.Errorf("%s %s as editor = %d, want 403", tc.method, tc.path, r.Code)
		}
	}

	// 2. Admin enables Gemini, sets Vault API key & Veo 3.1 Fast -> registers provider immediately.
	patchBody := `{"enabled":true,"baseUrl":"` + mockGemini.URL + `","useFastVideo":true,"videoDurationSeconds":6,"apiKey":"` + vaultKey + `"}`
	rec = h.do(http.MethodPatch, "/api/media/providers/gemini", domain.RoleAdmin, patchBody)
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH gemini status=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), vaultKey) {
		t.Fatalf("vault key leaked into PATCH response: %s", rec.Body.String())
	}
	var updated GeminiProviderView
	_ = json.Unmarshal(rec.Body.Bytes(), &updated)
	if !updated.Enabled || !updated.UseFastVideo || updated.VideoDurationSeconds != 6 || !updated.HasAPIKey || updated.APIKeySource != "vault" {
		t.Fatalf("unexpected updated gemini view: %+v", updated)
	}
	// Plaintext key must NEVER appear in saved media config documents.
	for _, raw := range h.cfg.rawDocs {
		if bytes.Contains(raw, []byte(vaultKey)) {
			t.Fatalf("vault key leaked into media config JSON!")
		}
	}
	// Provider is now live in registry!
	if _, ok := h.srv.mediaReg.Get(media.ProviderIDGemini); !ok {
		t.Fatal("expected gemini provider registered in mediaReg")
	}

	// 3. Test connection with Vault key -> OK, and test connection with invalid override key -> redacted!
	rec = h.do(http.MethodPost, "/api/media/providers/gemini/test", domain.RoleAdmin, `{}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST test status=%d body=%s", rec.Code, rec.Body.String())
	}
	var probe mcpclient.ProbeResult
	_ = json.Unmarshal(rec.Body.Bytes(), &probe)
	if !probe.OK || len(probe.Tools) != 2 {
		t.Fatalf("expected OK probe with 2 tools, got %+v", probe)
	}

	const badKey = "gemini-wrong-secret-override-77"
	rec = h.do(http.MethodPost, "/api/media/providers/gemini/test", domain.RoleAdmin, `{"apiKey":"`+badKey+`"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST test bad key status=%d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), badKey) {
		t.Fatalf("override key leaked in probe response: %s", rec.Body.String())
	}

	// 4. Clear Vault key -> cleanly falls back to env GEMINI_API_KEY!
	rec = h.do(http.MethodPatch, "/api/media/providers/gemini", domain.RoleAdmin, `{"clearApiKey":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH clearApiKey status=%d", rec.Code)
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &updated)
	if !updated.HasAPIKey || updated.APIKeySource != "env" {
		t.Fatalf("expected fallback to env key, got %+v", updated)
	}

	// 5. Creating an MCP server with reserved ID "gemini" is rejected.
	rec = h.do(http.MethodPost, "/api/mcp/servers", domain.RoleAdmin, `{"id":"gemini","name":"Conflict","transport":"http","endpoint":"https://mcp.example/mcp"}`)
	if rec.Code != http.StatusConflict && rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 409/422 for reserved id gemini, got %d (%s)", rec.Code, rec.Body.String())
	}

	// 6. Add OpenArt MCP server and configure Smart-Fallback-Chain routing.
	rec = h.do(http.MethodPost, "/api/mcp/servers", domain.RoleAdmin, `{"id":"openart","name":"OpenArt","preset":"openart","enabled":true,"transport":"http","endpoint":"https://mcp.openart.ai/mcp"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST mcp server status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = h.do(http.MethodPut, "/api/media/routing", domain.RoleAdmin, `{"image":["openart","gemini"],"video":["gemini","openart"],"fallbackOnError":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT routing status=%d body=%s", rec.Code, rec.Body.String())
	}
	var rawPutRouting map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &rawPutRouting); err != nil {
		t.Fatal(err)
	}
	if _, ok := rawPutRouting["audio"].([]any); !ok {
		t.Fatalf("expected PUT /api/media/routing to include empty audio array, got %s", rec.Body.String())
	}
	imgOrder := h.router.OrderedProviders(media.CapabilityImage)
	if len(imgOrder) != 2 || imgOrder[0].ID() != "openart" || imgOrder[1].ID() != "gemini" {
		t.Fatalf("routing not synced to image order: %v", imgOrder)
	}
	vidOrder := h.router.OrderedProviders(media.CapabilityVideo)
	if len(vidOrder) != 2 || vidOrder[0].ID() != "gemini" || vidOrder[1].ID() != "openart" {
		t.Fatalf("routing not synced to video order: %v", vidOrder)
	}

	// 7. Configure Budget-Guard limit for Gemini, simulate usage, check GET /api/media/budgets & reset.
	rec = h.do(http.MethodPut, "/api/media/budgets/gemini", domain.RoleAdmin, `{"monthlyCostLimitUsd":10,"monthlyAssetLimit":5,"warnThresholdPct":80,"hardStop":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT budget status=%d body=%s", rec.Code, rec.Body.String())
	}
	resv, _, err := h.budget.Reserve(context.Background(), "gemini", media.CapabilityVideo, 8.0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := resv.Commit(context.Background(), 4, 8.0); err != nil {
		t.Fatal(err)
	}
	rec = h.do(http.MethodGet, "/api/media/budgets", domain.RoleReviewer, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET budgets status=%d", rec.Code)
	}
	var budgets []media.ProviderBudgetStatus
	_ = json.Unmarshal(rec.Body.Bytes(), &budgets)
	var gemBudget *media.ProviderBudgetStatus
	for i := range budgets {
		if budgets[i].ProviderID == "gemini" {
			gemBudget = &budgets[i]
			break
		}
	}
	if gemBudget == nil || gemBudget.Status != media.BudgetHealthWarning || gemBudget.UsedAssets != 4 || gemBudget.UsedCostUSD != 8.0 {
		t.Fatalf("unexpected gemini budget status: %+v", gemBudget)
	}

	// Reset budget
	rec = h.do(http.MethodPost, "/api/media/budgets/gemini/reset", domain.RoleAdmin, `{}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST reset budget status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resetSt media.ProviderBudgetStatus
	_ = json.Unmarshal(rec.Body.Bytes(), &resetSt)
	if resetSt.UsedAssets != 0 || resetSt.UsedCostUSD != 0 || resetSt.Status != media.BudgetHealthOK {
		t.Fatalf("unexpected reset status: %+v", resetSt)
	}

	// Verify audit entries never contain secrets.
	for _, e := range h.audit.entries {
		if bytes.Contains(e.Details, []byte(vaultKey)) || bytes.Contains(e.Details, []byte(envKey)) || bytes.Contains(e.Details, []byte(badKey)) {
			t.Fatalf("secret leaked into audit entry %s: %s", e.Action, string(e.Details))
		}
	}

	// 8. Validation hardening: conflicting apiKey + clearApiKey, whitespace-only apiKey,
	// query/userinfo in baseUrl, unknown budget provider, and cross-origin test exfiltration blocked.
	if rec := h.do(http.MethodPatch, "/api/media/providers/gemini", domain.RoleAdmin, `{"apiKey":"abc","clearApiKey":true}`); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("conflicting apiKey+clearApiKey = %d, want 422", rec.Code)
	}
	if rec := h.do(http.MethodPatch, "/api/media/providers/gemini", domain.RoleAdmin, `{"apiKey":"   "}`); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("whitespace-only apiKey = %d, want 422", rec.Code)
	}
	if rec := h.do(http.MethodPatch, "/api/media/providers/gemini", domain.RoleAdmin, `{"apiKey":"  `+vaultKey+`  "}`); rec.Code != http.StatusOK {
		t.Fatalf("trimmed leading/trailing whitespace apiKey = %d (%s), want 200", rec.Code, rec.Body.String())
	}
	if rec := h.do(http.MethodPatch, "/api/media/providers/gemini", domain.RoleAdmin, `{"baseUrl":"https://generativelanguage.googleapis.com/v1beta?key=secret"}`); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("query in baseUrl = %d, want 422", rec.Code)
	}
	if rec := h.do(http.MethodPatch, "/api/media/providers/gemini", domain.RoleAdmin, `{"baseUrl":"https://user:pass@generativelanguage.googleapis.com/v1beta"}`); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("userinfo in baseUrl = %d, want 422", rec.Code)
	}
	if rec := h.do(http.MethodPatch, "/api/media/providers/gemini", domain.RoleAdmin, `{"baseUrl":"https://:443/v1beta"}`); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("empty hostname in baseUrl = %d, want 422", rec.Code)
	}
	if rec := h.do(http.MethodPut, "/api/media/budgets/nonexistent-provider", domain.RoleAdmin, `{"monthlyCostLimitUsd":5}`); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown budget provider = %d, want 404 (%s)", rec.Code, rec.Body.String())
	}

	// Security: POST /api/media/providers/gemini/test must NEVER send the stored
	// Vault/Env API key to an unsaved third-party origin without an explicit apiKey override.
	exfilHits := 0
	evilSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		exfilHits++
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"models":[]}`))
	}))
	defer evilSrv.Close()
	if rec := h.do(http.MethodPost, "/api/media/providers/gemini/test", domain.RoleAdmin, `{"baseUrl":"`+evilSrv.URL+`"}`); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("cross-origin test without apiKey = %d, want 422 (%s)", rec.Code, rec.Body.String())
	}
	if exfilHits != 0 {
		t.Fatalf("stored API key was sent to unsaved third-party origin (%d hits)", exfilHits)
	}
	// With an explicit apiKey override, pre-save testing against a new baseUrl is allowed.
	if rec := h.do(http.MethodPost, "/api/media/providers/gemini/test", domain.RoleAdmin, `{"baseUrl":"`+evilSrv.URL+`","apiKey":"explicit-test-key"}`); rec.Code != http.StatusOK {
		t.Fatalf("cross-origin test with explicit apiKey = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}

	// 9. Deleting an MCP server prunes its stale ID from Smart-Fallback routing AND budgets.
	if rec := h.do(http.MethodPut, "/api/media/budgets/openart", domain.RoleAdmin, `{"monthlyCostLimitUsd":20,"monthlyAssetLimit":50,"warnThresholdPct":80,"hardStop":true}`); rec.Code != http.StatusOK {
		t.Fatalf("PUT openart budget = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	if rec := h.do(http.MethodDelete, "/api/mcp/servers/openart", domain.RoleAdmin, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE openart = %d, want 204 (%s)", rec.Code, rec.Body.String())
	}
	routingAfterDelete := h.router.Routing()
	for _, id := range append(append([]string{}, routingAfterDelete.Image...), routingAfterDelete.Video...) {
		if id == "openart" {
			t.Fatalf("expected deleted server openart pruned from routing, got %+v", routingAfterDelete)
		}
	}
	rec = h.do(http.MethodGet, "/api/media/budgets", domain.RoleReviewer, "")
	var budgetsAfterDelete []media.ProviderBudgetStatus
	_ = json.Unmarshal(rec.Body.Bytes(), &budgetsAfterDelete)
	for _, b := range budgetsAfterDelete {
		if b.ProviderID == "openart" {
			t.Fatalf("expected deleted server openart pruned from budgets, got %+v", budgetsAfterDelete)
		}
	}

	// 10. Upgrade regression: legacy MediaConfig with nil Budgets / Capabilities normalizes to valid schema JSON.
	legacy := settings.MediaConfig{
		Servers: []settings.MCPServerConfig{
			{ID: "legacy-srv", Name: "Legacy", Transport: "http", Endpoint: "https://mcp.example/mcp"},
		},
	}
	normalizeMediaConfig(&legacy)
	rawLegacy, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.cfg.svc.Validate(settings.KeyMedia, rawLegacy); err != nil {
		t.Fatalf("normalized legacy MediaConfig failed schema validation: %v (%s)", err, string(rawLegacy))
	}
}

func TestRegenerateDraftMediaReturns429WhenBudgetExceeded(t *testing.T) {
	h := newMediaProviderHarness(t, "gemini-budget-429-fixture")

	// Register a fake provider and enforce MonthlyAssetLimit=1 already consumed.
	h.srv.mediaReg.Upsert(&stubWebMediaProvider{id: "gemini", caps: []media.Capability{media.CapabilityImage}})
	hardStop := true
	h.budget.UpdatePolicies(map[string]media.ProviderBudgetConfig{
		"gemini": {MonthlyAssetLimit: 1, HardStop: &hardStop},
	})
	resv, _, err := h.budget.Reserve(context.Background(), "gemini", media.CapabilityImage, 0.04)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = resv.Commit(context.Background(), 1, 0.04)

	draftID := uuid.New()
	rawMedia, _ := publish.EncodeDraftMedia(publish.DraftMedia{
		AspectRatio: "9:16",
		Prompts:     publish.MediaPrompts{ImagePrompt: "Server room"},
	})
	h.srv.draftMedia = &memDraftMediaStore{
		drafts: map[uuid.UUID]*domain.PlatformDraft{
			draftID: {
				ID:       draftID,
				Platform: "tiktok",
				Status:   domain.DraftInReview,
				Version:  1,
				Media:    rawMedia,
			},
		},
	}

	rec := h.do(http.MethodPost, "/api/drafts/"+draftID.String()+"/media/regenerate", domain.RoleEditor, `{"kind":"image","providerId":"gemini","version":1}`)
	if rec.Code != http.StatusTooManyRequests || !strings.Contains(rec.Body.String(), "budget_exceeded") {
		t.Fatalf("expected 429 budget_exceeded, got %d: %s", rec.Code, rec.Body.String())
	}

	// Rate limit -> 429 rate_limited, Timeout -> 504 timeout.
	h.srv.mediaReg.Upsert(&stubWebMediaProvider{
		id:   "rate-limited",
		caps: []media.Capability{media.CapabilityImage},
		err:  &media.ProviderError{ProviderID: "rate-limited", Code: "rate_limited", StatusCode: 429, Message: "quota", Retryable: true, Cause: media.ErrRateLimited},
	})
	recRL := h.do(http.MethodPost, "/api/drafts/"+draftID.String()+"/media/regenerate", domain.RoleEditor, `{"kind":"image","providerId":"rate-limited","version":1}`)
	if recRL.Code != http.StatusTooManyRequests || !strings.Contains(recRL.Body.String(), "rate_limited") {
		t.Fatalf("expected 429 rate_limited, got %d: %s", recRL.Code, recRL.Body.String())
	}

	h.srv.mediaReg.Upsert(&stubWebMediaProvider{
		id:   "timed-out",
		caps: []media.Capability{media.CapabilityImage},
		err:  &media.ProviderError{ProviderID: "timed-out", Code: "timeout", Message: "timed out", Retryable: true, Cause: media.ErrTimeout},
	})
	recTO := h.do(http.MethodPost, "/api/drafts/"+draftID.String()+"/media/regenerate", domain.RoleEditor, `{"kind":"image","providerId":"timed-out","version":1}`)
	if recTO.Code != http.StatusGatewayTimeout || !strings.Contains(recTO.Body.String(), "timeout") {
		t.Fatalf("expected 504 timeout, got %d: %s", recTO.Code, recTO.Body.String())
	}
}

type stubWebMediaProvider struct {
	id   string
	caps []media.Capability
	err  error
}

func (s *stubWebMediaProvider) ID() string                       { return s.id }
func (s *stubWebMediaProvider) Name() string                     { return s.id }
func (s *stubWebMediaProvider) Capabilities() []media.Capability { return s.caps }
func (s *stubWebMediaProvider) Supports(c media.Capability) bool {
	for _, x := range s.caps {
		if x == c {
			return true
		}
	}
	return false
}
func (s *stubWebMediaProvider) Generate(context.Context, media.GenerateRequest) (*media.GenerateResult, error) {
	return nil, s.err
}
func (s *stubWebMediaProvider) TestConnection(context.Context) mcpclient.ProbeResult {
	return mcpclient.ProbeResult{OK: true}
}

func (h *mediaProviderHarness) do(method, path string, role domain.Role, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if role != "" {
		req = req.WithContext(auth.WithPrincipal(req.Context(), &auth.Principal{
			User: domain.User{
				Username: strings.ToLower(string(role)),
				Role:     role,
				Active:   true,
			},
		}))
	}
	rec := httptest.NewRecorder()
	h.mux.ServeHTTP(rec, req)
	return rec
}
