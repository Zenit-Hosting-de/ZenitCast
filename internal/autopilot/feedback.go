package autopilot

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/brand"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

const (
	feedbackMinTotalPosts     = 8
	feedbackMinGroupPosts     = 3
	feedbackMinMultiplier     = 0.75
	feedbackMaxMultiplier     = 1.35
	feedbackStarvationMin     = 1.25
	feedbackStarvationBoost   = 1.30
	feedbackFormatMixWindow   = 10
	feedbackFormatMixMaxShare = 0.70
	feedbackFormatMixMinRuns  = 3
)

// FeedbackDecision carries deterministic, strictly bounded pillar weighting and
// format-diversity adjustments computed from PostInsightsReport and recent
// AutopilotRun history.
type FeedbackDecision struct {
	Active                  bool               `json:"active"`
	Reason                  string             `json:"reason"`
	SampleSize              int                `json:"sampleSize"`
	PillarMultipliers       map[string]float64 `json:"pillarMultipliers,omitempty"`
	StarvedPillars          []string           `json:"starvedPillars,omitempty"`
	PreferredFormatOverride string             `json:"preferredFormatOverride,omitempty"`
	FormatMixCapped         bool               `json:"formatMixCapped"`
	FormatShares            map[string]float64 `json:"formatShares,omitempty"`
}

type scoreBucket struct {
	posts       int
	scoreWeight float64
}

func (b *scoreBucket) add(posts int, avgScore float64) {
	if posts <= 0 || math.IsNaN(avgScore) || math.IsInf(avgScore, 0) {
		return
	}
	if avgScore < 0 {
		avgScore = 0
	}
	w := avgScore * float64(posts)
	if math.IsNaN(w) || math.IsInf(w, 0) {
		return
	}
	next := b.scoreWeight + w
	if math.IsNaN(next) || math.IsInf(next, 0) {
		return
	}
	b.posts += posts
	b.scoreWeight = next
}

func (b scoreBucket) avg() (float64, bool) {
	if b.posts <= 0 {
		return 0, false
	}
	avg := b.scoreWeight / float64(b.posts)
	if math.IsNaN(avg) || math.IsInf(avg, 0) {
		return 0, false
	}
	return avg, true
}

// ComputeFeedbackSignals evaluates insights performance signals and recent run
// history to produce bounded pillar multipliers and anti-monoculture guardrails.
//
// Guardrails:
//   - Inactive unless report.TotalPosts >= 8 and at least one group has >= 3 posts.
//   - Individual groups with < 3 posts remain neutral (1.0).
//   - Pillar multipliers are strictly clamped to [0.75, 1.35].
//   - Starvation protection: any enabled pillar not selected for >= 2*len(enabledPillars)
//     completed runs has penalties (<1.0) removed and receives a starvation boost
//     (1.30, within [1.25, 1.35]).
//   - Format-mix cap: no single format ("video"/"image") may exceed 70% of the
//     last 10 completed runs; exceeding it sets FormatMixCapped=true and rotates
//     PreferredFormatOverride deterministically to the next suitable format.
func ComputeFeedbackSignals(
	report domain.PostInsightsReport,
	pillars []brand.ContentPillar,
	recentRuns []domain.AutopilotRun,
) FeedbackDecision {
	return ComputeFeedbackSignalsWithLive(report, pillars, recentRuns, nil)
}

// ComputeFeedbackSignalsWithLive evaluates insights performance signals and
// recent run history like ComputeFeedbackSignals, while excluding pillars with
// a RequireLiveContextTag that currently has no live context (per isLive) from
// starvation tracking and the starvation threshold.
func ComputeFeedbackSignalsWithLive(
	report domain.PostInsightsReport,
	pillars []brand.ContentPillar,
	recentRuns []domain.AutopilotRun,
	isLive func(tag string) bool,
) FeedbackDecision {
	return ComputeFeedbackSignalsWithPillars(report, nil, pillars, recentRuns, isLive)
}

// ComputeFeedbackSignalsWithPillars evaluates insights performance signals and
// recent run history like ComputeFeedbackSignalsWithLive, preferring direct
// per-pillar metrics from byPillar when a pillar reaches the minimum group size.
func ComputeFeedbackSignalsWithPillars(
	report domain.PostInsightsReport,
	byPillar []domain.PillarPerformance,
	pillars []brand.ContentPillar,
	recentRuns []domain.AutopilotRun,
	isLive func(tag string) bool,
) FeedbackDecision {
	sampleSize := report.TotalPosts
	if sampleSize < 0 {
		sampleSize = 0
	}

	enabledPillars := make([]brand.ContentPillar, 0, len(pillars))
	liveEligiblePillars := make([]brand.ContentPillar, 0, len(pillars))
	multipliers := make(map[string]float64, len(pillars))
	liveCache := make(map[string]bool)
	for _, p := range pillars {
		id := strings.TrimSpace(p.ID)
		if !p.IsEnabled() || id == "" || strings.TrimSpace(p.Name) == "" {
			continue
		}
		enabledPillars = append(enabledPillars, p)
		multipliers[id] = 1.0

		eligible := true
		if tag := strings.ToLower(strings.TrimSpace(p.RequireLiveContextTag)); tag != "" {
			ok, seen := liveCache[tag]
			if !seen {
				ok = isLive != nil && isLive(tag)
				liveCache[tag] = ok
			}
			eligible = ok
		}
		if eligible {
			liveEligiblePillars = append(liveEligiblePillars, p)
		}
	}

	formatShares, formatCapped, formatOverride := evaluateFormatMix(recentRuns)

	dec := FeedbackDecision{
		Active:                  false,
		SampleSize:              sampleSize,
		PillarMultipliers:       multipliers,
		StarvedPillars:          []string{},
		PreferredFormatOverride: formatOverride,
		FormatMixCapped:         formatCapped,
		FormatShares:            formatShares,
	}

	if sampleSize < feedbackMinTotalPosts {
		dec.Reason = fmt.Sprintf("Stichprobe zu klein (%d/%d Beiträge)", sampleSize, feedbackMinTotalPosts)
		return dec
	}

	pillarBuckets := buildPillarBuckets(byPillar)
	mediaBuckets := buildMediaKindBuckets(report.ByMediaKind)
	providerBuckets, aiAggregate := buildProviderBuckets(report.ByProvider)
	platformBuckets := buildPlatformBuckets(report.ByPlatform)
	hashtagBuckets := buildHashtagBuckets(report.TopHashtags)

	if !hasEligibleGroup(pillarBuckets, mediaBuckets, providerBuckets, platformBuckets, hashtagBuckets) {
		dec.Reason = fmt.Sprintf("Keine Gruppe erreicht die Mindest-Stichprobe (mindestens %d Beiträge je Gruppe)", feedbackMinGroupPosts)
		return dec
	}

	baseline := resolveFeedbackBaseline(report, mediaBuckets, providerBuckets, platformBuckets)
	if baseline <= 0 {
		dec.Reason = "Keine auswertbare Basis-Bewertung im Insights-Bericht"
		return dec
	}

	dec.Active = true

	adjustedCount := 0
	for _, p := range enabledPillars {
		id := strings.TrimSpace(p.ID)
		if b, ok := pillarBuckets[strings.ToLower(id)]; ok && b.posts >= feedbackMinGroupPosts {
			if avg, ok := b.avg(); ok {
				mult := clampFeedbackMultiplier(avg / baseline)
				dec.PillarMultipliers[id] = roundFeedbackFloat(mult)
				if dec.PillarMultipliers[id] != 1.0 {
					adjustedCount++
				}
				continue
			}
		}
		ratios := collectPillarRatios(p, baseline, mediaBuckets, providerBuckets, aiAggregate, platformBuckets, hashtagBuckets)
		if len(ratios) == 0 {
			dec.PillarMultipliers[id] = 1.0
			continue
		}
		weightedSum := 0.0
		weightTotal := 0
		for _, wr := range ratios {
			if wr.posts <= 0 || math.IsNaN(wr.ratio) {
				continue
			}
			if math.IsInf(wr.ratio, 1) {
				weightedSum = math.Inf(1)
				weightTotal = 1
				break
			}
			if math.IsInf(wr.ratio, -1) {
				continue
			}
			weightedSum += wr.ratio * float64(wr.posts)
			weightTotal += wr.posts
		}
		if weightTotal <= 0 {
			dec.PillarMultipliers[id] = 1.0
			continue
		}
		avgRatio := weightedSum / float64(weightTotal)
		mult := clampFeedbackMultiplier(avgRatio)
		dec.PillarMultipliers[id] = roundFeedbackFloat(mult)
		if dec.PillarMultipliers[id] != 1.0 {
			adjustedCount++
		}
	}

	// Starvation protection: ensure no live-eligible enabled pillar starves when
	// feedback is active. Pillars gated by RequireLiveContextTag without active
	// live context are excluded from both StarvedPillars and the threshold.
	if len(liveEligiblePillars) > 0 {
		starvationThreshold := 2 * len(liveEligiblePillars)
		completedRuns := collectCompletedRuns(recentRuns)
		for _, p := range liveEligiblePillars {
			id := strings.TrimSpace(p.ID)
			runsSinceLast := completedRunsSincePillar(completedRuns, p)
			if runsSinceLast >= starvationThreshold {
				dec.StarvedPillars = append(dec.StarvedPillars, id)
				cur := dec.PillarMultipliers[id]
				if cur < feedbackStarvationBoost {
					cur = feedbackStarvationBoost
				}
				dec.PillarMultipliers[id] = roundFeedbackFloat(clampFeedbackMultiplier(cur))
			}
		}
	}

	parts := []string{fmt.Sprintf("Feedback aktiv (n=%d", sampleSize)}
	if adjustedCount > 0 {
		parts = append(parts, fmt.Sprintf("%d Säulen gewichtet", adjustedCount))
	}
	if len(dec.StarvedPillars) > 0 {
		parts = append(parts, fmt.Sprintf("Starvation-Schutz für %d Säule(n)", len(dec.StarvedPillars)))
	}
	if dec.FormatMixCapped && dec.PreferredFormatOverride != "" {
		parts = append(parts, fmt.Sprintf("Format-Mix-Cap -> %s", dec.PreferredFormatOverride))
	}
	dec.Reason = strings.Join(parts, ", ") + ")"
	return dec
}

func evaluateFormatMix(recentRuns []domain.AutopilotRun) (map[string]float64, bool, string) {
	ordered := collectCompletedRuns(recentRuns)
	counts := make(map[string]int)
	total := 0
	for _, run := range ordered {
		if len(run.MediaAssetIDs) == 0 {
			continue
		}
		kind := normalizeFeedbackMediaKind(run.SelectedMediaKind)
		if kind != "video" && kind != "image" {
			continue
		}
		counts[kind]++
		total++
		if total >= feedbackFormatMixWindow {
			break
		}
	}

	shares := make(map[string]float64, len(counts))
	if total == 0 {
		return shares, false, ""
	}
	for kind, count := range counts {
		shares[kind] = roundFeedbackFloat(float64(count) / float64(total))
	}

	if total < feedbackFormatMixMinRuns {
		return shares, false, ""
	}

	// Evaluate primary visual formats ("video" / "image") deterministically.
	// Use exact integer arithmetic (count*10 > 7*total) to avoid float rounding
	// edge cases at the 70% boundary (7/10 == 0.70 is allowed; 8/10 > 0.70 caps).
	videoCount := counts["video"]
	imageCount := counts["image"]

	topFormat := ""
	topCount := 0
	if videoCount >= imageCount && videoCount > 0 {
		topFormat = "video"
		topCount = videoCount
	} else if imageCount > 0 {
		topFormat = "image"
		topCount = imageCount
	}

	if topFormat == "" || topCount*10 <= 7*total {
		return shares, false, ""
	}

	override := nextFormatOption(topFormat)
	return shares, true, override
}

func nextFormatOption(cappedFormat string) string {
	switch cappedFormat {
	case "video":
		return "image"
	case "image":
		return "video"
	default:
		return "image"
	}
}

func normalizeFeedbackMediaKind(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "mux", "video", "browser_reel", "motion_reel":
		return "video"
	case "image", "feed_post":
		return "image"
	case "audio":
		return "audio"
	case "none", "text-only", "text_only":
		return "text-only"
	default:
		return ""
	}
}

func buildPillarBuckets(items []domain.PillarPerformance) map[string]*scoreBucket {
	buckets := make(map[string]*scoreBucket, len(items))
	for _, it := range items {
		id := strings.ToLower(strings.TrimSpace(it.PillarID))
		if id == "" {
			continue
		}
		b, ok := buckets[id]
		if !ok {
			b = &scoreBucket{}
			buckets[id] = b
		}
		b.add(it.Posts, it.AvgScore)
	}
	return buckets
}

func buildMediaKindBuckets(items []domain.MediaKindPerformance) map[string]*scoreBucket {
	buckets := make(map[string]*scoreBucket, len(items))
	for _, it := range items {
		raw := strings.TrimSpace(it.MediaKind)
		var kind string
		if raw == "" {
			kind = "text-only"
		} else {
			kind = normalizeFeedbackMediaKind(raw)
			if kind == "" {
				continue
			}
		}
		b, ok := buckets[kind]
		if !ok {
			b = &scoreBucket{}
			buckets[kind] = b
		}
		b.add(it.Posts, it.AvgScore)
	}
	return buckets
}

func normalizeFeedbackProvider(raw string) string {
	p := strings.ToLower(strings.TrimSpace(raw))
	switch p {
	case "social-card", "social_card", "card":
		return brand.PillarMediaSocialCard
	default:
		return p
	}
}

func buildProviderBuckets(items []domain.ProviderPerformance) (map[string]*scoreBucket, scoreBucket) {
	buckets := make(map[string]*scoreBucket, len(items))
	var aiAgg scoreBucket
	for _, it := range items {
		prov := normalizeFeedbackProvider(it.Provider)
		if prov == "" {
			continue
		}
		b, ok := buckets[prov]
		if !ok {
			b = &scoreBucket{}
			buckets[prov] = b
		}
		b.add(it.Posts, it.AvgScore)
		if prov != brand.PillarMediaSocialCard && prov != "none" {
			aiAgg.add(it.Posts, it.AvgScore)
		}
	}
	return buckets, aiAgg
}

func buildPlatformBuckets(items []domain.PlatformPerformance) map[string]*scoreBucket {
	buckets := make(map[string]*scoreBucket, len(items))
	for _, it := range items {
		plat := strings.ToLower(strings.TrimSpace(it.Platform))
		if plat == "" {
			continue
		}
		b, ok := buckets[plat]
		if !ok {
			b = &scoreBucket{}
			buckets[plat] = b
		}
		b.add(it.Posts, it.AvgScore)
	}
	return buckets
}

func buildHashtagBuckets(items []domain.HashtagPerformance) map[string]*scoreBucket {
	buckets := make(map[string]*scoreBucket, len(items))
	for _, it := range items {
		tag := strings.ToLower(strings.TrimLeft(strings.TrimSpace(it.Tag), "#"))
		if tag == "" {
			continue
		}
		b, ok := buckets[tag]
		if !ok {
			b = &scoreBucket{}
			buckets[tag] = b
		}
		b.add(it.Posts, it.AvgScore)
	}
	return buckets
}

func hasEligibleGroup(maps ...map[string]*scoreBucket) bool {
	for _, m := range maps {
		for _, b := range m {
			if b != nil && b.posts >= feedbackMinGroupPosts {
				return true
			}
		}
	}
	return false
}

func resolveFeedbackBaseline(
	report domain.PostInsightsReport,
	mediaBuckets, providerBuckets, platformBuckets map[string]*scoreBucket,
) float64 {
	if report.AvgScore > 0 && !math.IsNaN(report.AvgScore) && !math.IsInf(report.AvgScore, 0) {
		return report.AvgScore
	}
	for _, group := range []map[string]*scoreBucket{mediaBuckets, platformBuckets, providerBuckets} {
		var total scoreBucket
		for _, b := range group {
			if b == nil || b.posts <= 0 {
				continue
			}
			if avg, ok := b.avg(); ok {
				total.add(b.posts, avg)
			}
		}
		if avg, ok := total.avg(); ok && avg > 0 {
			return avg
		}
	}
	return 0
}

type weightedRatio struct {
	ratio float64
	posts int
}

func collectPillarRatios(
	p brand.ContentPillar,
	baseline float64,
	mediaBuckets, providerBuckets map[string]*scoreBucket,
	aiAggregate scoreBucket,
	platformBuckets, hashtagBuckets map[string]*scoreBucket,
) []weightedRatio {
	if baseline <= 0 {
		return nil
	}
	var ratios []weightedRatio

	if kind := normalizeFeedbackMediaKind(p.PreferredMediaKind); kind != "" && kind != "text-only" {
		if b, ok := mediaBuckets[kind]; ok && b.posts >= feedbackMinGroupPosts {
			if avg, ok := b.avg(); ok {
				ratios = append(ratios, weightedRatio{ratio: avg / baseline, posts: b.posts})
			}
		}
	}

	if prov := normalizeFeedbackProvider(p.PreferredMediaProvider); prov != "" && prov != brand.PillarMediaAuto {
		if b, ok := providerBuckets[prov]; ok && b.posts >= feedbackMinGroupPosts {
			if avg, ok := b.avg(); ok {
				ratios = append(ratios, weightedRatio{ratio: avg / baseline, posts: b.posts})
			}
		} else if prov == brand.PillarMediaAI && aiAggregate.posts >= feedbackMinGroupPosts {
			if avg, ok := aiAggregate.avg(); ok {
				ratios = append(ratios, weightedRatio{ratio: avg / baseline, posts: aiAggregate.posts})
			}
		}
	}

	if len(p.TargetPlatforms) > 0 {
		var platAgg scoreBucket
		seen := make(map[string]struct{}, len(p.TargetPlatforms))
		for _, rawPlat := range p.TargetPlatforms {
			plat := strings.ToLower(strings.TrimSpace(rawPlat))
			if plat == "" {
				continue
			}
			if _, dup := seen[plat]; dup {
				continue
			}
			seen[plat] = struct{}{}
			if b, ok := platformBuckets[plat]; ok && b.posts >= feedbackMinGroupPosts {
				if avg, ok := b.avg(); ok {
					platAgg.add(b.posts, avg)
				}
			}
		}
		if platAgg.posts >= feedbackMinGroupPosts {
			if avg, ok := platAgg.avg(); ok {
				ratios = append(ratios, weightedRatio{ratio: avg / baseline, posts: platAgg.posts})
			}
		}
	}

	if idTag := strings.ToLower(strings.TrimLeft(strings.TrimSpace(p.ID), "#")); idTag != "" {
		if b, ok := hashtagBuckets[idTag]; ok && b.posts >= feedbackMinGroupPosts {
			if avg, ok := b.avg(); ok {
				ratios = append(ratios, weightedRatio{ratio: avg / baseline, posts: b.posts})
			}
		}
	}

	return ratios
}

func collectCompletedRuns(runs []domain.AutopilotRun) []domain.AutopilotRun {
	out := make([]domain.AutopilotRun, 0, len(runs))
	hasTimestamps := false
	for _, r := range runs {
		if r.Status != domain.AutopilotRunCompleted {
			continue
		}
		if !r.StartedAt.IsZero() {
			hasTimestamps = true
		}
		out = append(out, r)
	}
	if hasTimestamps && len(out) > 1 {
		sort.SliceStable(out, func(i, j int) bool {
			return out[i].StartedAt.After(out[j].StartedAt)
		})
	}
	return out
}

func completedRunsSincePillar(completedRuns []domain.AutopilotRun, p brand.ContentPillar) int {
	for i, run := range completedRuns {
		if runMatchesPillar(run, p) {
			return i
		}
	}
	return len(completedRuns)
}

func clampFeedbackMultiplier(v float64) float64 {
	if math.IsNaN(v) || v < 0 || math.IsInf(v, -1) {
		return 1.0
	}
	if math.IsInf(v, 1) {
		return feedbackMaxMultiplier
	}
	if v < feedbackMinMultiplier {
		return feedbackMinMultiplier
	}
	if v > feedbackMaxMultiplier {
		return feedbackMaxMultiplier
	}
	return v
}

func roundFeedbackFloat(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	scaled := v * 10000
	if math.IsInf(scaled, 0) {
		return v
	}
	return math.Round(scaled) / 10000
}

func lookupPillarMultiplier(multipliers map[string]float64, pillarID string) (float64, bool) {
	if len(multipliers) == 0 {
		return 1.0, false
	}
	id := strings.TrimSpace(pillarID)
	if id == "" {
		return 1.0, false
	}
	if v, ok := multipliers[id]; ok {
		return v, true
	}
	for k, v := range multipliers {
		if strings.EqualFold(strings.TrimSpace(k), id) {
			return v, true
		}
	}
	return 1.0, false
}

func formatFeedbackSummaryNote(fb FeedbackDecision) string {
	if fb.Active {
		note := fmt.Sprintf("Feedback aktiv (n=%d", fb.SampleSize)
		if fb.FormatMixCapped && fb.PreferredFormatOverride != "" {
			note += fmt.Sprintf(", Format-Mix-Cap -> %s", fb.PreferredFormatOverride)
		}
		if len(fb.StarvedPillars) > 0 {
			note += ", Starvation-Schutz"
		}
		return note + ")"
	}
	if fb.FormatMixCapped && fb.PreferredFormatOverride != "" {
		return fmt.Sprintf("Format-Mix-Cap aktiv (-> %s)", fb.PreferredFormatOverride)
	}
	return ""
}
