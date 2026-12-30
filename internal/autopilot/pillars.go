package autopilot

import (
	"context"
	"strings"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/brand"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

const pillarSummaryPrefix = "Säule: "

// LiveContextChecker reports whether verified live context exists for a tag
// (for example "promo" for active vouchers or campaigns).
type LiveContextChecker interface {
	HasLiveContext(ctx context.Context, tag string) (bool, error)
}

// MediaAttachRequest carries optional pillar hints when attaching daily media.
type MediaAttachRequest struct {
	DraftID               uuid.UUID
	Kind                  domain.MediaKind
	IncludeAudio          bool
	Actor                 string
	PreferredProvider     string   // "social-card", "ai", "auto", or ""
	PreferredCardTemplate string   // e.g. "changelog", "hardware", "tip", "discount", "spotlight"
	VideoModel            string   // e.g. "zenit-reel-v1", "zenit-browser-reel-v1", "auto"
	BrowserAuthMode       string   // "anonymous", "authenticated", "both", "auto"
	BrowserRoutes         []string // relative paths or absolute URLs for browser-reel capture
	PillarID              string
	PillarName            string
	EventID               string
	EventTitle            string
	EventTheme            string
	EventDateLabel        string
	EventAccent           string
	EventHasPromo         bool
}

// PillarMediaCreator is an optional extension of MediaCreator that receives
// content pillar media preferences (social-card vs. AI provider and template).
type PillarMediaCreator interface {
	AttachDailyMediaWithOptions(ctx context.Context, req MediaAttachRequest) ([]uuid.UUID, error)
}

// SelectNextPillar chooses the next eligible content pillar using a
// deterministic deficit-weighted rotation based on cadenceWeight and recent
// completed runs. Any pillar with a non-empty RequireLiveContextTag is skipped
// when isLive is nil or returns false for that tag.
func SelectNextPillar(
	pillars []brand.ContentPillar,
	recentRuns []domain.AutopilotRun,
	isLive func(tag string) bool,
) *brand.ContentPillar {
	return SelectNextPillarWithFeedback(pillars, recentRuns, isLive, FeedbackDecision{})
}

// SelectNextPillarWithFeedback chooses the next eligible content pillar using
// deterministic deficit-weighted rotation adjusted by bounded feedback
// multipliers when fb.Active is true. Multipliers are clamped to [0.75, 1.35].
func SelectNextPillarWithFeedback(
	pillars []brand.ContentPillar,
	recentRuns []domain.AutopilotRun,
	isLive func(tag string) bool,
	fb FeedbackDecision,
) *brand.ContentPillar {
	if len(pillars) == 0 {
		return nil
	}

	var best *brand.ContentPillar
	bestScore := 0.0
	bestLastIdx := -1
	bestWeight := -1.0

	completedRuns := collectCompletedRuns(recentRuns)
	noRunIdx := len(completedRuns) + 1
	liveCache := map[string]bool{}

	for i := range pillars {
		p := pillars[i]
		if !p.IsEnabled() || strings.TrimSpace(p.ID) == "" || strings.TrimSpace(p.Name) == "" {
			continue
		}
		if tag := strings.ToLower(strings.TrimSpace(p.RequireLiveContextTag)); tag != "" {
			ok, seen := liveCache[tag]
			if !seen {
				ok = isLive != nil && isLive(tag)
				liveCache[tag] = ok
			}
			if !ok {
				continue
			}
		}

		count := 0
		lastIdx := noRunIdx
		for ri, run := range completedRuns {
			if runMatchesPillar(run, p) {
				count++
				if lastIdx == noRunIdx {
					lastIdx = ri
				}
			}
		}

		w := float64(p.Weight())
		if fb.Active {
			if mult, ok := lookupPillarMultiplier(fb.PillarMultipliers, p.ID); ok {
				w *= clampFeedbackMultiplier(mult)
			}
		}
		score := (float64(count) + 0.5) / w

		better := false
		switch {
		case best == nil:
			better = true
		case score < bestScore:
			better = true
		case score == bestScore && lastIdx > bestLastIdx:
			better = true
		case score == bestScore && lastIdx == bestLastIdx && w > bestWeight:
			better = true
		}
		if better {
			chosen := p
			best = &chosen
			bestScore = score
			bestLastIdx = lastIdx
			bestWeight = w
		}
	}

	return best
}

func runMatchesPillar(run domain.AutopilotRun, p brand.ContentPillar) bool {
	summary := strings.TrimSpace(run.Summary)
	if summary == "" {
		return false
	}
	lower := strings.ToLower(summary)
	if id := strings.ToLower(strings.TrimSpace(p.ID)); id != "" {
		if strings.Contains(lower, "[pillar:"+id+"]") {
			return true
		}
	}
	name := strings.ToLower(strings.TrimSpace(p.Name))
	if name == "" {
		return false
	}
	needle := strings.ToLower(pillarSummaryPrefix) + name
	idx := strings.Index(lower, needle)
	if idx < 0 {
		return false
	}
	end := idx + len(needle)
	if end >= len(lower) {
		return true
	}
	switch lower[end] {
	case '.', ',', ';', ':', ')', ']', '|', '\n':
		return true
	default:
		return false
	}
}

func formatPillarSummary(pillar *brand.ContentPillar, base string) string {
	base = strings.TrimSpace(base)
	if pillar == nil {
		return base
	}
	name := strings.TrimSpace(pillar.Name)
	id := strings.ToLower(strings.TrimSpace(pillar.ID))
	if name == "" && id == "" {
		return base
	}

	tag := ""
	if id != "" {
		tag = "[pillar:" + id + "]"
	}

	var out string
	if name != "" {
		prefix := pillarSummaryPrefix + name
		switch {
		case base == "":
			out = prefix
		case strings.HasPrefix(strings.ToLower(base), strings.ToLower(prefix)):
			out = base
		default:
			out = prefix + ". " + base
		}
	} else {
		out = base
	}

	if tag != "" && !strings.Contains(strings.ToLower(out), tag) {
		if out == "" {
			return tag
		}
		if name != "" && base == "" {
			return out + ". " + tag
		}
		return out + " " + tag
	}
	return out
}

func (s *Service) checkLiveContext(ctx context.Context, tag string) bool {
	tag = strings.TrimSpace(tag)
	if tag == "" {
		return true
	}
	if s.liveContext == nil {
		return false
	}
	ok, err := s.liveContext.HasLiveContext(ctx, tag)
	if err != nil {
		s.logger.Warn("autopilot: live context check failed; skipping pillar", "tag", tag, "err", err)
		return false
	}
	return ok
}

func (s *Service) choosePillarForKind(
	ctx context.Context,
	cfg Config,
	requestedID, preferredKind string,
	recent []domain.AutopilotRun,
	fb FeedbackDecision,
	isLive func(tag string) bool,
) (*brand.ContentPillar, error) {
	if isLive == nil {
		isLive = func(tag string) bool {
			return s.checkLiveContext(ctx, tag)
		}
	}
	if len(cfg.Pillars) == 0 {
		if strings.TrimSpace(requestedID) != "" {
			return nil, errPillarUnavailable(requestedID)
		}
		return nil, nil
	}
	if reqID := strings.ToLower(strings.TrimSpace(requestedID)); reqID != "" {
		for i := range cfg.Pillars {
			p := cfg.Pillars[i]
			if !strings.EqualFold(strings.TrimSpace(p.ID), reqID) || !p.IsEnabled() {
				continue
			}
			if tag := strings.TrimSpace(p.RequireLiveContextTag); tag != "" && !isLive(tag) {
				return nil, errPillarNoLiveContext(p.ID, tag)
			}
			chosen := p
			return &chosen, nil
		}
		return nil, errPillarUnavailable(requestedID)
	}

	if recent == nil && s.store != nil {
		if list, err := s.store.ListAutopilotRuns(ctx, maxRunListLimit); err == nil {
			recent = list
		} else {
			s.logger.Warn("autopilot: failed to load recent runs for pillar rotation", "err", err)
		}
	}

	if pk := strings.ToLower(strings.TrimSpace(preferredKind)); pk == "video" || pk == "image" {
		var matching []brand.ContentPillar
		for _, p := range cfg.Pillars {
			pmk := strings.ToLower(strings.TrimSpace(p.PreferredMediaKind))
			if pmk == pk || pmk == "" || pmk == brand.PillarMediaAuto {
				matching = append(matching, p)
			}
		}
		if len(matching) > 0 {
			if picked := SelectNextPillarWithFeedback(matching, recent, isLive, fb); picked != nil {
				return picked, nil
			}
		}
	}

	return SelectNextPillarWithFeedback(cfg.Pillars, recent, isLive, fb), nil
}

func errPillarUnavailable(id string) error {
	return &pillarError{msg: "autopilot: content pillar not found or disabled: " + strings.TrimSpace(id)}
}

func errPillarNoLiveContext(id, tag string) error {
	return &pillarError{msg: "autopilot: content pillar " + strings.TrimSpace(id) + " skipped: no live context for tag " + strings.TrimSpace(tag)}
}

type pillarError struct {
	msg string
}

func (e *pillarError) Error() string { return e.msg }
