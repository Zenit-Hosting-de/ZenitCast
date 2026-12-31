package web

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/crypto"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/mcp"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media/provider"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

type fakeMediaService struct {
	caps        media.CapabilitiesResponse
	suggest     domain.MediaPromptSuggestion
	genRes      media.GenerateJobResult
	uploaded    *domain.MediaAsset
	assets      []domain.MediaAsset
	openAsset   *domain.MediaAsset
	openBytes   []byte
	openInfo    os.FileInfo
	voices      []domain.MediaVoice
	accountInfo domain.MediaProviderAccountInfo
	servers     []domain.MCPServerStatus
	probed      domain.MCPServerStatus
	logs        []domain.MediaActivityEntry
	subCh       chan domain.MediaActivityEntry
	subNil      bool
	unsubFn     func()
	testRes     domain.MediaProviderTestResult
	err         error

	lastUploadKind     domain.MediaKind
	lastUploadAlt      string
	lastGenInput       media.GenerateInput
	lastPatch          media.AssetPatch
	deletedID          uuid.UUID
	probedID           string
	lastLogsLimit      int
	lastLogsDraftID    *uuid.UUID
	lastLogsStatus     domain.MediaStatus
	lastLogsKind       domain.MediaKind
	lastTestProviderID string
	lastTestHasDeadl   bool
	uploadStarted      chan struct{}
	uploadRelease      chan struct{}
	mu                 sync.Mutex
}

type bytesReadSeekCloser struct {
	*bytes.Reader
}

func (b bytesReadSeekCloser) Close() error { return nil }

func (f *fakeMediaService) Capabilities(context.Context) media.CapabilitiesResponse { return f.caps }

func (f *fakeMediaService) SuggestPrompt(context.Context, uuid.UUID, media.PromptSuggestInput) (domain.MediaPromptSuggestion, error) {
	return f.suggest, f.err
}

func (f *fakeMediaService) Generate(_ context.Context, _ uuid.UUID, in media.GenerateInput, _ string) (media.GenerateJobResult, error) {
	f.lastGenInput = in
	return f.genRes, f.err
}

func (f *fakeMediaService) Upload(ctx context.Context, draftID uuid.UUID, data []byte, kind domain.MediaKind, altText, createdBy string) (*domain.MediaAsset, error) {
	if f.uploadStarted != nil {
		select {
		case f.uploadStarted <- struct{}{}:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if f.uploadRelease != nil {
		select {
		case <-f.uploadRelease:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if f.err != nil {
		return nil, f.err
	}
	f.mu.Lock()
	f.lastUploadKind = kind
	f.lastUploadAlt = altText
	f.mu.Unlock()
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
	return f.openAsset, bytesReadSeekCloser{bytes.NewReader(f.openBytes)}, f.openInfo, nil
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

func (f *fakeMediaService) ProviderAccountInfo(_ context.Context, providerID string) (domain.MediaProviderAccountInfo, error) {
	if f.err != nil {
		return domain.MediaProviderAccountInfo{Provider: providerID}, f.err
	}
	res := f.accountInfo
	if res.Provider == "" {
		res.Provider = providerID
	}
	return res, nil
}

func (f *fakeMediaService) ListMCPServers(context.Context) []domain.MCPServerStatus {
	return f.servers
}

func (f *fakeMediaService) ProbeMCPServer(_ context.Context, serverID string) (domain.MCPServerStatus, error) {
	f.probedID = serverID
	return f.probed, f.err
}

func (f *fakeMediaService) RecentLogs(limit int) []domain.MediaActivityEntry {
	f.lastLogsLimit = limit
	return f.logs
}

func (f *fakeMediaService) RecentLogsFiltered(draftID *uuid.UUID, status domain.MediaStatus, kind domain.MediaKind, limit int) []domain.MediaActivityEntry {
	f.lastLogsDraftID = draftID
	f.lastLogsStatus = status
	f.lastLogsKind = kind
	f.lastLogsLimit = limit
	return f.logs
}

func (f *fakeMediaService) SubscribeLogs(context.Context) (<-chan domain.MediaActivityEntry, func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.subNil {
		return nil, nil
	}
	ch := f.subCh
	if ch == nil {
		ch = make(chan domain.MediaActivityEntry, 4)
		f.subCh = ch
	}
	unsub := f.unsubFn
	if unsub == nil {
		unsub = func() {}
	}
	return ch, unsub
}

func (f *fakeMediaService) TestProvider(ctx context.Context, providerID string) domain.MediaProviderTestResult {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastTestProviderID = providerID
	_, f.lastTestHasDeadl = ctx.Deadline()
	return f.testRes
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
		{"GET", "/api/media/logs/stream"},
		{"GET", "/api/mcp/servers"},
		{"POST", "/api/drafts/" + uuid.New().String() + "/media/generate"},
		{"PUT", "/api/media/providers/openai/key"},
		{"POST", "/api/media/providers/openai/test"},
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
	sha := "deadbeef0123456789"
	fake := &fakeMediaService{
		openAsset: &domain.MediaAsset{ID: id, MIMEType: "video/mp4", SHA256: sha, UpdatedAt: time.Now()},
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
	if got := rec.Header().Get("Content-Security-Policy"); got != "default-src 'none'; sandbox" {
		t.Fatalf("Content-Security-Policy = %q", got)
	}
	if got := rec.Header().Get("Cache-Control"); got != "private, no-cache" {
		t.Fatalf("Cache-Control = %q", got)
	}
	if got := rec.Header().Get("ETag"); got != `"`+sha+`"` {
		t.Fatalf("ETag = %q, want %q", got, `"`+sha+`"`)
	}
	if rec.Header().Get("Content-Type") != "video/mp4" {
		t.Fatalf("Content-Type = %q", rec.Header().Get("Content-Type"))
	}
	if got := rec.Body.String(); got != "2345" {
		t.Fatalf("body = %q, want 2345", got)
	}

	// Matching If-None-Match returns 304 Not Modified.
	cond := reqWithRole("GET", "/api/media/"+id.String(), nil, domain.RoleReviewer)
	cond.Header.Set("If-None-Match", `"`+sha+`"`)
	rec304 := httptest.NewRecorder()
	s.mux.ServeHTTP(rec304, cond)
	if rec304.Code != http.StatusNotModified {
		t.Fatalf("If-None-Match status = %d, want 304", rec304.Code)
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

func TestServeMediaMissingFileReturns404(t *testing.T) {
	id := uuid.New()
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"direct", os.ErrNotExist},
		{"wrapped", fmt.Errorf("media: open %q: %w", "missing.png", os.ErrNotExist)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeMediaService{err: tc.err}
			s := newTestMediaServer(fake)
			rec := httptest.NewRecorder()
			s.mux.ServeHTTP(rec, reqWithRole("GET", "/api/media/"+id.String(), nil, domain.RoleReviewer))
			if rec.Code != http.StatusNotFound {
				t.Fatalf("status = %d %s, want 404", rec.Code, rec.Body.String())
			}
			var body struct {
				Error struct {
					Code    string `json:"code"`
					Message string `json:"message"`
				} `json:"error"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode error body: %v (%s)", err, rec.Body.String())
			}
			if body.Error.Code != "not_found" {
				t.Fatalf("error code = %q, want not_found", body.Error.Code)
			}
			if body.Error.Message != "Die Mediendatei ist nicht mehr verfügbar." {
				t.Fatalf("error message = %q, want %q", body.Error.Message, "Die Mediendatei ist nicht mehr verfügbar.")
			}
		})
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
		{media.ErrFFmpegUnavailable, http.StatusUnprocessableEntity},
	} {
		rec := httptest.NewRecorder()
		s.mediaFail(rec, httptest.NewRequest("GET", "/", nil), tc.err)
		if rec.Code != tc.want {
			t.Errorf("mediaFail(%v) = %d, want %d", tc.err, rec.Code, tc.want)
		}
		if tc.err == media.ErrFFmpegUnavailable && !strings.Contains(rec.Body.String(), `"ffmpeg_unavailable"`) {
			t.Errorf("expected ffmpeg_unavailable code, got %s", rec.Body.String())
		}
	}
}

func TestMediaAndMCPProbeResponseAndValidation(t *testing.T) {
	fake := &fakeMediaService{
		probed:      domain.MCPServerStatus{ID: "fal", Healthy: true, Tools: []domain.MCPToolInfo{{Name: "gen_img", Kind: domain.MediaKindImage, Allowed: true}}},
		voices:      []domain.MediaVoice{{ID: "v1", Name: "Alice"}},
		accountInfo: domain.MediaProviderAccountInfo{Provider: "elevenlabs", Connected: true, Tier: "creator", Status: "active", CharacterCount: 1600, CharacterLimit: 100000, RemainingChars: 98400, VoiceLimit: 30},
	}
	s := newTestMediaServer(fake)

	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("GET", "/api/media/providers/elevenlabs/voices", nil, domain.RoleReviewer))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"Alice"`) {
		t.Fatalf("voices = %d %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("GET", "/api/media/providers/elevenlabs/account", nil, domain.RoleReviewer))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"creator"`) || !strings.Contains(rec.Body.String(), `"remainingChars":98400`) {
		t.Fatalf("account = %d %s", rec.Code, rec.Body.String())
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
	for _, badKey := range []string{"PATH", "LD_PRELOAD", "DYLD_INSERT_LIBRARIES", "PYTHONPATH", "NODE_OPTIONS", "BASH_ENV", "HOME", "path"} {
		body := `{"env":{"` + badKey + `":"evil"}}`
		rec = httptest.NewRecorder()
		s.mux.ServeHTTP(rec, reqWithRole("PUT", "/api/mcp/servers/fal/secret", strings.NewReader(body), domain.RoleAdmin))
		if rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("disallowed MCP env key %q = %d %s, want 422", badKey, rec.Code, rec.Body.String())
		}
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

func TestMediaMuxOnlyEmptyPrompt(t *testing.T) {
	videoID := uuid.New()
	audioID := uuid.New()
	fake := &fakeMediaService{
		genRes: media.GenerateJobResult{
			Asset: domain.MediaAsset{ID: uuid.New(), Kind: domain.MediaKindVideo, Status: domain.MediaStatusQueued},
			JobID: "mux-job-1",
		},
	}
	s := newTestMediaServer(fake)
	draftID := uuid.New().String()
	body := `{"kind":"video","prompt":"","muxWithVideo":true,"sourceAssetId":"` + videoID.String() + `","attachAudioAssetId":"` + audioID.String() + `"}`
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("POST", "/api/drafts/"+draftID+"/media/generate", strings.NewReader(body), domain.RoleEditor))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("mux-only generate = %d %s, want 202", rec.Code, rec.Body.String())
	}
	if !fake.lastGenInput.MuxWithVideo || fake.lastGenInput.Prompt != "" {
		t.Fatalf("unexpected forwarded input: %+v", fake.lastGenInput)
	}
	if fake.lastGenInput.SourceAssetID == nil || *fake.lastGenInput.SourceAssetID != videoID {
		t.Fatalf("sourceAssetId = %v, want %v", fake.lastGenInput.SourceAssetID, videoID)
	}
	if fake.lastGenInput.AttachAudioAssetID == nil || *fake.lastGenInput.AttachAudioAssetID != audioID {
		t.Fatalf("attachAudioAssetId = %v, want %v", fake.lastGenInput.AttachAudioAssetID, audioID)
	}
}

func TestMediaRateLimiting(t *testing.T) {
	fake := &fakeMediaService{
		genRes: media.GenerateJobResult{
			Asset: domain.MediaAsset{ID: uuid.New(), Kind: domain.MediaKindImage, Status: domain.MediaStatusQueued},
			JobID: "job-rl",
		},
		probed: domain.MCPServerStatus{ID: "fal", Healthy: true},
	}
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	s := newTestMediaServer(fake)
	s.opts.Now = func() time.Time { return now }

	draftID := uuid.New().String()
	// Generate burst = 6 for one actor.
	for i := 0; i < mediaGenBurst; i++ {
		rec := httptest.NewRecorder()
		s.mux.ServeHTTP(rec, reqWithRole("POST", "/api/drafts/"+draftID+"/media/generate", strings.NewReader(`{"kind":"image","prompt":"ok"}`), domain.RoleEditor))
		if rec.Code != http.StatusAccepted {
			t.Fatalf("gen req %d = %d, want 202", i, rec.Code)
		}
	}
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("POST", "/api/drafts/"+draftID+"/media/generate", strings.NewReader(`{"kind":"image","prompt":"ok"}`), domain.RoleEditor))
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("gen burst+1 = %d, want 429", rec.Code)
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Fatalf("missing Retry-After header on 429")
	}
	if !strings.Contains(rec.Body.String(), `"rate_limited"`) {
		t.Fatalf("expected rate_limited code, got %s", rec.Body.String())
	}

	// Probe burst = 3 for one actor.
	for i := 0; i < mcpProbeBurst; i++ {
		pRec := httptest.NewRecorder()
		s.mux.ServeHTTP(pRec, reqWithRole("POST", "/api/mcp/servers/fal/probe", nil, domain.RoleAdmin))
		if pRec.Code != http.StatusOK {
			t.Fatalf("probe req %d = %d, want 200", i, pRec.Code)
		}
	}
	pRec := httptest.NewRecorder()
	s.mux.ServeHTTP(pRec, reqWithRole("POST", "/api/mcp/servers/fal/probe", nil, domain.RoleAdmin))
	if pRec.Code != http.StatusTooManyRequests {
		t.Fatalf("probe burst+1 = %d, want 429", pRec.Code)
	}
	if pRec.Header().Get("Retry-After") == "" {
		t.Fatalf("missing Retry-After header on probe 429")
	}

	// Different actor still has its own bucket.
	rOther := reqWithRole("POST", "/api/drafts/"+draftID+"/media/generate", strings.NewReader(`{"kind":"image","prompt":"ok"}`), domain.RoleAdmin)
	otherRec := httptest.NewRecorder()
	s.mux.ServeHTTP(otherRec, rOther)
	if otherRec.Code != http.StatusAccepted {
		t.Fatalf("other actor gen = %d, want 202", otherRec.Code)
	}

	// DisableMediaRateLimit bypasses both limiters.
	sNoLimit := newTestMediaServer(fake)
	sNoLimit.opts.DisableMediaRateLimit = true
	for i := 0; i < mediaGenBurst+3; i++ {
		bypass := httptest.NewRecorder()
		sNoLimit.mux.ServeHTTP(bypass, reqWithRole("POST", "/api/drafts/"+draftID+"/media/generate", strings.NewReader(`{"kind":"image","prompt":"ok"}`), domain.RoleEditor))
		if bypass.Code != http.StatusAccepted {
			t.Fatalf("disabled limit gen %d = %d, want 202", i, bypass.Code)
		}
	}
	for i := 0; i < mcpProbeBurst+3; i++ {
		bypass := httptest.NewRecorder()
		sNoLimit.mux.ServeHTTP(bypass, reqWithRole("POST", "/api/mcp/servers/fal/probe", nil, domain.RoleAdmin))
		if bypass.Code != http.StatusOK {
			t.Fatalf("disabled limit probe %d = %d, want 200", i, bypass.Code)
		}
	}
}

func TestMediaLogsEndpoint(t *testing.T) {
	assetID := uuid.New()
	draftID := uuid.New()
	fake := &fakeMediaService{
		logs: []domain.MediaActivityEntry{
			{
				AssetID:  assetID,
				DraftID:  draftID,
				Kind:     domain.MediaKindImage,
				Status:   domain.MediaStatusGenerating,
				Source:   domain.MediaSourceAI,
				Stage:    "generating",
				Provider: "gemini",
				Model:    "gemini-nano-banana-3",
				Events: []domain.MediaProgressEvent{
					{Stage: "queued", Level: "info", Message: "Eingereiht"},
					{Stage: "generating", Level: "info", Message: "Anfrage gesendet"},
				},
			},
		},
	}
	s := newTestMediaServer(fake)

	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("GET", "/api/media/logs", nil, ""))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth logs = %d, want 401", rec.Code)
	}

	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("GET", "/api/media/logs?limit=15", nil, domain.RoleReviewer))
	if rec.Code != http.StatusOK {
		t.Fatalf("reviewer logs = %d %s, want 200", rec.Code, rec.Body.String())
	}
	if fake.lastLogsLimit != 15 {
		t.Fatalf("limit = %d, want 15", fake.lastLogsLimit)
	}
	var payload struct {
		Items []domain.MediaActivityEntry `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Items) != 1 || payload.Items[0].AssetID != assetID || len(payload.Items[0].Events) != 2 {
		t.Fatalf("unexpected logs payload: %+v", payload)
	}

	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("GET", "/api/media/logs?limit=999", nil, domain.RoleAdmin))
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid limit = %d, want 422", rec.Code)
	}

	// Filtered query parameters are forwarded accurately.
	rec = httptest.NewRecorder()
	url := "/api/media/logs?draftId=" + draftID.String() + "&status=generating&kind=image&limit=10"
	s.mux.ServeHTTP(rec, reqWithRole("GET", url, nil, domain.RoleEditor))
	if rec.Code != http.StatusOK {
		t.Fatalf("filtered logs = %d %s, want 200", rec.Code, rec.Body.String())
	}
	if fake.lastLogsDraftID == nil || *fake.lastLogsDraftID != draftID {
		t.Fatalf("draftId = %v, want %v", fake.lastLogsDraftID, draftID)
	}
	if fake.lastLogsStatus != domain.MediaStatusGenerating || fake.lastLogsKind != domain.MediaKindImage || fake.lastLogsLimit != 10 {
		t.Fatalf("filters = (%q, %q, %d), want (generating, image, 10)", fake.lastLogsStatus, fake.lastLogsKind, fake.lastLogsLimit)
	}

	// Invalid filters return 422.
	for _, bad := range []string{
		"/api/media/logs?draftId=not-a-uuid",
		"/api/media/logs?status=unknown",
		"/api/media/logs?kind=pdf",
		"/api/media/logs?limit=0",
		"/api/media/logs?limit=abc",
	} {
		rec = httptest.NewRecorder()
		s.mux.ServeHTTP(rec, reqWithRole("GET", bad, nil, domain.RoleReviewer))
		if rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("GET %s = %d, want 422", bad, rec.Code)
		}
	}
}

type nonFlushResponseWriter struct {
	header http.Header
	code   int
	body   bytes.Buffer
}

func (n *nonFlushResponseWriter) Header() http.Header         { return n.header }
func (n *nonFlushResponseWriter) Write(b []byte) (int, error) { return n.body.Write(b) }
func (n *nonFlushResponseWriter) WriteHeader(code int)        { n.code = code }

func TestMediaLogsStreamSSE(t *testing.T) {
	// Unauthenticated blocked.
	fake := &fakeMediaService{}
	s := newTestMediaServer(fake)
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("GET", "/api/media/logs/stream", nil, ""))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth stream = %d, want 401", rec.Code)
	}

	// Non-Flusher writer returns 501.
	nfw := &nonFlushResponseWriter{header: make(http.Header)}
	s.mux.ServeHTTP(nfw, reqWithRole("GET", "/api/media/logs/stream", nil, domain.RoleReviewer))
	if nfw.code != http.StatusNotImplemented {
		t.Fatalf("non-flusher stream = %d, want 501", nfw.code)
	}

	// Subscriber cap returning nil returns 503 too_many_subscribers.
	capped := &fakeMediaService{subNil: true}
	sCapped := newTestMediaServer(capped)
	rec = httptest.NewRecorder()
	sCapped.mux.ServeHTTP(rec, reqWithRole("GET", "/api/media/logs/stream", nil, domain.RoleReviewer))
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), `"too_many_subscribers"`) {
		t.Fatalf("capped stream = %d %s, want 503 too_many_subscribers", rec.Code, rec.Body.String())
	}

	// Real streaming via httptest.Server: receives connected comment + media_log event, stops cleanly on cancel.
	ch := make(chan domain.MediaActivityEntry, 2)
	unsubbed := make(chan struct{})
	var unsubOnce sync.Once
	streamFake := &fakeMediaService{
		subCh: ch,
		unsubFn: func() {
			unsubOnce.Do(func() { close(unsubbed) })
		},
	}
	sStream := newTestMediaServer(streamFake)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r = r.WithContext(auth.WithPrincipal(r.Context(), &auth.Principal{
			User: domain.User{ID: uuid.New(), Username: "reviewer", Role: domain.RoleReviewer},
		}))
		sStream.mux.ServeHTTP(w, r)
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/api/media/logs/stream", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("stream status = %d, want 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream; charset=utf-8" {
		t.Fatalf("Content-Type = %q, want text/event-stream; charset=utf-8", ct)
	}
	if cc := resp.Header.Get("Cache-Control"); cc != "no-cache" {
		t.Fatalf("Cache-Control = %q, want no-cache", cc)
	}
	if xa := resp.Header.Get("X-Accel-Buffering"); xa != "no" {
		t.Fatalf("X-Accel-Buffering = %q, want no", xa)
	}

	scanner := bufio.NewScanner(resp.Body)
	if !scanner.Scan() || scanner.Text() != ": connected" {
		t.Fatalf("expected ': connected', got %q (err=%v)", scanner.Text(), scanner.Err())
	}

	wantAssetID := uuid.New()
	wantDraftID := uuid.New()
	ch <- domain.MediaActivityEntry{
		AssetID:  wantAssetID,
		DraftID:  wantDraftID,
		Kind:     domain.MediaKindImage,
		Status:   domain.MediaStatusReady,
		Source:   domain.MediaSourceAI,
		Provider: "gemini",
	}

	var eventName, dataLine string
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "event: ") {
			eventName = strings.TrimPrefix(line, "event: ")
		} else if strings.HasPrefix(line, "data: ") {
			dataLine = strings.TrimPrefix(line, "data: ")
		} else if line == "" && eventName != "" {
			break
		}
	}
	if eventName != "media_log" {
		t.Fatalf("event = %q, want media_log", eventName)
	}
	var got domain.MediaActivityEntry
	if err := json.Unmarshal([]byte(dataLine), &got); err != nil {
		t.Fatalf("unmarshal data %q: %v", dataLine, err)
	}
	if got.AssetID != wantAssetID || got.DraftID != wantDraftID || got.Provider != "gemini" || got.Status != domain.MediaStatusReady {
		t.Fatalf("unexpected event payload: %+v", got)
	}

	// Cancel client context and verify subscriber cleanup runs.
	cancel()
	select {
	case <-unsubbed:
	case <-time.After(2 * time.Second):
		t.Fatal("expected unsub to be called after context cancel")
	}
}

func TestMediaProviderTestEndpoint(t *testing.T) {
	fake := &fakeMediaService{
		testRes: domain.MediaProviderTestResult{
			Provider:  "openai",
			OK:        true,
			AuthMode:  "api_key",
			LatencyMS: 42,
			Message:   "Verbindung erfolgreich",
			Models:    []string{"gpt-image-2.6-sunburst"},
		},
	}
	s := newTestMediaServer(fake)

	// Unauthenticated -> 401.
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("POST", "/api/media/providers/openai/test", nil, ""))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth test = %d, want 401", rec.Code)
	}

	// Editor -> 403 (admin only).
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("POST", "/api/media/providers/openai/test", nil, domain.RoleEditor))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("editor test = %d, want 403", rec.Code)
	}

	// Invalid provider IDs -> 422.
	for _, badID := range []string{"OpenAI", "bad!id", "foo.bar", strings.Repeat("a", 65)} {
		rec = httptest.NewRecorder()
		s.mux.ServeHTTP(rec, reqWithRole("POST", "/api/media/providers/"+badID+"/test", nil, domain.RoleAdmin))
		if rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("invalid id %q = %d, want 422", badID, rec.Code)
		}
	}

	// Admin -> 200 with full result payload and bounded context deadline.
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("POST", "/api/media/providers/openai_v2-beta/test", nil, domain.RoleAdmin))
	if rec.Code != http.StatusOK {
		t.Fatalf("admin test = %d %s, want 200", rec.Code, rec.Body.String())
	}
	if fake.lastTestProviderID != "openai_v2-beta" {
		t.Fatalf("providerID = %q, want openai_v2-beta", fake.lastTestProviderID)
	}
	if !fake.lastTestHasDeadl {
		t.Fatal("expected bounded timeout deadline on TestProvider context")
	}
	var got domain.MediaProviderTestResult
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Provider != "openai" || !got.OK || got.AuthMode != "api_key" || got.LatencyMS != 42 || got.Message != "Verbindung erfolgreich" || len(got.Models) != 1 || got.Models[0] != "gpt-image-2.6-sunburst" {
		t.Fatalf("unexpected test result: %+v", got)
	}
}

func TestMediaProviderTestRateLimited(t *testing.T) {
	fake := &fakeMediaService{
		testRes: domain.MediaProviderTestResult{Provider: "openai", OK: true},
	}
	s := newTestMediaServer(fake)
	s.opts.DisableMediaRateLimit = false
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	s.opts.Now = func() time.Time { return now }

	for i := range mediaProviderTestBurst {
		rec := httptest.NewRecorder()
		s.mux.ServeHTTP(rec, reqWithRole("POST", "/api/media/providers/openai/test", nil, domain.RoleAdmin))
		if rec.Code != http.StatusOK {
			t.Fatalf("burst call %d = %d %s, want 200", i+1, rec.Code, rec.Body.String())
		}
	}
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("POST", "/api/media/providers/openai/test", nil, domain.RoleAdmin))
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("rate-limited call = %d %s, want 429", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Fatal("expected Retry-After header on 429")
	}
}

func TestUploadMediaConcurrencyLimit(t *testing.T) {
	started := make(chan struct{}, mediaUploadMaxConcurrent)
	release := make(chan struct{})
	fake := &fakeMediaService{
		uploadStarted: started,
		uploadRelease: release,
	}
	s := newTestMediaServer(fake)
	draftID := uuid.NewString()

	makeReq := func() *http.Request {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		fw, err := mw.CreateFormFile("file", "test.png")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fw.Write([]byte("\x89PNG\r\n\x1a\nfake")); err != nil {
			t.Fatal(err)
		}
		if err := mw.Close(); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("POST", "/api/drafts/"+draftID+"/media/upload", &buf)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		return req.WithContext(auth.WithPrincipal(req.Context(), &auth.Principal{
			User: domain.User{ID: uuid.New(), Username: "admin", Role: domain.RoleAdmin},
		}))
	}

	var wg sync.WaitGroup
	codes := make([]int, mediaUploadMaxConcurrent)
	for i := range mediaUploadMaxConcurrent {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			rec := httptest.NewRecorder()
			s.mux.ServeHTTP(rec, makeReq())
			codes[idx] = rec.Code
		}(i)
	}
	for range mediaUploadMaxConcurrent {
		select {
		case <-started:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for uploads to fill semaphore")
		}
	}

	busyRec := httptest.NewRecorder()
	s.mux.ServeHTTP(busyRec, makeReq())
	if busyRec.Code != http.StatusTooManyRequests {
		t.Fatalf("5th concurrent upload = %d %s, want 429", busyRec.Code, busyRec.Body.String())
	}
	if busyRec.Header().Get("Retry-After") == "" {
		t.Fatal("expected Retry-After header on busy upload")
	}

	close(release)
	wg.Wait()
	for i, code := range codes {
		if code != http.StatusCreated {
			t.Fatalf("upload %d = %d, want 201", i, code)
		}
	}
}

func TestIsDisallowedMCPEnvKeyExpanded(t *testing.T) {
	disallowed := []string{
		"NODE_PATH", "ELECTRON_RUN_AS_NODE", "HTTP_PROXY", "HTTPS_PROXY",
		"ALL_PROXY", "NO_PROXY", "SSL_CERT_FILE", "SSL_CERT_DIR",
		"GIT_SSH_COMMAND", "GIT_EXEC_PATH", "SHELLOPTS", "PS4", "CDPATH",
		"NPM_CONFIG_REGISTRY", "npm_config_script_shell",
		"GIT_CONFIG_GLOBAL", "BASH_FUNC_foo%%",
	}
	for _, k := range disallowed {
		if !isDisallowedMCPEnvKey(k) {
			t.Errorf("isDisallowedMCPEnvKey(%q) = false, want true", k)
		}
	}
	for _, k := range []string{"API_KEY", "CUSTOM_TOKEN", "LOG_LEVEL"} {
		if isDisallowedMCPEnvKey(k) {
			t.Errorf("isDisallowedMCPEnvKey(%q) = true, want false", k)
		}
	}
}

func TestMediaProviderKeyRejectsAntigravity(t *testing.T) {
	s := newTestMediaServer(&fakeMediaService{})

	for _, tc := range []struct {
		method string
		body   io.Reader
	}{
		{http.MethodPut, strings.NewReader(`{"apiKey":"sk-should-be-rejected"}`)},
		{http.MethodDelete, nil},
	} {
		t.Run(tc.method, func(t *testing.T) {
			rec := httptest.NewRecorder()
			s.mux.ServeHTTP(rec, reqWithRole(tc.method, "/api/media/providers/antigravity/key", tc.body, domain.RoleAdmin))
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("%s antigravity key = %d %s, want 400", tc.method, rec.Code, rec.Body.String())
			}
			var body struct {
				Error struct {
					Code    string `json:"code"`
					Message string `json:"message"`
				} `json:"error"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode error body: %v (%s)", err, rec.Body.String())
			}
			if body.Error.Code != "invalid_provider" {
				t.Fatalf("error code = %q, want invalid_provider", body.Error.Code)
			}
			if !strings.Contains(body.Error.Message, "Antigravity (agy)") {
				t.Fatalf("unexpected error message: %q", body.Error.Message)
			}
		})
	}
}

type fakeFileInfo struct {
	name    string
	size    int64
	modTime time.Time
}

func (i fakeFileInfo) Name() string       { return i.name }
func (i fakeFileInfo) Size() int64        { return i.size }
func (i fakeFileInfo) Mode() os.FileMode  { return 0o640 }
func (i fakeFileInfo) ModTime() time.Time { return i.modTime }
func (i fakeFileInfo) IsDir() bool        { return false }
func (i fakeFileInfo) Sys() any           { return nil }

func TestServeMediaHEADRangeIfRangeAndModTimeFallback(t *testing.T) {
	id := uuid.New()
	data := []byte("0123456789abcdef")
	sha := "cafebabe0123456789"
	updatedAt := time.Date(2026, 12, 25, 10, 30, 0, 0, time.UTC)

	fake := &fakeMediaService{
		openAsset: &domain.MediaAsset{
			ID:        id,
			MIMEType:  " VIDEO/MP4; codecs=\"avc1.640028, mp4a.40.2\" ",
			SHA256:    sha,
			UpdatedAt: updatedAt,
		},
		openBytes: data,
		// Simulate S3 FileInfo without Last-Modified (zero ModTime) -> must fall back to asset.UpdatedAt.
		openInfo: fakeFileInfo{name: id.String() + ".mp4", size: int64(len(data))},
	}
	s := newTestMediaServer(fake)
	path := "/api/media/" + id.String()

	// 1. HEAD returns 200, Accept-Ranges: bytes, Content-Length, normalized MIME, Last-Modified from UpdatedAt, empty body.
	headRec := httptest.NewRecorder()
	s.mux.ServeHTTP(headRec, reqWithRole(http.MethodHead, path, nil, domain.RoleReviewer))
	if headRec.Code != http.StatusOK {
		t.Fatalf("HEAD status = %d, want 200", headRec.Code)
	}
	if got := headRec.Header().Get("Accept-Ranges"); got != "bytes" {
		t.Fatalf("HEAD Accept-Ranges = %q, want bytes", got)
	}
	if got := headRec.Header().Get("Content-Length"); got != "16" {
		t.Fatalf("HEAD Content-Length = %q, want 16", got)
	}
	if got := headRec.Header().Get("Content-Type"); got != "video/mp4" {
		t.Fatalf("HEAD Content-Type = %q, want video/mp4", got)
	}
	if got := headRec.Header().Get("ETag"); got != `"`+sha+`"` {
		t.Fatalf("HEAD ETag = %q, want %q", got, `"`+sha+`"`)
	}
	if got := headRec.Header().Get("Last-Modified"); got != updatedAt.UTC().Format(http.TimeFormat) {
		t.Fatalf("HEAD Last-Modified = %q, want %q (UpdatedAt fallback)", got, updatedAt.UTC().Format(http.TimeFormat))
	}
	if headRec.Body.Len() != 0 {
		t.Fatalf("HEAD body len = %d, want 0", headRec.Body.Len())
	}

	// 2. Safari/iOS initial probe Range: bytes=0-1 -> 206 Partial Content + Content-Range.
	probeReq := reqWithRole(http.MethodGet, path, nil, domain.RoleReviewer)
	probeReq.Header.Set("Range", "bytes=0-1")
	probeRec := httptest.NewRecorder()
	s.mux.ServeHTTP(probeRec, probeReq)
	if probeRec.Code != http.StatusPartialContent {
		t.Fatalf("Range bytes=0-1 status = %d, want 206", probeRec.Code)
	}
	if got := probeRec.Header().Get("Content-Range"); got != "bytes 0-1/16" {
		t.Fatalf("Content-Range = %q, want bytes 0-1/16", got)
	}
	if got := probeRec.Header().Get("Accept-Ranges"); got != "bytes" {
		t.Fatalf("Accept-Ranges = %q, want bytes", got)
	}
	if got := probeRec.Body.String(); got != "01" {
		t.Fatalf("Range bytes=0-1 body = %q, want 01", got)
	}

	// 3. If-Range matching ETag -> 206 Partial Content.
	ifRangeMatch := reqWithRole(http.MethodGet, path, nil, domain.RoleReviewer)
	ifRangeMatch.Header.Set("Range", "bytes=4-7")
	ifRangeMatch.Header.Set("If-Range", `"`+sha+`"`)
	matchRec := httptest.NewRecorder()
	s.mux.ServeHTTP(matchRec, ifRangeMatch)
	if matchRec.Code != http.StatusPartialContent {
		t.Fatalf("If-Range match status = %d, want 206", matchRec.Code)
	}
	if got := matchRec.Body.String(); got != "4567" {
		t.Fatalf("If-Range match body = %q, want 4567", got)
	}

	// 4. If-Range mismatched ETag -> 200 OK with full content.
	ifRangeMiss := reqWithRole(http.MethodGet, path, nil, domain.RoleReviewer)
	ifRangeMiss.Header.Set("Range", "bytes=4-7")
	ifRangeMiss.Header.Set("If-Range", `"different-etag"`)
	missRec := httptest.NewRecorder()
	s.mux.ServeHTTP(missRec, ifRangeMiss)
	if missRec.Code != http.StatusOK {
		t.Fatalf("If-Range mismatch status = %d, want 200", missRec.Code)
	}
	if got := missRec.Body.String(); got != string(data) {
		t.Fatalf("If-Range mismatch body = %q, want full %q", got, string(data))
	}

	// 5. Invalid/unsatisfiable Range -> 416 Range Not Satisfiable.
	badRange := reqWithRole(http.MethodGet, path, nil, domain.RoleReviewer)
	badRange.Header.Set("Range", "bytes=999-1000")
	badRec := httptest.NewRecorder()
	s.mux.ServeHTTP(badRec, badRange)
	if badRec.Code != http.StatusRequestedRangeNotSatisfiable {
		t.Fatalf("unsatisfiable Range status = %d, want 416", badRec.Code)
	}
	if got := badRec.Header().Get("Content-Range"); got != "bytes */16" {
		t.Fatalf("416 Content-Range = %q, want bytes */16", got)
	}

	// 6. If-None-Match matching ETag -> 304 Not Modified with empty body.
	condReq := reqWithRole(http.MethodGet, path, nil, domain.RoleReviewer)
	condReq.Header.Set("If-None-Match", `"`+sha+`"`)
	condRec := httptest.NewRecorder()
	s.mux.ServeHTTP(condRec, condReq)
	if condRec.Code != http.StatusNotModified {
		t.Fatalf("If-None-Match status = %d, want 304", condRec.Code)
	}
	if condRec.Body.Len() != 0 {
		t.Fatalf("304 body len = %d, want 0", condRec.Body.Len())
	}

	// 7. Non-zero FileInfo ModTime takes precedence over asset.UpdatedAt.
	fileMod := time.Date(2026, 12, 29, 14, 0, 0, 0, time.UTC)
	fake.openInfo = fakeFileInfo{name: id.String() + ".mp4", size: int64(len(data)), modTime: fileMod}
	modRec := httptest.NewRecorder()
	s.mux.ServeHTTP(modRec, reqWithRole(http.MethodHead, path, nil, domain.RoleReviewer))
	if got := modRec.Header().Get("Last-Modified"); got != fileMod.UTC().Format(http.TimeFormat) {
		t.Fatalf("non-zero FileInfo Last-Modified = %q, want %q", got, fileMod.UTC().Format(http.TimeFormat))
	}
}

func TestServeMediaPublicETagAndModTimeFallback(t *testing.T) {
	key, err := crypto.RandomBytes(32)
	if err != nil {
		t.Fatal(err)
	}
	kr, err := crypto.NewKeyring(key, nil)
	if err != nil {
		t.Fatal(err)
	}
	fixedNow := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	updatedAt := time.Date(2026, 12, 24, 9, 15, 0, 0, time.UTC)
	exp := fixedNow.Add(15 * time.Minute)
	id := uuid.New()
	sha := "abcdef0123456789"
	data := []byte("0123456789abcdef")

	fake := &fakeMediaService{
		openAsset: &domain.MediaAsset{
			ID:        id,
			Status:    domain.MediaStatusReady,
			MIMEType:  "video/mp4",
			SHA256:    sha,
			UpdatedAt: updatedAt,
		},
		openBytes: data,
		openInfo:  fakeFileInfo{name: id.String() + ".mp4", size: int64(len(data))}, // zero ModTime
	}
	s := &Server{
		opts: Options{
			Keyring:               kr,
			Media:                 fake,
			PublicURL:             "https://cast.example.org",
			DisableMediaRateLimit: true,
			Now:                   func() time.Time { return fixedNow },
		},
		log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		mux: http.NewServeMux(),
	}
	s.routes()

	sig := kr.SignMediaToken(id.String(), "orig", exp)
	u := fmt.Sprintf("/api/media/public/%s?exp=%d&sig=%s&fmt=orig", id.String(), exp.Unix(), sig)

	// HEAD verifies ETag, Accept-Ranges, and UpdatedAt fallback for zero FileInfo ModTime.
	headRec := httptest.NewRecorder()
	s.mux.ServeHTTP(headRec, httptest.NewRequest(http.MethodHead, u, nil))
	if headRec.Code != http.StatusOK {
		t.Fatalf("public HEAD = %d, want 200", headRec.Code)
	}
	if got := headRec.Header().Get("ETag"); got != `"`+sha+`"` {
		t.Fatalf("public ETag = %q, want %q", got, `"`+sha+`"`)
	}
	if got := headRec.Header().Get("Accept-Ranges"); got != "bytes" {
		t.Fatalf("public Accept-Ranges = %q, want bytes", got)
	}
	if got := headRec.Header().Get("Last-Modified"); got != updatedAt.UTC().Format(http.TimeFormat) {
		t.Fatalf("public Last-Modified = %q, want %q", got, updatedAt.UTC().Format(http.TimeFormat))
	}

	// If-None-Match matching ETag returns 304.
	condReq := httptest.NewRequest(http.MethodGet, u, nil)
	condReq.Header.Set("If-None-Match", `"`+sha+`"`)
	condRec := httptest.NewRecorder()
	s.mux.ServeHTTP(condRec, condReq)
	if condRec.Code != http.StatusNotModified {
		t.Fatalf("public If-None-Match = %d, want 304", condRec.Code)
	}
}
