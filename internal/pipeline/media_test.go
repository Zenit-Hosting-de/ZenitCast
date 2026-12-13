package pipeline

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/mcpclient"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/publishtest"
)

type stubMediaProvider struct {
	id     string
	name   string
	preset string
	caps   []media.Capability
	delay  time.Duration
	fail   error
	empty  bool

	mu    sync.Mutex
	calls []media.GenerateRequest
}

func (p *stubMediaProvider) ID() string                     { return p.id }
func (p *stubMediaProvider) Name() string                   { return p.name }
func (p *stubMediaProvider) Preset() string                 { return p.preset }
func (p *stubMediaProvider) Capabilities() []media.Capability { return append([]media.Capability(nil), p.caps...) }
func (p *stubMediaProvider) Supports(c media.Capability) bool {
	for _, have := range p.caps {
		if have == c {
			return true
		}
	}
	return false
}
func (p *stubMediaProvider) TestConnection(context.Context) mcpclient.ProbeResult {
	return mcpclient.ProbeResult{OK: true}
}

func (p *stubMediaProvider) Generate(ctx context.Context, req media.GenerateRequest) (*media.GenerateResult, error) {
	p.mu.Lock()
	p.calls = append(p.calls, req)
	p.mu.Unlock()

	if p.delay > 0 {
		select {
		case <-time.After(p.delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if p.fail != nil {
		return nil, p.fail
	}
	if p.empty {
		return &media.GenerateResult{ProviderID: p.id, ToolName: "noop", Assets: nil}, nil
	}
	mimeType := "image/png"
	switch req.Capability {
	case media.CapabilityVideo:
		mimeType = "video/mp4"
	case media.CapabilityAudio:
		mimeType = "audio/mpeg"
	}
	return &media.GenerateResult{
		ProviderID: p.id,
		ToolName:   "gen_" + string(req.Capability),
		Assets: []media.Asset{{
			ID:         p.id + "-" + string(req.Capability) + "-1",
			ProviderID: p.id,
			Kind:       req.Capability,
			MimeType:   mimeType,
			SizeBytes:  2048,
			Path:       p.id + ".bin",
			CreatedAt:  time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC),
		}},
	}, nil
}

func (p *stubMediaProvider) recordedCalls() []media.GenerateRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]media.GenerateRequest(nil), p.calls...)
}

func TestOrderedProvidersPriority(t *testing.T) {
	customA := &stubMediaProvider{id: "aaa-custom", name: "Custom A", preset: media.PresetCustom, caps: []media.Capability{media.CapabilityImage, media.CapabilityVideo, media.CapabilityAudio}}
	openArt := &stubMediaProvider{id: "zzz-visuals", name: "Studio", preset: media.PresetOpenArt, caps: []media.Capability{media.CapabilityImage, media.CapabilityVideo}}
	eleven := &stubMediaProvider{id: "zzz-voice", name: "TTS", preset: media.PresetElevenLabs, caps: []media.Capability{media.CapabilityAudio}}
	customB := &stubMediaProvider{id: "bbb-custom", name: "Custom B", preset: media.PresetCustom, caps: []media.Capability{media.CapabilityImage, media.CapabilityAudio}}

	reg := media.NewRegistry(customA, openArt, eleven, customB)

	imgOrder := OrderedProviders(reg, media.CapabilityImage)
	if len(imgOrder) != 3 || imgOrder[0].ID() != "zzz-visuals" || imgOrder[1].ID() != "aaa-custom" || imgOrder[2].ID() != "bbb-custom" {
		t.Fatalf("unexpected image provider order: %v", providerIDs(imgOrder))
	}

	vidOrder := OrderedProviders(reg, media.CapabilityVideo)
	if len(vidOrder) != 2 || vidOrder[0].ID() != "zzz-visuals" || vidOrder[1].ID() != "aaa-custom" {
		t.Fatalf("unexpected video provider order: %v", providerIDs(vidOrder))
	}

	audOrder := OrderedProviders(reg, media.CapabilityAudio)
	if len(audOrder) != 3 || audOrder[0].ID() != "zzz-voice" || audOrder[1].ID() != "aaa-custom" || audOrder[2].ID() != "bbb-custom" {
		t.Fatalf("unexpected audio provider order: %v", providerIDs(audOrder))
	}
}

func providerIDs(ps []media.Provider) []string {
	out := make([]string, len(ps))
	for i, p := range ps {
		out[i] = p.ID()
	}
	return out
}

func TestMediaOrchestratorGenerateForDraftPriorityFallbackAndRedaction(t *testing.T) {
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	// OpenArt succeeds for image, fails with leaked Bearer secret for video -> custom fallback succeeds.
	openArt := &stubMediaProvider{
		id:     "openart-primary",
		name:   "OpenArt",
		preset: media.PresetOpenArt,
		caps:   []media.Capability{media.CapabilityImage},
	}
	openArtVideoFail := &stubMediaProvider{
		id:     "openart-video",
		name:   "OpenArt Video",
		preset: media.PresetOpenArt,
		caps:   []media.Capability{media.CapabilityVideo},
		fail:   errors.New("upstream 401 Authorization: Bearer sk-super-secret-token-999"),
	}
	customVideoFallback := &stubMediaProvider{
		id:     "custom-video",
		name:   "Custom Video",
		preset: media.PresetCustom,
		caps:   []media.Capability{media.CapabilityVideo},
	}
	// ElevenLabs fails with leaked xi-api-key and no audio fallback exists -> non-fatal DraftMedia.Errors.
	elevenFail := &stubMediaProvider{
		id:     "elevenlabs-main",
		name:   "ElevenLabs",
		preset: media.PresetElevenLabs,
		caps:   []media.Capability{media.CapabilityAudio},
		fail:   errors.New("voice error xi-api-key=el-secret-4242"),
	}

	reg := media.NewRegistry(openArt, openArtVideoFail, customVideoFallback, elevenFail)
	orch := NewMediaOrchestrator(MediaOrchestratorOptions{
		Registry:     reg,
		AssetTimeout: 2 * time.Second,
		Logger:       logger,
		Now:          func() time.Time { return time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC) },
	})

	dm := buildDraftMedia("tiktok", &publish.MediaPrompts{
		ImagePrompt:     "Vertical server rack shot",
		VideoPrompt:     "Smooth vertical dolly shot",
		VoiceoverScript: "Schnelle Backups in 30 Sekunden.",
	})
	got := orch.GenerateForDraft(context.Background(), "tiktok", dm)

	if got.AspectRatio != "9:16" {
		t.Fatalf("AspectRatio = %q, want 9:16", got.AspectRatio)
	}
	if len(got.Assets) != 2 {
		t.Fatalf("got %d assets, want 2 (image + fallback video): %+v", len(got.Assets), got.Assets)
	}
	if got.Assets[0].Kind != publish.MediaKindImage || got.Assets[0].ProviderID != "openart-primary" ||
		got.Assets[0].URL != "/api/media/assets/openart-primary-image-1" || got.Assets[0].Status != publish.MediaStatusReady {
		t.Fatalf("image asset = %+v", got.Assets[0])
	}
	if got.Assets[1].Kind != publish.MediaKindVideo || got.Assets[1].ProviderID != "custom-video" ||
		got.Assets[1].AspectRatio != "9:16" {
		t.Fatalf("fallback video asset = %+v", got.Assets[1])
	}

	// Verify aspect_ratio, aspectRatio and platform params were sent.
	imgCalls := openArt.recordedCalls()
	if len(imgCalls) != 1 || imgCalls[0].Params["aspect_ratio"] != "9:16" || imgCalls[0].Params["aspectRatio"] != "9:16" || imgCalls[0].Params["platform"] != "tiktok" {
		t.Fatalf("unexpected openArt params: %+v", imgCalls)
	}

	// Verify non-fatal audio failure recorded in Errors with redacted secret.
	if len(got.Errors) != 1 || got.Errors[0].Kind != publish.MediaKindAudio || got.Errors[0].ProviderID != "elevenlabs-main" {
		t.Fatalf("unexpected errors: %+v", got.Errors)
	}
	if strings.Contains(got.Errors[0].Message, "el-secret-4242") || !strings.Contains(got.Errors[0].Message, mcpclient.RedactedPlaceholder) {
		t.Fatalf("audio error secret not redacted: %q", got.Errors[0].Message)
	}

	// Verify logs contain redacted warnings and NEVER plaintext secrets.
	logs := logBuf.String()
	if strings.Contains(logs, "sk-super-secret-token-999") || strings.Contains(logs, "el-secret-4242") {
		t.Fatalf("plaintext secret leaked into logs: %s", logs)
	}
	if !strings.Contains(logs, mcpclient.RedactedPlaceholder) {
		t.Fatalf("expected redacted placeholder in logs: %s", logs)
	}
}

func TestMediaOrchestratorPerAssetTimeoutTriggersFallback(t *testing.T) {
	slowPrimary := &stubMediaProvider{
		id:     "openart-slow",
		name:   "OpenArt",
		preset: media.PresetOpenArt,
		caps:   []media.Capability{media.CapabilityImage},
		delay:  250 * time.Millisecond,
	}
	fastFallback := &stubMediaProvider{
		id:     "custom-fast",
		name:   "Fast Backup",
		preset: media.PresetCustom,
		caps:   []media.Capability{media.CapabilityImage},
	}

	reg := media.NewRegistry(slowPrimary, fastFallback)
	orch := NewMediaOrchestrator(MediaOrchestratorOptions{
		Registry:     reg,
		AssetTimeout: 30 * time.Millisecond,
		Logger:       slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)),
	})

	att, err := orch.GenerateAsset(context.Background(), AssetGenerateRequest{
		Platform:    "instagram",
		Kind:        media.CapabilityImage,
		Prompt:      "Product showcase",
		AspectRatio: "4:5",
	})
	if err != nil {
		t.Fatalf("expected fallback to succeed after primary timeout, got %v", err)
	}
	if att.ProviderID != "custom-fast" || att.AspectRatio != "4:5" {
		t.Fatalf("unexpected attachment: %+v", att)
	}
}

func TestMediaOrchestratorGenerateAssetErrors(t *testing.T) {
	reg := media.NewRegistry()
	orch := NewMediaOrchestrator(MediaOrchestratorOptions{Registry: reg})

	if _, err := orch.GenerateAsset(context.Background(), AssetGenerateRequest{Kind: "bad", Prompt: "x"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("bad kind err = %v, want ErrInvalidInput", err)
	}
	if _, err := orch.GenerateAsset(context.Background(), AssetGenerateRequest{Kind: media.CapabilityImage, Prompt: "  "}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("empty prompt err = %v, want ErrInvalidInput", err)
	}
	if _, err := orch.GenerateAsset(context.Background(), AssetGenerateRequest{Kind: media.CapabilityImage, Prompt: "hi"}); !errors.Is(err, ErrNoMediaProvider) {
		t.Fatalf("no provider err = %v, want ErrNoMediaProvider", err)
	}

	emptyProvider := &stubMediaProvider{id: "openart", name: "OpenArt", preset: media.PresetOpenArt, caps: []media.Capability{media.CapabilityImage}, empty: true}
	_ = reg.Register(emptyProvider)
	if _, err := orch.GenerateAsset(context.Background(), AssetGenerateRequest{Kind: media.CapabilityImage, Prompt: "hi"}); !errors.Is(err, ErrMediaGenerationFailed) {
		t.Fatalf("empty result err = %v, want ErrMediaGenerationFailed", err)
	}
}

type mediaCapturingConn struct {
	*publishtest.Fake
	seen publish.PostContent
}

func (c *mediaCapturingConn) Validate(pc publish.PostContent) []publish.Issue {
	c.seen = pc
	return nil
}

func TestValidatePropagatesReadyMediaToConnector(t *testing.T) {
	conn := &mediaCapturingConn{Fake: publishtest.New("tiktok")}
	svc := &Service{opts: Options{Config: testConfig(), Registry: publish.NewRegistry(conn)}}

	raw, err := publish.EncodeDraftMedia(publish.DraftMedia{
		AspectRatio: "9:16",
		Assets: []publish.MediaAttachment{
			{ID: "ready-1", Kind: publish.MediaKindVideo, MimeType: "video/mp4", URL: "/api/media/assets/ready-1", Status: publish.MediaStatusReady},
			{ID: "failed-1", Kind: publish.MediaKindAudio, MimeType: "audio/mpeg", URL: "/api/media/assets/failed-1", Status: publish.MediaStatusFailed},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.Validate(context.Background(), &domain.PlatformDraft{
		Platform: "tiktok",
		Text:     "Kurzer Clip!",
		Media:    raw,
	})
	if !conn.seen.HasMedia() || len(conn.seen.Media) != 1 || conn.seen.Media[0].ID != "ready-1" {
		t.Fatalf("connector saw media = %+v, want only ready-1", conn.seen.Media)
	}
}

func TestMergeAndGenerateRewriteMedia(t *testing.T) {
	openArt := &stubMediaProvider{id: "openart", name: "OpenArt", preset: media.PresetOpenArt, caps: []media.Capability{media.CapabilityImage}}
	eleven := &stubMediaProvider{id: "elevenlabs", name: "ElevenLabs", preset: media.PresetElevenLabs, caps: []media.Capability{media.CapabilityAudio}}
	reg := media.NewRegistry(openArt, eleven)
	svc := &Service{opts: Options{
		Config: testConfig(),
		Media:  NewMediaOrchestrator(MediaOrchestratorOptions{Registry: reg}),
	}}

	existing := publish.DraftMedia{
		AspectRatio: "9:16",
		Prompts: publish.MediaPrompts{
			ImagePrompt:     "Old image",
			VoiceoverScript: "Same script",
			AspectRatio:     "9:16",
		},
		Assets: []publish.MediaAttachment{
			{ID: "old-img", Kind: publish.MediaKindImage, MimeType: "image/png", URL: "/api/media/assets/old-img", Status: publish.MediaStatusReady},
			{ID: "keep-aud", Kind: publish.MediaKindAudio, MimeType: "audio/mpeg", URL: "/api/media/assets/keep-aud", Status: publish.MediaStatusReady},
		},
	}

	merged, changed := mergeRewriteMedia(existing, "tiktok", &publish.MediaPrompts{
		ImagePrompt:     "New sharper image",
		VoiceoverScript: "Same script",
		AspectRatio:     "9:16",
	})
	if len(changed) != 1 || changed[0] != media.CapabilityImage {
		t.Fatalf("changed = %v, want [image]", changed)
	}
	updated := svc.generateRewriteMedia(context.Background(), "tiktok", merged, changed)
	if len(updated.Assets) != 2 {
		t.Fatalf("assets = %+v", updated.Assets)
	}
	if updated.Assets[0].ID == "old-img" || updated.Assets[0].ProviderID != "openart" {
		t.Fatalf("expected image replaced, got %+v", updated.Assets[0])
	}
	if updated.Assets[1].ID != "keep-aud" {
		t.Fatalf("expected unchanged audio asset kept, got %+v", updated.Assets[1])
	}
	if len(eleven.recordedCalls()) != 0 {
		t.Fatalf("elevenlabs should not be called for unchanged voiceover script")
	}

	// Ensure JSON encoding round-trips cleanly.
	b, err := publish.EncodeDraftMedia(updated)
	if err != nil {
		t.Fatal(err)
	}
	var decoded publish.DraftMedia
	if err := json.Unmarshal(b, &decoded); err != nil || decoded.Prompts.ImagePrompt != "New sharper image" {
		t.Fatalf("decoded = %+v, err = %v", decoded, err)
	}
}
