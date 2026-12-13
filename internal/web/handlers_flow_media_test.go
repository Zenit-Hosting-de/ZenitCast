package web

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/brand"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/content"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media/inbox"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/review"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

// --- unit test doubles (no PostgreSQL required) -----------------------------

type stubFlowMediaStore struct {
	mu      sync.Mutex
	sources map[uuid.UUID]domain.Source
	items   map[uuid.UUID]domain.SourceItem
	ctxs    map[uuid.UUID]domain.SourceContext
	camps   map[uuid.UUID]domain.Campaign
	prompts map[uuid.UUID]domain.FlowPrompt
	media   map[uuid.UUID]domain.MediaInboxItem
	byHash  map[string]uuid.UUID
	drafts  map[uuid.UUID]domain.PlatformDraft
	posts   map[uuid.UUID]domain.Post
	ideas   map[uuid.UUID]domain.Idea
}

func newStubFlowMediaStore() *stubFlowMediaStore {
	return &stubFlowMediaStore{
		sources: map[uuid.UUID]domain.Source{},
		items:   map[uuid.UUID]domain.SourceItem{},
		ctxs:    map[uuid.UUID]domain.SourceContext{},
		camps:   map[uuid.UUID]domain.Campaign{},
		prompts: map[uuid.UUID]domain.FlowPrompt{},
		media:   map[uuid.UUID]domain.MediaInboxItem{},
		byHash:  map[string]uuid.UUID{},
		drafts:  map[uuid.UUID]domain.PlatformDraft{},
		posts:   map[uuid.UUID]domain.Post{},
		ideas:   map[uuid.UUID]domain.Idea{},
	}
}

func (s *stubFlowMediaStore) GetSource(_ context.Context, id uuid.UUID) (*domain.Source, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.sources[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	return &v, nil
}
func (s *stubFlowMediaStore) ListSources(_ context.Context) ([]domain.Source, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]domain.Source, 0, len(s.sources))
	for _, v := range s.sources {
		out = append(out, v)
	}
	return out, nil
}
func (s *stubFlowMediaStore) GetSourceItem(_ context.Context, id uuid.UUID) (*domain.SourceItem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.items[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	return &v, nil
}
func (s *stubFlowMediaStore) ListRecentSourceItems(_ context.Context, sourceID *uuid.UUID, _ int) ([]domain.SourceItem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []domain.SourceItem{}
	for _, v := range s.items {
		if sourceID != nil && v.SourceID != *sourceID {
			continue
		}
		out = append(out, v)
	}
	return out, nil
}
func (s *stubFlowMediaStore) GetSourceContext(_ context.Context, id uuid.UUID) (*domain.SourceContext, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.ctxs[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	return &v, nil
}
func (s *stubFlowMediaStore) ListSourceContexts(_ context.Context, _ bool) ([]domain.SourceContext, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []domain.SourceContext{}
	for _, v := range s.ctxs {
		out = append(out, v)
	}
	return out, nil
}
func (s *stubFlowMediaStore) GetCampaign(_ context.Context, id uuid.UUID) (*domain.Campaign, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.camps[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	return &v, nil
}
func (s *stubFlowMediaStore) GetCampaignBySlug(_ context.Context, slug string) (*domain.Campaign, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.camps {
		if c.Slug == slug {
			cc := c
			return &cc, nil
		}
	}
	return nil, store.ErrNotFound
}
func (s *stubFlowMediaStore) ListCampaigns(_ context.Context, _ bool) ([]domain.Campaign, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []domain.Campaign{}
	for _, c := range s.camps {
		out = append(out, c)
	}
	return out, nil
}
func (s *stubFlowMediaStore) CreateFlowPrompt(_ context.Context, x *domain.FlowPrompt) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if x.ID == uuid.Nil {
		x.ID = uuid.New()
	}
	s.prompts[x.ID] = *x
	return nil
}
func (s *stubFlowMediaStore) GetFlowPrompt(_ context.Context, id uuid.UUID) (*domain.FlowPrompt, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.prompts[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	return &v, nil
}
func (s *stubFlowMediaStore) ListFlowPrompts(_ context.Context, _ store.FlowPromptFilter) ([]domain.FlowPrompt, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []domain.FlowPrompt{}
	for _, v := range s.prompts {
		out = append(out, v)
	}
	return out, nil
}
func (s *stubFlowMediaStore) DeleteFlowPrompt(_ context.Context, id uuid.UUID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.prompts[id]; !ok {
		return store.ErrNotFound
	}
	delete(s.prompts, id)
	return nil
}
func (s *stubFlowMediaStore) CreateMediaInboxItem(_ context.Context, x *domain.MediaInboxItem) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.byHash[x.SHA256Hash]; exists {
		return store.ErrConflict
	}
	if x.ID == uuid.Nil {
		x.ID = uuid.New()
	}
	s.media[x.ID] = *x
	s.byHash[x.SHA256Hash] = x.ID
	return nil
}
func (s *stubFlowMediaStore) GetMediaInboxItem(_ context.Context, id uuid.UUID) (*domain.MediaInboxItem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.media[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	return &v, nil
}
func (s *stubFlowMediaStore) GetMediaInboxItemBySHA256(_ context.Context, hash string) (*domain.MediaInboxItem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id, ok := s.byHash[hash]
	if !ok {
		return nil, store.ErrNotFound
	}
	v := s.media[id]
	return &v, nil
}
func (s *stubFlowMediaStore) ListMediaInboxItems(_ context.Context, _ store.MediaInboxFilter) ([]domain.MediaInboxItem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []domain.MediaInboxItem{}
	for _, v := range s.media {
		out = append(out, v)
	}
	return out, nil
}
func (s *stubFlowMediaStore) UpdateMediaInboxItem(_ context.Context, x *domain.MediaInboxItem) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.media[x.ID]; !ok {
		return store.ErrNotFound
	}
	x.UpdatedAt = time.Now().UTC()
	s.media[x.ID] = *x
	return nil
}
func (s *stubFlowMediaStore) DeleteMediaInboxItem(_ context.Context, id uuid.UUID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.media[id]
	if !ok {
		return store.ErrNotFound
	}
	delete(s.byHash, v.SHA256Hash)
	delete(s.media, id)
	return nil
}
func (s *stubFlowMediaStore) CountMediaInboxByStatus(_ context.Context) (map[domain.MediaInboxStatus]int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[domain.MediaInboxStatus]int{}
	for _, v := range s.media {
		out[v.Status]++
	}
	return out, nil
}
func (s *stubFlowMediaStore) GetDraft(_ context.Context, id uuid.UUID) (*domain.PlatformDraft, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.drafts[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	return &v, nil
}
func (s *stubFlowMediaStore) ListDrafts(_ context.Context, _ store.DraftFilter) ([]store.DraftWithContext, error) {
	return nil, nil
}
func (s *stubFlowMediaStore) CreateDraft(_ context.Context, x *domain.PlatformDraft) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if x.ID == uuid.Nil {
		x.ID = uuid.New()
	}
	if x.Version == 0 {
		x.Version = 1
	}
	s.drafts[x.ID] = *x
	return nil
}
func (s *stubFlowMediaStore) GetPost(_ context.Context, id uuid.UUID) (*domain.Post, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.posts[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	return &v, nil
}
func (s *stubFlowMediaStore) CreatePost(_ context.Context, x *domain.Post) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if x.ID == uuid.Nil {
		x.ID = uuid.New()
	}
	s.posts[x.ID] = *x
	return nil
}
func (s *stubFlowMediaStore) CreateIdea(_ context.Context, x *domain.Idea) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if x.ID == uuid.Nil {
		x.ID = uuid.New()
	}
	s.ideas[x.ID] = *x
	return nil
}

type stubDraftEditor struct{ st *stubFlowMediaStore }

func (e *stubDraftEditor) Edit(_ context.Context, id uuid.UUID, in review.EditInput, actor string) (*domain.PlatformDraft, error) {
	e.st.mu.Lock()
	defer e.st.mu.Unlock()
	d, ok := e.st.drafts[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	if in.Media != nil {
		d.Media = *in.Media
	}
	if in.Text != nil {
		d.Text = *in.Text
	}
	if in.Hashtags != nil {
		d.Hashtags = *in.Hashtags
	}
	d.Version++
	d.UpdatedBy = actor
	e.st.drafts[id] = d
	return &d, nil
}

func (e *stubDraftEditor) Submit(_ context.Context, id uuid.UUID, actor string) (*domain.PlatformDraft, error) {
	e.st.mu.Lock()
	defer e.st.mu.Unlock()
	d, ok := e.st.drafts[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	d.Status = domain.DraftInReview
	d.UpdatedBy = actor
	e.st.drafts[id] = d
	return &d, nil
}

func makeSamplePNG(t *testing.T, w, h int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestFlowStudioAndMediaInboxHandlersUnit(t *testing.T) {
	stub := newStubFlowMediaStore()
	srcID := uuid.New()
	itemID := uuid.New()
	stub.sources[srcID] = domain.Source{ID: srcID, Type: "context", Name: "Zenit Feed", Enabled: true}
	stub.items[itemID] = domain.SourceItem{
		ID:       itemID,
		SourceID: srcID,
		Title:    "Neues Rust Gameserver Cluster Upgrade",
		Summary:  "Schnellere NVMe Nodes und stabiler DDoS-Schutz für alle Rust-Server.",
		URL:      "https://zenit-hosting.de/gameserver",
	}

	flowSvc := content.NewFlowStudio(content.Options{
		Store: stub,
		Brand: func() brand.Config {
			return brand.Config{Name: "Zenit Hosting", DefaultHashtags: []string{"ZenitHosting"}}
		},
	})
	mediaSvc, err := inbox.New(inbox.Options{
		Store:      stub,
		Review:     &stubDraftEditor{st: stub},
		StorageDir: t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}

	srv := &Server{
		opts: Options{
			FlowStudio:          flowSvc,
			MediaInbox:          mediaSvc,
			MaxBodyBytes:        DefaultMaxBodyBytes,
			MaxUploadBytes:      DefaultMaxUploadBytes,
			MaxMediaUploadBytes: DefaultMaxMediaUploadBytes,
		},
		log: slog.Default(),
		mux: http.NewServeMux(),
	}
	srv.mux.HandleFunc("GET /api/flow/presets", srv.flowPresets)
	srv.mux.HandleFunc("GET /api/flow/context-items", srv.flowContextItems)
	srv.mux.HandleFunc("POST /api/flow/prompts", srv.createFlowPrompt)
	srv.mux.HandleFunc("GET /api/flow/prompts", srv.listFlowPrompts)
	srv.mux.HandleFunc("GET /api/flow/prompts/{id}", srv.getFlowPrompt)
	srv.mux.HandleFunc("DELETE /api/flow/prompts/{id}", srv.deleteFlowPrompt)
	srv.mux.HandleFunc("GET /api/media/inbox/status", srv.mediaInboxStatus)
	srv.mux.HandleFunc("GET /api/media/inbox", srv.listMediaInbox)
	srv.mux.HandleFunc("POST /api/media/inbox/upload", srv.uploadMediaInbox)
	srv.mux.HandleFunc("POST /api/media/inbox/scan", srv.scanMediaInbox)
	srv.mux.HandleFunc("GET /api/media/inbox/{id}", srv.getMediaInbox)
	srv.mux.HandleFunc("GET /api/media/inbox/{id}/file", srv.serveMediaInboxFile)
	srv.mux.HandleFunc("GET /api/media/inbox/{id}/voiceover", srv.serveMediaInboxVoiceover)
	srv.mux.HandleFunc("POST /api/media/inbox/{id}/assign", srv.assignMediaInbox)
	srv.mux.HandleFunc("POST /api/media/inbox/{id}/process", srv.processMediaInbox)
	srv.mux.HandleFunc("DELETE /api/media/inbox/{id}", srv.deleteMediaInbox)

	// 1) GET /api/flow/presets
	rec := httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/flow/presets", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"9:16"`) || !strings.Contains(rec.Body.String(), `"16:9"`) {
		t.Fatalf("presets: %d %s", rec.Code, rec.Body.String())
	}

	// 2) GET /api/flow/context-items
	rec = httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/flow/context-items", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), itemID.String()) {
		t.Fatalf("context-items: %d %s", rec.Code, rec.Body.String())
	}

	// 3) POST /api/flow/prompts
	body := `{"sourceItemId":"` + itemID.String() + `","targetPlatform":"tiktok","durationSec":8}`
	rec = httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/flow/prompts", strings.NewReader(body)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("createFlowPrompt: %d %s", rec.Code, rec.Body.String())
	}
	var fp domain.FlowPrompt
	if err := json.Unmarshal(rec.Body.Bytes(), &fp); err != nil {
		t.Fatal(err)
	}
	if fp.AspectRatio != "9:16" || !strings.Contains(fp.FullPrompt, "Scene:") {
		t.Fatalf("unexpected flow prompt response: %+v", fp)
	}

	// 3b) GET /api/flow/prompts/{id} & preview save=false -> 200
	rec = httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/flow/prompts/"+fp.ID.String(), nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), fp.ID.String()) {
		t.Fatalf("getFlowPrompt: %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/flow/prompts", strings.NewReader(`{"topic":"Preview Clip","save":false}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("preview flow prompt: %d %s", rec.Code, rec.Body.String())
	}

	// 4) POST /api/media/inbox/upload (valid PNG)
	var mp bytes.Buffer
	mw := multipart.NewWriter(&mp)
	_ = mw.WriteField("flowPromptId", fp.ID.String())
	_ = mw.WriteField("autoCaptions", "true")
	part, err := mw.CreateFormFile("file", "flow-render.png")
	if err != nil {
		t.Fatal(err)
	}
	pngData := makeSamplePNG(t, 1080, 1920)
	_, _ = part.Write(pngData)
	_ = mw.Close()

	req := httptest.NewRequest("POST", "/api/media/inbox/upload", &mp)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec = httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("uploadMediaInbox: %d %s", rec.Code, rec.Body.String())
	}
	var uploaded domain.MediaInboxItem
	if err := json.Unmarshal(rec.Body.Bytes(), &uploaded); err != nil {
		t.Fatal(err)
	}
	if uploaded.MimeType != "image/png" || uploaded.AspectRatio != "9:16" || uploaded.FileURL == "" {
		t.Fatalf("unexpected uploaded item: %+v", uploaded)
	}

	// 5) Duplicate upload must return 409 duplicate_media with existingId
	var dupMP bytes.Buffer
	dmw := multipart.NewWriter(&dupMP)
	dpart, _ := dmw.CreateFormFile("file", "flow-render-copy.png")
	_, _ = dpart.Write(pngData)
	_ = dmw.Close()
	req = httptest.NewRequest("POST", "/api/media/inbox/upload", &dupMP)
	req.Header.Set("Content-Type", dmw.FormDataContentType())
	rec = httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"duplicate_media"`) || !strings.Contains(rec.Body.String(), uploaded.ID.String()) {
		t.Fatalf("duplicate upload: %d %s", rec.Code, rec.Body.String())
	}

	// 6) Invalid magic bytes must return 415 unsupported_media_type
	var badMP bytes.Buffer
	bmw := multipart.NewWriter(&badMP)
	bpart, _ := bmw.CreateFormFile("file", "fake.mp4")
	_, _ = bpart.Write([]byte("plain text pretending to be mp4"))
	_ = bmw.Close()
	req = httptest.NewRequest("POST", "/api/media/inbox/upload", &badMP)
	req.Header.Set("Content-Type", bmw.FormDataContentType())
	rec = httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnsupportedMediaType || !strings.Contains(rec.Body.String(), `"unsupported_media_type"`) {
		t.Fatalf("bad magic upload: %d %s", rec.Code, rec.Body.String())
	}

	// 7) GET /api/media/inbox/{id}, /file (full + Range 206), /voiceover (404 when absent)
	rec = httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/media/inbox/"+uploaded.ID.String(), nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), uploaded.ID.String()) {
		t.Fatalf("getMediaInbox: %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/media/inbox/"+uploaded.ID.String()+"/file", nil))
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/png" || !bytes.Equal(rec.Body.Bytes(), pngData) {
		t.Fatalf("serve file: %d ct=%q len=%d", rec.Code, rec.Header().Get("Content-Type"), rec.Body.Len())
	}
	rangeReq := httptest.NewRequest("GET", "/api/media/inbox/"+uploaded.ID.String()+"/file", nil)
	rangeReq.Header.Set("Range", "bytes=0-15")
	rec = httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, rangeReq)
	if rec.Code != http.StatusPartialContent || rec.Body.Len() != 16 {
		t.Fatalf("serve range: %d len=%d", rec.Code, rec.Body.Len())
	}
	rec = httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/media/inbox/"+uploaded.ID.String()+"/voiceover", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing voiceover: %d", rec.Code)
	}

	// 7b) POST /api/media/inbox/scan returns 409 when watch folder is disabled
	rec = httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/media/inbox/scan", nil))
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"watch_folder_disabled"`) {
		t.Fatalf("scan disabled: %d %s", rec.Code, rec.Body.String())
	}

	// 7c) POST /api/media/inbox/{id}/assign links an existing draft
	existingDraftID := uuid.New()
	stub.drafts[existingDraftID] = domain.PlatformDraft{ID: existingDraftID, Platform: domain.PlatformMeta, Status: domain.DraftDraft, Version: 1}
	rec = httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/media/inbox/"+uploaded.ID.String()+"/assign", strings.NewReader(`{"draftId":"`+existingDraftID.String()+`"}`)))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), existingDraftID.String()) {
		t.Fatalf("assignMediaInbox: %d %s", rec.Code, rec.Body.String())
	}

	// 8) POST /api/media/inbox/{id}/process hands off into review queue
	rec = httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/media/inbox/"+uploaded.ID.String()+"/process", strings.NewReader(`{"autoCaptions":true}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("processMediaInbox: %d %s", rec.Code, rec.Body.String())
	}
	var processed domain.MediaInboxItem
	if err := json.Unmarshal(rec.Body.Bytes(), &processed); err != nil {
		t.Fatal(err)
	}
	if processed.Status != domain.MediaInboxQueued || processed.DraftID == nil {
		t.Fatalf("expected QUEUED with draftId, got %+v", processed)
	}

	// 9) GET /api/media/inbox/status
	rec = httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/media/inbox/status", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"QUEUED":1`) {
		t.Fatalf("status: %d %s", rec.Code, rec.Body.String())
	}

	// 10) DELETE item & prompt
	rec = httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, httptest.NewRequest("DELETE", "/api/media/inbox/"+uploaded.ID.String(), nil))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete media: %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, httptest.NewRequest("DELETE", "/api/flow/prompts/"+fp.ID.String(), nil))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete prompt: %d", rec.Code)
	}
}

func TestUploadMediaInboxChunkedMaxBytesAndWatchScanAndRBAC(t *testing.T) {
	stub := newStubFlowMediaStore()
	storageDir := t.TempDir()
	watchDir := t.TempDir()

	flowSvc := content.NewFlowStudio(content.Options{
		Store: stub,
		Brand: func() brand.Config { return brand.Config{Name: "Zenit Hosting"} },
	})
	mediaSvc, err := inbox.New(inbox.Options{
		Store:       stub,
		Review:      &stubDraftEditor{st: stub},
		StorageDir:  storageDir,
		WatchDir:    watchDir,
		MaxBytes:    1024,
		SettleDelay: 0,
	})
	if err != nil {
		t.Fatal(err)
	}

	srv := &Server{
		opts: Options{
			FlowStudio:          flowSvc,
			MediaInbox:          mediaSvc,
			MaxBodyBytes:        DefaultMaxBodyBytes,
			MaxUploadBytes:      128,
			MaxMediaUploadBytes: 256,
		},
		log: slog.Default(),
		mux: http.NewServeMux(),
	}
	srv.handle("GET /api/flow/presets", anyUser, srv.flowPresets)
	srv.handle("POST /api/flow/prompts", editor, srv.createFlowPrompt)
	srv.handle("POST /api/media/inbox/upload", editor, srv.uploadMediaInbox)
	srv.handle("POST /api/media/inbox/scan", editor, srv.scanMediaInbox)
	handler := srv.limitBody(srv.mux)

	withRole := func(r *http.Request, role domain.Role) *http.Request {
		return r.WithContext(auth.WithPrincipal(r.Context(), &auth.Principal{
			User: domain.User{ID: uuid.New(), Username: "user-" + string(role), Role: role, Active: true},
		}))
	}

	// Unauthenticated -> 401
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest("GET", "/api/flow/presets", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth GET presets: %d", rec.Code)
	}

	// Reviewer can read presets (200) but cannot create prompts or upload (403).
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, withRole(httptest.NewRequest("GET", "/api/flow/presets", nil), domain.RoleReviewer))
	if rec.Code != http.StatusOK {
		t.Fatalf("reviewer GET presets: %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, withRole(httptest.NewRequest("POST", "/api/flow/prompts", strings.NewReader(`{"topic":"Test"}`)), domain.RoleReviewer))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("reviewer POST prompt: %d", rec.Code)
	}

	// Chunked multipart upload exceeding MaxMediaUploadBytes must return 413 too_large (not 400).
	var bigMP bytes.Buffer
	mw := multipart.NewWriter(&bigMP)
	part, _ := mw.CreateFormFile("file", "oversize.png")
	_, _ = part.Write(bytes.Repeat([]byte{0x89, 0x50, 0x4e, 0x47}, 120))
	_ = mw.Close()
	req := httptest.NewRequest("POST", "/api/media/inbox/upload", &bigMP)
	req.ContentLength = -1 // simulate chunked transfer encoding
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, withRole(req, domain.RoleEditor))
	if rec.Code != http.StatusRequestEntityTooLarge || !strings.Contains(rec.Body.String(), `"too_large"`) {
		t.Fatalf("chunked oversize upload: %d %s", rec.Code, rec.Body.String())
	}

	// Editor triggering watch-folder scan ingests valid PNG from watchDir.
	if err := os.WriteFile(filepath.Join(watchDir, "drop.png"), makeSamplePNG(t, 16, 16), 0o640); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, withRole(httptest.NewRequest("POST", "/api/media/inbox/scan", nil), domain.RoleEditor))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ingested":1`) {
		t.Fatalf("editor POST scan: %d %s", rec.Code, rec.Body.String())
	}
}
