package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/redis/go-redis/v9"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/audit"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/crypto"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/mcpclient"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/settings"
)

// --- in-memory test doubles for standalone unit tests (no PostgreSQL needed) --

type memMCPConfigStore struct {
	mu      sync.Mutex
	svc     *settings.Service
	cfg     settings.MediaConfig
	version int
	rawDocs [][]byte
}

func newMemMCPConfigStore(t *testing.T, allowCustom bool) *memMCPConfigStore {
	t.Helper()
	svc, err := settings.New(settings.Options{
		Redis:               redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", MaxRetries: -1}),
		AllowCustomCommands: allowCustom,
	})
	if err != nil {
		t.Fatal(err)
	}
	return &memMCPConfigStore{
		svc:     svc,
		cfg:     svc.Media(),
		version: 1,
	}
}

func (m *memMCPConfigStore) LoadMedia(_ context.Context) (settings.MediaConfig, int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	raw, _ := json.Marshal(m.cfg)
	var cp settings.MediaConfig
	_ = json.Unmarshal(raw, &cp)
	if cp.Servers == nil {
		cp.Servers = []settings.MCPServerConfig{}
	}
	return cp, m.version, nil
}

func (m *memMCPConfigStore) SaveMedia(_ context.Context, cfg settings.MediaConfig, expectedVersion int, _, _ string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if expectedVersion != m.version {
		return settings.ErrVersionConflict
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	if err := m.svc.Validate(settings.KeyMedia, raw); err != nil {
		return err
	}
	m.rawDocs = append(m.rawDocs, raw)
	var cp settings.MediaConfig
	_ = json.Unmarshal(raw, &cp)
	m.cfg = cp
	m.version++
	return nil
}

// encryptedMemSecrets exercises real crypto.Keyring AES-GCM encryption in unit tests.
type encryptedMemSecrets struct {
	mu     sync.Mutex
	kr     *crypto.Keyring
	sealed map[string]crypto.Sealed
}

func newEncryptedMemSecrets(t *testing.T) *encryptedMemSecrets {
	t.Helper()
	key, err := crypto.RandomBytes(32)
	if err != nil {
		t.Fatal(err)
	}
	kr, err := crypto.NewKeyring(key, nil)
	if err != nil {
		t.Fatal(err)
	}
	return &encryptedMemSecrets{kr: kr, sealed: map[string]crypto.Sealed{}}
}

func (e *encryptedMemSecrets) PutMCPAPIKey(_ context.Context, serverID, apiKey string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if apiKey == "" {
		delete(e.sealed, serverID)
		return nil
	}
	s, err := e.kr.Seal([]byte(apiKey), secretAAD(ScopeMCPAPIKey, serverID))
	if err != nil {
		return err
	}
	e.sealed[serverID] = s
	return nil
}

func (e *encryptedMemSecrets) MCPAPIKey(_ context.Context, serverID string) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	s, ok := e.sealed[serverID]
	if !ok {
		return "", nil
	}
	pt, err := e.kr.Open(s, secretAAD(ScopeMCPAPIKey, serverID))
	if err != nil {
		return "", err
	}
	return string(pt), nil
}

func (e *encryptedMemSecrets) DeleteMCPAPIKey(_ context.Context, serverID string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.sealed, serverID)
	return nil
}

func (e *encryptedMemSecrets) MCPServersWithAPIKey(_ context.Context) (map[string]bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make(map[string]bool, len(e.sealed))
	for id := range e.sealed {
		out[id] = true
	}
	return out, nil
}

type memAuditInserter struct {
	mu      sync.Mutex
	entries []domain.AuditEntry
}

func (a *memAuditInserter) InsertAudit(_ context.Context, e *domain.AuditEntry) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.entries = append(a.entries, *e)
	return nil
}

type mcpUnitHarness struct {
	srv     *Server
	cfg     *memMCPConfigStore
	secrets *encryptedMemSecrets
	audit   *memAuditInserter
	mux     *http.ServeMux
}

func newMCPUnitHarness(t *testing.T, allowCustom bool) *mcpUnitHarness {
	t.Helper()
	cfg := newMemMCPConfigStore(t, allowCustom)
	secrets := newEncryptedMemSecrets(t)
	aud := &memAuditInserter{}
	s := &Server{
		opts: Options{
			Audit:               audit.New(aud, slog.New(slog.NewTextHandler(io.Discard, nil))),
			AllowCustomCommands: allowCustom,
			AllowLocalhostMCP:   true,
			MaxBodyBytes:        DefaultMaxBodyBytes,
		},
		log:        slog.New(slog.NewTextHandler(io.Discard, nil)),
		mcpCfg:     cfg,
		mcpSecrets: secrets,
		mcpPresets: media.DefaultPresetRegistry(),
		mcpDial:    mcpclient.Dial,
		mediaReg:   media.NewRegistry(),
		mux:        http.NewServeMux(),
	}
	s.handle("GET /api/mcp/presets", anyUser, s.listMCPPresets)
	s.handle("GET /api/mcp/servers", anyUser, s.listMCPServers)
	s.handle("GET /api/mcp/servers/{id}", anyUser, s.getMCPServer)
	s.handle("POST /api/mcp/servers", admin, s.createMCPServer)
	s.handle("PATCH /api/mcp/servers/{id}", admin, s.patchMCPServer)
	s.handle("DELETE /api/mcp/servers/{id}", admin, s.deleteMCPServer)
	s.handle("POST /api/mcp/servers/{id}/test", admin, s.testMCPServer)
	s.handle("GET /api/mcp/servers/{id}/tools", admin, s.listMCPServerTools)
	return &mcpUnitHarness{srv: s, cfg: cfg, secrets: secrets, audit: aud, mux: s.mux}
}

func (h *mcpUnitHarness) call(role domain.Role, method, path string, body any) *httptest.ResponseRecorder {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, rd)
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

func mockMCPHTTPServer(t *testing.T, wantHeader, wantValue string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if wantHeader != "" && r.Header.Get(wantHeader) != wantValue {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = fmt.Fprintf(w, "invalid credentials: %s", r.Header.Get(wantHeader))
			return
		}
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Method == "notifications/initialized" {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "initialize":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0", "id": req.ID,
				"result": map[string]any{
					"protocolVersion": "2025-03-26",
					"serverInfo":      map[string]any{"name": "openart-test", "version": "1.0.0"},
				},
			})
		case "tools/list":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0", "id": req.ID,
				"result": map[string]any{
					"tools": []map[string]any{
						{"name": "generate_image", "description": "Generate image", "inputSchema": map[string]any{"type": "object"}},
						{"name": "generate_video", "description": "Generate video"},
					},
				},
			})
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestMCPHandlersCRUDRBACSecurityAndProbe(t *testing.T) {
	h := newMCPUnitHarness(t, false)
	const secretKey = "oa-super-secret-api-key-9876"
	mcpSrv := mockMCPHTTPServer(t, "Authorization", "Bearer "+secretKey)

	// 1. Unauthenticated request -> 401.
	if rec := h.call("", "GET", "/api/mcp/presets", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth presets: %d", rec.Code)
	}

	// 2. Editor can read presets and server list, but cannot create/modify/test.
	rec := h.call(domain.RoleEditor, "GET", "/api/mcp/presets", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("presets: %d %s", rec.Code, rec.Body)
	}
	var presets []media.Preset
	if err := json.Unmarshal(rec.Body.Bytes(), &presets); err != nil || len(presets) != 3 {
		t.Fatalf("presets json: %s (%v)", rec.Body, err)
	}

	if rec := h.call(domain.RoleEditor, "POST", "/api/mcp/servers", map[string]any{
		"name": "Nope", "preset": "openart", "endpoint": mcpSrv.URL,
	}); rec.Code != http.StatusForbidden {
		t.Fatalf("editor POST should be 403, got %d", rec.Code)
	}

	// 3. Stdio server rejected with 422 when AllowCustomCommands is false.
	rec = h.call(domain.RoleAdmin, "POST", "/api/mcp/servers", map[string]any{
		"name": "Local ElevenLabs", "preset": "elevenlabs", "transport": "stdio", "command": "uvx", "args": []string{"elevenlabs-mcp"},
	})
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "ZENITCAST_ALLOW_CUSTOM_COMMANDS") {
		t.Fatalf("stdio without flag: %d %s", rec.Code, rec.Body)
	}

	// 4. Admin creates an OpenArt server (auto-generated slug ID + encrypted secret).
	rec = h.call(domain.RoleAdmin, "POST", "/api/mcp/servers", map[string]any{
		"name":     "OpenArt Studio",
		"preset":   "openart",
		"endpoint": mcpSrv.URL,
		"apiKey":   secretKey,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), secretKey) {
		t.Fatalf("create response leaked API key: %s", rec.Body)
	}
	var created MCPServerView
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.ID != "openart-studio" || !created.HasAPIKey || created.SecretHeader != "Authorization" || created.SecretPrefix != "Bearer " {
		t.Fatalf("unexpected created view: %+v", created)
	}

	// Verify no plaintext key in stored media config JSON or encrypted ciphertext or audit log.
	for _, raw := range h.cfg.rawDocs {
		if bytes.Contains(raw, []byte(secretKey)) {
			t.Fatalf("media config document contains plaintext secret: %s", raw)
		}
	}
	if sealed := h.secrets.sealed[created.ID]; len(sealed.Ciphertext) == 0 || bytes.Contains(sealed.Ciphertext, []byte(secretKey)) {
		t.Fatalf("secret not properly encrypted in vault")
	}
	for _, e := range h.audit.entries {
		if bytes.Contains(e.Details, []byte(secretKey)) {
			t.Fatalf("audit entry leaked secret: %s", e.Details)
		}
	}

	// 5. Duplicate name without explicit ID gets unique suffixed slug.
	rec = h.call(domain.RoleAdmin, "POST", "/api/mcp/servers", map[string]any{
		"name":     "OpenArt Studio",
		"preset":   "openart",
		"endpoint": mcpSrv.URL,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("second create: %d %s", rec.Code, rec.Body)
	}
	var second MCPServerView
	_ = json.Unmarshal(rec.Body.Bytes(), &second)
	if second.ID != "openart-studio-2" || second.HasAPIKey {
		t.Fatalf("unexpected second server: %+v", second)
	}

	// 6. GET /api/mcp/servers & GET /api/mcp/servers/{id}
	rec = h.call(domain.RoleEditor, "GET", "/api/mcp/servers", nil)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), secretKey) {
		t.Fatalf("list: %d %s", rec.Code, rec.Body)
	}
	rec = h.call(domain.RoleEditor, "GET", "/api/mcp/servers/openart-studio", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get: %d %s", rec.Code, rec.Body)
	}
	if rec := h.call(domain.RoleEditor, "GET", "/api/mcp/servers/unknown", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("get unknown: %d", rec.Code)
	}

	// 7. 1-Click connection test & live tool scan succeed with decrypted Vault key.
	rec = h.call(domain.RoleAdmin, "POST", "/api/mcp/servers/openart-studio/test", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("test: %d %s", rec.Code, rec.Body)
	}
	var probe mcpclient.ProbeResult
	if err := json.Unmarshal(rec.Body.Bytes(), &probe); err != nil {
		t.Fatal(err)
	}
	if !probe.OK || probe.ServerInfo == nil || probe.ServerInfo.Name != "openart-test" || len(probe.Tools) != 2 {
		t.Fatalf("unexpected probe: %+v", probe)
	}

	rec = h.call(domain.RoleAdmin, "GET", "/api/mcp/servers/openart-studio/tools", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("tools: %d %s", rec.Code, rec.Body)
	}
	var tools []mcpclient.Tool
	if err := json.Unmarshal(rec.Body.Bytes(), &tools); err != nil || len(tools) != 2 || tools[0].Name != "generate_image" {
		t.Fatalf("unexpected tools: %s (%v)", rec.Body, err)
	}

	// 8. PATCH with empty apiKey preserves existing Vault secret.
	rec = h.call(domain.RoleAdmin, "PATCH", "/api/mcp/servers/openart-studio", map[string]any{
		"name":   "OpenArt Renamed",
		"apiKey": "",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("patch keep key: %d %s", rec.Code, rec.Body)
	}
	var patched MCPServerView
	_ = json.Unmarshal(rec.Body.Bytes(), &patched)
	if patched.Name != "OpenArt Renamed" || !patched.HasAPIKey {
		t.Fatalf("patch lost key or name: %+v", patched)
	}

	// 9. PATCH with wrong API key -> test fails and REDACTS the wrong key!
	const wrongKey = "oa-wrong-secret-leak-check-5555"
	rec = h.call(domain.RoleAdmin, "PATCH", "/api/mcp/servers/openart-studio", map[string]any{
		"apiKey": wrongKey,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("patch rotate key: %d %s", rec.Code, rec.Body)
	}
	rec = h.call(domain.RoleAdmin, "POST", "/api/mcp/servers/openart-studio/test", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("test failed status: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), wrongKey) {
		t.Fatalf("test error leaked API key: %s", rec.Body)
	}
	var failProbe mcpclient.ProbeResult
	_ = json.Unmarshal(rec.Body.Bytes(), &failProbe)
	if failProbe.OK || failProbe.Error == "" || !strings.Contains(failProbe.Error, mcpclient.RedactedPlaceholder) {
		t.Fatalf("expected failed redacted probe: %+v", failProbe)
	}

	// Live tool scan also redacts secret on 502 error.
	rec = h.call(domain.RoleAdmin, "GET", "/api/mcp/servers/openart-studio/tools", nil)
	if rec.Code != http.StatusBadGateway || strings.Contains(rec.Body.String(), wrongKey) {
		t.Fatalf("tools error: %d %s", rec.Code, rec.Body)
	}

	// 10. PATCH with clearApiKey removes secret from Vault.
	rec = h.call(domain.RoleAdmin, "PATCH", "/api/mcp/servers/openart-studio", map[string]any{
		"clearApiKey": true,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("patch clearApiKey: %d %s", rec.Code, rec.Body)
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &patched)
	if patched.HasAPIKey {
		t.Fatalf("expected HasAPIKey=false after clearApiKey")
	}

	// 11. DELETE removes server and its Vault secret.
	rec = h.call(domain.RoleAdmin, "DELETE", "/api/mcp/servers/openart-studio", nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body)
	}
	if rec := h.call(domain.RoleAdmin, "GET", "/api/mcp/servers/openart-studio", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 after delete, got %d", rec.Code)
	}
}

func TestMCPHandlersAllowCustomCommandsStdio(t *testing.T) {
	h := newMCPUnitHarness(t, true)
	rec := h.call(domain.RoleAdmin, "POST", "/api/mcp/servers", map[string]any{
		"name":      "ElevenLabs Stdio",
		"preset":    "elevenlabs",
		"transport": "stdio",
		"apiKey":    "xi-stdio-secret-1234",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create stdio with AllowCustomCommands: %d %s", rec.Code, rec.Body)
	}
	var view MCPServerView
	_ = json.Unmarshal(rec.Body.Bytes(), &view)
	if view.Command != "uvx" || len(view.Args) != 1 || view.Args[0] != "elevenlabs-mcp" || !view.HasAPIKey {
		t.Fatalf("unexpected stdio view: %+v", view)
	}
}

// TestMCPServersIntegration exercises the full PostgreSQL + Vault + Settings +
// Auth stack when ZENITCAST_TEST_DATABASE_URL is configured.
func TestMCPServersIntegration(t *testing.T) {
	e := newEnv(t)
	e.srv.opts.AllowLocalhostMCP = true
	const secretKey = "xi-integration-secret-key-007"
	mcpSrv := mockMCPHTTPServer(t, "xi-api-key", secretKey)

	code, raw, _ := e.req("POST", "/api/mcp/servers", map[string]any{
		"name":     "ElevenLabs Cloud",
		"preset":   "elevenlabs",
		"endpoint": mcpSrv.URL,
		"apiKey":   secretKey,
	}, true)
	if code != http.StatusCreated {
		t.Fatalf("POST /api/mcp/servers: %d %s", code, raw)
	}
	if bytes.Contains(raw, []byte(secretKey)) {
		t.Fatalf("response leaked secret: %s", raw)
	}
	var created MCPServerView
	_ = json.Unmarshal(raw, &created)
	if !created.HasAPIKey || created.SecretHeader != "xi-api-key" {
		t.Fatalf("unexpected view: %+v", created)
	}

	// Verify Vault stored the key encrypted and decrypts it cleanly.
	gotKey, err := e.vault.MCPAPIKey(context.Background(), created.ID)
	if err != nil || gotKey != secretKey {
		t.Fatalf("vault MCPAPIKey: %q %v", gotKey, err)
	}

	// 1-click connection test.
	code, raw, _ = e.req("POST", "/api/mcp/servers/"+created.ID+"/test", nil, true)
	if code != http.StatusOK {
		t.Fatalf("test: %d %s", code, raw)
	}
	var probe mcpclient.ProbeResult
	_ = json.Unmarshal(raw, &probe)
	if !probe.OK || len(probe.Tools) != 2 {
		t.Fatalf("probe: %+v", probe)
	}

	// Delete cleans up both settings and vault.
	code, raw, _ = e.req("DELETE", "/api/mcp/servers/"+created.ID, nil, true)
	if code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", code, raw)
	}
	if gotKey, err := e.vault.MCPAPIKey(context.Background(), created.ID); err != nil || gotKey != "" {
		t.Fatalf("vault secret not deleted: %q %v", gotKey, err)
	}
}
