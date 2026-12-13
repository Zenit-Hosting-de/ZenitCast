package media

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/mcpclient"
)

// Default per-capability timeouts used by Router when not overridden.
const (
	DefaultRouterAssetTimeout = 90 * time.Second
	DefaultRouterVideoTimeout = 10 * time.Minute
	MaxRouterTimeout          = 30 * time.Minute
)

// RoutingConfig defines the Smart-Fallback-Chain provider priority per media
// capability (e.g. video: ["gemini", "openart", "custom-mcp"]).
type RoutingConfig struct {
	Image           []string `json:"image,omitempty"`
	Video           []string `json:"video,omitempty"`
	Audio           []string `json:"audio,omitempty"`
	FallbackOnError *bool    `json:"fallbackOnError,omitempty"`
}

// PriorityFor returns a copy of the configured provider priority list for cap.
func (c RoutingConfig) PriorityFor(cap Capability) []string {
	var src []string
	switch cap {
	case CapabilityImage:
		src = c.Image
	case CapabilityVideo:
		src = c.Video
	case CapabilityAudio:
		src = c.Audio
	default:
		return nil
	}
	if len(src) == 0 {
		return []string{}
	}
	out := make([]string, 0, len(src))
	seen := make(map[string]struct{}, len(src))
	for _, id := range src {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

// FallbackEnabled reports whether failures/rate-limits/budget stops advance to
// the next provider in the chain (default true).
func (c RoutingConfig) FallbackEnabled() bool {
	if c.FallbackOnError == nil {
		return true
	}
	return *c.FallbackOnError
}

// WithDefaults returns a normalized copy of c with non-nil slices.
func (c RoutingConfig) WithDefaults() RoutingConfig {
	fb := c.FallbackEnabled()
	return RoutingConfig{
		Image:           c.PriorityFor(CapabilityImage),
		Video:           c.PriorityFor(CapabilityVideo),
		Audio:           c.PriorityFor(CapabilityAudio),
		FallbackOnError: &fb,
	}
}

// MarshalJSON ensures image, video and audio are always serialized as JSON
// arrays (never omitted or null) and fallbackOnError is always a boolean,
// matching the REST API contract and JSON schema.
func (c RoutingConfig) MarshalJSON() ([]byte, error) {
	n := c.WithDefaults()
	return json.Marshal(struct {
		Image           []string `json:"image"`
		Video           []string `json:"video"`
		Audio           []string `json:"audio"`
		FallbackOnError bool     `json:"fallbackOnError"`
	}{
		Image:           n.Image,
		Video:           n.Video,
		Audio:           n.Audio,
		FallbackOnError: n.FallbackEnabled(),
	})
}

// FallbackAttempt records one failed or budget-blocked provider attempt inside
// the Smart-Fallback-Chain.
type FallbackAttempt struct {
	ProviderID  string    `json:"providerId"`
	Reason      string    `json:"reason"`
	Error       string    `json:"error"`
	RateLimited bool      `json:"rateLimited,omitempty"`
	BudgetStop  bool      `json:"budgetStop,omitempty"`
	DurationMs  int64     `json:"durationMs"`
	At          time.Time `json:"at"`
}

// FallbackError is returned when every candidate provider in the fallback chain
// failed or was blocked by Budget-Guard.
type FallbackError struct {
	Capability Capability
	Attempts   []FallbackAttempt
	lastErr    error
}

func (e *FallbackError) Error() string {
	if len(e.Attempts) == 0 {
		return ErrAllProvidersFailed.Error()
	}
	last := e.Attempts[len(e.Attempts)-1]
	return fmt.Sprintf("Media-Generierung (%s) über %s fehlgeschlagen: %s", e.Capability, last.ProviderID, last.Error)
}

func (e *FallbackError) Unwrap() []error {
	errs := []error{ErrAllProvidersFailed}
	if len(e.Attempts) == 0 {
		return errs
	}
	allBudget := true
	allRateLimited := true
	allTimeout := true
	for _, a := range e.Attempts {
		if !a.BudgetStop {
			allBudget = false
		}
		if !a.RateLimited {
			allRateLimited = false
		}
		if a.Reason != "timeout" {
			allTimeout = false
		}
	}
	if allBudget {
		errs = append(errs, ErrBudgetExceeded)
	}
	if allRateLimited {
		errs = append(errs, ErrRateLimited)
	}
	if allTimeout {
		errs = append(errs, ErrTimeout)
	}
	if len(e.Attempts) == 1 && e.lastErr != nil {
		errs = append(errs, e.lastErr)
	}
	return errs
}

// RouterOptions configures a Smart-Fallback-Chain Router.
type RouterOptions struct {
	Registry     *Registry
	Budget       *BudgetGuard
	Routing      RoutingConfig
	AssetTimeout time.Duration
	VideoTimeout time.Duration
	Logger       *slog.Logger
	Now          func() time.Time
}

// Router orchestrates media generation across providers according to
// configurable priority chains, automatic fallback on rate limits / errors /
// budget limits, and Budget-Guard enforcement. Safe for concurrent use.
type Router struct {
	mu                 sync.RWMutex
	registry           *Registry
	budget             *BudgetGuard
	routing            RoutingConfig
	assetTimeout       time.Duration
	videoTimeout       time.Duration
	customAssetTimeout bool
	customVideoTimeout bool
	log                *slog.Logger
	now                func() time.Time
}

// NewRouter creates a new Smart-Fallback-Chain Router.
func NewRouter(opts RouterOptions) *Router {
	customAsset := opts.AssetTimeout > 0
	assetTimeout := opts.AssetTimeout
	if !customAsset {
		assetTimeout = DefaultRouterAssetTimeout
	}
	customVideo := opts.VideoTimeout > 0
	videoTimeout := opts.VideoTimeout
	if !customVideo {
		videoTimeout = DefaultRouterVideoTimeout
	}
	log := opts.Logger
	if log == nil {
		log = slog.Default()
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	return &Router{
		registry:           opts.Registry,
		budget:             opts.Budget,
		routing:            opts.Routing.WithDefaults(),
		assetTimeout:       assetTimeout,
		videoTimeout:       videoTimeout,
		customAssetTimeout: customAsset,
		customVideoTimeout: customVideo,
		log:                log.With("component", "media.router"),
		now:                now,
	}
}

// Registry returns the underlying provider Registry.
func (r *Router) Registry() *Registry {
	if r == nil {
		return nil
	}
	return r.registry
}

// Budget returns the configured BudgetGuard (may be nil).
func (r *Router) Budget() *BudgetGuard {
	if r == nil {
		return nil
	}
	return r.budget
}

// UpdateRouting atomically updates the provider priority & fallback configuration.
func (r *Router) UpdateRouting(cfg RoutingConfig) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.routing = cfg.WithDefaults()
	r.mu.Unlock()
}

// Routing returns a copy of the active RoutingConfig.
func (r *Router) Routing() RoutingConfig {
	if r == nil {
		return RoutingConfig{}.WithDefaults()
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.routing.WithDefaults()
}

// OrderedProviders returns all registered providers supporting cap ordered by
// the configured Smart-Fallback-Chain priority, followed by remaining eligible
// providers (with sensible defaults when no explicit priority is configured).
func (r *Router) OrderedProviders(cap Capability) []Provider {
	if r == nil || r.registry == nil {
		return nil
	}
	all := r.registry.ByCapability(cap)
	if len(all) <= 1 {
		return all
	}

	r.mu.RLock()
	priority := r.routing.PriorityFor(cap)
	r.mu.RUnlock()

	byID := make(map[string]Provider, len(all))
	for _, p := range all {
		byID[p.ID()] = p
	}

	out := make([]Provider, 0, len(all))
	added := make(map[string]struct{}, len(all))
	for _, id := range priority {
		if p, ok := byID[id]; ok {
			if _, dup := added[id]; !dup {
				out = append(out, p)
				added[id] = struct{}{}
			}
		}
	}

	// Collect remaining registered providers not explicitly listed in priority.
	remaining := make([]Provider, 0, len(all)-len(out))
	for _, p := range all {
		if _, ok := added[p.ID()]; !ok {
			remaining = append(remaining, p)
		}
	}
	if len(remaining) == 0 {
		return out
	}

	// Apply built-in preference order to unlisted providers:
	// image/video: Gemini -> OpenArt -> others; audio: ElevenLabs -> others.
	var tier1, tier2, tier3 []Provider
	for _, p := range remaining {
		switch defaultProviderRank(cap, p) {
		case 1:
			tier1 = append(tier1, p)
		case 2:
			tier2 = append(tier2, p)
		default:
			tier3 = append(tier3, p)
		}
	}
	out = append(out, tier1...)
	out = append(out, tier2...)
	out = append(out, tier3...)
	return out
}

func defaultProviderRank(cap Capability, p Provider) int {
	if p == nil {
		return 3
	}
	preset := ""
	if withPreset, ok := p.(interface{ Preset() string }); ok {
		preset = strings.ToLower(strings.TrimSpace(withPreset.Preset()))
	}
	id := strings.ToLower(strings.TrimSpace(p.ID()))
	name := strings.ToLower(strings.TrimSpace(p.Name()))
	match := func(target string) bool {
		return preset == target || strings.Contains(id, target) || strings.Contains(name, target)
	}
	switch cap {
	case CapabilityImage, CapabilityVideo:
		if match(ProviderIDGemini) {
			return 1
		}
		if match(PresetOpenArt) {
			return 2
		}
	case CapabilityAudio:
		if match(PresetElevenLabs) {
			return 1
		}
	}
	return 3
}

// Generate runs media generation through the configured Smart-Fallback-Chain
// with Budget-Guard checks. When preferredProviderID is non-empty, only that
// provider is attempted (no fallback).
func (r *Router) Generate(ctx context.Context, req GenerateRequest, preferredProviderID string) (*GenerateResult, []FallbackAttempt, error) {
	if r == nil || r.registry == nil {
		return nil, nil, ErrProviderNotFound
	}
	if !ValidCapability(req.Capability) {
		return nil, nil, fmt.Errorf("%w: %s", ErrUnsupportedCapability, req.Capability)
	}

	var candidates []Provider
	forced := strings.TrimSpace(preferredProviderID) != ""
	if forced {
		pid := strings.TrimSpace(preferredProviderID)
		p, ok := r.registry.Get(pid)
		if !ok || !p.Supports(req.Capability) {
			return nil, nil, fmt.Errorf("%w: %s", ErrProviderNotFound, pid)
		}
		candidates = []Provider{p}
	} else {
		candidates = r.OrderedProviders(req.Capability)
		if len(candidates) == 0 {
			return nil, nil, fmt.Errorf("%w: %s", ErrProviderNotFound, req.Capability)
		}
	}

	fallbackEnabled := !forced && r.Routing().FallbackEnabled()

	var (
		attempts []FallbackAttempt
		lastErr  error
	)
	for idx, p := range candidates {
		if ctx.Err() != nil {
			return nil, attempts, wrapContextErr(ctx.Err())
		}

		var providerEst float64
		if ce, ok := p.(CostEstimator); ok {
			providerEst = ce.EstimateCostUSD(req)
		}

		var (
			resv         *BudgetReservation
			budgetStatus ProviderBudgetStatus
		)
		if r.budget != nil {
			var berr error
			resv, budgetStatus, berr = r.budget.Reserve(ctx, p.ID(), req.Capability, providerEst)
			if berr != nil {
				if ctx.Err() != nil {
					return nil, attempts, wrapContextErr(ctx.Err())
				}
				isBudgetStop := errors.Is(berr, ErrBudgetExceeded)
				reason := "budget_error"
				if isBudgetStop {
					reason = "budget_exceeded"
				} else {
					r.log.Warn("media budget reservation failed", "provider", p.ID(), "err", mcpclient.RedactSecrets(berr.Error()))
				}
				lastErr = berr
				msg := mcpclient.RedactSecrets(berr.Error())
				attempts = append(attempts, FallbackAttempt{
					ProviderID: p.ID(),
					Reason:     reason,
					Error:      msg,
					BudgetStop: isBudgetStop,
					At:         r.now().UTC(),
				})
				if !fallbackEnabled {
					break
				}
				continue
			}
		}

		timeout := r.effectiveTimeout(p, req.Capability)
		start := time.Now()
		actx, cancel := context.WithTimeout(ctx, timeout)
		res, err := p.Generate(actx, req)
		cancel()
		elapsedMs := time.Since(start).Milliseconds()

		if err == nil && res != nil && len(res.Assets) > 0 {
			if resv != nil {
				actualCost := extractResultCostUSD(res)
				if actualCost <= 0 && providerEst > 0 {
					actualCost = providerEst * float64(len(res.Assets))
				}
				commitCtx, commitCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
				committed, cerr := resv.Commit(commitCtx, len(res.Assets), actualCost)
				commitCancel()
				if cerr == nil {
					budgetStatus = committed
				} else {
					r.log.Warn("media budget commit failed after successful generation",
						"provider", p.ID(), "capability", req.Capability, "err", mcpclient.RedactSecrets(cerr.Error()))
				}
			}
			if res.Metadata == nil {
				res.Metadata = map[string]any{}
			}
			res.Metadata["fallbackUsed"] = idx > 0
			if len(attempts) > 0 {
				res.Metadata["fallbackAttempts"] = attempts
			}
			if budgetStatus.Warning != "" {
				res.Metadata["budgetWarning"] = budgetStatus.Warning
				res.Metadata["budgetStatus"] = string(budgetStatus.Status)
			}
			if idx > 0 {
				r.log.Info("media generation succeeded via fallback provider",
					"capability", req.Capability, "provider", p.ID(), "failedAttempts", len(attempts))
			}
			return res, attempts, nil
		}

		if resv != nil {
			resv.Release()
		}
		if ctx.Err() != nil {
			return nil, attempts, wrapContextErr(ctx.Err())
		}
		if err == nil {
			err = errors.New("Provider lieferte kein Media-Asset zurück")
		}
		lastErr = err
		reason, rateLimited := classifyAttemptFailure(err)
		msg := mcpclient.RedactSecrets(err.Error())
		r.log.Warn("media provider attempt failed",
			"capability", req.Capability, "provider", p.ID(), "reason", reason, "rateLimited", rateLimited, "err", msg)
		attempts = append(attempts, FallbackAttempt{
			ProviderID:  p.ID(),
			Reason:      reason,
			Error:       msg,
			RateLimited: rateLimited,
			DurationMs:  elapsedMs,
			At:          r.now().UTC(),
		})

		if !fallbackEnabled {
			break
		}
	}

	return nil, attempts, &FallbackError{
		Capability: req.Capability,
		Attempts:   attempts,
		lastErr:    lastErr,
	}
}

func (r *Router) effectiveTimeout(p Provider, cap Capability) time.Duration {
	if cap == CapabilityVideo {
		if r.customVideoTimeout {
			return r.videoTimeout
		}
		if te, ok := p.(TimeoutEstimator); ok {
			if d := te.TimeoutFor(cap); d > 0 {
				if d > MaxRouterTimeout {
					return MaxRouterTimeout
				}
				return d
			}
		}
		return r.videoTimeout
	}
	if r.customAssetTimeout {
		return r.assetTimeout
	}
	if te, ok := p.(TimeoutEstimator); ok {
		if d := te.TimeoutFor(cap); d > 0 {
			if d > MaxRouterTimeout {
				return MaxRouterTimeout
			}
			return d
		}
	}
	return r.assetTimeout
}

func classifyAttemptFailure(err error) (reason string, rateLimited bool) {
	switch {
	case errors.Is(err, ErrRateLimited):
		return "rate_limited", true
	case errors.Is(err, ErrBudgetExceeded):
		return "budget_exceeded", false
	case errors.Is(err, ErrTimeout), errors.Is(err, context.DeadlineExceeded):
		return "timeout", false
	case errors.Is(err, ErrProviderAuth):
		return "auth_error", false
	case errors.Is(err, ErrProviderUnavailable):
		return "upstream_error", false
	}
	var perr *ProviderError
	if errors.As(err, &perr) && perr.Code != "" {
		return perr.Code, perr.Code == "rate_limited"
	}
	lower := strings.ToLower(err.Error())
	if strings.Contains(lower, "429") || strings.Contains(lower, "rate limit") || strings.Contains(lower, "resource_exhausted") {
		return "rate_limited", true
	}
	return "upstream_error", false
}

func wrapContextErr(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%w: %w", ErrTimeout, err)
	}
	return err
}

func extractResultCostUSD(res *GenerateResult) float64 {
	if res == nil || res.Metadata == nil {
		return 0
	}
	if v, ok := res.Metadata["estimatedCostUsd"]; ok {
		switch n := v.(type) {
		case float64:
			return n
		case int:
			return float64(n)
		}
	}
	return 0
}
