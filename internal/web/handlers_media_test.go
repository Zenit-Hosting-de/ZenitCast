package web

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/mcp"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media/provider"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

type fakeMediaService struct {
	caps      media.CapabilitiesResponse
	suggest   domain.MediaPromptSuggestion
	genRes    media.GenerateJobResult
	uploaded  *domain.MediaAsset
	assets    []domain.MediaAsset
	openAsset *domain.MediaAsset
	openBytes []byte
	voices    []domain.MediaVoice
	servers   []domain.MCPServerStatus
	probed    domain.MCPServerStatus
	err       error

	lastUploadKind domain.MediaKind
	lastUploadAlt  string
	lastPatch      media.AssetPatch
	deletedID      uuid.UUID
	probedID       string
}

type bytesReadSeekCloser struct {
	*bytes.Reader
}

func (b bytesReadSeekCloser) Close() error { return nil }

func (f *fakeMediaService) Capabilities(context.Context) media.CapabilitiesResponse { return f.caps }

func (f *fakeMediaService) SuggestPrompt(context.Context, uuid.UUID, media.PromptSuggestInput) (domain.MediaPromptSuggestion, error) {
	return f.suggest, f.err
}

func (f *fakeMediaService) Generate(context.Context, uuid.UUID, media.GenerateInput, string) (media.GenerateJobResult, error) {
	return f.genRes, f.err
}

func (f *fakeMediaService) Upload(_ context.Context, draftID uuid.UUID, data []byte, kind domain.MediaKind, altText, createdBy string) (*domain.MediaAsset, error) {
	if f.err != nil {
		return nil, f.err
	}
	f.lastUploadKind = kind
	f.lastUploadAlt = altText
	if f.uploaded != nil {
		return f.uploaded, nil
	}
	return &domain.MediaAsset{
		ID: uuid.New(), DraftID: draftID, Kind: kind, Status: domain.MediaStatusReady,
		Source: domain.MediaSourceUpload, AltText: altText, SizeBytes: int64(len(data)), CreatedBy: createdBy,
	}, nil
}

func (f *fakeMediaService) ListByDraft(context.Context, uuid.UUID) ([]domain.MediaAsset, error) {
	return f.assets, f.err
}

func (f *fakeMediaService) OpenAsset(context.Context, uuid.UUID) (*domain.MediaAsset, io.ReadSeekCloser, os.FileInfo, error) {
	if f.err != nil {
		return nil, nil, nil, f.err
	}
	if f.openAsset == nil {
		return nil, nil, nil, store.ErrNotFound
	}
	return f.openAsset, bytesReadSeekCloser{bytes.NewReader(f.openBytes)}, nil, nil
}

func (f *fakeMediaService) PatchAsset(_ context.Context, id uuid.UUID, patch media.AssetPatch) (*domain.MediaAsset, error) {
	if f.err != nil {
		return nil, f.err
	}
	f.lastPatch = patch
	alt := ""
	if patch.AltText != nil {
		alt = *patch.AltText
	}
	sel := false
	if patch.Selected != nil {
		sel = *patch.Selected
	}
	ord := 0
	if patch.SortOrder != nil {
		ord = *patch.SortOrder
	}
	return &domain.MediaAsset{ID: id, AltText: alt, Selected: sel, SortOrder: ord}, nil
}

func (f *fakeMediaService) DeleteAsset(_ context.Context, id uuid.UUID) error {
	if f.err != nil {
		return f.err
	}
	f.deletedID = id
	return nil
}

func (f *fakeMediaService) ListVoices(context.Context, string) ([]domain.MediaVoice, error) {
	return f.voices, f.err
}

func (f *fakeMediaService) ListMCPServers(context.Context) []domain.MCPServerStatus {
	return f.servers
}

func (f *fakeMediaService) ProbeMCPServer(_ context.Context, serverID string) (domain.MCPServerStatus, error) {
	f.probedID = serverID
	return f.probed, f.err
}

func newTestMediaServer(svc MediaService) *Server {
	s := &Server{
		opts: Options{
			Media:               svc,
			MaxBodyBytes:        DefaultMaxBodyBytes,
			MaxUploadBytes:      DefaultMaxUploadBytes,
			MaxMediaUploadBytes: 1 << 20,
			Now:                 time.Now,
		},
		log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		mux: http.NewServeMux(),
	}
	s.routes()
	return s
}

func reqWithRole(method, path string, body io.Reader, role domain.Role) *http.Request {
	r := httptest.NewRequest(method, path, body)
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	if role != "" {
		r = r.WithContext(auth.WithPrincipal(r.Context(), &auth.Principal{
			User: domain.User{ID: uuid.New(), Username: strings.ToLower(string(role)), Role: role},
		}))
	}
	return r
}

func TestMediaUnavailableReturns503(t *testing.T) {
	s := newTestMediaServer(nil)
	for _, tc := range []struct{ method, path string }{
		{"GET", "/api/media/capabilities"},
		{"GET", "/api/mcp/servers"},
		{"POST", "/api/drafts/" + uuid.New().String() + "/media/generate"},
		{"PUT", "/api/media/providers/openai/key"},
		{"PUT", "/api/mcp/servers/fal/secret"},
	} {
		rec := httptest.NewRecorder()
		s.mux.ServeHTTP(rec, reqWithRole(tc.method, tc.path, strings.NewReader(`{}`), domain.RoleAdmin))
		if rec.Code != http.StatusServiceUnavailable {
			t.Errorf("%s %s = %d, want 503", tc.method, tc.path, rec.Code)
		}
	}
}

func TestMediaRBAC(t *testing.T) {
	fake := &fakeMediaService{
		caps:    media.CapabilitiesResponse{FFmpegAvailable: true},
		servers: []domain.MCPServerStatus{{ID: "fal", Name: "Fal"}},
	}
	s := newTestMediaServer(fake)
	id := uuid.New().String()

	// Unauthenticated blocked.
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("GET", "/api/media/capabilities", nil, ""))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth caps = %d, want 401", rec.Code)
	}

	// Reviewer can read capabilities, list media, list MCP servers, but cannot edit or admin.
	for _, path := range []string{"/api/media/capabilities", "/api/drafts/" + id + "/media", "/api/mcp/servers"} {
		rec := httptest.NewRecorder()
		s.mux.ServeHTTP(rec, reqWithRole("GET", path, nil, domain.RoleReviewer))
		if rec.Code != http.StatusOK {
			t.Errorf("reviewer GET %s = %d, want 200", path, rec.Code)
		}
	}
	for _, tc := range []struct {
		method, path string
		role         domain.Role
	}{
		{"POST", "/api/drafts/" + id + "/media/generate", domain.RoleReviewer},
		{"PATCH", "/api/media/" + id, domain.RoleReviewer},
		{"DELETE", "/api/media/" + id, domain.RoleReviewer},
		{"PUT", "/api/media/providers/openai/key", domain.RoleEditor},
		{"DELETE", "/api/media/providers/openai/key", domain.RoleEditor},
		{"POST", "/api/mcp/servers/fal/probe", domain.RoleEditor},
		{"PUT", "/api/mcp/servers/fal/secret", domain.RoleEditor},
		{"DELETE", "/api/mcp/servers/fal/secret", domain.RoleEditor},
	} {
		rec := httptest.NewRecorder()
		s.mux.ServeHTTP(rec, reqWithRole(tc.method, tc.path, strings.NewReader(`{}`), tc.role))
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s %s %s = %d, want 403", tc.role, tc.method, tc.path, rec.Code)
		}
	}
}

func TestMediaRangeStreaming(t *testing.T) {
	id := uuid.New()
	data := []byte("0123456789abcdef")
	fake := &fakeMediaService{
		openAsset: &domain.MediaAsset{ID: id, MIMEType: "video/mp4", UpdatedAt: time.Now()},
		openBytes: data,
	}
	s := newTestMediaServer(fake)

	r := reqWithRole("GET", "/api/media/"+id.String(), nil, domain.RoleReviewer)
	r.Header.Set("Range", "bytes=2-5")
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, r)
	if rec.Code != http.StatusPartialContent {
		t.Fatalf("range status = %d, want 206", rec.Code)
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing nosniff header")
	}
	if rec.Header().Get("Content-Type") != "video/mp4" {
		t.Fatalf("Content-Type = %q", rec.Header().Get("Content-Type"))
	}
	if got := rec.Body.String(); got != "2345" {
		t.Fatalf("body = %q, want 2345", got)
	}
}

func TestMediaUploadAndGenerate(t *testing.T) {
	fake := &fakeMediaService{
		genRes: media.GenerateJobResult{
			Asset: domain.MediaAsset{ID: uuid.New(), Kind: domain.MediaKindImage, Status: domain.MediaStatusQueued},
			JobID: "job-1",
		},
		suggest: domain.MediaPromptSuggestion{Prompt: "Clean graphic", AltText: "Graphic"},
	}
	s := newTestMediaServer(fake)
	draftID := uuid.New().String()

	// Suggest prompt.
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("POST", "/api/drafts/"+draftID+"/media/prompt", strings.NewReader(`{"kind":"image"}`), domain.RoleEditor))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"Clean graphic"`) {
		t.Fatalf("prompt = %d %s", rec.Code, rec.Body.String())
	}

	// Generate returns 202 Accepted.
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("POST", "/api/drafts/"+draftID+"/media/generate", strings.NewReader(`{"kind":"image","prompt":"A cat"}`), domain.RoleEditor))
	if rec.Code != http.StatusAccepted || !strings.Contains(rec.Body.String(), `"jobId":"job-1"`) {
		t.Fatalf("generate = %d %s", rec.Code, rec.Body.String())
	}

	// Multipart upload auto-detects PNG from magic bytes.
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("altText", "Logo")
	fw, _ := mw.CreateFormFile("file", "logo.png")
	_, _ = fw.Write([]byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0, 0, 0, 0})
	_ = mw.Close()

	r := reqWithRole("POST", "/api/drafts/"+draftID+"/media/upload", &buf, domain.RoleEditor)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, r)
	if rec.Code != http.StatusCreated {
		t.Fatalf("upload = %d %s", rec.Code, rec.Body.String())
	}
	if fake.lastUploadKind != domain.MediaKindImage || fake.lastUploadAlt != "Logo" {
		t.Fatalf("upload parsed kind=%q alt=%q", fake.lastUploadKind, fake.lastUploadAlt)
	}

	// Patch & delete.
	assetID := uuid.New()
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("PATCH", "/api/media/"+assetID.String(), strings.NewReader(`{"altText":"New","selected":true,"sortOrder":2}`), domain.RoleEditor))
	if rec.Code != http.StatusOK || fake.lastPatch.AltText == nil || *fake.lastPatch.AltText != "New" {
		t.Fatalf("patch = %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("DELETE", "/api/media/"+assetID.String(), nil, domain.RoleEditor))
	if rec.Code != http.StatusNoContent || fake.deletedID != assetID {
		t.Fatalf("delete = %d id=%v", rec.Code, fake.deletedID)
	}
}

func TestMediaErrorMapping(t *testing.T) {
	s := newTestMediaServer(&fakeMediaService{})
	for _, tc := range []struct {
		err  error
		want int
	}{
		{store.ErrNotFound, http.StatusNotFound},
		{media.ErrInvalidMedia, http.StatusBadRequest},
		{media.ErrUnsupportedMIME, http.StatusUnprocessableEntity},
		{media.ErrTooLarge, http.StatusRequestEntityTooLarge},
		{mcp.ErrToolNotAllowed, http.StatusForbidden},
		{mcp.ErrServerNotFound, http.StatusNotFound},
		{provider.ErrNotConfigured, http.StatusUnprocessableEntity},
		{provider.ErrRateLimited, http.StatusTooManyRequests},
	} {
		rec := httptest.NewRecorder()
		s.mediaFail(rec, httptest.NewRequest("GET", "/", nil), tc.err)
		if rec.Code != tc.want {
			t.Errorf("mediaFail(%v) = %d, want %d", tc.err, rec.Code, tc.want)
		}
	}
}

func TestMediaAndMCPProbeResponseAndValidation(t *testing.T) {
	fake := &fakeMediaService{
		probed: domain.MCPServerStatus{ID: "fal", Healthy: true, Tools: []domain.MCPToolInfo{{Name: "gen_img", Kind: domain.MediaKindImage, Allowed: true}}},
		voices: []domain.MediaVoice{{ID: "v1", Name: "Alice"}},
	}
	s := newTestMediaServer(fake)

	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("GET", "/api/media/providers/elevenlabs/voices", nil, domain.RoleReviewer))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"Alice"`) {
		t.Fatalf("voices = %d %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("POST", "/api/mcp/servers/fal/probe", nil, domain.RoleAdmin))
	if rec.Code != http.StatusOK || fake.probedID != "fal" || !strings.Contains(rec.Body.String(), `"healthy":true`) {
		t.Fatalf("probe = %d %s", rec.Code, rec.Body.String())
	}

	// Secret validation rejects empty/newline payloads without echoing anything.
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("PUT", "/api/media/providers/openai/key", strings.NewReader(`{"apiKey":"bad\nsecret-xyz"}`), domain.RoleAdmin))
	if rec.Code != http.StatusUnprocessableEntity || strings.Contains(rec.Body.String(), "secret-xyz") {
		t.Fatalf("bad key = %d %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("PUT", "/api/mcp/servers/fal/secret", strings.NewReader(`{}`), domain.RoleAdmin))
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("empty mcp secret = %d %s", rec.Code, rec.Body.String())
	}
}

func TestIsMediaUploadPath(t *testing.T) {
	if !isMediaUploadPath("POST", "/api/drafts/abc-123/media/upload") {
		t.Fatal("expected upload path match")
	}
	for _, tc := range []struct{ m, p string }{
		{"GET", "/api/drafts/abc/media/upload"},
		{"POST", "/api/drafts/a/b/media/upload"},
		{"POST", "/api/drafts//media/upload"},
		{"POST", "/api/drafts/abc/media/generate"},
	} {
		if isMediaUploadPath(tc.m, tc.p) {
			t.Errorf("unexpected match for %s %s", tc.m, tc.p)
		}
	}
}

func TestMediaHandlerJSONShapeNoStorageKey(t *testing.T) {
	b, _ := json.Marshal(domain.MediaAsset{ID: uuid.New(), StorageKey: "super-secret-path.png"})
	if strings.Contains(string(b), "super-secret-path") || strings.Contains(string(b), "storageKey") {
		t.Fatalf("storageKey leaked: %s", b)
	}
}
