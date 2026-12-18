package media

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media/provider"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

type fakePromptSuggester struct {
	mu      sync.Mutex
	calls   int
	lastReq PromptSuggestRequest
	fn      func(ctx context.Context, req PromptSuggestRequest) (domain.MediaPromptSuggestion, error)
}

func (f *fakePromptSuggester) SuggestMediaPrompt(ctx context.Context, req PromptSuggestRequest) (domain.MediaPromptSuggestion, error) {
	f.mu.Lock()
	f.calls++
	f.lastReq = req
	fn := f.fn
	f.mu.Unlock()
	if fn == nil {
		return domain.MediaPromptSuggestion{}, nil
	}
	return fn(ctx, req)
}

func (f *fakePromptSuggester) snapshot() (int, PromptSuggestRequest) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls, f.lastReq
}

func newPromptTestService(ms mediaStore, ps PromptSuggester, cfgFn func() Config, logBuf *bytes.Buffer) *Service {
	var logger *slog.Logger
	if logBuf != nil {
		logger = slog.New(slog.NewTextHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	}
	svc := NewService(ServiceOptions{
		Config:  cfgFn,
		Prompts: ps,
		Muxer:   NewMuxer(WithFFmpegBinary("")),
		Logger:  logger,
	})
	if ms != nil {
		svc.withStore(ms)
	}
	return svc
}

func TestSuggestPromptHappyPathJSON(t *testing.T) {
	const rawJSON = `{
		"prompt": "Minimalist studio photo of a lighthouse at sunrise, warm amber rim light",
		"negativePrompt": "text overlay, watermark, blurry horizon",
		"altText": "Warm sunrise photo of a minimalist lighthouse on coastal rocks",
		"aspectRatio": "4:5",
		"voiceoverScript": "Built for calm, reliable broadcasts every morning.",
		"durationSeconds": 15
	}`
	var expected domain.MediaPromptSuggestion
	if err := json.Unmarshal([]byte(rawJSON), &expected); err != nil {
		t.Fatalf("unmarshal suggestion JSON: %v", err)
	}

	draftMastodon := &domain.PlatformDraft{
		ID:       uuid.New(),
		Platform: "mastodon",
		Text:     "Launch day note with confidential-draft-marker",
	}
	draftOther := &domain.PlatformDraft{
		ID:       uuid.New(),
		Platform: "bluesky",
		Text:     "Default aspect ratio draft",
	}
	ms := newFakeMediaStore(draftMastodon, draftOther)

	var logBuf bytes.Buffer
	suggester := &fakePromptSuggester{
		fn: func(_ context.Context, _ PromptSuggestRequest) (domain.MediaPromptSuggestion, error) {
			return expected, nil
		},
	}
	svc := newPromptTestService(ms, suggester, func() Config {
		return Config{
			Defaults: DefaultsConfig{
				AspectRatios:     map[string]string{"mastodon": "4:5"},
				BrandVisualStyle: "  clean editorial photography  ",
			},
		}
	}, &logBuf)
	defer svc.Close()

	got, err := svc.SuggestPrompt(context.Background(), draftMastodon.ID, PromptSuggestInput{
		Kind:             domain.MediaKindVideo,
		IncludeVoiceover: true,
		Style:            "  cinematic soft light  ",
	})
	if err != nil {
		t.Fatalf("SuggestPrompt: %v", err)
	}
	if got != expected {
		t.Fatalf("got suggestion %+v, want %+v", got, expected)
	}

	calls, req := suggester.snapshot()
	if calls != 1 {
		t.Fatalf("suggester calls = %d, want 1", calls)
	}
	if req.Draft.ID != draftMastodon.ID || req.Kind != domain.MediaKindVideo || !req.IncludeVoiceover {
		t.Fatalf("unexpected request fields: %+v", req)
	}
	if req.AspectRatio != "4:5" {
		t.Fatalf("AspectRatio = %q, want 4:5", req.AspectRatio)
	}
	if req.Style != "cinematic soft light" {
		t.Fatalf("Style = %q, want trimmed style", req.Style)
	}
	if req.BrandVisualStyle != "clean editorial photography" {
		t.Fatalf("BrandVisualStyle = %q, want trimmed brand visual style", req.BrandVisualStyle)
	}

	// Verify platform without configured ratio falls back to DefaultAspectRatio.
	if _, err := svc.SuggestPrompt(context.Background(), draftOther.ID, PromptSuggestInput{
		Kind: domain.MediaKindImage,
	}); err != nil {
		t.Fatalf("SuggestPrompt default aspect ratio: %v", err)
	}
	_, req2 := suggester.snapshot()
	if req2.AspectRatio != DefaultAspectRatio {
		t.Fatalf("fallback AspectRatio = %q, want %q", req2.AspectRatio, DefaultAspectRatio)
	}

	logs := logBuf.String()
	if !strings.Contains(logs, "media prompt suggestion started") || !strings.Contains(logs, "media prompt suggestion finished") {
		t.Fatalf("expected start/finish logs, got: %s", logs)
	}
	if strings.Contains(logs, "confidential-draft-marker") || strings.Contains(logs, expected.Prompt) {
		t.Fatalf("logs unexpectedly leaked draft or prompt content: %s", logs)
	}
}

func TestSuggestPromptContextCanceled(t *testing.T) {
	draft := &domain.PlatformDraft{ID: uuid.New(), Platform: "mastodon", Text: "Cancel test"}
	ms := newFakeMediaStore(draft)

	t.Run("pre-canceled", func(t *testing.T) {
		var logBuf bytes.Buffer
		suggester := &fakePromptSuggester{
			fn: func(ctx context.Context, _ PromptSuggestRequest) (domain.MediaPromptSuggestion, error) {
				return domain.MediaPromptSuggestion{}, ctx.Err()
			},
		}
		svc := newPromptTestService(ms, suggester, nil, &logBuf)
		defer svc.Close()

		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		start := time.Now()
		_, err := svc.SuggestPrompt(ctx, draft.ID, PromptSuggestInput{Kind: domain.MediaKindImage})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
			t.Fatalf("pre-canceled SuggestPrompt took %v, expected prompt return", elapsed)
		}
	})

	t.Run("canceled in-flight", func(t *testing.T) {
		var logBuf bytes.Buffer
		started := make(chan struct{})
		suggester := &fakePromptSuggester{
			fn: func(ctx context.Context, _ PromptSuggestRequest) (domain.MediaPromptSuggestion, error) {
				close(started)
				<-ctx.Done()
				return domain.MediaPromptSuggestion{}, ctx.Err()
			},
		}
		svc := newPromptTestService(ms, suggester, nil, &logBuf)
		defer svc.Close()

		ctx, cancel := context.WithCancel(context.Background())
		errCh := make(chan error, 1)
		go func() {
			_, err := svc.SuggestPrompt(ctx, draft.ID, PromptSuggestInput{Kind: domain.MediaKindVideo})
			errCh <- err
		}()

		<-started
		cancelAt := time.Now()
		cancel()

		select {
		case err := <-errCh:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("err = %v, want context.Canceled", err)
			}
			if elapsed := time.Since(cancelAt); elapsed > 500*time.Millisecond {
				t.Fatalf("in-flight SuggestPrompt took %v after cancel", elapsed)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for canceled SuggestPrompt to return")
		}
	})
}

func TestSuggestPromptContextDeadlineExceeded(t *testing.T) {
	draft := &domain.PlatformDraft{ID: uuid.New(), Platform: "bluesky", Text: "Timeout test"}
	ms := newFakeMediaStore(draft)

	var logBuf bytes.Buffer
	suggester := &fakePromptSuggester{
		fn: func(ctx context.Context, _ PromptSuggestRequest) (domain.MediaPromptSuggestion, error) {
			select {
			case <-time.After(5 * time.Second):
				return domain.MediaPromptSuggestion{Prompt: "too late"}, nil
			case <-ctx.Done():
				return domain.MediaPromptSuggestion{}, ctx.Err()
			}
		},
	}
	svc := newPromptTestService(ms, suggester, nil, &logBuf)
	defer svc.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, err := svc.SuggestPrompt(ctx, draft.ID, PromptSuggestInput{Kind: domain.MediaKindAudio})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want context.DeadlineExceeded", err)
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("SuggestPrompt took %v, expected prompt deadline return", elapsed)
	}
}

func TestSuggestPromptValidationAndMissingDeps(t *testing.T) {
	draft := &domain.PlatformDraft{ID: uuid.New(), Platform: "mastodon", Text: "Validation draft"}
	ms := newFakeMediaStore(draft)

	t.Run("invalid kind", func(t *testing.T) {
		suggester := &fakePromptSuggester{}
		svc := newPromptTestService(ms, suggester, nil, nil)
		defer svc.Close()

		_, err := svc.SuggestPrompt(context.Background(), draft.ID, PromptSuggestInput{Kind: domain.MediaKind("invalid")})
		if !errors.Is(err, ErrInvalidMedia) {
			t.Fatalf("err = %v, want ErrInvalidMedia", err)
		}
		if calls, _ := suggester.snapshot(); calls != 0 {
			t.Fatalf("expected suggester not called, got %d", calls)
		}
	})

	t.Run("nil store", func(t *testing.T) {
		suggester := &fakePromptSuggester{}
		svc := newPromptTestService(nil, suggester, nil, nil)
		defer svc.Close()

		_, err := svc.SuggestPrompt(context.Background(), draft.ID, PromptSuggestInput{Kind: domain.MediaKindImage})
		if !errors.Is(err, ErrInvalidMedia) {
			t.Fatalf("err = %v, want ErrInvalidMedia", err)
		}
		if calls, _ := suggester.snapshot(); calls != 0 {
			t.Fatalf("expected suggester not called, got %d", calls)
		}
	})

	t.Run("nil suggester", func(t *testing.T) {
		svc := newPromptTestService(ms, nil, nil, nil)
		defer svc.Close()

		_, err := svc.SuggestPrompt(context.Background(), draft.ID, PromptSuggestInput{Kind: domain.MediaKindImage})
		if !errors.Is(err, provider.ErrNotConfigured) {
			t.Fatalf("err = %v, want provider.ErrNotConfigured", err)
		}
	})

	t.Run("missing draft", func(t *testing.T) {
		suggester := &fakePromptSuggester{}
		svc := newPromptTestService(ms, suggester, nil, nil)
		defer svc.Close()

		_, err := svc.SuggestPrompt(context.Background(), uuid.New(), PromptSuggestInput{Kind: domain.MediaKindImage})
		if !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("err = %v, want store.ErrNotFound", err)
		}
		if calls, _ := suggester.snapshot(); calls != 0 {
			t.Fatalf("expected suggester not called, got %d", calls)
		}
	})
}

func TestSuggestPromptErrorAndLogRedaction(t *testing.T) {
	const (
		openAIKey  = "sk-promptsecret1234567890"
		geminiKey  = "AIzaPromptSecretKey123456"
		bearerTok  = "tok-prompt-bearer-secret"
		queryKey   = "qsecret987654"
		headerKey  = "hdr-secret-value-555"
		draftToken = "draft-private-marker-42"
	)
	draft := &domain.PlatformDraft{
		ID:       uuid.New(),
		Platform: "mastodon",
		Text:     "Secret draft body " + draftToken,
	}
	ms := newFakeMediaStore(draft)

	sentinelErr := errors.New("malformed JSON from router")
	rawErr := fmt.Errorf("%w: openai=%s gemini=%s Bearer %s https://llm.example/v1?api_key=%s x-goog-api-key:%s",
		sentinelErr, openAIKey, geminiKey, bearerTok, queryKey, headerKey)

	var logBuf bytes.Buffer
	suggester := &fakePromptSuggester{
		fn: func(_ context.Context, _ PromptSuggestRequest) (domain.MediaPromptSuggestion, error) {
			return domain.MediaPromptSuggestion{}, rawErr
		},
	}
	svc := newPromptTestService(ms, suggester, nil, &logBuf)
	defer svc.Close()

	_, err := svc.SuggestPrompt(context.Background(), draft.ID, PromptSuggestInput{
		Kind:  domain.MediaKindImage,
		Style: "style-marker-" + openAIKey,
	})
	if err == nil {
		t.Fatal("expected error from SuggestPrompt")
	}
	if !errors.Is(err, sentinelErr) {
		t.Fatalf("err = %v, want wrapped sentinel %v", err, sentinelErr)
	}

	secrets := []string{openAIKey, geminiKey, bearerTok, queryKey, headerKey, draftToken}
	logs := logBuf.String()
	if !strings.Contains(logs, "media prompt suggestion failed") {
		t.Fatalf("expected failure log entry, got: %s", logs)
	}
	if !strings.Contains(logs, "[REDACTED]") {
		t.Fatalf("expected redacted markers in logs, got: %s", logs)
	}
	for _, secret := range secrets {
		if strings.Contains(logs, secret) {
			t.Fatalf("secret %q leaked into SuggestPrompt logs: %s", secret, logs)
		}
	}

	// Ensure progress tracker entries (if any) never contain secrets.
	recent := svc.RecentLogs(20)
	recentJSON, marshalErr := json.Marshal(recent)
	if marshalErr != nil {
		t.Fatalf("marshal RecentLogs: %v", marshalErr)
	}
	for _, secret := range secrets {
		if strings.Contains(string(recentJSON), secret) {
			t.Fatalf("secret %q leaked into progress tracker RecentLogs: %s", secret, string(recentJSON))
		}
	}

	// Record finding without editing unassigned internal/media/service.go:
	// SuggestPrompt redacts err.Error() in logs, and web.Server.mediaFail maps
	// errors to fixed safe HTTP messages, but Service.SuggestPrompt returns the
	// underlying suggester error directly.
	for _, secret := range []string{openAIKey, geminiKey, bearerTok, queryKey, headerKey} {
		if strings.Contains(err.Error(), secret) {
			t.Logf("NOTE: Service.SuggestPrompt returned raw error containing secret pattern %q (redacted in logs only)", secret)
			break
		}
	}
}
