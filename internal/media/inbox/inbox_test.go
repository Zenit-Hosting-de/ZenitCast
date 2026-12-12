package inbox

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/brand"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/review"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

// --- in-memory test doubles -------------------------------------------------

type memRepo struct {
	mu      sync.Mutex
	items   map[uuid.UUID]domain.MediaInboxItem
	byHash  map[string]uuid.UUID
	drafts  map[uuid.UUID]domain.PlatformDraft
	posts   map[uuid.UUID]domain.Post
	ideas   map[uuid.UUID]domain.Idea
	camps   map[uuid.UUID]domain.Campaign
	prompts map[uuid.UUID]domain.FlowPrompt
}

func newMemRepo() *memRepo {
	return &memRepo{
		items:   map[uuid.UUID]domain.MediaInboxItem{},
		byHash:  map[string]uuid.UUID{},
		drafts:  map[uuid.UUID]domain.PlatformDraft{},
		posts:   map[uuid.UUID]domain.Post{},
		ideas:   map[uuid.UUID]domain.Idea{},
		camps:   map[uuid.UUID]domain.Campaign{},
		prompts: map[uuid.UUID]domain.FlowPrompt{},
	}
}

func (m *memRepo) CreateMediaInboxItem(_ context.Context, x *domain.MediaInboxItem) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.byHash[x.SHA256Hash]; exists {
		return store.ErrConflict
	}
	if x.ID == uuid.Nil {
		x.ID = uuid.New()
	}
	m.items[x.ID] = *x
	m.byHash[x.SHA256Hash] = x.ID
	return nil
}

func (m *memRepo) GetMediaInboxItem(_ context.Context, id uuid.UUID) (*domain.MediaInboxItem, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	it, ok := m.items[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	return &it, nil
}

func (m *memRepo) GetMediaInboxItemBySHA256(_ context.Context, hash string) (*domain.MediaInboxItem, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id, ok := m.byHash[hash]
	if !ok {
		return nil, store.ErrNotFound
	}
	it := m.items[id]
	return &it, nil
}

func (m *memRepo) ListMediaInboxItems(_ context.Context, f store.MediaInboxFilter) ([]domain.MediaInboxItem, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []domain.MediaInboxItem{}
	for _, it := range m.items {
		if f.Status != "" && it.Status != f.Status {
			continue
		}
		if f.MediaKind != "" && it.MediaKind != f.MediaKind {
			continue
		}
		if f.DraftID != nil && (it.DraftID == nil || *it.DraftID != *f.DraftID) {
			continue
		}
		if f.CampaignID != nil && (it.CampaignID == nil || *it.CampaignID != *f.CampaignID) {
			continue
		}
		out = append(out, it)
	}
	return out, nil
}

func (m *memRepo) UpdateMediaInboxItem(_ context.Context, x *domain.MediaInboxItem) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.items[x.ID]; !ok {
		return store.ErrNotFound
	}
	x.UpdatedAt = time.Now().UTC()
	m.items[x.ID] = *x
	return nil
}

func (m *memRepo) DeleteMediaInboxItem(_ context.Context, id uuid.UUID) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	it, ok := m.items[id]
	if !ok {
		return store.ErrNotFound
	}
	delete(m.byHash, it.SHA256Hash)
	delete(m.items, id)
	return nil
}

func (m *memRepo) CountMediaInboxByStatus(_ context.Context) (map[domain.MediaInboxStatus]int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[domain.MediaInboxStatus]int{}
	for _, it := range m.items {
		out[it.Status]++
	}
	return out, nil
}

func (m *memRepo) GetDraft(_ context.Context, id uuid.UUID) (*domain.PlatformDraft, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.drafts[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	return &d, nil
}

func (m *memRepo) ListDrafts(_ context.Context, f store.DraftFilter) ([]store.DraftWithContext, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []store.DraftWithContext{}
	for _, d := range m.drafts {
		if f.Platform != "" && d.Platform != f.Platform {
			continue
		}
		post := m.posts[d.PostID]
		if f.CampaignID != nil && (post.CampaignID == nil || *post.CampaignID != *f.CampaignID) {
			continue
		}
		idea := m.ideas[post.IdeaID]
		out = append(out, store.DraftWithContext{PlatformDraft: d, Post: post, Idea: idea})
	}
	return out, nil
}

func (m *memRepo) CreateDraft(_ context.Context, x *domain.PlatformDraft) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if x.ID == uuid.Nil {
		x.ID = uuid.New()
	}
	if x.Version == 0 {
		x.Version = 1
	}
	if x.Status == "" {
		x.Status = domain.DraftDraft
	}
	m.drafts[x.ID] = *x
	return nil
}

func (m *memRepo) GetPost(_ context.Context, id uuid.UUID) (*domain.Post, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.posts[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	return &p, nil
}

func (m *memRepo) CreatePost(_ context.Context, x *domain.Post) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if x.ID == uuid.Nil {
		x.ID = uuid.New()
	}
	m.posts[x.ID] = *x
	return nil
}

func (m *memRepo) CreateIdea(_ context.Context, x *domain.Idea) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if x.ID == uuid.Nil {
		x.ID = uuid.New()
	}
	m.ideas[x.ID] = *x
	return nil
}

func (m *memRepo) GetCampaign(_ context.Context, id uuid.UUID) (*domain.Campaign, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.camps[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	return &c, nil
}

func (m *memRepo) GetCampaignBySlug(_ context.Context, slug string) (*domain.Campaign, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, c := range m.camps {
		if c.Slug == slug {
			cc := c
			return &cc, nil
		}
	}
	return nil, store.ErrNotFound
}

func (m *memRepo) ListCampaigns(_ context.Context, activeOnly bool) ([]domain.Campaign, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []domain.Campaign{}
	for _, c := range m.camps {
		if activeOnly && !c.Active {
			continue
		}
		out = append(out, c)
	}
	return out, nil
}

func (m *memRepo) GetFlowPrompt(_ context.Context, id uuid.UUID) (*domain.FlowPrompt, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.prompts[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	return &p, nil
}

type fakeEditor struct {
	repo *memRepo
}

func (f *fakeEditor) Edit(_ context.Context, id uuid.UUID, in review.EditInput, actor string) (*domain.PlatformDraft, error) {
	f.repo.mu.Lock()
	defer f.repo.mu.Unlock()
	d, ok := f.repo.drafts[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	if in.Text != nil {
		d.Text = *in.Text
	}
	if in.Hashtags != nil {
		d.Hashtags = *in.Hashtags
	}
	if in.Media != nil {
		d.Media = *in.Media
	}
	d.Version++
	d.UpdatedBy = actor
	f.repo.drafts[id] = d
	return &d, nil
}

func (f *fakeEditor) Submit(_ context.Context, id uuid.UUID, actor string) (*domain.PlatformDraft, error) {
	f.repo.mu.Lock()
	defer f.repo.mu.Unlock()
	d, ok := f.repo.drafts[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	d.Status = domain.DraftInReview
	d.UpdatedBy = actor
	f.repo.drafts[id] = d
	return &d, nil
}

// --- synthetic media fixture builders ---------------------------------------

func makePNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	img.Set(0, 0, color.RGBA{R: 12, G: 180, B: 220, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func makeJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 80}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func mp4Box(boxType string, payload []byte) []byte {
	var b bytes.Buffer
	_ = binary.Write(&b, binary.BigEndian, uint32(8+len(payload)))
	b.WriteString(boxType)
	b.Write(payload)
	return b.Bytes()
}

// makeMP4 creates a minimal valid ISO-BMFF MP4 file with ftyp, mvhd and tkhd
// carrying the requested width, height and duration.
func makeMP4(width, height uint32, durationSec uint32, salt byte) []byte {
	ftypPayload := []byte("isom\x00\x00\x02\x00isommp41")
	ftyp := mp4Box("ftyp", ftypPayload)

	// mvhd v0: 4 bytes version/flags + 4 ctime + 4 mtime + 4 timescale + 4 duration + padding
	mvhdPayload := make([]byte, 100)
	binary.BigEndian.PutUint32(mvhdPayload[12:16], 1000)
	binary.BigEndian.PutUint32(mvhdPayload[16:20], durationSec*1000)
	mvhd := mp4Box("mvhd", mvhdPayload)

	// tkhd v0: width at offset 76, height at offset 80 (16.16 fixed point)
	tkhdPayload := make([]byte, 84)
	tkhdPayload[0] = 0 // version 0
	tkhdPayload[3] = 3 // flags
	binary.BigEndian.PutUint32(tkhdPayload[76:80], width<<16)
	binary.BigEndian.PutUint32(tkhdPayload[80:84], height<<16)
	tkhd := mp4Box("tkhd", tkhdPayload)
	trak := mp4Box("trak", tkhd)

	moov := mp4Box("moov", append(mvhd, trak...))
	mdat := mp4Box("mdat", []byte{salt, 0x01, 0x02, 0x03})

	out := append(ftyp, moov...)
	return append(out, mdat...)
}

func ebmlElem(id []byte, body []byte) []byte {
	var b bytes.Buffer
	b.Write(id)
	n := len(body)
	switch {
	case n < 0x7f:
		b.WriteByte(byte(0x80 | n))
	default:
		b.WriteByte(byte(0x40 | (n >> 8)))
		b.WriteByte(byte(n & 0xff))
	}
	b.Write(body)
	return b.Bytes()
}

// makeWebM creates a minimal EBML WebM stream with Info (TimecodeScale, Duration)
// and Tracks/TrackEntry/Video (PixelWidth, PixelHeight).
func makeWebM(width, height uint16, durationMs float32) []byte {
	docType := ebmlElem([]byte{0x42, 0x82}, []byte("webm"))
	ebmlHdr := ebmlElem([]byte{0x1a, 0x45, 0xdf, 0xa3}, docType)

	tcBytes := make([]byte, 4)
	binary.BigEndian.PutUint32(tcBytes, 1_000_000)
	tcScale := ebmlElem([]byte{0x2a, 0xd7, 0xb1}, tcBytes)

	durBytes := make([]byte, 4)
	binary.BigEndian.PutUint32(durBytes, math.Float32bits(durationMs))
	durElem := ebmlElem([]byte{0x44, 0x89}, durBytes)
	info := ebmlElem([]byte{0x15, 0x49, 0xa9, 0x66}, append(tcScale, durElem...))

	wBytes := make([]byte, 2)
	binary.BigEndian.PutUint16(wBytes, width)
	hBytes := make([]byte, 2)
	binary.BigEndian.PutUint16(hBytes, height)
	video := ebmlElem([]byte{0xe0}, append(ebmlElem([]byte{0xb0}, wBytes), ebmlElem([]byte{0xba}, hBytes)...))
	trackEntry := ebmlElem([]byte{0xae}, video)
	tracks := ebmlElem([]byte{0x16, 0x54, 0xae, 0x6b}, trackEntry)

	seg := ebmlElem([]byte{0x18, 0x53, 0x80, 0x67}, append(info, tracks...))
	return append(ebmlHdr, seg...)
}

// --- tests ------------------------------------------------------------------

func TestMagicBytesAndMetadataExtraction(t *testing.T) {
	dir := t.TempDir()

	// PNG 1080x1920
	pngBytes := makePNG(t, 1080, 1920)
	mime, ext, kind, err := DetectMediaType(pngBytes)
	if err != nil || mime != "image/png" || ext != ".png" || kind != domain.MediaKindImage {
		t.Fatalf("PNG detect: mime=%q ext=%q kind=%q err=%v", mime, ext, kind, err)
	}
	pngPath := filepath.Join(dir, "sample.png")
	_ = os.WriteFile(pngPath, pngBytes, 0o640)
	meta := ExtractMetadata(pngPath, mime)
	if meta.Width != 1080 || meta.Height != 1920 || meta.AspectRatio != "9:16" {
		t.Fatalf("PNG metadata = %+v", meta)
	}

	// JPEG 1920x1080
	jpgBytes := makeJPEG(t, 1920, 1080)
	mime, ext, kind, err = DetectMediaType(jpgBytes)
	if err != nil || mime != "image/jpeg" || ext != ".jpg" || kind != domain.MediaKindImage {
		t.Fatalf("JPEG detect: mime=%q ext=%q kind=%q err=%v", mime, ext, kind, err)
	}
	jpgPath := filepath.Join(dir, "sample.jpg")
	_ = os.WriteFile(jpgPath, jpgBytes, 0o640)
	meta = ExtractMetadata(jpgPath, mime)
	if meta.Width != 1920 || meta.Height != 1080 || meta.AspectRatio != "16:9" {
		t.Fatalf("JPEG metadata = %+v", meta)
	}

	// MP4 1080x1920 8s
	mp4Bytes := makeMP4(1080, 1920, 8, 0x10)
	mime, ext, kind, err = DetectMediaType(mp4Bytes)
	if err != nil || mime != "video/mp4" || ext != ".mp4" || kind != domain.MediaKindVideo {
		t.Fatalf("MP4 detect: mime=%q ext=%q kind=%q err=%v", mime, ext, kind, err)
	}
	mp4Path := filepath.Join(dir, "sample.mp4")
	_ = os.WriteFile(mp4Path, mp4Bytes, 0o640)
	meta = ExtractMetadata(mp4Path, mime)
	if meta.Width != 1080 || meta.Height != 1920 || meta.AspectRatio != "9:16" || meta.DurationSec != 8.0 {
		t.Fatalf("MP4 metadata = %+v", meta)
	}

	// WebM 1920x1080 5.5s
	webmBytes := makeWebM(1920, 1080, 5500)
	mime, ext, kind, err = DetectMediaType(webmBytes)
	if err != nil || mime != "video/webm" || ext != ".webm" || kind != domain.MediaKindVideo {
		t.Fatalf("WebM detect: mime=%q ext=%q kind=%q err=%v", mime, ext, kind, err)
	}
	webmPath := filepath.Join(dir, "sample.webm")
	_ = os.WriteFile(webmPath, webmBytes, 0o640)
	meta = ExtractMetadata(webmPath, mime)
	if meta.Width != 1920 || meta.Height != 1080 || meta.AspectRatio != "16:9" || meta.DurationSec != 5.5 {
		t.Fatalf("WebM metadata = %+v", meta)
	}

	// Fake MP4 (HTML/script disguised as .mp4) must be rejected.
	if _, _, _, err := DetectMediaType([]byte("<html><script>alert(1)</script></html>")); !errors.Is(err, ErrUnsupportedMedia) {
		t.Fatalf("expected ErrUnsupportedMedia for HTML, got %v", err)
	}
	if _, _, _, err := DetectMediaType(nil); !errors.Is(err, ErrEmptyFile) {
		t.Fatalf("expected ErrEmptyFile, got %v", err)
	}
}

func TestIngestDuplicateSizeLimitAndAutoTriggers(t *testing.T) {
	repo := newMemRepo()
	editor := &fakeEditor{repo: repo}
	storageDir := t.TempDir()

	// Mock ElevenLabs server returning synthetic MP3 bytes.
	const testHeaderVal = "el-mock-header-001"
	var gotHeader string
	ttsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHeader = r.Header.Get("xi-api-key")
		w.Header().Set("Content-Type", "audio/mpeg")
		_, _ = w.Write([]byte("ID3\x03\x00\x00\x00\x00\x00\x00mock-mp3-data"))
	}))
	defer ttsSrv.Close()

	voClient := NewElevenLabsClient(ElevenLabsOptions{
		Credential:     testHeaderVal,
		DefaultVoiceID: "voice-zenit",
		BaseURL:        ttsSrv.URL,
		StorageDir:     storageDir,
		HTTPClient:     ttsSrv.Client(),
	})

	svc, err := New(Options{
		Store:     repo,
		Review:    editor,
		Voiceover: voClient,
		Brand: func() brand.Config {
			return brand.Config{Name: "Zenit Hosting", DefaultHashtags: []string{"ZenitHosting"}}
		},
		StorageDir: storageDir,
		MaxBytes:   2048,
	})
	if err != nil {
		t.Fatal(err)
	}

	campID := uuid.New()
	repo.camps[campID] = domain.Campaign{ID: campID, Slug: "veo-launch", Name: "Veo Launch", Active: true}
	promptID := uuid.New()
	repo.prompts[promptID] = domain.FlowPrompt{
		ID:                promptID,
		CampaignID:        &campID,
		Title:             "Minecraft Modpack Server Clip",
		TargetPlatform:    "tiktok",
		AspectRatio:       "9:16",
		VoiceoverScript:   "Starte jetzt deinen Minecraft Modpack Server bei Zenit Hosting.",
		SuggestedHashtags: []string{"ZenitHosting", "Minecraft"},
	}

	mp4 := makeMP4(1080, 1920, 8, 0x22)
	item, err := svc.Ingest(context.Background(), IngestRequest{
		Reader:       bytes.NewReader(mp4),
		OriginalName: "veo-launch_clip.mp4",
		Source:       domain.MediaSourceUpload,
		FlowPromptID: &promptID,
		Options: domain.MediaInboxOptions{
			AutoMatch:     true,
			AutoVoiceover: true,
			AutoCaptions:  true,
			AutoQueue:     true,
		},
		Actor: "editor1",
	})
	if err != nil {
		t.Fatalf("Ingest failed: %v", err)
	}
	if item.Status != domain.MediaInboxQueued {
		t.Fatalf("status = %s, want QUEUED", item.Status)
	}
	if item.DraftID == nil || item.CampaignID == nil || *item.CampaignID != campID {
		t.Fatalf("missing draft/campaign link: draft=%v camp=%v", item.DraftID, item.CampaignID)
	}
	if gotHeader != testHeaderVal {
		t.Fatalf("ElevenLabs header mismatch: got %q", gotHeader)
	}
	if item.Triggers.Voiceover == nil || item.Triggers.Voiceover.Status != "COMPLETED" || item.VoiceoverURL == "" {
		t.Fatalf("expected completed voiceover trigger: %+v", item.Triggers.Voiceover)
	}
	if item.Triggers.Captions == nil || len(item.Triggers.Captions.Hashtags) == 0 {
		t.Fatalf("expected captions trigger: %+v", item.Triggers.Captions)
	}
	if item.Triggers.ReviewQueue == nil || item.Triggers.ReviewQueue.Status != "QUEUED" {
		t.Fatalf("expected review queue trigger: %+v", item.Triggers.ReviewQueue)
	}

	// Draft must be IN_REVIEW and contain the media attachment + voiceover.
	draft := repo.drafts[*item.DraftID]
	if draft.Status != domain.DraftInReview {
		t.Fatalf("draft status = %s, want IN_REVIEW", draft.Status)
	}
	var dm DraftMedia
	if err := json.Unmarshal(draft.Media, &dm); err != nil {
		t.Fatalf("unmarshal draft.Media: %v", err)
	}
	if len(dm.Attachments) != 1 || dm.Attachments[0].ID != item.ID || dm.Voiceover == nil {
		t.Fatalf("unexpected draft media: %+v", dm)
	}

	// Duplicate hash must return ErrDuplicate with ExistingID.
	_, err = svc.Ingest(context.Background(), IngestRequest{
		Reader:       bytes.NewReader(mp4),
		OriginalName: "copy.mp4",
		Actor:        "editor1",
	})
	var dupErr *DuplicateError
	if !errors.As(err, &dupErr) || dupErr.ExistingID != item.ID {
		t.Fatalf("expected DuplicateError referencing %s, got %v", item.ID, err)
	}

	// Oversized file must fail with ErrFileTooLarge.
	huge := append(makeMP4(1080, 1920, 8, 0x33), bytes.Repeat([]byte{0x41}, 3000)...)
	if _, err := svc.Ingest(context.Background(), IngestRequest{
		Reader:       bytes.NewReader(huge),
		OriginalName: "huge.mp4",
	}); !errors.Is(err, ErrFileTooLarge) {
		t.Fatalf("expected ErrFileTooLarge, got %v", err)
	}
}

func TestWatchFolderScanAndAutoMatch(t *testing.T) {
	repo := newMemRepo()
	editor := &fakeEditor{repo: repo}
	storageDir := t.TempDir()
	watchDir := t.TempDir()

	// Prepare an open draft in a campaign so watch folder auto-matches it.
	campID := uuid.New()
	repo.camps[campID] = domain.Campaign{ID: campID, Slug: "rust-wipe", Name: "Rust Wipe", Active: true}
	ideaID := uuid.New()
	repo.ideas[ideaID] = domain.Idea{ID: ideaID, CampaignID: &campID, Title: "Rust Wipe Teaser", Status: domain.IdeaAccepted}
	postID := uuid.New()
	repo.posts[postID] = domain.Post{ID: postID, IdeaID: ideaID, CampaignID: &campID}
	draftID := uuid.New()
	repo.drafts[draftID] = domain.PlatformDraft{
		ID:       draftID,
		PostID:   postID,
		Platform: domain.PlatformMeta,
		Status:   domain.DraftDraft,
		Version:  1,
	}

	svc, err := New(Options{
		Store:        repo,
		Review:       editor,
		StorageDir:   storageDir,
		WatchDir:     watchDir,
		PollInterval: 50 * time.Millisecond,
		SettleDelay:  0,
		WatchDefaults: domain.MediaInboxOptions{
			AutoMatch:     true,
			AutoVoiceover: true, // unconfigured -> SKIPPED cleanly
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Drop: 1 valid MP4 matching campaign slug, 1 fake MP4, 1 .part file (ignored), 1 dotfile (ignored).
	validPath := filepath.Join(watchDir, "rust-wipe_flow.mp4")
	if err := os.WriteFile(validPath, makeMP4(1080, 1920, 6, 0x55), 0o640); err != nil {
		t.Fatal(err)
	}
	fakePath := filepath.Join(watchDir, "bad_video.mp4")
	if err := os.WriteFile(fakePath, []byte("not-a-real-mp4"), 0o640); err != nil {
		t.Fatal(err)
	}
	partPath := filepath.Join(watchDir, "downloading.mp4.part")
	if err := os.WriteFile(partPath, makeMP4(1080, 1920, 6, 0x56), 0o640); err != nil {
		t.Fatal(err)
	}
	dotPath := filepath.Join(watchDir, ".hidden.mp4")
	if err := os.WriteFile(dotPath, makeMP4(1080, 1920, 6, 0x57), 0o640); err != nil {
		t.Fatal(err)
	}

	sum, err := svc.ScanOnce(context.Background())
	if err != nil {
		t.Fatalf("ScanOnce: %v", err)
	}
	if sum.Ingested != 1 || sum.Rejected != 1 || sum.Skipped < 2 {
		t.Fatalf("unexpected scan summary: %+v", sum)
	}

	// Verify processed/ and rejected/ moves.
	if _, err := os.Stat(filepath.Join(watchDir, "processed", "rust-wipe_flow.mp4")); err != nil {
		t.Fatalf("valid file not moved to processed/: %v", err)
	}
	if _, err := os.Stat(filepath.Join(watchDir, "rejected", "bad_video.mp4")); err != nil {
		t.Fatalf("invalid file not moved to rejected/: %v", err)
	}
	if _, err := os.Stat(partPath); err != nil {
		t.Fatalf(".part file should remain untouched: %v", err)
	}

	items, err := svc.List(context.Background(), store.MediaInboxFilter{})
	if err != nil || len(items) != 1 {
		t.Fatalf("expected 1 ingested item, got %d (%v)", len(items), err)
	}
	if items[0].DraftID == nil || *items[0].DraftID != draftID {
		t.Fatalf("expected auto-match to draft %s, got %v", draftID, items[0].DraftID)
	}
	if items[0].Status != domain.MediaInboxAssigned {
		t.Fatalf("expected ASSIGNED status, got %s", items[0].Status)
	}
	if items[0].Triggers.Voiceover == nil || items[0].Triggers.Voiceover.Status != "SKIPPED" {
		t.Fatalf("expected SKIPPED voiceover when unconfigured, got %+v", items[0].Triggers.Voiceover)
	}
}

func TestElevenLabsErrorRedactsCredential(t *testing.T) {
	const testVal = "el-redaction-probe-999"
	client := NewElevenLabsClient(ElevenLabsOptions{
		Credential: testVal,
		BaseURL:    "http://127.0.0.1:1/" + testVal,
		StorageDir: t.TempDir(),
	})
	_, err := client.Synthesize(context.Background(), VoiceoverRequest{
		ItemID: uuid.New(),
		Text:   "Hallo Welt",
	})
	if err == nil {
		t.Fatal("expected network error")
	}
	if strings.Contains(err.Error(), testVal) {
		t.Fatalf("error leaked credential: %v", err)
	}
}
