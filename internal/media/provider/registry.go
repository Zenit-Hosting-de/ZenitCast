package provider

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
)

// RoutingConfig defines ordered fallback lists of provider IDs or MCP targets
// ("mcp:<serverId>:<tool>").
type RoutingConfig struct {
	Image        []string
	Video        []string
	ImageToVideo []string
	AudioTTS     []string
	AudioSFX     []string
	AudioMusic   []string
}

// MCPBridgeResolver resolves a dynamic "mcp:<serverId>:<tool>" routing target
// into a Provider implementation.
type MCPBridgeResolver func(serverID, toolName string) (Provider, error)

// ParseMCPTarget parses a target of the form "mcp:<serverId>:<tool>".
func ParseMCPTarget(target string) (serverID, toolName string, ok bool) {
	if !strings.HasPrefix(target, "mcp:") {
		return "", "", false
	}
	rest := strings.TrimPrefix(target, "mcp:")
	parts := strings.SplitN(rest, ":", 2)
	if len(parts) != 2 {
		return "", "", false
	}
	serverID = strings.TrimSpace(parts[0])
	toolName = strings.TrimSpace(parts[1])
	if serverID == "" || toolName == "" {
		return "", "", false
	}
	return serverID, toolName, true
}

// Registry stores registered media providers, routing lists, and an optional
// MCP bridge resolver. It is safe for concurrent use.
type Registry struct {
	mu          sync.RWMutex
	providers   map[string]Provider
	order       []string
	routing     RoutingConfig
	mcpResolver MCPBridgeResolver
}

// NewRegistry returns an empty provider registry.
func NewRegistry() *Registry {
	return &Registry{
		providers: make(map[string]Provider),
	}
}

// Register adds or replaces a provider in the registry.
func (r *Registry) Register(p Provider) {
	if p == nil {
		return
	}
	id := strings.TrimSpace(p.ID())
	if id == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.providers[id]; !exists {
		r.order = append(r.order, id)
	}
	r.providers[id] = p
}

// Get looks up a registered provider by ID.
func (r *Registry) Get(id string) (Provider, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	p, ok := r.providers[strings.TrimSpace(id)]
	return p, ok
}

// SetRouting replaces the registry's fallback routing lists.
func (r *Registry) SetRouting(cfg RoutingConfig) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.routing = RoutingConfig{
		Image:        append([]string(nil), cfg.Image...),
		Video:        append([]string(nil), cfg.Video...),
		ImageToVideo: append([]string(nil), cfg.ImageToVideo...),
		AudioTTS:     append([]string(nil), cfg.AudioTTS...),
		AudioSFX:     append([]string(nil), cfg.AudioSFX...),
		AudioMusic:   append([]string(nil), cfg.AudioMusic...),
	}
}

// SetMCPResolver installs a resolver for "mcp:<serverId>:<tool>" targets.
func (r *Registry) SetMCPResolver(fn MCPBridgeResolver) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.mcpResolver = fn
}

// AllCapabilities returns the Capabilities of all registered providers in
// registration order.
func (r *Registry) AllCapabilities() []Capabilities {
	r.mu.RLock()
	providers := make([]Provider, 0, len(r.order))
	for _, id := range r.order {
		if p, ok := r.providers[id]; ok {
			providers = append(providers, p)
		}
	}
	r.mu.RUnlock()
	out := make([]Capabilities, 0, len(providers))
	for _, p := range providers {
		out = append(out, p.Capabilities())
	}
	return out
}

// Resolve returns ordered candidate providers for the given request shape.
// When explicitProvider is non-empty, it is placed first (and must exist or
// resolve via MCP), followed by any non-duplicate candidates from the routing
// list that support the requested kind (and image-to-video when isI2V is true).
func (r *Registry) Resolve(kind string, explicitProvider string, audioMode string, isI2V bool) ([]Provider, error) {
	r.mu.RLock()
	var routeList []string
	switch kind {
	case KindImage:
		routeList = append([]string(nil), r.routing.Image...)
	case KindVideo:
		if isI2V && len(r.routing.ImageToVideo) > 0 {
			routeList = append([]string(nil), r.routing.ImageToVideo...)
		} else {
			routeList = append([]string(nil), r.routing.Video...)
		}
	case KindAudio:
		switch strings.ToLower(strings.TrimSpace(audioMode)) {
		case AudioSFX:
			routeList = append([]string(nil), r.routing.AudioSFX...)
		case AudioMusic:
			routeList = append([]string(nil), r.routing.AudioMusic...)
		default:
			routeList = append([]string(nil), r.routing.AudioTTS...)
		}
	default:
		r.mu.RUnlock()
		return nil, fmt.Errorf("%w: unknown media kind %q", ErrNotSupported, kind)
	}
	providersCopy := make(map[string]Provider, len(r.providers))
	for k, v := range r.providers {
		providersCopy[k] = v
	}
	mcpResolver := r.mcpResolver
	r.mu.RUnlock()

	resolveTarget := func(target string) (Provider, error) {
		if p, ok := providersCopy[target]; ok {
			return p, nil
		}
		if serverID, toolName, ok := ParseMCPTarget(target); ok && mcpResolver != nil {
			p, err := mcpResolver(serverID, toolName)
			if err != nil {
				return nil, err
			}
			if p != nil {
				return p, nil
			}
		}
		return nil, fmt.Errorf("%w: provider %q not registered", ErrNotConfigured, target)
	}

	seen := make(map[string]struct{})
	var candidates []Provider

	explicit := strings.TrimSpace(explicitProvider)
	if explicit != "" {
		p, err := resolveTarget(explicit)
		if err != nil {
			return nil, err
		}
		if !supportsRequest(p, kind, isI2V) {
			return nil, fmt.Errorf("%w: provider %q does not support %s (i2v=%t)", ErrNotSupported, explicit, kind, isI2V)
		}
		seen[p.ID()] = struct{}{}
		candidates = append(candidates, p)
	}

	for _, target := range routeList {
		t := strings.TrimSpace(target)
		if t == "" {
			continue
		}
		p, err := resolveTarget(t)
		if err != nil || p == nil {
			continue
		}
		if _, dup := seen[p.ID()]; dup {
			continue
		}
		if !supportsRequest(p, kind, isI2V) {
			continue
		}
		seen[p.ID()] = struct{}{}
		candidates = append(candidates, p)
	}

	if len(candidates) == 0 && explicit == "" && kind == KindAudio {
		mode := strings.ToLower(strings.TrimSpace(audioMode))
		if mode == "" || mode == AudioTTS {
			if p, ok := providersCopy["piper"]; ok && supportsRequest(p, kind, isI2V) {
				candidates = append(candidates, p)
			}
		}
	}
	if len(candidates) == 0 {
		return nil, fmt.Errorf("%w: no provider available for %s", ErrNotConfigured, kind)
	}
	return candidates, nil
}

func supportsRequest(p Provider, kind string, isI2V bool) bool {
	caps := p.Capabilities()
	if !hasKind(caps.Kinds, kind) {
		return false
	}
	switch kind {
	case KindImage:
		_, ok := p.(ImageGenerator)
		return ok
	case KindVideo:
		if isI2V && !caps.SupportsImageToVideo {
			return false
		}
		_, ok := p.(VideoGenerator)
		return ok
	case KindAudio:
		_, ok := p.(AudioGenerator)
		return ok
	default:
		return false
	}
}

// GenerateImageWithFallback executes image generation across resolved candidates
// in order, aborting immediately on context cancellation/deadline exceeded.
func (r *Registry) GenerateImageWithFallback(ctx context.Context, explicitProvider string, req ImageRequest) (Output, error) {
	candidates, err := r.Resolve(KindImage, explicitProvider, "", false)
	if err != nil {
		return Output{}, err
	}
	var errs []error
	for _, p := range candidates {
		if err := ctx.Err(); err != nil {
			return Output{}, err
		}
		gen, ok := p.(ImageGenerator)
		if !ok {
			continue
		}
		out, err := gen.GenerateImage(ctx, req)
		if err == nil {
			return out, nil
		}
		if isContextErr(err) {
			return Output{}, err
		}
		errs = append(errs, fmt.Errorf("%s: %w", p.ID(), redactErr(err)))
	}
	if len(errs) == 0 {
		return Output{}, fmt.Errorf("%w: no image generator available", ErrNotConfigured)
	}
	return Output{}, fmt.Errorf("all image providers failed: %w", errors.Join(errs...))
}

// GenerateVideoWithFallback executes video (or image-to-video) generation across
// resolved candidates in order.
func (r *Registry) GenerateVideoWithFallback(ctx context.Context, explicitProvider string, req VideoRequest) (Output, error) {
	isI2V := len(req.SourceImage) > 0
	candidates, err := r.Resolve(KindVideo, explicitProvider, "", isI2V)
	if err != nil {
		return Output{}, err
	}
	var errs []error
	for _, p := range candidates {
		if err := ctx.Err(); err != nil {
			return Output{}, err
		}
		gen, ok := p.(VideoGenerator)
		if !ok {
			continue
		}
		out, err := gen.GenerateVideo(ctx, req)
		if err == nil {
			return out, nil
		}
		if isContextErr(err) {
			return Output{}, err
		}
		errs = append(errs, fmt.Errorf("%s: %w", p.ID(), redactErr(err)))
	}
	if len(errs) == 0 {
		return Output{}, fmt.Errorf("%w: no video generator available", ErrNotConfigured)
	}
	return Output{}, fmt.Errorf("all video providers failed: %w", errors.Join(errs...))
}

// GenerateAudioWithFallback executes audio generation across resolved candidates
// in order.
func (r *Registry) GenerateAudioWithFallback(ctx context.Context, explicitProvider string, req AudioRequest) (Output, error) {
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode == "" {
		mode = AudioTTS
	}
	candidates, err := r.Resolve(KindAudio, explicitProvider, mode, false)
	if err != nil {
		return Output{}, err
	}
	var errs []error
	for _, p := range candidates {
		if err := ctx.Err(); err != nil {
			return Output{}, err
		}
		gen, ok := p.(AudioGenerator)
		if !ok {
			continue
		}
		out, err := gen.GenerateAudio(ctx, req)
		if err == nil {
			return out, nil
		}
		if isContextErr(err) {
			return Output{}, err
		}
		errs = append(errs, fmt.Errorf("%s: %w", p.ID(), redactErr(err)))
	}
	if len(errs) == 0 {
		return Output{}, fmt.Errorf("%w: no audio generator available", ErrNotConfigured)
	}
	return Output{}, fmt.Errorf("all audio providers failed: %w", errors.Join(errs...))
}

func isContextErr(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

func redactErr(err error) error {
	if err == nil {
		return nil
	}
	var pe *ProviderError
	if errors.As(err, &pe) {
		return pe
	}
	// Preserve sentinel wrapping without mutating known sentinels.
	clean := redact(err.Error())
	if clean == err.Error() {
		return err
	}
	return &wrappedRedactedError{msg: clean, err: err}
}

type wrappedRedactedError struct {
	msg string
	err error
}

func (e *wrappedRedactedError) Error() string { return e.msg }
func (e *wrappedRedactedError) Is(target error) bool {
	return errors.Is(e.err, target)
}
