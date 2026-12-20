package media

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/mcp"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/mcp/mcptest"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media/provider"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

type fakeSecrets struct {
	keys    map[string]string
	secrets map[string]mcp.ServerSecret
	keyErr  error
}

func (f *fakeSecrets) MediaProviderKey(_ context.Context, id string) (string, error) {
	if f.keyErr != nil {
		return "", f.keyErr
	}
	return f.keys[id], nil
}

func (f *fakeSecrets) HasMediaProviderKey(_ context.Context, id string) (bool, error) {
	if f.keyErr != nil {
		return false, f.keyErr
	}
	return f.keys[id] != "", nil
}

func (f *fakeSecrets) MCPSecret(_ context.Context, id string) (mcp.ServerSecret, error) {
	return f.secrets[id], nil
}

func (f *fakeSecrets) HasMCPSecret(_ context.Context, id string) (bool, error) {
	s, ok := f.secrets[id]
	return ok && (s.Token != "" || len(s.Headers) > 0 || len(s.Env) > 0), nil
}

func TestMuxerUnavailableGraceful(t *testing.T) {
	m := NewMuxer(WithFFmpegBinary("zenitcast-definitely-missing-ffmpeg-binary"))
	if m.Available() {
		t.Fatal("expected missing ffmpeg binary to report Available() == false")
	}

	tmp := t.TempDir()
	err := m.Mux(
		context.Background(),
		filepath.Join(tmp, "v.mp4"),
		filepath.Join(tmp, "a.wav"),
		filepath.Join(tmp, "out.mp4"),
	)
	if !errors.Is(err, ErrFFmpegUnavailable) {
		t.Fatalf("expected ErrFFmpegUnavailable, got %v", err)
	}

	empty := NewMuxer(WithFFmpegBinary(""))
	if empty.Available() {
		t.Fatal("expected empty binary override to report Available() == false")
	}

	var nilMuxer *Muxer
	if nilMuxer.Available() {
		t.Fatal("expected nil muxer to report Available() == false")
	}
}

func TestMuxerRejectsRelativePaths(t *testing.T) {
	// Use the current test binary itself solely to pass Available() for input validation check.
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	m := NewMuxer(WithFFmpegBinary(exe))
	if !m.Available() {
		t.Fatal("expected executable path to be available")
	}
	if err := m.Mux(context.Background(), "-flag.mp4", "a.wav", "out.mp4"); !errors.Is(err, ErrInvalidMedia) {
		t.Fatalf("expected ErrInvalidMedia for non-absolute paths, got %v", err)
	}
}

func TestTailBufferBounds(t *testing.T) {
	tb := newTailBuffer(8)
	_, _ = tb.Write([]byte("12345"))
	_, _ = tb.Write([]byte("67890"))
	if got := tb.String(); got != "34567890" {
		t.Fatalf("got %q, want %q", got, "34567890")
	}
	_, _ = tb.Write([]byte("abcdefghij"))
	if got := tb.String(); got != "cdefghij" {
		t.Fatalf("got %q, want %q", got, "cdefghij")
	}
}

func TestServiceCapabilitiesAndNoSecretLeak(t *testing.T) {
	const superSecret = "sk-supersecretkey1234567890"
	secrets := &fakeSecrets{
		keys: map[string]string{
			"openai": superSecret,
		},
	}
	svc := NewService(ServiceOptions{
		Config: func() Config {
			return Config{
				Providers: map[string]ProviderConfig{
					"openai": {Enabled: true, TimeoutSeconds: 60},
					"gemini": {Enabled: false},
					"custom": {Enabled: true, BaseURL: "http://127.0.0.1:8188", AllowPrivate: true},
				},
				MCPServers: []mcp.ServerConfig{
					{
						ID:           "comfy",
						Name:         "ComfyUI MCP",
						Enabled:      true,
						Transport:    mcp.TransportStreamableHTTP,
						URL:          "https://mcp.example.com",
						AllowedTools: []string{"generate_image"},
					},
				},
			}
		},
		Secrets: secrets,
		Muxer:   NewMuxer(WithFFmpegBinary("")),
		UseStub: true,
	})
	defer svc.Close()

	caps := svc.Capabilities(context.Background())
	if caps.FFmpegAvailable {
		t.Fatal("expected FFmpegAvailable == false")
	}
	found := map[string]domain.MediaProviderInfo{}
	for _, p := range caps.Providers {
		found[p.ID] = p
		if strings.Contains(p.Error, superSecret) || strings.Contains(p.DisplayName, superSecret) {
			t.Fatalf("secret leaked in provider info for %s", p.ID)
		}
	}
	if !found["openai"].Enabled || !found["openai"].Configured {
		t.Fatalf("expected openai enabled+configured, got %+v", found["openai"])
	}
	if found["gemini"].Enabled || found["gemini"].Configured {
		t.Fatalf("expected gemini disabled+unconfigured, got %+v", found["gemini"])
	}
	if !found["custom"].Configured || !found["custom"].AllowPrivate {
		t.Fatalf("expected custom configured+allowPrivate, got %+v", found["custom"])
	}
	if !found["stub"].Enabled || !found["stub"].Configured {
		t.Fatalf("expected stub enabled+configured, got %+v", found["stub"])
	}
	if len(caps.MCPServers) != 1 || caps.MCPServers[0].ID != "comfy" {
		t.Fatalf("unexpected MCP servers: %+v", caps.MCPServers)
	}
}

func TestServiceStubRoutingAndVoices(t *testing.T) {
	svc := NewService(ServiceOptions{
		UseStub: true,
		Muxer:   NewMuxer(WithFFmpegBinary("")),
	})
	defer svc.Close()

	voices, err := svc.ListVoices(context.Background(), "stub")
	if err != nil {
		t.Fatalf("ListVoices(stub): %v", err)
	}
	if len(voices) == 0 {
		t.Fatal("expected stub voices to be non-empty")
	}

	reg, _, err := svc.buildRegistry(context.Background(), Config{
		MCPServers: []mcp.ServerConfig{
			{
				ID:           "local",
				Enabled:      true,
				Transport:    mcp.TransportStreamableHTTP,
				URL:          "https://mcp.example.com",
				AllowedTools: []string{"gen_img"},
				ToolMappings: map[string]mcp.ToolMapping{
					"gen_img": {Kind: "image", PromptArg: "prompt"},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("buildRegistry: %v", err)
	}

	out, err := reg.GenerateImageWithFallback(context.Background(), "", provider.ImageRequest{
		Prompt:      "a clean minimalist studio photo",
		AspectRatio: "16:9",
	})
	if err != nil {
		t.Fatalf("stub image generation failed: %v", err)
	}
	if out.MIMEType != "image/png" || len(out.Data) == 0 {
		t.Fatalf("unexpected stub image output: mime=%q len=%d", out.MIMEType, len(out.Data))
	}

	// Verify MCP allowlist enforcement via registry resolver.
	if _, err := reg.Resolve(provider.KindImage, "mcp:local:forbidden_tool", "", false); !errors.Is(err, mcp.ErrToolNotAllowed) {
		t.Fatalf("expected ErrToolNotAllowed, got %v", err)
	}
	cands, err := reg.Resolve(provider.KindImage, "mcp:local:gen_img", "", false)
	if err != nil || len(cands) == 0 || cands[0].ID() != "mcp:local:gen_img" {
		t.Fatalf("expected allowed MCP bridge candidate, got cands=%v err=%v", cands, err)
	}
}

func TestResolveGenerateSource(t *testing.T) {
	vidID := uuid.New()
	audID := uuid.New()

	cases := []struct {
		name     string
		req      GenerateInput
		wantSrc  domain.MediaSource
		wantProv string
		wantSID  string
		wantTool string
	}{
		{
			name:     "direct provider",
			req:      GenerateInput{Kind: domain.MediaKindImage, Provider: "openai", Prompt: "cat"},
			wantSrc:  domain.MediaSourceAI,
			wantProv: "openai",
		},
		{
			name:     "explicit mcp fields",
			req:      GenerateInput{Kind: domain.MediaKindImage, MCPServerID: "srv", MCPTool: "draw", Prompt: "cat"},
			wantSrc:  domain.MediaSourceMCP,
			wantProv: "mcp:srv:draw",
			wantSID:  "srv",
			wantTool: "draw",
		},
		{
			name:     "mcp target in provider string",
			req:      GenerateInput{Kind: domain.MediaKindImage, Provider: "mcp:srv:draw", Prompt: "cat"},
			wantSrc:  domain.MediaSourceMCP,
			wantProv: "mcp:srv:draw",
			wantSID:  "srv",
			wantTool: "draw",
		},
		{
			name: "mux only",
			req: GenerateInput{
				Kind:               domain.MediaKindVideo,
				SourceAssetID:      &vidID,
				AttachAudioAssetID: &audID,
				MuxWithVideo:       true,
			},
			wantSrc: domain.MediaSourceMux,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src, prov, sid, tool := resolveGenerateSource(tc.req)
			if src != tc.wantSrc || prov != tc.wantProv || sid != tc.wantSID || tool != tc.wantTool {
				t.Fatalf("got (%q,%q,%q,%q), want (%q,%q,%q,%q)", src, prov, sid, tool, tc.wantSrc, tc.wantProv, tc.wantSID, tc.wantTool)
			}
		})
	}
}

func TestRedactSecrets(t *testing.T) {
	raw := "failed calling api with sk-abc123def456ghi789 and Bearer my-tok-999 and ?api_key=xyz123&ok=1 and explicit=mysecretval"
	got := redactSecrets(raw, "mysecretval")
	for _, leaked := range []string{"sk-abc123def456ghi789", "my-tok-999", "xyz123", "mysecretval"} {
		if strings.Contains(got, leaked) {
			t.Fatalf("expected %q to be redacted in %q", leaked, got)
		}
	}
}

func TestMCPStatusToDomain(t *testing.T) {
	now := time.Now().UTC()
	st := mcpStatusToDomain(mcp.ServerStatus{
		ID:           "s1",
		Name:         "Server 1",
		Enabled:      true,
		Transport:    mcp.TransportStreamableHTTP,
		Configured:   true,
		Healthy:      true,
		Message:      "ok with Bearer topsecret123",
		ProbedAt:     &now,
		AllowedTools: []string{"t1"},
		Tools: []mcp.Tool{
			{Name: "t1", Kind: "video", Allowed: true},
			{Name: "t2", Kind: "unknown", Allowed: false},
		},
	})
	if st.Transport != "streamable-http" || len(st.Tools) != 2 {
		t.Fatalf("unexpected converted status: %+v", st)
	}
	if strings.Contains(st.Message, "topsecret123") {
		t.Fatalf("secret leaked in MCP status message: %q", st.Message)
	}
	if st.Tools[0].Kind != domain.MediaKindVideo || st.Tools[1].Kind != domain.MediaKindImage {
		t.Fatalf("unexpected tool kinds: %+v", st.Tools)
	}
}

func TestBuildStorageKeyAndAltText(t *testing.T) {
	dID := uuid.New()
	aID := uuid.New()
	key := buildStorageKey(dID, aID, "png")
	if !strings.HasPrefix(key, "drafts/"+dID.String()+"/") || !strings.HasSuffix(key, "/"+aID.String()+".png") {
		t.Fatalf("unexpected key %q", key)
	}
	if got := defaultAltText(domain.MediaKindImage, ""); got != "Generated image" {
		t.Fatalf("unexpected default image alt text: %q", got)
	}
	if got := defaultAltText(domain.MediaKindVideo, "   \t\n  "); got != "Generated video" {
		t.Fatalf("unexpected default video alt text: %q", got)
	}
	if got := defaultAltText(domain.MediaKindAudio, "spoken voiceover"); got != "" {
		t.Fatalf("expected empty default audio alt text, got %q", got)
	}
	if got := defaultAltText(domain.MediaKindImage, "  calm   coastal\n\tlighthouse   "); got != "calm coastal lighthouse" {
		t.Fatalf("expected collapsed alt text, got %q", got)
	}
	exact := strings.Repeat("a", 200)
	if got := defaultAltText(domain.MediaKindImage, exact); got != exact {
		t.Fatalf("expected 200-rune prompt to remain unchanged, got len=%d", len([]rune(got)))
	}
	long := strings.Repeat("ä", 250)
	gotLong := defaultAltText(domain.MediaKindVideo, long)
	if gotLen := len([]rune(gotLong)); gotLen != 200 {
		t.Fatalf("expected truncated alt text length 200, got %d", gotLen)
	}
	if !strings.HasSuffix(gotLong, "…") {
		t.Fatalf("expected truncated alt text to end with ellipsis, got %q", gotLong)
	}
}

type fakeMediaStore struct {
	mu     sync.Mutex
	drafts map[uuid.UUID]*domain.PlatformDraft
	assets map[uuid.UUID]*domain.MediaAsset
	syncs  int
}

func newFakeMediaStore(drafts ...*domain.PlatformDraft) *fakeMediaStore {
	f := &fakeMediaStore{
		drafts: make(map[uuid.UUID]*domain.PlatformDraft, len(drafts)),
		assets: make(map[uuid.UUID]*domain.MediaAsset),
	}
	for _, d := range drafts {
		cp := *d
		f.drafts[cp.ID] = &cp
	}
	return f
}

func (f *fakeMediaStore) GetDraft(_ context.Context, id uuid.UUID) (*domain.PlatformDraft, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	d, ok := f.drafts[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	cp := *d
	return &cp, nil
}

func (f *fakeMediaStore) GetMediaAsset(_ context.Context, id uuid.UUID) (*domain.MediaAsset, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	a, ok := f.assets[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	cp := cloneAsset(a)
	return &cp, nil
}

func (f *fakeMediaStore) ListMediaAssetsByDraft(_ context.Context, draftID uuid.UUID) ([]domain.MediaAsset, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []domain.MediaAsset
	for _, a := range f.assets {
		if a.DraftID == draftID {
			out = append(out, cloneAsset(a))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].SortOrder != out[j].SortOrder {
			return out[i].SortOrder < out[j].SortOrder
		}
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID.String() < out[j].ID.String()
	})
	return out, nil
}

func (f *fakeMediaStore) CreateMediaAsset(_ context.Context, x *domain.MediaAsset) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if x.ID == uuid.Nil {
		x.ID = uuid.New()
	}
	if x.Status == "" {
		x.Status = domain.MediaStatusQueued
	}
	if x.AudioMode == "" {
		x.AudioMode = domain.AudioModeNone
	}
	now := time.Now().UTC()
	if x.CreatedAt.IsZero() {
		x.CreatedAt = now
	}
	if x.UpdatedAt.IsZero() {
		x.UpdatedAt = x.CreatedAt
	}
	cp := cloneAsset(x)
	f.assets[cp.ID] = &cp
	return nil
}

func (f *fakeMediaStore) UpdateMediaAssetStatus(_ context.Context, id uuid.UUID, status domain.MediaStatus, errMsg string) (*domain.MediaAsset, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	a, ok := f.assets[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	a.Status = status
	a.Error = errMsg
	a.UpdatedAt = time.Now().UTC()
	cp := cloneAsset(a)
	return &cp, nil
}

func (f *fakeMediaStore) UpdateMediaAssetResult(_ context.Context, id uuid.UUID, r store.MediaAssetResult) (*domain.MediaAsset, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	a, ok := f.assets[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	a.Status = r.Status
	a.StorageKey = r.StorageKey
	a.MIMEType = r.MIMEType
	a.SizeBytes = r.SizeBytes
	a.Width = r.Width
	a.Height = r.Height
	a.DurationMS = r.DurationMS
	a.SHA256 = r.SHA256
	a.Error = r.Error
	a.UpdatedAt = time.Now().UTC()
	cp := cloneAsset(a)
	return &cp, nil
}

func (f *fakeMediaStore) UpdateMediaAssetMeta(_ context.Context, id uuid.UUID, m store.MediaAssetMeta) (*domain.MediaAsset, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	a, ok := f.assets[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	a.AltText = m.AltText
	a.Selected = m.Selected
	a.SortOrder = m.SortOrder
	a.UpdatedAt = time.Now().UTC()
	cp := cloneAsset(a)
	return &cp, nil
}

func (f *fakeMediaStore) DeleteMediaAsset(_ context.Context, id uuid.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.assets[id]; !ok {
		return store.ErrNotFound
	}
	delete(f.assets, id)
	return nil
}

func (f *fakeMediaStore) CountMediaAssetsByDraft(_ context.Context, draftID uuid.UUID) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, a := range f.assets {
		if a.DraftID == draftID {
			n++
		}
	}
	return n, nil
}

func (f *fakeMediaStore) SyncDraftMedia(_ context.Context, draftID uuid.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	d, ok := f.drafts[draftID]
	if !ok {
		return store.ErrNotFound
	}
	var list []domain.MediaAsset
	for _, a := range f.assets {
		if a.DraftID == draftID && a.Selected && a.Status == domain.MediaStatusReady {
			list = append(list, cloneAsset(a))
		}
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].SortOrder != list[j].SortOrder {
			return list[i].SortOrder < list[j].SortOrder
		}
		if !list[i].CreatedAt.Equal(list[j].CreatedAt) {
			return list[i].CreatedAt.Before(list[j].CreatedAt)
		}
		return list[i].ID.String() < list[j].ID.String()
	})
	if len(list) == 0 {
		d.Media = nil
	} else {
		atts := make([]domain.MediaAttachment, len(list))
		for i, a := range list {
			atts[i] = domain.MediaAttachment{
				AssetID: a.ID, Kind: a.Kind, MIMEType: a.MIMEType,
				AltText: a.AltText, Transcript: a.Transcript,
				Width: a.Width, Height: a.Height, DurationMS: a.DurationMS, SortOrder: a.SortOrder,
			}
		}
		raw, err := json.Marshal(atts)
		if err != nil {
			return err
		}
		d.Media = raw
	}
	f.syncs++
	return nil
}

func (f *fakeMediaStore) ListExpiredMediaAssets(_ context.Context, before time.Time, limit int) ([]domain.MediaAsset, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []domain.MediaAsset
	for _, a := range f.assets {
		if a.CreatedAt.Before(before) {
			out = append(out, cloneAsset(a))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID.String() < out[j].ID.String()
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (f *fakeMediaStore) FailStuckMediaAssets(_ context.Context, olderThan time.Time, message string) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, a := range f.assets {
		if (a.Status == domain.MediaStatusQueued || a.Status == domain.MediaStatusGenerating) && a.UpdatedAt.Before(olderThan) {
			a.Status = domain.MediaStatusFailed
			a.Error = message
			a.UpdatedAt = time.Now().UTC()
			n++
		}
	}
	return n, nil
}

func (f *fakeMediaStore) syncCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.syncs
}

func cloneAsset(a *domain.MediaAsset) domain.MediaAsset {
	cp := *a
	if a.SourceAssetID != nil {
		id := *a.SourceAssetID
		cp.SourceAssetID = &id
	}
	if a.AttachedAudioAssetID != nil {
		id := *a.AttachedAudioAssetID
		cp.AttachedAudioAssetID = &id
	}
	return cp
}

func testPNGBytes(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.SetRGBA(0, 0, color.RGBA{R: 10, G: 120, B: 220, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func waitForAsset(t *testing.T, svc *Service, id uuid.UUID) *domain.MediaAsset {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		a, err := svc.GetAsset(context.Background(), id)
		if err != nil {
			t.Fatalf("GetAsset(%s): %v", id, err)
		}
		if a.Status == domain.MediaStatusReady || a.Status == domain.MediaStatusFailed {
			return a
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for asset %s", id)
	return nil
}

func counterValue(t *testing.T, reg *prometheus.Registry, name string, wantLabels map[string]string) float64 {
	t.Helper()
	mfs, err := reg.Gather()
	if err != nil {
		t.Fatalf("reg.Gather: %v", err)
	}
	for _, mf := range mfs {
		if mf.GetName() != name {
			continue
		}
		for _, m := range mf.GetMetric() {
			match := true
			for k, v := range wantLabels {
				found := false
				for _, lp := range m.GetLabel() {
					if lp.GetName() == k && lp.GetValue() == v {
						found = true
						break
					}
				}
				if !found {
					match = false
					break
				}
			}
			if match {
				return m.GetCounter().GetValue()
			}
		}
	}
	return 0
}

func TestServiceAsyncLifecycleAndMetrics(t *testing.T) {
	ctx := context.Background()
	draft := &domain.PlatformDraft{ID: uuid.New(), Platform: "mastodon", Text: "Hello ZenitCast"}
	ms := newFakeMediaStore(draft)
	storage, err := NewLocalStorage(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var cfgMu sync.RWMutex
	cfg := Config{
		Defaults: DefaultsConfig{
			RetentionDays: 30,
		},
	}
	svc := NewService(ServiceOptions{
		Storage: storage,
		Config: func() Config {
			cfgMu.RLock()
			defer cfgMu.RUnlock()
			return cfg
		},
		Muxer:   NewMuxer(WithFFmpegBinary("")),
		UseStub: true,
	}).withStore(ms)
	defer svc.Close()

	reg := prometheus.NewRegistry()
	if err := svc.RegisterMetrics(reg); err != nil {
		t.Fatalf("RegisterMetrics: %v", err)
	}
	// Repeated registration on the same service and nil registerer are safe no-ops.
	if err := svc.RegisterMetrics(reg); err != nil {
		t.Fatalf("second RegisterMetrics: %v", err)
	}
	if err := svc.RegisterMetrics(nil); err != nil {
		t.Fatalf("RegisterMetrics(nil): %v", err)
	}

	// 1. Image generation (stub) -> ready, storage file + SHA-256 verified + SyncDraftMedia called.
	imgJob, err := svc.Generate(ctx, draft.ID, GenerateInput{
		Kind:        domain.MediaKindImage,
		Prompt:      "A blue lighthouse",
		AspectRatio: "16:9",
	}, "alice")
	if err != nil {
		t.Fatalf("Generate image: %v", err)
	}
	imgAsset := waitForAsset(t, svc, imgJob.Asset.ID)
	if imgAsset.Status != domain.MediaStatusReady {
		t.Fatalf("image status = %s, err = %q", imgAsset.Status, imgAsset.Error)
	}
	imgBytes, err := storage.Read(ctx, imgAsset.StorageKey, 1<<20)
	if err != nil {
		t.Fatalf("storage.Read image: %v", err)
	}
	sum := sha256.Sum256(imgBytes)
	if imgAsset.SHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("SHA256 mismatch: asset=%s computed=%x", imgAsset.SHA256, sum)
	}
	if ms.syncCount() == 0 {
		t.Fatal("expected SyncDraftMedia to be called after image generation")
	}

	// 2. Audio TTS generation (stub) -> ready.
	audJob, err := svc.Generate(ctx, draft.ID, GenerateInput{
		Kind:   domain.MediaKindAudio,
		Prompt: "Welcome to ZenitCast",
	}, "alice")
	if err != nil {
		t.Fatalf("Generate audio: %v", err)
	}
	audAsset := waitForAsset(t, svc, audJob.Asset.ID)
	if audAsset.Status != domain.MediaStatusReady {
		t.Fatalf("audio status = %s, err = %q", audAsset.Status, audAsset.Error)
	}

	// 3. Video & Image-to-Video generation with attached audio and unavailable ffmpeg falls back gracefully.
	vidJob, err := svc.Generate(ctx, draft.ID, GenerateInput{
		Kind:               domain.MediaKindVideo,
		Prompt:             "Slow pan over lighthouse",
		SourceAssetID:      &imgAsset.ID,
		AttachAudioAssetID: &audAsset.ID,
		MuxWithVideo:       true,
	}, "alice")
	if err != nil {
		t.Fatalf("Generate I2V video: %v", err)
	}
	vidAsset := waitForAsset(t, svc, vidJob.Asset.ID)
	if vidAsset.Status != domain.MediaStatusReady || vidAsset.MIMEType != "video/mp4" {
		t.Fatalf("video asset = (%s, %q, %q)", vidAsset.Status, vidAsset.MIMEType, vidAsset.Error)
	}

	// 4. Standalone mux-only mode returns ErrFFmpegUnavailable when ffmpeg is missing.
	_, err = svc.Generate(ctx, draft.ID, GenerateInput{
		Kind:               domain.MediaKindVideo,
		SourceAssetID:      &vidAsset.ID,
		AttachAudioAssetID: &audAsset.ID,
		MuxWithVideo:       true,
	}, "alice")
	if !errors.Is(err, ErrFFmpegUnavailable) {
		t.Fatalf("mux-only without ffmpeg = %v, want ErrFFmpegUnavailable", err)
	}

	// 5. Upload -> PatchAsset -> LoadPublishMedia (sort order) -> DeleteAsset.
	rawPNG := testPNGBytes(t)
	up, err := svc.Upload(ctx, draft.ID, rawPNG, domain.MediaKindImage, "Initial alt", "bob")
	if err != nil {
		t.Fatalf("Upload: %v", err)
	}
	sel := true
	orderFirst := 0
	orderSecond := 1
	newAlt := "Updated alt text"
	if _, err := svc.PatchAsset(ctx, up.ID, AssetPatch{AltText: &newAlt, Selected: &sel, SortOrder: &orderFirst}); err != nil {
		t.Fatalf("PatchAsset upload: %v", err)
	}
	if _, err := svc.PatchAsset(ctx, imgAsset.ID, AssetPatch{Selected: &sel, SortOrder: &orderSecond}); err != nil {
		t.Fatalf("PatchAsset generated image: %v", err)
	}
	pubMedia, err := svc.LoadPublishMedia(ctx, draft.ID)
	if err != nil {
		t.Fatalf("LoadPublishMedia: %v", err)
	}
	if len(pubMedia) != 2 {
		t.Fatalf("LoadPublishMedia len = %d, want 2", len(pubMedia))
	}
	if pubMedia[0].AssetID != up.ID || pubMedia[0].AltText != newAlt || !bytes.Equal(pubMedia[0].Data, rawPNG) {
		t.Fatalf("pubMedia[0] mismatch: id=%s alt=%q len=%d", pubMedia[0].AssetID, pubMedia[0].AltText, len(pubMedia[0].Data))
	}
	if pubMedia[1].AssetID != imgAsset.ID || !bytes.Equal(pubMedia[1].Data, imgBytes) {
		t.Fatalf("pubMedia[1] mismatch: id=%s len=%d", pubMedia[1].AssetID, len(pubMedia[1].Data))
	}
	if err := svc.DeleteAsset(ctx, up.ID); err != nil {
		t.Fatalf("DeleteAsset: %v", err)
	}
	if _, err := storage.Read(ctx, up.StorageKey, 1<<20); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected deleted file to be gone, got %v", err)
	}

	// 6. Dynamic maxBytesForKind enforcement on Upload.
	cfgMu.Lock()
	cfg.Defaults.MaxImageMB = 1
	cfgMu.Unlock()
	oversized := make([]byte, (1<<20)+1)
	copy(oversized, rawPNG)
	if _, err := svc.Upload(ctx, draft.ID, oversized, domain.MediaKindImage, "too big", "bob"); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("expected ErrTooLarge for dynamic MaxImageMB=1, got %v", err)
	}

	// 7. Verify Prometheus counters incremented.
	if got := counterValue(t, reg, "zenitcast_media_generations_total", map[string]string{"kind": "image", "source": "ai", "status": "ok"}); got != 1 {
		t.Fatalf("image generation ok counter = %v, want 1", got)
	}
	if got := counterValue(t, reg, "zenitcast_media_generations_total", map[string]string{"kind": "video", "source": "ai", "status": "ok"}); got != 1 {
		t.Fatalf("video generation ok counter = %v, want 1", got)
	}
	if got := counterValue(t, reg, "zenitcast_media_generations_total", map[string]string{"kind": "audio", "source": "ai", "status": "ok"}); got != 1 {
		t.Fatalf("audio generation ok counter = %v, want 1", got)
	}
	if got := counterValue(t, reg, "zenitcast_media_uploads_total", map[string]string{"kind": "image", "status": "ok"}); got != 1 {
		t.Fatalf("upload ok counter = %v, want 1", got)
	}
	if got := counterValue(t, reg, "zenitcast_media_uploads_total", map[string]string{"kind": "image", "status": "error"}); got != 1 {
		t.Fatalf("upload error counter = %v, want 1", got)
	}
}

func TestServiceMCPGenerationAndAllowlist(t *testing.T) {
	ctx := context.Background()
	pngData := testPNGBytes(t)
	fakeSrv := mcptest.NewFakeServer(
		mcptest.ToolDef{Name: "gen_img", Description: "Generates image"},
		mcptest.ToolDef{Name: "forbidden", Description: "Not allowed"},
	)
	fakeSrv.Handler = func(name string, args map[string]any) (any, error) {
		return map[string]any{
			"content": []map[string]any{
				{
					"type":     "image",
					"mimeType": "image/png",
					"data":     base64.StdEncoding.EncodeToString(pngData),
				},
			},
		}, nil
	}
	httpSrv := fakeSrv.StartHTTP()
	defer fakeSrv.Close()

	draft := &domain.PlatformDraft{ID: uuid.New(), Platform: "bluesky", Text: "MCP post"}
	ms := newFakeMediaStore(draft)
	storage, err := NewLocalStorage(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mcpPool := mcp.NewPool(mcp.PoolOptions{
		HTTPClientOverride: httpSrv.Client(),
	})
	defer mcpPool.Close()
	svc := NewService(ServiceOptions{
		Storage: storage,
		MCP:     mcpPool,
		Config: func() Config {
			return Config{
				MCPServers: []mcp.ServerConfig{
					{
						ID:           "img-mcp",
						Name:         "Image MCP",
						Enabled:      true,
						Transport:    mcp.TransportStreamableHTTP,
						URL:          httpSrv.URL + "/mcp",
						AllowPrivate: true,
						AllowedTools: []string{"gen_img"},
						ToolMappings: map[string]mcp.ToolMapping{
							"gen_img": {Kind: "image", PromptArg: "prompt"},
						},
					},
				},
			}
		},
		Muxer: NewMuxer(WithFFmpegBinary("")),
	}).withStore(ms)
	defer svc.Close()

	reg := prometheus.NewRegistry()
	if err := svc.RegisterMetrics(reg); err != nil {
		t.Fatal(err)
	}

	// Allowed MCP tool succeeds end-to-end.
	job, err := svc.Generate(ctx, draft.ID, GenerateInput{
		Kind:        domain.MediaKindImage,
		MCPServerID: "img-mcp",
		MCPTool:     "gen_img",
		Prompt:      "cyberpunk lighthouse",
	}, "alice")
	if err != nil {
		t.Fatalf("Generate MCP: %v", err)
	}
	asset := waitForAsset(t, svc, job.Asset.ID)
	if asset.Status != domain.MediaStatusReady || asset.Source != domain.MediaSourceMCP {
		t.Fatalf("MCP asset = (%s, %s, %q)", asset.Status, asset.Source, asset.Error)
	}
	if fakeSrv.CallCount("gen_img") != 1 {
		t.Fatalf("MCP CallCount(gen_img) = %d, want 1", fakeSrv.CallCount("gen_img"))
	}
	if got := counterValue(t, reg, "zenitcast_mcp_tool_calls_total", map[string]string{"server": "img-mcp", "status": "ok"}); got != 1 {
		t.Fatalf("mcp ok counter = %v, want 1", got)
	}

	// Disallowed MCP tool fails with ErrToolNotAllowed and never invokes server.
	blockedJob, err := svc.Generate(ctx, draft.ID, GenerateInput{
		Kind:        domain.MediaKindImage,
		MCPServerID: "img-mcp",
		MCPTool:     "forbidden",
		Prompt:      "should be blocked",
	}, "alice")
	if err != nil {
		t.Fatalf("Generate blocked MCP: %v", err)
	}
	blockedAsset := waitForAsset(t, svc, blockedJob.Asset.ID)
	if blockedAsset.Status != domain.MediaStatusFailed {
		t.Fatalf("blocked asset status = %s, want failed", blockedAsset.Status)
	}
	if !strings.Contains(blockedAsset.Error, mcp.ErrToolNotAllowed.Error()) {
		t.Fatalf("blocked asset error = %q, want substring %q", blockedAsset.Error, mcp.ErrToolNotAllowed.Error())
	}
	if fakeSrv.CallCount("forbidden") != 0 {
		t.Fatalf("forbidden tool was invoked %d times", fakeSrv.CallCount("forbidden"))
	}
}

func TestServiceRecoverStuckJobsAndCleanupExpired(t *testing.T) {
	ctx := context.Background()
	draft := &domain.PlatformDraft{ID: uuid.New(), Platform: "mastodon", Text: "Cleanup test"}
	ms := newFakeMediaStore(draft)
	storage, err := NewLocalStorage(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	svc := NewService(ServiceOptions{
		Storage: storage,
		Config: func() Config {
			return Config{Defaults: DefaultsConfig{RetentionDays: 30}}
		},
		Muxer: NewMuxer(WithFFmpegBinary("")),
	}).withStore(ms)
	defer svc.Close()

	now := time.Now().UTC()
	stale := &domain.MediaAsset{
		DraftID: draft.ID, Kind: domain.MediaKindImage, Status: domain.MediaStatusGenerating,
		Source: domain.MediaSourceAI, CreatedAt: now.Add(-2 * time.Hour), UpdatedAt: now.Add(-2 * time.Hour),
	}
	fresh := &domain.MediaAsset{
		DraftID: draft.ID, Kind: domain.MediaKindImage, Status: domain.MediaStatusQueued,
		Source: domain.MediaSourceAI, CreatedAt: now.Add(-2 * time.Minute), UpdatedAt: now.Add(-2 * time.Minute),
	}
	oldStored, err := storage.Put(ctx, buildStorageKey(draft.ID, uuid.New(), ".png"), domain.MediaKindImage, testPNGBytes(t))
	if err != nil {
		t.Fatal(err)
	}
	expired := &domain.MediaAsset{
		DraftID: draft.ID, Kind: domain.MediaKindImage, Status: domain.MediaStatusReady,
		Source: domain.MediaSourceUpload, StorageKey: oldStored.Key, MIMEType: oldStored.MIMEType,
		SizeBytes: oldStored.SizeBytes, SHA256: oldStored.SHA256,
		CreatedAt: now.Add(-45 * 24 * time.Hour), UpdatedAt: now.Add(-45 * 24 * time.Hour),
	}
	for _, a := range []*domain.MediaAsset{stale, fresh, expired} {
		if err := ms.CreateMediaAsset(ctx, a); err != nil {
			t.Fatal(err)
		}
	}

	recovered, err := svc.RecoverStuckJobs(ctx, 30*time.Minute)
	if err != nil {
		t.Fatalf("RecoverStuckJobs: %v", err)
	}
	if recovered != 1 {
		t.Fatalf("RecoverStuckJobs = %d, want 1", recovered)
	}
	if got, _ := svc.GetAsset(ctx, stale.ID); got.Status != domain.MediaStatusFailed {
		t.Fatalf("stale asset status = %s, want failed", got.Status)
	}
	if got, _ := svc.GetAsset(ctx, fresh.ID); got.Status != domain.MediaStatusQueued {
		t.Fatalf("fresh asset status = %s, want queued", got.Status)
	}

	deleted, err := svc.CleanupExpired(ctx, now)
	if err != nil {
		t.Fatalf("CleanupExpired: %v", err)
	}
	if deleted != 1 {
		t.Fatalf("CleanupExpired = %d, want 1", deleted)
	}
	if _, err := svc.GetAsset(ctx, expired.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expected expired asset deleted, got %v", err)
	}
	if _, err := storage.Read(ctx, oldStored.Key, 1<<20); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected expired file deleted, got %v", err)
	}
}

type fakeStorageSecrets struct {
	creds S3Credentials
	err   error
}

func (f *fakeStorageSecrets) MediaStorageCredentials(_ context.Context) (S3Credentials, error) {
	if f.err != nil {
		return S3Credentials{}, f.err
	}
	return f.creds, nil
}

func (f *fakeStorageSecrets) HasMediaStorageCredentials(_ context.Context) (bool, error) {
	if f.err != nil {
		return false, f.err
	}
	return f.creds.AccessKeyID != "" && f.creds.SecretAccessKey != "", nil
}

func TestServiceStorageStatusAndProbe(t *testing.T) {
	if DefaultRetentionDays != 60 {
		t.Fatalf("DefaultRetentionDays = %d, want 60", DefaultRetentionDays)
	}
	ctx := context.Background()
	local, err := NewLocalStorage(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	// Local backend status & probe.
	localSvc := NewService(ServiceOptions{
		Storage: local,
		Config:  func() Config { return Config{} },
		Muxer:   NewMuxer(WithFFmpegBinary("")),
	})
	defer localSvc.Close()

	lst := localSvc.StorageStatus(ctx)
	if lst.Backend != "local" || !lst.Configured || !lst.Healthy || lst.RetentionDays != 60 {
		t.Fatalf("unexpected local status: %+v", lst)
	}
	lprobe, err := localSvc.TestStorage(ctx)
	if err != nil || !lprobe.OK || lprobe.Backend != "local" {
		t.Fatalf("local probe failed: %+v %v", lprobe, err)
	}

	// Hybrid backend with fake S3 server.
	fakeS3 := newFakeS3Server(t, "zenitcast-media", true, "")
	const secretKey = "s3-super-secret-value-xyz"
	secrets := &fakeStorageSecrets{}
	cfg := Config{
		Storage: StorageConfig{
			Backend: "hybrid",
			S3: S3StorageSettings{
				Endpoint:     fakeS3.server.URL,
				Region:       "eu-central-1",
				Bucket:       "zenitcast-media",
				Prefix:       "assets",
				PathStyle:    true,
				AllowPrivate: true,
			},
		},
	}
	svc := NewService(ServiceOptions{
		Storage:        local,
		StorageSecrets: secrets,
		Config:         func() Config { return cfg },
		TestS3Client:   fakeS3.server.Client(),
		Muxer:          NewMuxer(WithFFmpegBinary("")),
	})
	defer svc.Close()

	// Missing credentials reported cleanly as unconfigured.
	stMissing := svc.StorageStatus(ctx)
	if stMissing.Backend != "hybrid" || stMissing.Configured || stMissing.Healthy || !stMissing.LocalMirror || stMissing.RetentionDays != 60 {
		t.Fatalf("unexpected unconfigured hybrid status: %+v", stMissing)
	}

	secrets.creds = S3Credentials{
		AccessKeyID:     "AKIA-TEST-KEY",
		SecretAccessKey: secretKey,
	}
	stOK := svc.StorageStatus(ctx)
	if stOK.Backend != "hybrid" || !stOK.Configured || !stOK.Healthy || stOK.Bucket != "zenitcast-media" || stOK.Region != "eu-central-1" || stOK.Prefix != "assets" || !stOK.LocalMirror || stOK.RetentionDays != 60 {
		t.Fatalf("unexpected hybrid status: %+v", stOK)
	}
	if strings.Contains(stOK.Message, secretKey) {
		t.Fatalf("secret leaked in storage status message: %q", stOK.Message)
	}

	probe, err := svc.TestStorage(ctx)
	if err != nil || !probe.OK || probe.Backend != "hybrid" {
		t.Fatalf("hybrid probe failed: %+v %v", probe, err)
	}
}

func TestServiceHybridS3RetentionCleanup60Days(t *testing.T) {
	ctx := context.Background()
	draft := &domain.PlatformDraft{ID: uuid.New(), Platform: "mastodon", Text: "S3 retention"}
	ms := newFakeMediaStore(draft)
	local, err := NewLocalStorage(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	fakeS3 := newFakeS3Server(t, "zenitcast-media", true, "")
	secrets := &fakeStorageSecrets{
		creds: S3Credentials{
			AccessKeyID:     "AKIA-TEST",
			SecretAccessKey: "SECRET-TEST",
		},
	}
	svc := NewService(ServiceOptions{
		Storage:        local,
		StorageSecrets: secrets,
		TestS3Client:   fakeS3.server.Client(),
		Config: func() Config {
			return Config{
				Storage: StorageConfig{
					Backend: "hybrid",
					S3: S3StorageSettings{
						Endpoint:     fakeS3.server.URL,
						Region:       "eu-central-1",
						Bucket:       "zenitcast-media",
						Prefix:       "media",
						PathStyle:    true,
						AllowPrivate: true,
					},
				},
			}
		},
		Muxer: NewMuxer(WithFFmpegBinary("")),
	}).withStore(ms)
	defer svc.Close()

	// Upload a fresh asset through HybridStorage (S3 + local mirror).
	recentAsset, err := svc.Upload(ctx, draft.ID, testPNGBytes(t), domain.MediaKindImage, "recent", "tester")
	if err != nil {
		t.Fatalf("Upload recent: %v", err)
	}
	// Upload an asset that we age past 60 days.
	expiredAsset, err := svc.Upload(ctx, draft.ID, testPNGBytes(t), domain.MediaKindImage, "expired", "tester")
	if err != nil {
		t.Fatalf("Upload expired: %v", err)
	}
	// Place an orphan object directly in S3 older than 60 days.
	now := time.Now().UTC()
	orphanFullKey := "media/drafts/" + draft.ID.String() + "/orphan.png"
	fakeS3.mu.Lock()
	fakeS3.objects[orphanFullKey] = fakeS3Object{
		data:        testPNGBytes(t),
		contentType: "image/png",
		modTime:     now.Add(-75 * 24 * time.Hour),
		etag:        "orphan-etag",
	}
	// Age expired DB row and S3 object timestamps.
	expFullKey := "media/" + expiredAsset.StorageKey
	if obj, ok := fakeS3.objects[expFullKey]; ok {
		obj.modTime = now.Add(-65 * 24 * time.Hour)
		fakeS3.objects[expFullKey] = obj
	}
	recFullKey := "media/" + recentAsset.StorageKey
	if obj, ok := fakeS3.objects[recFullKey]; ok {
		obj.modTime = now.Add(-10 * 24 * time.Hour)
		fakeS3.objects[recFullKey] = obj
	}
	fakeS3.mu.Unlock()

	ms.mu.Lock()
	ms.assets[expiredAsset.ID].CreatedAt = now.Add(-65 * 24 * time.Hour)
	ms.assets[expiredAsset.ID].UpdatedAt = now.Add(-65 * 24 * time.Hour)
	ms.assets[recentAsset.ID].CreatedAt = now.Add(-10 * 24 * time.Hour)
	ms.assets[recentAsset.ID].UpdatedAt = now.Add(-10 * 24 * time.Hour)
	ms.mu.Unlock()

	// Verify OpenAsset reads cleanly in hybrid mode.
	_, rc, info, err := svc.OpenAsset(ctx, recentAsset.ID)
	if err != nil {
		t.Fatalf("OpenAsset recent: %v", err)
	}
	_ = rc.Close()
	if info.Size() == 0 {
		t.Fatal("expected non-empty recent asset")
	}

	deleted, err := svc.CleanupExpired(ctx, now)
	if err != nil {
		t.Fatalf("CleanupExpired: %v", err)
	}
	if deleted < 2 {
		t.Fatalf("CleanupExpired deleted = %d, want >= 2 (expired asset + orphan)", deleted)
	}

	if _, err := svc.GetAsset(ctx, expiredAsset.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expected expired DB row deleted, got %v", err)
	}
	if _, err := svc.GetAsset(ctx, recentAsset.ID); err != nil {
		t.Fatalf("expected recent DB row retained, got %v", err)
	}

	fakeS3.mu.Lock()
	_, expExists := fakeS3.objects[expFullKey]
	_, orphanExists := fakeS3.objects[orphanFullKey]
	_, recExists := fakeS3.objects[recFullKey]
	fakeS3.mu.Unlock()
	if expExists {
		t.Fatalf("expected expired S3 object %q deleted", expFullKey)
	}
	if orphanExists {
		t.Fatalf("expected orphan S3 object %q deleted", orphanFullKey)
	}
	if !recExists {
		t.Fatalf("expected recent S3 object %q retained", recFullKey)
	}
}

func TestAutoSelectFirstReadyAssetOnGenerateAndUpload(t *testing.T) {
	ctx := context.Background()
	genDraft := &domain.PlatformDraft{ID: uuid.New(), Platform: domain.PlatformDiscord, Text: "Gen draft"}
	upDraft := &domain.PlatformDraft{ID: uuid.New(), Platform: domain.PlatformDiscord, Text: "Upload draft"}
	ms := newFakeMediaStore(genDraft, upDraft)
	storage, err := NewLocalStorage(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	svc := NewService(ServiceOptions{
		Storage: storage,
		UseStub: true,
		Config:  func() Config { return Config{} },
	}).withStore(ms)
	t.Cleanup(func() { _ = svc.Close() })

	// 1. AI generation: first ready image auto-selects; second stays unselected.
	job1, err := svc.Generate(ctx, genDraft.ID, GenerateInput{
		Kind:    domain.MediaKindImage,
		Prompt:  "First generated image",
		AltText: "First alt",
	}, "alice")
	if err != nil {
		t.Fatalf("Generate first: %v", err)
	}
	firstGen := waitForAsset(t, svc, job1.Asset.ID)
	if firstGen.Status != domain.MediaStatusReady || !firstGen.Selected {
		t.Fatalf("first generated asset: status=%s selected=%v, want ready/true", firstGen.Status, firstGen.Selected)
	}
	pubMedia, err := svc.LoadPublishMedia(ctx, genDraft.ID)
	if err != nil || len(pubMedia) != 1 || pubMedia[0].AssetID != firstGen.ID {
		t.Fatalf("LoadPublishMedia after first generate: len=%d err=%v", len(pubMedia), err)
	}

	job2, err := svc.Generate(ctx, genDraft.ID, GenerateInput{
		Kind:   domain.MediaKindImage,
		Prompt: "Second generated image",
	}, "alice")
	if err != nil {
		t.Fatalf("Generate second: %v", err)
	}
	secondGen := waitForAsset(t, svc, job2.Asset.ID)
	if secondGen.Status != domain.MediaStatusReady || secondGen.Selected {
		t.Fatalf("second generated asset: status=%s selected=%v, want ready/false", secondGen.Status, secondGen.Selected)
	}

	// 2. Upload: first uploaded image auto-selects; second stays unselected.
	rawPNG := testPNGBytes(t)

	up1, err := svc.Upload(ctx, upDraft.ID, rawPNG, domain.MediaKindImage, "Uploaded alt", "bob")
	if err != nil {
		t.Fatalf("Upload first: %v", err)
	}
	if !up1.Selected {
		t.Fatal("expected first uploaded asset to be auto-selected")
	}
	pubUp, err := svc.LoadPublishMedia(ctx, upDraft.ID)
	if err != nil || len(pubUp) != 1 || pubUp[0].AssetID != up1.ID {
		t.Fatalf("LoadPublishMedia after first upload: len=%d err=%v", len(pubUp), err)
	}

	up2, err := svc.Upload(ctx, upDraft.ID, rawPNG, domain.MediaKindImage, "Second upload", "bob")
	if err != nil {
		t.Fatalf("Upload second: %v", err)
	}
	if up2.Selected {
		t.Fatal("expected second uploaded asset to remain unselected when one is already selected")
	}
}

func TestGenerateAltTextFallback(t *testing.T) {
	ctx := context.Background()
	draft := &domain.PlatformDraft{ID: uuid.New(), Platform: domain.PlatformBluesky, Text: "Alt fallback"}
	ms := newFakeMediaStore(draft)
	storage, err := NewLocalStorage(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	svc := NewService(ServiceOptions{
		Storage: storage,
		UseStub: true,
		Config:  func() Config { return Config{} },
	}).withStore(ms)
	t.Cleanup(func() { _ = svc.Close() })

	// 1. Image with omitted altText collapses whitespace from prompt.
	imgJob, err := svc.Generate(ctx, draft.ID, GenerateInput{
		Kind:   domain.MediaKindImage,
		Prompt: "  blue\t\tlighthouse   at\n sunrise  ",
	}, "alice")
	if err != nil {
		t.Fatalf("Generate image: %v", err)
	}
	if imgJob.Asset.AltText != "blue lighthouse at sunrise" {
		t.Fatalf("image AltText = %q, want %q", imgJob.Asset.AltText, "blue lighthouse at sunrise")
	}

	// 2. Video with omitted altText and >200-rune prompt truncates to <=200 runes.
	longPrompt := "  " + strings.Repeat("Wellen ", 40) + "  "
	vidJob, err := svc.Generate(ctx, draft.ID, GenerateInput{
		Kind:   domain.MediaKindVideo,
		Prompt: longPrompt,
	}, "alice")
	if err != nil {
		t.Fatalf("Generate video: %v", err)
	}
	gotRunes := []rune(vidJob.Asset.AltText)
	if len(gotRunes) == 0 || len(gotRunes) > 200 {
		t.Fatalf("video AltText rune len = %d, want 1..200", len(gotRunes))
	}
	if !strings.HasSuffix(vidJob.Asset.AltText, "…") {
		t.Fatalf("video AltText = %q, want ellipsis suffix", vidJob.Asset.AltText)
	}

	// 3. Audio with omitted altText stays empty.
	audJob, err := svc.Generate(ctx, draft.ID, GenerateInput{
		Kind:   domain.MediaKindAudio,
		Prompt: "Short spoken intro for the post",
	}, "alice")
	if err != nil {
		t.Fatalf("Generate audio: %v", err)
	}
	if audJob.Asset.AltText != "" {
		t.Fatalf("audio AltText = %q, want empty", audJob.Asset.AltText)
	}

	// 4. User-supplied altText is preserved (trimmed, never overwritten).
	userJob, err := svc.Generate(ctx, draft.ID, GenerateInput{
		Kind:    domain.MediaKindImage,
		Prompt:  "Prompt that should not replace user alt text",
		AltText: "  Custom user alt  ",
	}, "alice")
	if err != nil {
		t.Fatalf("Generate image with user alt: %v", err)
	}
	if userJob.Asset.AltText != "Custom user alt" {
		t.Fatalf("user AltText = %q, want %q", userJob.Asset.AltText, "Custom user alt")
	}

	for _, id := range []uuid.UUID{imgJob.Asset.ID, vidJob.Asset.ID, audJob.Asset.ID, userJob.Asset.ID} {
		_ = waitForAsset(t, svc, id)
	}
}

func TestOpenAssetAndLoadPublishMediaMissingFile(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	draft := &domain.PlatformDraft{ID: uuid.New(), Platform: domain.PlatformMastodon, Text: "Missing file"}
	ms := newFakeMediaStore(draft)
	storage, err := NewLocalStorage(tmpDir)
	if err != nil {
		t.Fatal(err)
	}
	svc := NewService(ServiceOptions{
		Storage: storage,
		Config:  func() Config { return Config{} },
	}).withStore(ms)
	t.Cleanup(func() { _ = svc.Close() })

	asset, err := svc.Upload(ctx, draft.ID, testPNGBytes(t), domain.MediaKindImage, "alt", "alice")
	if err != nil {
		t.Fatalf("Upload: %v", err)
	}
	if err := storage.Delete(ctx, asset.StorageKey); err != nil {
		t.Fatalf("storage.Delete: %v", err)
	}

	_, _, _, openErr := svc.OpenAsset(ctx, asset.ID)
	if !errors.Is(openErr, os.ErrNotExist) {
		t.Fatalf("OpenAsset error = %v, want wrapping os.ErrNotExist", openErr)
	}
	if strings.Contains(openErr.Error(), tmpDir) {
		t.Fatalf("OpenAsset error leaked local directory path: %q", openErr.Error())
	}

	_, loadErr := svc.LoadPublishMedia(ctx, draft.ID)
	if !errors.Is(loadErr, os.ErrNotExist) {
		t.Fatalf("LoadPublishMedia error = %v, want wrapping os.ErrNotExist", loadErr)
	}
	if strings.Contains(loadErr.Error(), tmpDir) {
		t.Fatalf("LoadPublishMedia error leaked local directory path: %q", loadErr.Error())
	}

	// Missing storage key on a selected ready asset also wraps os.ErrNotExist.
	noKey := &domain.MediaAsset{
		ID:       uuid.New(),
		DraftID:  draft.ID,
		Kind:     domain.MediaKindImage,
		Status:   domain.MediaStatusReady,
		Source:   domain.MediaSourceUpload,
		Selected: true,
	}
	if err := ms.CreateMediaAsset(ctx, noKey); err != nil {
		t.Fatal(err)
	}
	if err := ms.DeleteMediaAsset(ctx, asset.ID); err != nil {
		t.Fatal(err)
	}
	_, noKeyErr := svc.LoadPublishMedia(ctx, draft.ID)
	if !errors.Is(noKeyErr, os.ErrNotExist) {
		t.Fatalf("LoadPublishMedia(no storage key) error = %v, want wrapping os.ErrNotExist", noKeyErr)
	}
}

type fakeAntigravityRunner struct {
	mu      sync.Mutex
	status  provider.AntigravityStatus
	probe   provider.AntigravityProbeResult
	probeEr error
	imgData []byte
	imgErr  error
	lastReq *provider.AntigravityImageRequest
	calls   int
}

func (f *fakeAntigravityRunner) Status(_ context.Context) provider.AntigravityStatus {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.status
}

func (f *fakeAntigravityRunner) Probe(_ context.Context) (provider.AntigravityProbeResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.probe, f.probeEr
}

func (f *fakeAntigravityRunner) GenerateImage(_ context.Context, req provider.AntigravityImageRequest) (provider.AntigravityImageResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := req
	cp.SourceImage = append([]byte(nil), req.SourceImage...)
	f.lastReq = &cp
	f.calls++
	if f.imgErr != nil {
		return provider.AntigravityImageResult{}, f.imgErr
	}
	return provider.AntigravityImageResult{
		Data:     append([]byte(nil), f.imgData...),
		MIMEType: "image/png",
		Width:    2,
		Height:   2,
		Model:    req.Model,
	}, nil
}

type trackingSecrets struct {
	fakeSecrets
	mu          sync.Mutex
	keyCalls    []string
	hasKeyCalls []string
}

func (t *trackingSecrets) MediaProviderKey(ctx context.Context, id string) (string, error) {
	t.mu.Lock()
	t.keyCalls = append(t.keyCalls, id)
	t.mu.Unlock()
	return t.fakeSecrets.MediaProviderKey(ctx, id)
}

func (t *trackingSecrets) HasMediaProviderKey(ctx context.Context, id string) (bool, error) {
	t.mu.Lock()
	t.hasKeyCalls = append(t.hasKeyCalls, id)
	t.mu.Unlock()
	return t.fakeSecrets.HasMediaProviderKey(ctx, id)
}

type fakeGoogleOAuth struct {
	hasToken bool
}

func (f *fakeGoogleOAuth) GoogleOAuthToken(context.Context) (provider.GoogleOAuthToken, error) {
	return provider.GoogleOAuthToken{}, nil
}

func (f *fakeGoogleOAuth) GoogleOAuthClient(context.Context) (provider.GoogleOAuthClient, error) {
	return provider.GoogleOAuthClient{}, nil
}

func (f *fakeGoogleOAuth) HasGoogleOAuthToken(context.Context) (bool, error) {
	return f.hasToken, nil
}

func (f *fakeGoogleOAuth) HasGoogleOAuthClient(context.Context) (bool, error) {
	return false, nil
}

func TestAntigravityCapabilitiesAuthTypesAndNoKeyLookup(t *testing.T) {
	ctx := context.Background()
	secrets := &trackingSecrets{
		fakeSecrets: fakeSecrets{
			keys: map[string]string{
				"openai": "sk-test-key",
			},
		},
	}
	runner := &fakeAntigravityRunner{
		status: provider.AntigravityStatus{
			Installed:     true,
			Authenticated: true,
			Version:       "1.2.3",
		},
	}
	svc := NewService(ServiceOptions{
		Config: func() Config {
			return Config{
				Providers: map[string]ProviderConfig{
					"antigravity": {Enabled: true},
					"openai":      {Enabled: true},
					"gemini":      {Enabled: true},
					"custom":      {Enabled: true, BaseURL: "http://127.0.0.1:8188", AllowPrivate: true},
				},
			}
		},
		Secrets:           secrets,
		GoogleOAuth:       &fakeGoogleOAuth{hasToken: true},
		AntigravityRunner: runner,
		Muxer:             NewMuxer(WithFFmpegBinary("")),
		UseStub:           true,
	})
	defer svc.Close()

	caps := svc.Capabilities(ctx)
	byID := map[string]domain.MediaProviderInfo{}
	for _, p := range caps.Providers {
		byID[p.ID] = p
	}

	ag := byID["antigravity"]
	if ag.AuthType != "cli" || !ag.Configured || !ag.Enabled || ag.Error != "" {
		t.Fatalf("unexpected antigravity info (configured): %+v", ag)
	}
	if byID["gemini"].AuthType != "oauth" || !byID["gemini"].Configured {
		t.Fatalf("unexpected gemini info (oauth): %+v", byID["gemini"])
	}
	if byID["openai"].AuthType != "api-key" || !byID["openai"].Configured {
		t.Fatalf("unexpected openai info: %+v", byID["openai"])
	}
	if byID["custom"].AuthType != "none" || !byID["custom"].Configured {
		t.Fatalf("unexpected custom info (no key): %+v", byID["custom"])
	}
	if byID["stub"].AuthType != "none" || !byID["stub"].Configured {
		t.Fatalf("unexpected stub info: %+v", byID["stub"])
	}

	secrets.mu.Lock()
	for _, id := range secrets.hasKeyCalls {
		if id == "antigravity" {
			secrets.mu.Unlock()
			t.Fatal("HasMediaProviderKey must not be called for antigravity")
		}
	}
	secrets.mu.Unlock()

	// Missing CLI reports Configured=false and propagates status Message as Error.
	runner.mu.Lock()
	runner.status = provider.AntigravityStatus{
		Installed:     false,
		Authenticated: false,
		Message:       "agy binary not found",
	}
	runner.mu.Unlock()

	capsMissing := svc.Capabilities(ctx)
	for _, p := range capsMissing.Providers {
		if p.ID == "antigravity" {
			if p.AuthType != "cli" || p.Configured || p.Error != "agy binary not found" {
				t.Fatalf("unexpected antigravity info (missing): %+v", p)
			}
			return
		}
	}
	t.Fatal("antigravity provider missing from capabilities")
}

func TestAntigravityTestProviderWithoutVaultKey(t *testing.T) {
	secrets := &trackingSecrets{}
	runner := &fakeAntigravityRunner{
		probe: provider.AntigravityProbeResult{
			OK:     true,
			Models: []string{"auto", "gemini-helium-medium"},
		},
	}
	svc := NewService(ServiceOptions{
		Config: func() Config {
			return Config{
				Providers: map[string]ProviderConfig{
					"antigravity": {Enabled: true},
				},
			}
		},
		Secrets:           secrets,
		AntigravityRunner: runner,
		Muxer:             NewMuxer(WithFFmpegBinary("")),
	})
	defer svc.Close()

	res := svc.TestProvider(context.Background(), "antigravity")
	if !res.OK {
		t.Fatalf("TestProvider(antigravity) failed: %+v", res)
	}
	if res.AuthMode != "cli" {
		t.Fatalf("TestProvider(antigravity) AuthMode = %q, want %q", res.AuthMode, "cli")
	}
	if len(res.Models) != 2 {
		t.Fatalf("TestProvider(antigravity) Models = %v, want 2 models", res.Models)
	}
	secrets.mu.Lock()
	defer secrets.mu.Unlock()
	if len(secrets.keyCalls) != 0 {
		t.Fatalf("expected no MediaProviderKey lookups for antigravity, got %v", secrets.keyCalls)
	}
}

func TestAntigravityGenerateAndSourceImagePropagation(t *testing.T) {
	ctx := context.Background()
	draft := &domain.PlatformDraft{ID: uuid.New(), Platform: "mastodon", Text: "Antigravity test"}
	ms := newFakeMediaStore(draft)
	storage, err := NewLocalStorage(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	generatedPNG := testPNGBytes(t)
	runner := &fakeAntigravityRunner{
		status: provider.AntigravityStatus{
			Installed:     true,
			Authenticated: true,
		},
		imgData: generatedPNG,
	}
	secrets := &trackingSecrets{}
	svc := NewService(ServiceOptions{
		Storage: storage,
		Config: func() Config {
			return Config{
				Providers: map[string]ProviderConfig{
					"antigravity": {Enabled: true},
				},
			}
		},
		Secrets:           secrets,
		AntigravityRunner: runner,
		DataDir:           t.TempDir(),
		Muxer:             NewMuxer(WithFFmpegBinary("")),
	}).withStore(ms)
	defer svc.Close()

	// 1. Direct generation via antigravity through buildRegistry -> mock runner -> ready asset.
	job, err := svc.Generate(ctx, draft.ID, GenerateInput{
		Kind:     domain.MediaKindImage,
		Provider: "antigravity",
		Prompt:   "A crisp studio illustration of a lighthouse",
	}, "alice")
	if err != nil {
		t.Fatalf("Generate(antigravity): %v", err)
	}
	asset := waitForAsset(t, svc, job.Asset.ID)
	if asset.Status != domain.MediaStatusReady || asset.MIMEType != "image/png" {
		t.Fatalf("antigravity asset = (%s, %q, %q)", asset.Status, asset.MIMEType, asset.Error)
	}
	stored, err := storage.Read(ctx, asset.StorageKey, 1<<20)
	if err != nil || !bytes.Equal(stored, generatedPNG) {
		t.Fatalf("stored image mismatch: err=%v len=%d", err, len(stored))
	}

	secrets.mu.Lock()
	for _, id := range secrets.keyCalls {
		if id == "antigravity" {
			secrets.mu.Unlock()
			t.Fatal("MediaProviderKey must not be called for antigravity generation")
		}
	}
	secrets.mu.Unlock()

	// 2. Image generation with SourceAssetID forwards SourceImage and SourceMIME to the generator.
	srcPNG := testPNGBytes(t)
	srcAsset, err := svc.Upload(ctx, draft.ID, srcPNG, domain.MediaKindImage, "source image", "alice")
	if err != nil {
		t.Fatalf("Upload source image: %v", err)
	}
	editJob, err := svc.Generate(ctx, draft.ID, GenerateInput{
		Kind:          domain.MediaKindImage,
		Provider:      "antigravity",
		Prompt:        "Transform this lighthouse into a sunset painting",
		SourceAssetID: &srcAsset.ID,
	}, "alice")
	if err != nil {
		t.Fatalf("Generate image with SourceAssetID: %v", err)
	}
	editAsset := waitForAsset(t, svc, editJob.Asset.ID)
	if editAsset.Status != domain.MediaStatusReady {
		t.Fatalf("edit asset status = %s, err = %q", editAsset.Status, editAsset.Error)
	}

	runner.mu.Lock()
	gotReq := runner.lastReq
	runner.mu.Unlock()
	if gotReq == nil {
		t.Fatal("expected mock runner to receive image request")
	}
	if gotReq.SourceMIME != "image/png" {
		t.Fatalf("SourceMIME = %q, want %q", gotReq.SourceMIME, "image/png")
	}
	if !bytes.Equal(gotReq.SourceImage, srcPNG) {
		t.Fatalf("SourceImage mismatch: got %d bytes, want %d bytes", len(gotReq.SourceImage), len(srcPNG))
	}
}
