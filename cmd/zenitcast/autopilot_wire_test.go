package main

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/autopilot"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/brand"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/settings"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

type fakeDraftWaitStore struct {
	mu     sync.Mutex
	polls  int
	drafts []domain.PlatformDraft
	jobs   map[uuid.UUID]domain.LLMJobStatus
	onPoll func(poll int, s *fakeDraftWaitStore)
}

func (f *fakeDraftWaitStore) ListDraftsByPost(_ context.Context, _ uuid.UUID) ([]domain.PlatformDraft, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.polls++
	if f.onPoll != nil {
		f.onPoll(f.polls, f)
	}
	return append([]domain.PlatformDraft(nil), f.drafts...), nil
}

func (f *fakeDraftWaitStore) GetLLMJob(_ context.Context, id uuid.UUID) (*domain.LLMJob, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return &domain.LLMJob{ID: id, Status: f.jobs[id]}, nil
}

func TestWaitForAutopilotDrafts(t *testing.T) {
	t.Run("polls until job finishes and draft exists", func(t *testing.T) {
		jobID := uuid.New()
		draftID := uuid.New()
		st := &fakeDraftWaitStore{
			jobs: map[uuid.UUID]domain.LLMJobStatus{jobID: domain.JobQueued},
			onPoll: func(poll int, s *fakeDraftWaitStore) {
				if poll == 2 {
					s.jobs[jobID] = domain.JobRunning
				}
				if poll == 3 {
					s.jobs[jobID] = domain.JobDone
					s.drafts = []domain.PlatformDraft{{ID: draftID}}
				}
			},
		}
		got := waitForAutopilotDrafts(context.Background(), st, uuid.New(), []uuid.UUID{jobID}, 5*time.Millisecond, time.Second, 50*time.Millisecond)
		if len(got) != 1 || got[0] != draftID {
			t.Fatalf("got draft IDs %v, want [%s]", got, draftID)
		}
	})

	t.Run("returns early when job fails", func(t *testing.T) {
		jobID := uuid.New()
		st := &fakeDraftWaitStore{
			jobs: map[uuid.UUID]domain.LLMJobStatus{jobID: domain.JobFailed},
		}
		start := time.Now()
		got := waitForAutopilotDrafts(context.Background(), st, uuid.New(), []uuid.UUID{jobID}, 5*time.Millisecond, time.Second, 500*time.Millisecond)
		if len(got) != 0 {
			t.Fatalf("expected no drafts, got %v", got)
		}
		if time.Since(start) > 200*time.Millisecond {
			t.Fatalf("expected immediate return on failed job, took %s", time.Since(start))
		}
	})

	t.Run("respects grace window after done without draft yet", func(t *testing.T) {
		jobID := uuid.New()
		draftID := uuid.New()
		st := &fakeDraftWaitStore{
			jobs: map[uuid.UUID]domain.LLMJobStatus{jobID: domain.JobDone},
			onPoll: func(poll int, s *fakeDraftWaitStore) {
				if poll == 3 {
					s.drafts = []domain.PlatformDraft{{ID: draftID}}
				}
			},
		}
		got := waitForAutopilotDrafts(context.Background(), st, uuid.New(), []uuid.UUID{jobID}, 5*time.Millisecond, time.Second, 200*time.Millisecond)
		if len(got) != 1 || got[0] != draftID {
			t.Fatalf("got draft IDs %v, want [%s]", got, draftID)
		}
	})
}

func TestResolveSocialCardModel(t *testing.T) {
	m := &autopilotMedia{}
	ctx := context.Background()

	t.Run("image always resolves to zenit-card-v1", func(t *testing.T) {
		for _, vm := range []string{"", "auto", "zenit-browser-reel-v1"} {
			params := map[string]any{}
			got := m.resolveSocialCardModel(ctx, autopilot.MediaAttachRequest{
				Kind:       domain.MediaKindImage,
				VideoModel: vm,
			}, params)
			if got != "zenit-card-v1" {
				t.Fatalf("videoModel=%q: got %q, want zenit-card-v1", vm, got)
			}
		}
	})

	t.Run("video empty or auto without browser routes resolves to zenit-reel-v1", func(t *testing.T) {
		for _, vm := range []string{"", "auto", "  AUTO  ", "veo-2.0"} {
			params := map[string]any{}
			got := m.resolveSocialCardModel(ctx, autopilot.MediaAttachRequest{
				Kind:          domain.MediaKindVideo,
				VideoModel:    vm,
				BrowserRoutes: []string{"  ", ""},
			}, params)
			if got != "zenit-reel-v1" {
				t.Fatalf("videoModel=%q: got %q, want zenit-reel-v1", vm, got)
			}
			if _, hasURLs := params["browserUrls"]; hasURLs {
				t.Fatalf("videoModel=%q: expected no browserUrls, got %v", vm, params["browserUrls"])
			}
		}
	})

	t.Run("video explicit zenit-browser-reel-v1 sets fallback flag and routes", func(t *testing.T) {
		params := map[string]any{}
		got := m.resolveSocialCardModel(ctx, autopilot.MediaAttachRequest{
			Kind:            domain.MediaKindVideo,
			VideoModel:      "zenit-browser-reel-v1",
			BrowserAuthMode: "anonymous",
			PillarID:        "hardware",
		}, params)
		if got != "zenit-browser-reel-v1" {
			t.Fatalf("got %q, want zenit-browser-reel-v1", got)
		}
		if allow, _ := params["allowFallbackToCardReel"].(bool); !allow {
			t.Fatalf("expected allowFallbackToCardReel=true, got %v", params["allowFallbackToCardReel"])
		}
		if auth, _ := params["browserAuthMode"].(string); auth != "anonymous" {
			t.Fatalf("expected browserAuthMode=anonymous, got %q", auth)
		}
		routes, _ := params["browserUrls"].([]string)
		if !slices.Equal(routes, []string{"/hardware"}) {
			t.Fatalf("expected browserUrls=[/hardware], got %v", routes)
		}
	})

	t.Run("video auto with active browser routes resolves to zenit-browser-reel-v1", func(t *testing.T) {
		params := map[string]any{}
		got := m.resolveSocialCardModel(ctx, autopilot.MediaAttachRequest{
			Kind:          domain.MediaKindVideo,
			VideoModel:    "auto",
			BrowserRoutes: []string{"/flex", "/preise"},
		}, params)
		if got != "zenit-browser-reel-v1" {
			t.Fatalf("got %q, want zenit-browser-reel-v1", got)
		}
		if allow, _ := params["allowFallbackToCardReel"].(bool); !allow {
			t.Fatalf("expected allowFallbackToCardReel=true, got %v", params["allowFallbackToCardReel"])
		}
		routes, _ := params["browserUrls"].([]string)
		if !slices.Equal(routes, []string{"/flex", "/preise"}) {
			t.Fatalf("expected browserUrls=[/flex /preise], got %v", routes)
		}
	})

	t.Run("video explicit zenit-reel-v1 clears browser params even when routes exist", func(t *testing.T) {
		params := map[string]any{"browserUrls": []string{"/stale"}, "browserAuthMode": "auto"}
		got := m.resolveSocialCardModel(ctx, autopilot.MediaAttachRequest{
			Kind:          domain.MediaKindVideo,
			VideoModel:    "zenit-reel-v1",
			BrowserRoutes: []string{"/flex"},
		}, params)
		if got != "zenit-reel-v1" {
			t.Fatalf("got %q, want zenit-reel-v1", got)
		}
		if _, ok := params["browserUrls"]; ok {
			t.Fatalf("expected browserUrls to be cleared, got %v", params["browserUrls"])
		}
	})
}

func TestShouldRunSocialCardFallback(t *testing.T) {
	cases := []struct {
		name         string
		kind         domain.MediaKind
		prefProvider string
		genProvider  string
		want         bool
	}{
		{"image ai provider", domain.MediaKindImage, brand.PillarMediaAI, "", true},
		{"video ai provider", domain.MediaKindVideo, brand.PillarMediaAI, "", true},
		{"image auto provider", domain.MediaKindImage, brand.PillarMediaAuto, "", true},
		{"video auto provider", domain.MediaKindVideo, brand.PillarMediaAuto, "", true},
		{"image empty provider", domain.MediaKindImage, "", "", true},
		{"video empty provider", domain.MediaKindVideo, "", "", true},
		{"already social-card", domain.MediaKindVideo, brand.PillarMediaAuto, brand.PillarMediaSocialCard, false},
		{"social-card preferred", domain.MediaKindImage, brand.PillarMediaSocialCard, "", false},
		{"audio never falls back", domain.MediaKindAudio, brand.PillarMediaAuto, "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := shouldRunSocialCardFallback(tc.kind, tc.prefProvider, tc.genProvider); got != tc.want {
				t.Fatalf("shouldRunSocialCardFallback(%q, %q, %q) = %v, want %v", tc.kind, tc.prefProvider, tc.genProvider, got, tc.want)
			}
		})
	}
}

func TestBuildSocialCardFallbackInput(t *testing.T) {
	m := &autopilotMedia{}
	ctx := context.Background()

	videoParams := map[string]any{}
	audioID := uuid.New()
	videoFB := m.buildSocialCardFallbackInput(
		ctx,
		autopilot.MediaAttachRequest{Kind: domain.MediaKindVideo, VideoModel: "auto"},
		"Draft Text",
		"4:5",
		media.GenerateInput{
			Prompt:             "AI Prompt",
			AltText:            "Alt",
			AttachAudioAssetID: &audioID,
			MuxWithVideo:       true,
			VoiceoverScript:    "Hallo Zenit!",
			ReelAudioMode:      settings.ReelAudioModeVoiceoverBed,
		},
		videoParams,
	)
	if videoFB.Provider != brand.PillarMediaSocialCard {
		t.Fatalf("video fallback provider = %q, want %q", videoFB.Provider, brand.PillarMediaSocialCard)
	}
	if videoFB.Model != "zenit-reel-v1" {
		t.Fatalf("video fallback model = %q, want zenit-reel-v1", videoFB.Model)
	}
	if videoFB.AspectRatio != "9:16" {
		t.Fatalf("video fallback aspect = %q, want 9:16", videoFB.AspectRatio)
	}
	if videoFB.AttachAudioAssetID == nil || *videoFB.AttachAudioAssetID != audioID {
		t.Fatalf("video fallback AttachAudioAssetID = %v, want %s", videoFB.AttachAudioAssetID, audioID)
	}
	if !videoFB.MuxWithVideo {
		t.Fatalf("video fallback MuxWithVideo = false, want true")
	}
	if videoFB.VoiceoverScript != "Hallo Zenit!" || videoFB.ReelAudioMode != settings.ReelAudioModeVoiceoverBed {
		t.Fatalf("video fallback did not propagate voiceover fields: script=%q mode=%q", videoFB.VoiceoverScript, videoFB.ReelAudioMode)
	}

	videoNoAudioFB := m.buildSocialCardFallbackInput(
		ctx,
		autopilot.MediaAttachRequest{Kind: domain.MediaKindVideo, VideoModel: "auto"},
		"Draft Text",
		"4:5",
		media.GenerateInput{Prompt: "AI Prompt", AltText: "Alt"},
		map[string]any{},
	)
	if videoNoAudioFB.AttachAudioAssetID != nil || videoNoAudioFB.MuxWithVideo {
		t.Fatalf("expected nil audio and MuxWithVideo=false when genIn has no audio, got id=%v mux=%v",
			videoNoAudioFB.AttachAudioAssetID, videoNoAudioFB.MuxWithVideo)
	}

	imageParams := map[string]any{}
	imageFB := m.buildSocialCardFallbackInput(
		ctx,
		autopilot.MediaAttachRequest{Kind: domain.MediaKindImage},
		"",
		"4:5",
		media.GenerateInput{
			Prompt:             "Suggested Prompt",
			AltText:            "Alt",
			AttachAudioAssetID: &audioID,
			MuxWithVideo:       true,
		},
		imageParams,
	)
	if imageFB.Provider != brand.PillarMediaSocialCard {
		t.Fatalf("image fallback provider = %q, want %q", imageFB.Provider, brand.PillarMediaSocialCard)
	}
	if imageFB.Model != "zenit-card-v1" {
		t.Fatalf("image fallback model = %q, want zenit-card-v1", imageFB.Model)
	}
	if imageFB.Prompt != "Suggested Prompt" {
		t.Fatalf("image fallback prompt = %q, want Suggested Prompt", imageFB.Prompt)
	}
	if imageFB.AttachAudioAssetID != nil || imageFB.MuxWithVideo {
		t.Fatalf("image fallback must not propagate audio mux fields, got id=%v mux=%v",
			imageFB.AttachAudioAssetID, imageFB.MuxWithVideo)
	}
}

func TestShouldAttachReelVoiceover(t *testing.T) {
	cases := []struct {
		name          string
		includeAudio  bool
		reelAudioMode string
		want          bool
	}{
		{"voiceover mode with includeAudio=true", true, settings.ReelAudioModeVoiceover, true},
		{"voiceover mode with includeAudio=false", false, settings.ReelAudioModeVoiceover, true},
		{"voiceover mode case-insensitive", false, "  VOICEOVER ", true},
		{"silence mode with includeAudio=true", true, settings.ReelAudioModeSilence, false},
		{"silence mode with includeAudio=false", false, settings.ReelAudioModeSilence, false},
		{"ambient mode with includeAudio=true", true, settings.ReelAudioModeAmbient, false},
		{"ambient mode with includeAudio=false", false, settings.ReelAudioModeAmbient, false},
		{"empty mode with includeAudio=true", true, "", true},
		{"empty mode with includeAudio=false", false, "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := shouldAttachReelVoiceover(tc.includeAudio, tc.reelAudioMode); got != tc.want {
				t.Fatalf("shouldAttachReelVoiceover(%v, %q) = %v, want %v", tc.includeAudio, tc.reelAudioMode, got, tc.want)
			}
		})
	}
}

type fakeMediaAssetGetter struct {
	mu     sync.Mutex
	polls  int
	asset  domain.MediaAsset
	onPoll func(poll int, a *domain.MediaAsset)
}

func (f *fakeMediaAssetGetter) GetMediaAsset(_ context.Context, _ uuid.UUID) (*domain.MediaAsset, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.polls++
	if f.onPoll != nil {
		f.onPoll(f.polls, &f.asset)
	}
	cp := f.asset
	return &cp, nil
}

func TestWaitForAudioAssetStatus(t *testing.T) {
	t.Run("returns immediately on ready even when Selected is false", func(t *testing.T) {
		id := uuid.New()
		getter := &fakeMediaAssetGetter{
			asset: domain.MediaAsset{ID: id, Status: domain.MediaStatusReady, Selected: false},
		}
		start := time.Now()
		got, err := waitForAudioAssetStatus(context.Background(), getter, id, 5*time.Millisecond, time.Second)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if got == nil || got.Status != domain.MediaStatusReady {
			t.Fatalf("got %+v, want READY", got)
		}
		if time.Since(start) > 200*time.Millisecond {
			t.Fatalf("expected immediate return on non-selected ready audio asset, took %s", time.Since(start))
		}
	})

	t.Run("returns immediately on failed", func(t *testing.T) {
		id := uuid.New()
		getter := &fakeMediaAssetGetter{
			asset: domain.MediaAsset{ID: id, Status: domain.MediaStatusFailed, Error: "tts error"},
		}
		start := time.Now()
		got, err := waitForAudioAssetStatus(context.Background(), getter, id, 5*time.Millisecond, time.Second)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if got == nil || got.Status != domain.MediaStatusFailed {
			t.Fatalf("got %+v, want FAILED", got)
		}
		if time.Since(start) > 200*time.Millisecond {
			t.Fatalf("expected immediate return on failed audio asset, took %s", time.Since(start))
		}
	})

	t.Run("polls until ready", func(t *testing.T) {
		id := uuid.New()
		getter := &fakeMediaAssetGetter{
			asset: domain.MediaAsset{ID: id, Status: domain.MediaStatusGenerating},
			onPoll: func(poll int, a *domain.MediaAsset) {
				if poll >= 3 {
					a.Status = domain.MediaStatusReady
				}
			},
		}
		got, err := waitForAudioAssetStatus(context.Background(), getter, id, 5*time.Millisecond, time.Second)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if got == nil || got.Status != domain.MediaStatusReady {
			t.Fatalf("got %+v, want READY", got)
		}
	})
}

type fakeMediaWaitStore struct {
	mu       sync.Mutex
	polls    int
	asset    domain.MediaAsset
	draft    domain.PlatformDraft
	draftErr error
	onPoll   func(poll int, s *fakeMediaWaitStore)
}

func (f *fakeMediaWaitStore) GetMediaAsset(_ context.Context, _ uuid.UUID) (*domain.MediaAsset, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.polls++
	if f.onPoll != nil {
		f.onPoll(f.polls, f)
	}
	cp := f.asset
	return &cp, nil
}

func (f *fakeMediaWaitStore) GetDraft(_ context.Context, _ uuid.UUID) (*domain.PlatformDraft, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.draftErr != nil {
		return nil, f.draftErr
	}
	cp := f.draft
	return &cp, nil
}

func TestMediaWaitTimeoutAndStatusSync(t *testing.T) {
	if got := mediaWaitTimeout(domain.MediaKindVideo); got != 210*time.Second {
		t.Fatalf("video wait timeout = %v, want 210s", got)
	}
	if got := mediaWaitTimeout(domain.MediaKindImage); got != 90*time.Second {
		t.Fatalf("image wait timeout = %v, want 90s", got)
	}

	t.Run("waits until draft.Media is populated even if Selected is true", func(t *testing.T) {
		draftID := uuid.New()
		assetID := uuid.New()
		st := &fakeMediaWaitStore{
			asset: domain.MediaAsset{ID: assetID, DraftID: draftID, Status: domain.MediaStatusReady, Selected: true},
			draft: domain.PlatformDraft{ID: draftID, Media: nil},
			onPoll: func(poll int, s *fakeMediaWaitStore) {
				if poll >= 3 {
					s.draft.Media = json.RawMessage(`[{"assetId":"` + assetID.String() + `"}]`)
				}
			},
		}
		got, err := waitForMediaAssetStatus(context.Background(), st, draftID, assetID, 5*time.Millisecond, time.Second)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if got == nil || got.Status != domain.MediaStatusReady {
			t.Fatalf("got %+v, want READY", got)
		}
		if st.polls < 3 {
			t.Fatalf("expected waitForMediaAssetStatus to keep polling until draft.Media synced, polls=%d", st.polls)
		}
	})

	t.Run("returns immediately when draft is deleted", func(t *testing.T) {
		draftID := uuid.New()
		assetID := uuid.New()
		st := &fakeMediaWaitStore{
			asset:    domain.MediaAsset{ID: assetID, DraftID: draftID, Status: domain.MediaStatusReady, Selected: true},
			draftErr: store.ErrNotFound,
		}
		start := time.Now()
		_, err := waitForMediaAssetStatus(context.Background(), st, draftID, assetID, 5*time.Millisecond, time.Second)
		if !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("expected store.ErrNotFound, got %v", err)
		}
		if time.Since(start) > 200*time.Millisecond {
			t.Fatalf("expected immediate return on deleted draft, took %s", time.Since(start))
		}
	})

	t.Run("returns timeout error when asset remains generating", func(t *testing.T) {
		draftID := uuid.New()
		assetID := uuid.New()
		st := &fakeMediaWaitStore{
			asset: domain.MediaAsset{ID: assetID, DraftID: draftID, Status: domain.MediaStatusGenerating},
		}
		got, err := waitForMediaAssetStatus(context.Background(), st, draftID, assetID, 5*time.Millisecond, 30*time.Millisecond)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected DeadlineExceeded, got %v", err)
		}
		if got == nil || got.Status != domain.MediaStatusGenerating {
			t.Fatalf("unexpected asset: %+v", got)
		}
	})
}
