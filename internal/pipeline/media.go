package pipeline

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/mcpclient"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

// DefaultAssetTimeout bounds a single provider image/audio generation call.
const DefaultAssetTimeout = 90 * time.Second

// DefaultVideoTimeout bounds an asynchronous video generation call (e.g. Veo 3.1).
const DefaultVideoTimeout = 10 * time.Minute

// Media prompt field length limits (runes).
const (
	maxMediaPromptLen     = 2000
	maxVoiceoverScriptLen = 4000
)

var (
	// ErrNoMediaProvider means no enabled provider supports the requested
	// media modality (or the explicitly requested provider ID is unavailable).
	ErrNoMediaProvider = errors.New("pipeline: kein passender Media-Provider konfiguriert")
	// ErrMediaGenerationFailed means every candidate provider failed to produce
	// a media asset.
	ErrMediaGenerationFailed = errors.New("pipeline: Media-Generierung fehlgeschlagen")
)

// MediaGenerationError records all failed provider attempts for one modality.
type MediaGenerationError struct {
	Kind     string
	Attempts []publish.MediaError
	Cause    error
}

func (e *MediaGenerationError) Error() string {
	if len(e.Attempts) == 0 {
		return ErrMediaGenerationFailed.Error()
	}
	last := e.Attempts[len(e.Attempts)-1]
	if last.ProviderID != "" {
		return fmt.Sprintf("Media-Generierung (%s) über %s fehlgeschlagen: %s", e.Kind, last.ProviderID, last.Message)
	}
	return fmt.Sprintf("Media-Generierung (%s) fehlgeschlagen: %s", e.Kind, last.Message)
}

func (e *MediaGenerationError) Unwrap() []error {
	if e.Cause != nil {
		return []error{ErrMediaGenerationFailed, e.Cause}
	}
	return []error{ErrMediaGenerationFailed}
}

// AssetGenerateRequest describes a single-asset generation call (e.g. from the
// review UI regenerate endpoint).
type AssetGenerateRequest struct {
	Platform    string
	Kind        media.Capability
	Prompt      string
	AspectRatio string
	ProviderID  string
}

// MediaGenerator orchestrates automatic and on-demand media asset generation.
type MediaGenerator interface {
	GenerateForDraft(ctx context.Context, platform string, dm publish.DraftMedia) publish.DraftMedia
	GenerateAsset(ctx context.Context, req AssetGenerateRequest) (publish.MediaAttachment, error)
}

// MediaOrchestratorOptions configures a MediaOrchestrator.
type MediaOrchestratorOptions struct {
	Registry     *media.Registry
	Router       *media.Router
	Store        media.AssetStore
	AssetTimeout time.Duration
	VideoTimeout time.Duration
	Logger       *slog.Logger
	Now          func() time.Time
}

// MediaOrchestrator resolves providers via media.Router (configurable
// Smart-Fallback-Chain & Budget-Guard), enforces per-asset/video timeouts,
// redacts secrets from logs/errors and produces structured
// publish.MediaAttachment / publish.MediaError entries.
type MediaOrchestrator struct {
	registry     *media.Registry
	router       *media.Router
	store        media.AssetStore
	assetTimeout time.Duration
	videoTimeout time.Duration
	log          *slog.Logger
	now          func() time.Time
}

// NewMediaOrchestrator creates a MediaOrchestrator backed by a shared
// *media.Router (or *media.Registry) and optional media.AssetStore.
func NewMediaOrchestrator(opts MediaOrchestratorOptions) *MediaOrchestrator {
	timeout := opts.AssetTimeout
	if timeout <= 0 {
		timeout = DefaultAssetTimeout
	}
	videoTimeout := opts.VideoTimeout
	if videoTimeout <= 0 {
		if opts.AssetTimeout > 0 && opts.AssetTimeout < DefaultAssetTimeout {
			videoTimeout = opts.AssetTimeout
		} else {
			videoTimeout = DefaultVideoTimeout
		}
	}
	log := opts.Logger
	if log == nil {
		log = slog.Default()
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	reg := opts.Registry
	router := opts.Router
	if router != nil && reg == nil {
		reg = router.Registry()
	}
	if router == nil && reg != nil {
		routerVideoTimeout := opts.VideoTimeout
		if routerVideoTimeout <= 0 && opts.AssetTimeout > 0 && opts.AssetTimeout < DefaultAssetTimeout {
			routerVideoTimeout = opts.AssetTimeout
		}
		router = media.NewRouter(media.RouterOptions{
			Registry:     reg,
			AssetTimeout: opts.AssetTimeout,
			VideoTimeout: routerVideoTimeout,
			Logger:       log,
			Now:          now,
		})
	}
	return &MediaOrchestrator{
		registry:     reg,
		router:       router,
		store:        opts.Store,
		assetTimeout: timeout,
		videoTimeout: videoTimeout,
		log:          log.With("component", "pipeline.media"),
		now:          now,
	}
}

// OrderedProviders returns all registered providers supporting cap in default
// priority order: Gemini -> OpenArt -> others for image/video, ElevenLabs ->
// others for audio.
func OrderedProviders(reg *media.Registry, cap media.Capability) []media.Provider {
	if reg == nil {
		return nil
	}
	return media.NewRouter(media.RouterOptions{Registry: reg}).OrderedProviders(cap)
}

// GenerateForDraft generates assets for every non-empty prompt in dm for which
// at least one enabled provider is registered. Provider errors are logged with
// secret redaction and recorded in dm.Errors without failing draft creation.
func (o *MediaOrchestrator) GenerateForDraft(ctx context.Context, platform string, dm publish.DraftMedia) publish.DraftMedia {
	aspectRatio := resolveAspectRatio(platform, dm.AspectRatio, dm.Prompts.AspectRatio)
	dm.AspectRatio = aspectRatio
	if !dm.Prompts.IsZero() {
		dm.Prompts.AspectRatio = aspectRatio
	}
	if o == nil || o.router == nil {
		return dm
	}

	tasks := []struct {
		cap    media.Capability
		prompt string
	}{
		{media.CapabilityImage, strings.TrimSpace(dm.Prompts.ImagePrompt)},
		{media.CapabilityVideo, strings.TrimSpace(dm.Prompts.VideoPrompt)},
		{media.CapabilityAudio, strings.TrimSpace(dm.Prompts.VoiceoverScript)},
	}

	for _, t := range tasks {
		if t.prompt == "" {
			continue
		}
		if len(o.router.OrderedProviders(t.cap)) == 0 {
			continue
		}
		attachments, attempts, _ := o.generateViaRouter(ctx, platform, t.cap, t.prompt, aspectRatio, "")
		if len(attachments) > 0 {
			dm.Assets = append(dm.Assets, attachments...)
		} else if len(attempts) > 0 {
			dm.Errors = append(dm.Errors, attempts...)
		}
	}
	return dm
}

// GenerateAsset generates a single asset using either req.ProviderID (when
// set) or the prioritized provider chain with automatic fallback and Budget-Guard.
func (o *MediaOrchestrator) GenerateAsset(ctx context.Context, req AssetGenerateRequest) (publish.MediaAttachment, error) {
	if !media.ValidCapability(req.Kind) {
		return publish.MediaAttachment{}, &InputError{Path: "kind", Message: "Erlaubte Medientypen sind image, video oder audio."}
	}
	prompt := strings.TrimSpace(req.Prompt)
	if prompt == "" {
		return publish.MediaAttachment{}, &InputError{Path: "prompt", Message: "Gib einen Prompt für die Generierung ein."}
	}
	if o == nil || o.router == nil {
		return publish.MediaAttachment{}, ErrNoMediaProvider
	}

	pid := strings.TrimSpace(req.ProviderID)
	if pid != "" {
		if o.registry == nil {
			return publish.MediaAttachment{}, fmt.Errorf("%w: %s", ErrNoMediaProvider, pid)
		}
		p, ok := o.registry.Get(pid)
		if !ok || !p.Supports(req.Kind) {
			return publish.MediaAttachment{}, fmt.Errorf("%w: %s", ErrNoMediaProvider, pid)
		}
	} else if len(o.router.OrderedProviders(req.Kind)) == 0 {
		return publish.MediaAttachment{}, fmt.Errorf("%w: %s", ErrNoMediaProvider, req.Kind)
	}

	aspectRatio := resolveAspectRatio(req.Platform, req.AspectRatio, "")
	attachments, attempts, err := o.generateViaRouter(ctx, req.Platform, req.Kind, prompt, aspectRatio, pid)
	if len(attachments) > 0 {
		return attachments[0], nil
	}
	if errors.Is(err, media.ErrProviderNotFound) {
		return publish.MediaAttachment{}, fmt.Errorf("%w: %s", ErrNoMediaProvider, req.Kind)
	}
	return publish.MediaAttachment{}, &MediaGenerationError{Kind: string(req.Kind), Attempts: attempts, Cause: err}
}

func (o *MediaOrchestrator) generateViaRouter(
	ctx context.Context,
	platform string,
	cap media.Capability,
	prompt string,
	aspectRatio string,
	preferredProviderID string,
) ([]publish.MediaAttachment, []publish.MediaError, error) {
	params := map[string]any{
		"aspect_ratio": aspectRatio,
		"aspectRatio":  aspectRatio,
		"platform":     platform,
	}
	res, fallbackAttempts, err := o.router.Generate(ctx, media.GenerateRequest{
		Capability: cap,
		Prompt:     prompt,
		Params:     params,
	}, preferredProviderID)

	attempts := make([]publish.MediaError, 0, len(fallbackAttempts))
	for _, fa := range fallbackAttempts {
		at := fa.At
		if at.IsZero() {
			at = o.now()
		}
		attempts = append(attempts, publish.MediaError{
			Kind:       string(cap),
			ProviderID: fa.ProviderID,
			Message:    mcpclient.RedactSecrets(fa.Error),
			At:         at.UTC().Format(time.RFC3339),
		})
	}

	if err == nil && res != nil && len(res.Assets) > 0 {
		attachments := make([]publish.MediaAttachment, 0, len(res.Assets))
		for _, a := range res.Assets {
			providerID := strings.TrimSpace(res.ProviderID)
			if providerID == "" {
				providerID = strings.TrimSpace(a.ProviderID)
			}
			createdAt := a.CreatedAt
			if createdAt.IsZero() {
				createdAt = o.now()
			}
			attachments = append(attachments, publish.MediaAttachment{
				ID:          a.ID,
				Kind:        string(cap),
				MimeType:    a.MimeType,
				SizeBytes:   a.SizeBytes,
				URL:         "/api/media/assets/" + a.ID,
				AspectRatio: aspectRatio,
				Prompt:      prompt,
				ProviderID:  providerID,
				ToolName:    res.ToolName,
				Status:      publish.MediaStatusReady,
				CreatedAt:   createdAt.UTC().Format(time.RFC3339),
			})
		}
		return attachments, attempts, nil
	}

	return nil, attempts, err
}

func resolveAspectRatio(platform string, preferred ...string) string {
	for _, r := range preferred {
		r = strings.TrimSpace(r)
		if ValidAspectRatio(r) {
			return r
		}
	}
	return PlatformMediaSpec(platform).AspectRatio
}

func sanitizeMediaPrompts(platform string, in *publish.MediaPrompts) (string, publish.MediaPrompts) {
	spec := PlatformMediaSpec(platform)
	aspectRatio := spec.AspectRatio
	var prompts publish.MediaPrompts
	if in != nil {
		if ValidAspectRatio(in.AspectRatio) {
			aspectRatio = strings.TrimSpace(in.AspectRatio)
		}
		prompts.ImagePrompt = truncate(in.ImagePrompt, maxMediaPromptLen)
		prompts.VideoPrompt = truncate(in.VideoPrompt, maxMediaPromptLen)
		prompts.VoiceoverScript = truncate(in.VoiceoverScript, maxVoiceoverScriptLen)
		if !prompts.IsZero() || ValidAspectRatio(in.AspectRatio) {
			prompts.AspectRatio = aspectRatio
		}
	}
	return aspectRatio, prompts
}

func buildDraftMedia(platform string, in *publish.MediaPrompts) publish.DraftMedia {
	aspectRatio, prompts := sanitizeMediaPrompts(platform, in)
	return publish.DraftMedia{
		AspectRatio: aspectRatio,
		Prompts:     prompts,
	}
}

// mergeRewriteMedia updates existing DraftMedia with prompts from a rewrite
// answer and returns the modalities whose prompts changed.
func mergeRewriteMedia(existing publish.DraftMedia, platform string, in *publish.MediaPrompts) (publish.DraftMedia, []media.Capability) {
	if in == nil {
		return existing, nil
	}
	aspectRatio, incoming := sanitizeMediaPrompts(platform, in)
	if existing.AspectRatio == "" || ValidAspectRatio(in.AspectRatio) {
		existing.AspectRatio = aspectRatio
	}
	existing.Prompts.AspectRatio = existing.AspectRatio

	var changed []media.Capability
	if incoming.ImagePrompt != "" && incoming.ImagePrompt != existing.Prompts.ImagePrompt {
		existing.Prompts.ImagePrompt = incoming.ImagePrompt
		changed = append(changed, media.CapabilityImage)
	}
	if incoming.VideoPrompt != "" && incoming.VideoPrompt != existing.Prompts.VideoPrompt {
		existing.Prompts.VideoPrompt = incoming.VideoPrompt
		changed = append(changed, media.CapabilityVideo)
	}
	if incoming.VoiceoverScript != "" && incoming.VoiceoverScript != existing.Prompts.VoiceoverScript {
		existing.Prompts.VoiceoverScript = incoming.VoiceoverScript
		changed = append(changed, media.CapabilityAudio)
	}
	return existing, changed
}

// replaceOrAppendAsset replaces an existing asset with matching replaceID (or
// first matching kind when replaceID is empty) or appends att.
func replaceOrAppendAsset(assets []publish.MediaAttachment, att publish.MediaAttachment, replaceID string) []publish.MediaAttachment {
	out := append([]publish.MediaAttachment(nil), assets...)
	if replaceID != "" {
		for i := range out {
			if out[i].ID == replaceID {
				out[i] = att
				return out
			}
		}
	}
	for i := range out {
		if strings.EqualFold(out[i].Kind, att.Kind) {
			out[i] = att
			return out
		}
	}
	return append(out, att)
}

// clearMediaErrors removes previous errors for kind.
func clearMediaErrors(errs []publish.MediaError, kind string) []publish.MediaError {
	if len(errs) == 0 {
		return nil
	}
	out := make([]publish.MediaError, 0, len(errs))
	for _, e := range errs {
		if !strings.EqualFold(e.Kind, kind) {
			out = append(out, e)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// prepareDraftMedia builds DraftMedia from the LLM prompts and, when a
// MediaGenerator is configured on s, automatically generates media assets.
func (s *Service) prepareDraftMedia(ctx context.Context, platform string, prompts *publish.MediaPrompts) publish.DraftMedia {
	dm := buildDraftMedia(platform, prompts)
	if s.opts.Media != nil {
		dm = s.opts.Media.GenerateForDraft(ctx, platform, dm)
	}
	return dm
}

// generateRewriteMedia generates assets for modalities whose prompts changed
// during a rewrite, replacing existing assets of the same kind and recording
// non-fatal errors in dm.Errors.
func (s *Service) generateRewriteMedia(ctx context.Context, platform string, dm publish.DraftMedia, kinds []media.Capability) publish.DraftMedia {
	if s.opts.Media == nil || len(kinds) == 0 {
		return dm
	}
	for _, cap := range kinds {
		var prompt string
		switch cap {
		case media.CapabilityImage:
			prompt = strings.TrimSpace(dm.Prompts.ImagePrompt)
		case media.CapabilityVideo:
			prompt = strings.TrimSpace(dm.Prompts.VideoPrompt)
		case media.CapabilityAudio:
			prompt = strings.TrimSpace(dm.Prompts.VoiceoverScript)
		}
		if prompt == "" {
			continue
		}
		att, err := s.opts.Media.GenerateAsset(ctx, AssetGenerateRequest{
			Platform:    platform,
			Kind:        cap,
			Prompt:      prompt,
			AspectRatio: dm.AspectRatio,
		})
		if err != nil {
			if errors.Is(err, ErrNoMediaProvider) {
				continue
			}
			var mge *MediaGenerationError
			if errors.As(err, &mge) && len(mge.Attempts) > 0 {
				dm.Errors = append(clearMediaErrors(dm.Errors, string(cap)), mge.Attempts...)
			} else {
				dm.Errors = append(clearMediaErrors(dm.Errors, string(cap)), publish.MediaError{
					Kind:    string(cap),
					Message: mcpclient.RedactSecrets(err.Error()),
					At:      time.Now().UTC().Format(time.RFC3339),
				})
			}
			continue
		}
		dm.Assets = replaceOrAppendAsset(dm.Assets, att, "")
		dm.Errors = clearMediaErrors(dm.Errors, string(cap))
	}
	return dm
}

// Compile-time interface check.
var _ MediaGenerator = (*MediaOrchestrator)(nil)
