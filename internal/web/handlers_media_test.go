package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/mcpclient"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/pipeline"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/review"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

// Minimal valid 1x1 PNG header/body for MIME sniffing and LocalAssetStore tests.
var samplePNG = []byte{
	0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a,
	0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
	0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
	0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4,
	0x89, 0x00, 0x00, 0x00, 0x0a, 0x49, 0x44, 0x41,
	0x54, 0x78, 0x9c, 0x63, 0x00, 0x01, 0x00, 0x00,
	0x05, 0x00, 0x01, 0x0d, 0x0a, 0x2d, 0xb4, 0x00,
	0x00, 0x00, 0x00, 0x49, 0x45, 0x4e, 0x44, 0xae,
	0x42, 0x60, 0x82,
}

// memDraftMediaStore simulates review.Service.Edit semantics (optimistic
// locking, status guards and approval withdrawal) in memory without PostgreSQL.
type memDraftMediaStore struct {
	mu     sync.Mutex
	drafts map[uuid.UUID]*domain.PlatformDraft
}

func newMemDraftMediaStore() *memDraftMediaStore {
	return &memDraftMediaStore{drafts: map[uuid.UUID]*domain.PlatformDraft{}}
}

func (m *memDraftMediaStore) seed(d *domain.PlatformDraft) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := *d
	m.drafts[d.ID] = &cp
}

func (m *memDraftMediaStore) GetDraft(_ context.Context, id uuid.UUID) (*domain.PlatformDraft, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.drafts[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	cp := *d
	return &cp, nil
}

func (m *memDraftMediaStore) EditDraft(_ context.Context, id uuid.UUID, in review.EditInput, actor string) (*domain.PlatformDraft, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.drafts[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	if cur.Status == domain.DraftPublishing || cur.Status == domain.DraftPublished {
		return nil, &review.TransitionError{Action: review.ActionEdit, From: cur.Status}
	}
	if in.Version != 0 && in.Version != cur.Version {
		return nil, fmt.Errorf("%w: draft is at version %d, not %d", store.ErrVersionConflict, cur.Version, in.Version)
	}
	next := *cur
	if in.Media != nil {
		next.Media = append(json.RawMessage(nil), (*in.Media)...)
	}
	next.Version++
	next.UpdatedBy = actor
	switch cur.Status {
	case domain.DraftApproved, domain.DraftScheduled, domain.DraftFailed:
		next.Status = domain.DraftInReview
		next.ApprovedVersion = nil
	case domain.DraftRejected:
		next.Status = domain.DraftDraft
		next.ApprovedVersion = nil
	}
	m.drafts[id] = &next
	cp := next
	return &cp, nil
}

type fakeMediaProvider struct {
	id     string
	name   string
	preset string
	caps   []media.Capability
	store  media.AssetStore
	fail   error
}

func (p *fakeMediaProvider) ID() string                       { return p.id }
func (p *fakeMediaProvider) Name() string                     { return p.name }
func (p *fakeMediaProvider) Preset() string                   { return p.preset }
func (p *fakeMediaProvider) Capabilities() []media.Capability { return p.caps }
func (p *fakeMediaProvider) Supports(c media.Capability) bool {
	for _, have := range p.caps {
		if have == c {
			return true
		}
	}
	return false
}
func (p *fakeMediaProvider) TestConnection(context.Context) mcpclient.ProbeResult {
	return mcpclient.ProbeResult{OK: true}
}
func (p *fakeMediaProvider) Generate(ctx context.Context, req media.GenerateRequest) (*media.GenerateResult, error) {
	if p.fail != nil {
		return nil, p.fail
	}
	mimeType := "image/png"
	payload := samplePNG
	if req.Capability == media.CapabilityAudio {
		mimeType = "audio/mpeg"
		payload = []byte("ID3\x03\x00\x00\x00\x00\x00\x00fake-mp3-data")
	} else if req.Capability == media.CapabilityVideo {
		mimeType = "video/mp4"
		payload = []byte("\x00\x00\x00\x18ftypmp42\x00\x00\x00\x00mp42isom")
	}
	asset, err := p.store.Save(ctx, media.SaveAssetInput{
		ProviderID: p.id,
		Kind:       req.Capability,
		MimeType:   mimeType,
		Data:       bytes.NewReader(payload),
	})
	if err != nil {
		return nil, err
	}
	return &media.GenerateResult{
		ProviderID: p.id,
		ToolName:   "generate_" + string(req.Capability),
		Assets:     []media.Asset{asset},
	}, nil
}

type mediaUnitHarness struct {
	srv        *Server
	drafts     *memDraftMediaStore
	assetStore *media.LocalAssetStore
	reg        *media.Registry
	mux        *http.ServeMux
}

func newMediaUnitHarness(t *testing.T, maxAssetBytes int64) *mediaUnitHarness {
	t.Helper()
	as, err := media.NewLocalAssetStore(media.LocalAssetStoreOptions{
		Dir:           t.TempDir(),
		MaxAssetBytes: maxAssetBytes,
		Now:           func() time.Time { return time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatal(err)
	}
	reg := media.NewRegistry()
	drafts := newMemDraftMediaStore()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := &Server{
		opts: Options{
			MaxBodyBytes:   DefaultMaxBodyBytes,
			MaxUploadBytes: DefaultMaxUploadBytes,
			Now:            time.Now,
		},
		log:        log,
		mediaReg:   reg,
		assetStore: as,
		mediaGen: pipeline.NewMediaOrchestrator(pipeline.MediaOrchestratorOptions{
			Registry: reg,
			Store:    as,
			Logger:   log,
		}),
		draftMedia: drafts,
		mux:        http.NewServeMux(),
	}
	s.handle("GET /api/media/assets/{id}", anyUser, s.getMediaAsset)
	s.handle("POST /api/drafts/{id}/media/regenerate", editor, s.regenerateDraftMedia)
	s.handle("POST /api/drafts/{id}/media/upload", editor, s.uploadDraftMedia)
	s.handle("DELETE /api/drafts/{id}/media/{assetId}", editor, s.deleteDraftMedia)
	return &mediaUnitHarness{srv: s, drafts: drafts, assetStore: as, reg: reg, mux: s.mux}
}

func (h *mediaUnitHarness) callJSON(role domain.Role, method, path string, body any) *httptest.ResponseRecorder {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, rd)
	if role != "" {
		req = req.WithContext(auth.WithPrincipal(req.Context(), &auth.Principal{
			User: domain.User{Username: strings.ToLower(string(role)), Role: role, Active: true},
		}))
	}
	rec := httptest.NewRecorder()
	h.mux.ServeHTTP(rec, req)
	return rec
}

func (h *mediaUnitHarness) callReq(role domain.Role, req *http.Request) *httptest.ResponseRecorder {
	if role != "" {
		req = req.WithContext(auth.WithPrincipal(req.Context(), &auth.Principal{
			User: domain.User{Username: strings.ToLower(string(role)), Role: role, Active: true},
		}))
	}
	rec := httptest.NewRecorder()
	h.mux.ServeHTTP(rec, req)
	return rec
}

func TestGetMediaAssetServeRangeAndErrors(t *testing.T) {
	h := newMediaUnitHarness(t, 1<<20)
	asset, err := h.assetStore.Save(context.Background(), media.SaveAssetInput{
		ID:         "asset-png-1",
		ProviderID: "openart",
		Kind:       media.CapabilityImage,
		MimeType:   "image/png",
		Data:       bytes.NewReader(samplePNG),
	})
	if err != nil {
		t.Fatal(err)
	}

	// Unauthenticated -> 401.
	if rec := h.callJSON("", "GET", "/api/media/assets/"+asset.ID, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth GET asset: %d", rec.Code)
	}

	// Authenticated reviewer -> 200 with Content-Type and nosniff.
	rec := h.callJSON(domain.RoleReviewer, "GET", "/api/media/assets/"+asset.ID, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET asset: %d %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "image/png" {
		t.Fatalf("Content-Type = %q, want image/png", ct)
	}
	if ns := rec.Header().Get("X-Content-Type-Options"); ns != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q, want nosniff", ns)
	}
	if !bytes.Equal(rec.Body.Bytes(), samplePNG) {
		t.Fatalf("body mismatch: got %d bytes", rec.Body.Len())
	}

	// Range request -> 206 Partial Content.
	rangeReq := httptest.NewRequest("GET", "/api/media/assets/"+asset.ID, nil)
	rangeReq.Header.Set("Range", "bytes=0-7")
	rangeRec := h.callReq(domain.RoleEditor, rangeReq)
	if rangeRec.Code != http.StatusPartialContent {
		t.Fatalf("Range GET: %d %s", rangeRec.Code, rangeRec.Body.String())
	}
	if !bytes.Equal(rangeRec.Body.Bytes(), samplePNG[:8]) {
		t.Fatalf("Range body mismatch")
	}

	// Unknown or invalid IDs -> 404.
	for _, bad := range []string{"does-not-exist", "..secret", "bad%20id"} {
		if rec := h.callJSON(domain.RoleEditor, "GET", "/api/media/assets/"+bad, nil); rec.Code != http.StatusNotFound {
			t.Fatalf("GET %q = %d, want 404", bad, rec.Code)
		}
	}
	// Direct path-traversal PathValue ("..") is also rejected with 404.
	travReq := httptest.NewRequest("GET", "/api/media/assets/x", nil)
	travReq.SetPathValue("id", "..")
	travRec := httptest.NewRecorder()
	h.srv.getMediaAsset(travRec, travReq)
	if travRec.Code != http.StatusNotFound {
		t.Fatalf("direct path traversal = %d, want 404", travRec.Code)
	}
}

func TestRegenerateDraftMediaEndpoints(t *testing.T) {
	h := newMediaUnitHarness(t, 1<<20)
	draftID := uuid.New()
	initialMedia, _ := publish.EncodeDraftMedia(publish.DraftMedia{
		AspectRatio: "9:16",
		Prompts: publish.MediaPrompts{
			ImagePrompt: "Existing neon prompt",
			AspectRatio: "9:16",
		},
		Assets: []publish.MediaAttachment{
			{ID: "old-img", Kind: publish.MediaKindImage, MimeType: "image/png", URL: "/api/media/assets/old-img", Status: publish.MediaStatusReady},
		},
		Errors: []publish.MediaError{
			{Kind: publish.MediaKindImage, ProviderID: "openart", Message: "previous transient error"},
		},
	})
	approvedVer := 2
	h.drafts.seed(&domain.PlatformDraft{
		ID:              draftID,
		Platform:        "tiktok",
		Text:            "TikTok Draft",
		Status:          domain.DraftApproved,
		Version:         2,
		ApprovedVersion: &approvedVer,
		Media:           initialMedia,
	})
	path := "/api/drafts/" + draftID.String() + "/media/regenerate"

	// RBAC: reviewer cannot regenerate.
	if rec := h.callJSON(domain.RoleReviewer, "POST", path, map[string]any{"kind": "image"}); rec.Code != http.StatusForbidden {
		t.Fatalf("reviewer regenerate = %d, want 403", rec.Code)
	}

	// Validation errors -> 422.
	if rec := h.callJSON(domain.RoleEditor, "POST", path, map[string]any{"kind": "invalid"}); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid kind = %d, want 422", rec.Code)
	}
	if rec := h.callJSON(domain.RoleEditor, "POST", path, map[string]any{"kind": "audio"}); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("empty prompt = %d, want 422", rec.Code)
	}
	if rec := h.callJSON(domain.RoleEditor, "POST", path, map[string]any{"kind": "image", "aspectRatio": "3:2"}); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("bad aspectRatio = %d, want 422", rec.Code)
	}

	// Version conflict -> 409.
	if rec := h.callJSON(domain.RoleEditor, "POST", path, map[string]any{"kind": "image", "version": 99}); rec.Code != http.StatusConflict {
		t.Fatalf("stale version = %d, want 409", rec.Code)
	}

	// No provider configured -> 503.
	if rec := h.callJSON(domain.RoleEditor, "POST", path, map[string]any{"kind": "image", "version": 2}); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("no provider = %d, want 503 (%s)", rec.Code, rec.Body.String())
	}

	// Failing provider with leaked secret -> 502 with redacted error.
	_ = h.reg.Upsert(&fakeMediaProvider{
		id:     "openart-bad",
		name:   "OpenArt",
		preset: media.PresetOpenArt,
		caps:   []media.Capability{media.CapabilityImage},
		store:  h.assetStore,
		fail:   errors.New("upstream error Authorization: Bearer sk-secret-xyz"),
	})
	recFail := h.callJSON(domain.RoleEditor, "POST", path, map[string]any{"kind": "image", "version": 2})
	if recFail.Code != http.StatusBadGateway {
		t.Fatalf("provider fail = %d, want 502 (%s)", recFail.Code, recFail.Body.String())
	}
	if strings.Contains(recFail.Body.String(), "sk-secret-xyz") {
		t.Fatalf("secret leaked in 502 response: %s", recFail.Body.String())
	}

	// Add fallback provider -> succeeds, replaces old-img, clears image error, bumps version & withdraws approval!
	_ = h.reg.Upsert(&fakeMediaProvider{
		id:     "custom-ok",
		name:   "Custom",
		preset: media.PresetCustom,
		caps:   []media.Capability{media.CapabilityImage},
		store:  h.assetStore,
	})
	recOK := h.callJSON(domain.RoleEditor, "POST", path, map[string]any{
		"kind":           "image",
		"replaceAssetId": "old-img",
		"version":        2,
	})
	if recOK.Code != http.StatusOK {
		t.Fatalf("regenerate fallback = %d %s", recOK.Code, recOK.Body.String())
	}
	var updated domain.PlatformDraft
	if err := json.Unmarshal(recOK.Body.Bytes(), &updated); err != nil {
		t.Fatal(err)
	}
	if updated.Version != 3 || updated.Status != domain.DraftInReview || updated.ApprovedVersion != nil {
		t.Fatalf("expected version 3 IN_REVIEW with cleared approval, got v=%d status=%s approved=%v",
			updated.Version, updated.Status, updated.ApprovedVersion)
	}
	dm, err := publish.ParseDraftMedia(updated.Media)
	if err != nil {
		t.Fatal(err)
	}
	if len(dm.Assets) != 1 || dm.Assets[0].ID == "old-img" || dm.Assets[0].ProviderID != "custom-ok" {
		t.Fatalf("unexpected regenerated assets: %+v", dm.Assets)
	}
	if len(dm.Errors) != 0 {
		t.Fatalf("expected previous image errors cleared, got %+v", dm.Errors)
	}

	// Published draft cannot be edited -> 409.
	pubID := uuid.New()
	h.drafts.seed(&domain.PlatformDraft{ID: pubID, Platform: "tiktok", Status: domain.DraftPublished, Version: 1})
	if rec := h.callJSON(domain.RoleEditor, "POST", "/api/drafts/"+pubID.String()+"/media/regenerate", map[string]any{"kind": "image", "prompt": "x"}); rec.Code != http.StatusConflict {
		t.Fatalf("published regenerate = %d, want 409", rec.Code)
	}
}

func makeMultipartUpload(t *testing.T, fields map[string]string, fileField, fileName, contentType string, content []byte) (*bytes.Buffer, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range fields {
		if err := mw.WriteField(k, v); err != nil {
			t.Fatal(err)
		}
	}
	if fileField != "" {
		hdr := make(textproto.MIMEHeader)
		hdr.Set("Content-Disposition", fmt.Sprintf(`form-data; name=%q; filename=%q`, fileField, fileName))
		if contentType != "" {
			hdr.Set("Content-Type", contentType)
		}
		part, err := mw.CreatePart(hdr)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	return &buf, mw.FormDataContentType()
}

func TestUploadAndDeleteDraftMediaEndpoints(t *testing.T) {
	h := newMediaUnitHarness(t, 256) // 256 bytes max asset limit for size-limit test
	draftID := uuid.New()
	h.drafts.seed(&domain.PlatformDraft{
		ID:       draftID,
		Platform: "instagram",
		Text:     "Instagram Post",
		Status:   domain.DraftInReview,
		Version:  1,
	})
	uploadPath := "/api/drafts/" + draftID.String() + "/media/upload"

	// Reviewer cannot upload -> 403.
	body, ct := makeMultipartUpload(t, nil, "file", "pic.png", "image/png", samplePNG)
	req := httptest.NewRequest("POST", uploadPath, body)
	req.Header.Set("Content-Type", ct)
	if rec := h.callReq(domain.RoleReviewer, req); rec.Code != http.StatusForbidden {
		t.Fatalf("reviewer upload = %d, want 403", rec.Code)
	}

	// Missing file -> 422.
	body, ct = makeMultipartUpload(t, map[string]string{"altText": "x"}, "", "", "", nil)
	req = httptest.NewRequest("POST", uploadPath, body)
	req.Header.Set("Content-Type", ct)
	if rec := h.callReq(domain.RoleEditor, req); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("missing file = %d, want 422", rec.Code)
	}

	// Unsupported MIME type -> 422.
	body, ct = makeMultipartUpload(t, nil, "file", "notes.txt", "text/plain", []byte("hello"))
	req = httptest.NewRequest("POST", uploadPath, body)
	req.Header.Set("Content-Type", ct)
	if rec := h.callReq(domain.RoleEditor, req); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("unsupported mime = %d, want 422 (%s)", rec.Code, rec.Body.String())
	}

	// Kind mismatch (kind=video with PNG) -> 422 and no orphaned file stored.
	body, ct = makeMultipartUpload(t, map[string]string{"kind": "video"}, "file", "pic.png", "image/png", samplePNG)
	req = httptest.NewRequest("POST", uploadPath, body)
	req.Header.Set("Content-Type", ct)
	if rec := h.callReq(domain.RoleEditor, req); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("kind mismatch = %d, want 422", rec.Code)
	}
	if stored, _ := h.assetStore.List(context.Background()); len(stored) != 0 {
		t.Fatalf("expected 0 stored files after kind mismatch cleanup, got %d", len(stored))
	}

	// Oversized file -> 413.
	bigPNG := append(append([]byte(nil), samplePNG...), bytes.Repeat([]byte{0}, 300)...)
	body, ct = makeMultipartUpload(t, nil, "file", "big.png", "image/png", bigPNG)
	req = httptest.NewRequest("POST", uploadPath, body)
	req.Header.Set("Content-Type", ct)
	if rec := h.callReq(domain.RoleEditor, req); rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized upload = %d, want 413 (%s)", rec.Code, rec.Body.String())
	}

	// Stale version -> 409 (no orphaned file).
	body, ct = makeMultipartUpload(t, map[string]string{"version": "9"}, "file", "pic.png", "image/png", samplePNG)
	req = httptest.NewRequest("POST", uploadPath, body)
	req.Header.Set("Content-Type", ct)
	if rec := h.callReq(domain.RoleEditor, req); rec.Code != http.StatusConflict {
		t.Fatalf("stale version upload = %d, want 409", rec.Code)
	}

	// Valid upload -> 200 OK with providerId="upload" and downloadable asset!
	body, ct = makeMultipartUpload(t, map[string]string{
		"altText":     "Server-Rack Frontansicht",
		"aspectRatio": "4:5",
		"version":     "1",
	}, "file", "cover.png", "image/png", samplePNG)
	req = httptest.NewRequest("POST", uploadPath, body)
	req.Header.Set("Content-Type", ct)
	rec := h.callReq(domain.RoleEditor, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("valid upload = %d %s", rec.Code, rec.Body.String())
	}
	var uploaded domain.PlatformDraft
	if err := json.Unmarshal(rec.Body.Bytes(), &uploaded); err != nil {
		t.Fatal(err)
	}
	dm, err := publish.ParseDraftMedia(uploaded.Media)
	if err != nil {
		t.Fatal(err)
	}
	if uploaded.Version != 2 || len(dm.Assets) != 1 {
		t.Fatalf("after upload: v=%d assets=%+v", uploaded.Version, dm.Assets)
	}
	att := dm.Assets[0]
	if att.ProviderID != "upload" || att.Kind != publish.MediaKindImage || att.AltText != "Server-Rack Frontansicht" || att.AspectRatio != "4:5" {
		t.Fatalf("unexpected attachment: %+v", att)
	}

	// Verify asset is retrievable via GET /api/media/assets/{id}.
	getRec := h.callJSON(domain.RoleReviewer, "GET", att.URL, nil)
	if getRec.Code != http.StatusOK || !bytes.Equal(getRec.Body.Bytes(), samplePNG) {
		t.Fatalf("GET uploaded asset: %d len=%d", getRec.Code, getRec.Body.Len())
	}

	// Delete: reviewer forbidden (403), invalid version (422), stale version (409), unknown asset (404), valid delete (200).
	delPath := "/api/drafts/" + draftID.String() + "/media/" + att.ID
	if rec := h.callJSON(domain.RoleReviewer, "DELETE", delPath, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("reviewer delete = %d, want 403", rec.Code)
	}
	if rec := h.callJSON(domain.RoleEditor, "DELETE", delPath+"?version=abc", nil); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("bad version delete = %d, want 422", rec.Code)
	}
	if rec := h.callJSON(domain.RoleEditor, "DELETE", delPath+"?version=1", nil); rec.Code != http.StatusConflict {
		t.Fatalf("stale version delete = %d, want 409", rec.Code)
	}
	if rec := h.callJSON(domain.RoleEditor, "DELETE", "/api/drafts/"+draftID.String()+"/media/unknown-id", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown asset delete = %d, want 404", rec.Code)
	}

	delRec := h.callJSON(domain.RoleEditor, "DELETE", delPath+"?version=2", nil)
	if delRec.Code != http.StatusOK {
		t.Fatalf("valid delete = %d %s", delRec.Code, delRec.Body.String())
	}
	var afterDel domain.PlatformDraft
	if err := json.Unmarshal(delRec.Body.Bytes(), &afterDel); err != nil {
		t.Fatal(err)
	}
	dmAfter, err := publish.ParseDraftMedia(afterDel.Media)
	if err != nil {
		t.Fatal(err)
	}
	if afterDel.Version != 3 || len(dmAfter.Assets) != 0 {
		t.Fatalf("after delete: v=%d assets=%+v", afterDel.Version, dmAfter.Assets)
	}
}
