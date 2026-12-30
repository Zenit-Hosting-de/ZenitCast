package analytics

import (
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	_ "time/tzdata"
	"unicode"
	"unicode/utf8"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/brand"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

const (
	// InsightsTimezone is the canonical timezone for dashboard series and heatmaps.
	InsightsTimezone = "Europe/Berlin"

	minRecommendedSample   = 5
	anomalyHighRatio       = 1.8
	anomalyLowRatio        = 0.4
	maxAnomalies           = 20
	pipelineErrorThreshold = 0.10
	topFlopLimit           = 5

	formatBrowserReel = "browser_reel"
	formatMotionReel  = "motion_reel"
	formatFeedPost    = "feed_post"
	formatVideo       = "video"
	formatAudio       = "audio"
	formatTextOnly    = "text_only"

	pillarUnassignedID   = "unassigned"
	pillarUnassignedName = "Allgemein / Manuell"
)

// PostMetricRangeStore is an optional extension of PostMetricStore supporting
// half-open [from, to) time ranges for period-over-period comparisons.
type PostMetricRangeStore interface {
	ListPublishedPostMetricsRange(ctx context.Context, from, to time.Time, platform string, limit int) ([]domain.PostMetricRow, error)
}

// PipelineHealthStore is an optional extension of PostMetricStore providing
// operational health stats for publications, media assets, and LLM calls.
type PipelineHealthStore interface {
	GetPipelineHealthStats(ctx context.Context, since time.Time, platform string) (domain.PipelineHealthStats, error)
}

var (
	berlinOnce sync.Once
	berlinLoc  *time.Location

	pillarTagRE = regexp.MustCompile(`(?i)\[pillar:([a-z0-9_-]+)\]`)
)

func insightsLocation() *time.Location {
	berlinOnce.Do(func() {
		loc, err := time.LoadLocation(InsightsTimezone)
		if err != nil || loc == nil {
			loc = time.FixedZone("CET", 3600)
		}
		berlinLoc = loc
	})
	return berlinLoc
}

// ClassifyFormatWithProvider maps primary media kind, provider, and model into
// a canonical format identifier and German display label.
func ClassifyFormatWithProvider(mediaKind, provider, model string) (format, label string) {
	m := strings.ToLower(strings.TrimSpace(model))
	p := strings.ToLower(strings.TrimSpace(provider))
	k := strings.ToLower(strings.TrimSpace(mediaKind))
	switch {
	case m == "zenit-browser-reel-v1":
		return formatBrowserReel, "Live-Chrome-Reel"
	case m == "zenit-reel-v1":
		return formatMotionReel, "Motion-Reel"
	case p == "social-card" && (k == "video" || k == "mux") && m == "":
		return formatMotionReel, "Motion-Reel"
	case k == "image":
		return formatFeedPost, "4:5 Feed-Post"
	case k == "video" || k == "mux":
		return formatVideo, "Video / Mux"
	case k == "audio":
		return formatAudio, "Audio"
	default:
		return formatTextOnly, "Text-Post"
	}
}

// ClassifyFormat maps primary media kind and model into a canonical format
// identifier and German display label.
func ClassifyFormat(mediaKind, model string) (format, label string) {
	return ClassifyFormatWithProvider(mediaKind, "", model)
}

func formatLabelFor(format string) string {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case formatBrowserReel:
		return "Live-Chrome-Reel"
	case formatMotionReel:
		return "Motion-Reel"
	case formatFeedPost:
		return "4:5 Feed-Post"
	case formatVideo:
		return "Video / Mux"
	case formatAudio:
		return "Audio"
	case formatTextOnly:
		return "Text-Post"
	default:
		return "Text-Post"
	}
}

func resolveRowFormat(row domain.PostMetricRow) (string, string) {
	if f := strings.ToLower(strings.TrimSpace(row.Format)); f != "" {
		switch f {
		case formatBrowserReel, formatMotionReel, formatFeedPost, formatVideo, formatAudio, formatTextOnly:
			return f, formatLabelFor(f)
		}
	}
	return ClassifyFormatWithProvider(row.MediaKind, row.Provider, row.Model)
}

type keywordPillarDef struct {
	id       string
	name     string
	keywords []string
}

var defaultKeywordPillars = []keywordPillarDef{
	{
		id:   "tarife",
		name: "Tarife & Angebote",
		keywords: []string{
			"tarif", "tarife", "preis", "preise", "angebot", "rabatt",
			"promo", "aktion", "gutschein", "voucher", "€/monat", "paket", "upgrade",
		},
	},
	{
		id:   "hardware",
		name: "Hardware & Infrastruktur",
		keywords: []string{
			"hardware", "ryzen", "epyc", "nvme", "ddr5", "rechenzentrum",
			"datacenter", "rack", "uplink", "ddos", "latenz", "benchmark", "cpu", "server",
		},
	},
	{
		id:   "guides",
		name: "Guides & Tipps",
		keywords: []string{
			"guide", "guides", "anleitung", "tutorial", "tipp", "tipps",
			"how-to", "howto", "konfiguration", "setup", "best practice", "schritt-für-schritt", "optimier",
		},
	},
	{
		id:   "community",
		name: "Community",
		keywords: []string{
			"community", "discord", "event", "gewinnspiel", "giveaway",
			"umfrage", "feedback", "showcase", "mitglieder", "spieler", "gamer", "support",
		},
	},
	{
		id:   "changelog",
		name: "Changelog & Updates",
		keywords: []string{
			"changelog", "release", "update", "version", "feature",
			"neuheit", "patch", "rollout",
		},
	},
}

// ClassifyPillar assigns a publication row to a content pillar using explicit
// autopilot/idea markers, configured brand pillars, and deterministic keyword
// heuristics before falling back to unassigned.
func ClassifyPillar(row domain.PostMetricRow, pillars []brand.ContentPillar) (pillarID, pillarName string) {
	if id := strings.TrimSpace(row.PillarID); id != "" {
		if name := strings.TrimSpace(row.PillarName); name != "" {
			return strings.ToLower(id), name
		}
		if p, ok := findPillarByID(pillars, id); ok {
			return strings.ToLower(strings.TrimSpace(p.ID)), strings.TrimSpace(p.Name)
		}
		return strings.ToLower(id), defaultPillarName(id)
	}

	// 1. AutopilotSummary: [pillar:<id>] or "Säule: <Name>"
	if id, name, ok := matchPillarFromText(row.AutopilotSummary, "säule:", pillars); ok {
		return id, name
	}

	// 2. IdeaNotes: [pillar:<id>] or "Inhaltssäule: <Name>"
	if id, name, ok := matchPillarFromText(row.IdeaNotes, "inhaltssäule:", pillars); ok {
		return id, name
	}

	// 3. Configured brand.ContentPillar exact ID/Name match in summary/notes/title.
	if len(pillars) > 0 {
		haystack := strings.ToLower(strings.Join([]string{row.AutopilotSummary, row.IdeaNotes, row.IdeaTitle}, " "))
		for _, p := range pillars {
			pID := strings.ToLower(strings.TrimSpace(p.ID))
			pName := strings.TrimSpace(p.Name)
			if pID == "" || pName == "" {
				continue
			}
			if containsBoundaryPhrase(haystack, strings.ToLower(pName)) {
				return pID, pName
			}
		}
	}

	// 4. Keyword heuristics across title, notes, text, and hashtags.
	combined := strings.ToLower(strings.Join([]string{
		row.IdeaTitle,
		row.IdeaNotes,
		row.Text,
		strings.Join(row.Hashtags, " "),
	}, " "))
	if strings.TrimSpace(combined) != "" {
		bestID := ""
		bestScore := 0
		for _, def := range defaultKeywordPillars {
			hits := 0
			for _, kw := range def.keywords {
				if strings.Contains(combined, kw) {
					hits++
				}
			}
			if hits > bestScore {
				bestScore = hits
				bestID = def.id
			}
		}
		if bestID != "" {
			if p, ok := findPillarByID(pillars, bestID); ok {
				return strings.ToLower(strings.TrimSpace(p.ID)), strings.TrimSpace(p.Name)
			}
			return bestID, defaultPillarName(bestID)
		}
	}

	return pillarUnassignedID, pillarUnassignedName
}

func matchPillarFromText(text, labelPrefix string, pillars []brand.ContentPillar) (string, string, bool) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return "", "", false
	}
	if m := pillarTagRE.FindStringSubmatch(trimmed); len(m) == 2 {
		id := strings.ToLower(strings.TrimSpace(m[1]))
		if p, ok := findPillarByID(pillars, id); ok {
			return strings.ToLower(strings.TrimSpace(p.ID)), strings.TrimSpace(p.Name), true
		}
		return id, defaultPillarName(id), true
	}

	lower := strings.ToLower(trimmed)
	// Try configured pillars first for exact labelPrefix + Name match.
	for _, p := range pillars {
		pID := strings.ToLower(strings.TrimSpace(p.ID))
		pName := strings.TrimSpace(p.Name)
		if pID == "" || pName == "" {
			continue
		}
		needle := labelPrefix + " " + strings.ToLower(pName)
		if idx := strings.Index(lower, needle); idx >= 0 {
			end := idx + len(needle)
			if isPillarBoundaryAfter(lower[end:]) {
				return pID, pName, true
			}
		}
	}

	// Generic extraction after labelPrefix.
	_, prefixEnd, ok := indexFoldedPrefix(trimmed, labelPrefix)
	if !ok {
		return "", "", false
	}
	rest := strings.TrimSpace(trimmed[prefixEnd:])
	if rest == "" {
		return "", "", false
	}
	stop := len(rest)
	for i, r := range rest {
		if isPillarDelimiter(r) {
			stop = i
			break
		}
	}
	extracted := strings.TrimSpace(rest[:stop])
	if extracted == "" {
		return "", "", false
	}
	if p, ok := findPillarByName(pillars, extracted); ok {
		return strings.ToLower(strings.TrimSpace(p.ID)), strings.TrimSpace(p.Name), true
	}
	slug := slugifyPillar(extracted)
	if slug == "" {
		return "", "", false
	}
	return slug, extracted, true
}

func indexFoldedPrefix(s, lowerNeedle string) (start, end int, ok bool) {
	lower := strings.ToLower(s)
	idx := strings.Index(lower, lowerNeedle)
	if idx < 0 {
		return 0, 0, false
	}
	if len(lower) == len(s) && idx+len(lowerNeedle) <= len(s) {
		return idx, idx + len(lowerNeedle), true
	}
	needleRunes := []rune(lowerNeedle)
	if len(needleRunes) == 0 {
		return 0, 0, true
	}
	for i := range s {
		pos := i
		matched := true
		for _, nr := range needleRunes {
			if pos >= len(s) {
				matched = false
				break
			}
			r, size := utf8.DecodeRuneInString(s[pos:])
			if unicode.ToLower(r) != nr {
				matched = false
				break
			}
			pos += size
		}
		if matched {
			return i, pos, true
		}
	}
	return 0, 0, false
}

func isPillarBoundaryAfter(rest string) bool {
	if rest == "" {
		return true
	}
	r, _ := utf8.DecodeRuneInString(rest)
	if isPillarDelimiter(r) {
		return true
	}
	if unicode.IsSpace(r) {
		afterSpace := strings.TrimLeftFunc(rest, unicode.IsSpace)
		if afterSpace == "" {
			return true
		}
		next, _ := utf8.DecodeRuneInString(afterSpace)
		return isPillarDelimiter(next) || next == '(' || next == '['
	}
	return false
}

func isPillarDelimiter(r rune) bool {
	switch r {
	case '.', ',', ';', ':', ')', ']', '|', '\n', '\r', '!', '?', '–', '—':
		return true
	default:
		return false
	}
}

func containsBoundaryPhrase(haystack, needle string) bool {
	if needle == "" {
		return false
	}
	for offset := 0; offset <= len(haystack)-len(needle); {
		rel := strings.Index(haystack[offset:], needle)
		if rel < 0 {
			return false
		}
		idx := offset + rel
		end := idx + len(needle)

		leftOK := true
		if idx > 0 {
			prev, _ := utf8.DecodeLastRuneInString(haystack[:idx])
			if unicode.IsLetter(prev) || unicode.IsDigit(prev) {
				leftOK = false
			}
		}

		rightOK := true
		if end < len(haystack) {
			next, _ := utf8.DecodeRuneInString(haystack[end:])
			if unicode.IsLetter(next) || unicode.IsDigit(next) {
				rightOK = false
			}
		}

		if leftOK && rightOK {
			return true
		}

		_, step := utf8.DecodeRuneInString(haystack[idx:])
		if step <= 0 {
			step = 1
		}
		offset = idx + step
	}
	return false
}

func findPillarByID(pillars []brand.ContentPillar, id string) (brand.ContentPillar, bool) {
	needle := strings.ToLower(strings.TrimSpace(id))
	for _, p := range pillars {
		if strings.ToLower(strings.TrimSpace(p.ID)) == needle {
			return p, true
		}
	}
	return brand.ContentPillar{}, false
}

func findPillarByName(pillars []brand.ContentPillar, name string) (brand.ContentPillar, bool) {
	needle := strings.ToLower(strings.TrimSpace(name))
	for _, p := range pillars {
		if strings.ToLower(strings.TrimSpace(p.Name)) == needle {
			return p, true
		}
	}
	return brand.ContentPillar{}, false
}

func defaultPillarName(id string) string {
	lower := strings.ToLower(strings.TrimSpace(id))
	for _, def := range defaultKeywordPillars {
		if def.id == lower {
			return def.name
		}
	}
	if lower == pillarUnassignedID || lower == "" {
		return pillarUnassignedName
	}
	parts := strings.FieldsFunc(lower, func(r rune) bool { return r == '-' || r == '_' || r == ' ' })
	for i, part := range parts {
		if len(part) > 0 {
			runes := []rune(part)
			runes[0] = unicode.ToUpper(runes[0])
			parts[i] = string(runes)
		}
	}
	return strings.Join(parts, " ")
}

func slugifyPillar(name string) string {
	var b strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		switch {
		case r == 'ä':
			b.WriteString("ae")
			lastDash = false
		case r == 'ö':
			b.WriteString("oe")
			lastDash = false
		case r == 'ü':
			b.WriteString("ue")
			lastDash = false
		case r == 'ß':
			b.WriteString("ss")
			lastDash = false
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			lastDash = false
		default:
			if b.Len() > 0 && !lastDash {
				b.WriteByte('-')
				lastDash = true
			}
		}
	}
	return strings.Trim(b.String(), "-")
}

// enrichedPost is a normalized, scored, and classified post row used across
// Overview, Breakdown, Recommendations, and Export.
type enrichedPost struct {
	row            domain.PostMetricRow
	platform       string
	mediaKind      string
	provider       string
	format         string
	formatLabel    string
	pillarID       string
	pillarName     string
	engagements    int64
	denom          int64
	score          float64
	engagementRate float64
}

func enrichRows(rows []domain.PostMetricRow, pillars []brand.ContentPillar) []enrichedPost {
	out := make([]enrichedPost, 0, len(rows))
	for _, raw := range rows {
		row := sanitizePostMetrics(raw)
		eng := postEngagements(row)
		denom := postEngagementDenominator(row)
		score := postScore(row)
		rate := postEngagementRateForRow(eng, row.Reach, row.Impressions)
		format, formatLabel := resolveRowFormat(row)
		pillarID, pillarName := ClassifyPillar(row, pillars)
		out = append(out, enrichedPost{
			row:            row,
			platform:       normalizePlatform(row.Platform),
			mediaKind:      normalizeMediaKind(row.MediaKind),
			provider:       strings.TrimSpace(row.Provider),
			format:         format,
			formatLabel:    formatLabel,
			pillarID:       pillarID,
			pillarName:     pillarName,
			engagements:    eng,
			denom:          denom,
			score:          score,
			engagementRate: rate,
		})
	}
	return out
}

func hasFetchedMetrics(row domain.PostMetricRow) bool {
	return row.FetchedAt != nil && !row.FetchedAt.IsZero()
}

func isUnfetchedZeroRow(ep enrichedPost) bool {
	return !hasFetchedMetrics(ep.row) && ep.score == 0 && ep.denom == 0
}

func cloneTimePtr(t *time.Time) *time.Time {
	if t == nil || t.IsZero() {
		return nil
	}
	utc := t.UTC()
	return &utc
}

func maxFetchedAt(posts []enrichedPost) *time.Time {
	var latest time.Time
	for _, ep := range posts {
		if !hasFetchedMetrics(ep.row) {
			continue
		}
		ts := ep.row.FetchedAt.UTC()
		if latest.IsZero() || ts.After(latest) {
			latest = ts
		}
	}
	if latest.IsZero() {
		return nil
	}
	return &latest
}

func (ep enrichedPost) toTopPost() domain.TopPost {
	return domain.TopPost{
		PublicationID:  ep.row.PublicationID,
		DraftID:        ep.row.DraftID,
		Platform:       ep.platform,
		ExternalURL:    ep.row.ExternalURL,
		PublishedAt:    ep.row.PublishedAt,
		TextSnippet:    truncateSnippet(ep.row.Text, maxInsightsSnippetRunes),
		MediaKind:      ep.mediaKind,
		Provider:       ep.provider,
		Model:          ep.row.Model,
		Hashtags:       cleanHashtagSlice(ep.row.Hashtags),
		Impressions:    ep.row.Impressions,
		Reach:          ep.row.Reach,
		Likes:          ep.row.Likes,
		Shares:         ep.row.Shares,
		Comments:       ep.row.Comments,
		Clicks:         ep.row.Clicks,
		Saves:          ep.row.Saves,
		Format:         ep.format,
		FormatLabel:    ep.formatLabel,
		PillarID:       ep.pillarID,
		PillarName:     ep.pillarName,
		Score:          ep.score,
		EngagementRate: ep.engagementRate,
		FetchedAt:      cloneTimePtr(ep.row.FetchedAt),
	}
}

func (s *InsightsService) loadRange(ctx context.Context, from, to time.Time, platform string) ([]domain.PostMetricRow, error) {
	if rs, ok := s.store.(PostMetricRangeStore); ok {
		return rs.ListPublishedPostMetricsRange(ctx, from, to, platform, defaultInsightsFetchLimit)
	}
	rows, err := s.store.ListPublishedPostMetrics(ctx, from, platform, defaultInsightsFetchLimit)
	if err != nil {
		return nil, err
	}
	filtered := make([]domain.PostMetricRow, 0, len(rows))
	for _, r := range rows {
		if !r.PublishedAt.Before(from) && r.PublishedAt.Before(to) {
			filtered = append(filtered, r)
		}
	}
	return filtered, nil
}

func (s *InsightsService) loadPipelineHealth(ctx context.Context, since time.Time, platform string) (domain.PipelineHealthStats, error) {
	if hs, ok := s.store.(PipelineHealthStore); ok {
		stats, err := hs.GetPipelineHealthStats(ctx, since, platform)
		if err != nil {
			return domain.PipelineHealthStats{}, err
		}
		if stats.MediaCostHints == nil {
			stats.MediaCostHints = []domain.MediaCostSummary{}
		}
		return stats, nil
	}
	return domain.PipelineHealthStats{
		MediaCostHints: []domain.MediaCostSummary{},
	}, nil
}

// Overview computes KPIs, period-over-period deltas ([now-days, now] vs.
// [now-2*days, now-days)), top format, and an Europe/Berlin trend series
// (daily for <= 90 days, Monday-based weekly for > 90 days).
func (s *InsightsService) Overview(ctx context.Context, windowDays int, platform string) (domain.InsightsOverview, error) {
	if s == nil || s.store == nil {
		return domain.InsightsOverview{}, errors.New("analytics: post metric store is required")
	}
	windowDays = clampInsightsWindow(windowDays)
	platform = normalizePlatform(platform)
	now := s.currentTime()

	currentFrom := now.AddDate(0, 0, -windowDays)
	prevFrom := now.AddDate(0, 0, -2*windowDays)

	currRows, err := s.loadRange(ctx, currentFrom, now.Add(time.Microsecond), platform)
	if err != nil {
		return domain.InsightsOverview{}, err
	}
	prevRows, err := s.loadRange(ctx, prevFrom, currentFrom, platform)
	if err != nil {
		return domain.InsightsOverview{}, err
	}

	return BuildInsightsOverview(currRows, prevRows, windowDays, platform, now, s.pillars()), nil
}

// BuildInsightsOverview is a pure deterministic builder for InsightsOverview.
func BuildInsightsOverview(
	currentRows, previousRows []domain.PostMetricRow,
	windowDays int,
	platform string,
	now time.Time,
	pillars []brand.ContentPillar,
) domain.InsightsOverview {
	windowDays = clampInsightsWindow(windowDays)
	platform = normalizePlatform(platform)
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}

	granularity := "day"
	if windowDays > 90 {
		granularity = "week"
	}

	currEnriched := enrichRows(currentRows, pillars)
	prevEnriched := enrichRows(previousRows, pillars)

	currKPIs, currHasRate := computeKPIs(currEnriched)
	prevKPIs, prevHasRate := computeKPIs(prevEnriched)
	deltas := computeDeltas(currKPIs, prevKPIs, currHasRate, prevHasRate)

	formats := buildFormatPerformance(currEnriched)
	var topFormat *domain.FormatPerformance
	if len(formats) > 0 {
		cp := formats[0]
		topFormat = &cp
	}

	series := buildTrendSeries(currEnriched, granularity, insightsLocation())

	return domain.InsightsOverview{
		WindowDays:          windowDays,
		Platform:            platform,
		Timezone:            InsightsTimezone,
		Granularity:         granularity,
		GeneratedAt:         now,
		SampleSize:          len(currEnriched),
		PostsWithMetrics:    currKPIs.PostsWithMetrics,
		LastMetricFetchedAt: maxFetchedAt(currEnriched),
		LowSampleWarning:    len(currEnriched) < minRecommendedSample,
		Current:             currKPIs,
		Previous:            prevKPIs,
		Deltas:              deltas,
		TopFormat:           topFormat,
		Series:              series,
	}
}

// Breakdown computes format performance, pillar performance, Europe/Berlin
// weekday×hour heatmap, and pipeline health statistics for the requested window.
func (s *InsightsService) Breakdown(ctx context.Context, windowDays int, platform string) (domain.InsightsBreakdown, error) {
	if s == nil || s.store == nil {
		return domain.InsightsBreakdown{}, errors.New("analytics: post metric store is required")
	}
	windowDays = clampInsightsWindow(windowDays)
	platform = normalizePlatform(platform)
	now := s.currentTime()
	since := now.AddDate(0, 0, -windowDays)

	rows, err := s.loadRange(ctx, since, now.Add(time.Microsecond), platform)
	if err != nil {
		return domain.InsightsBreakdown{}, err
	}
	health, err := s.loadPipelineHealth(ctx, since, platform)
	if err != nil {
		return domain.InsightsBreakdown{}, err
	}

	return BuildInsightsBreakdown(rows, health, windowDays, platform, now, s.pillars()), nil
}

// BuildInsightsBreakdown is a pure deterministic builder for InsightsBreakdown.
func BuildInsightsBreakdown(
	rows []domain.PostMetricRow,
	health domain.PipelineHealthStats,
	windowDays int,
	platform string,
	now time.Time,
	pillars []brand.ContentPillar,
) domain.InsightsBreakdown {
	windowDays = clampInsightsWindow(windowDays)
	platform = normalizePlatform(platform)
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	if health.MediaCostHints == nil {
		health.MediaCostHints = []domain.MediaCostSummary{}
	}

	enriched := enrichRows(rows, pillars)
	return domain.InsightsBreakdown{
		WindowDays:     windowDays,
		Platform:       platform,
		Timezone:       InsightsTimezone,
		GeneratedAt:    now,
		ByFormat:       buildFormatPerformance(enriched),
		ByPillar:       buildPillarPerformance(enriched),
		ByPlatform:     buildPlatformPerformance(enriched),
		ByHashtag:      buildHashtagPerformance(enriched),
		Heatmap:        buildHeatmap(enriched, insightsLocation()),
		PipelineHealth: health,
	}
}

// Recommendations computes deterministic action items, Top-5 / disjoint Flop-5
// posts, and high/low outlier anomalies for the requested window.
func (s *InsightsService) Recommendations(ctx context.Context, windowDays int, platform string) (domain.InsightsRecommendations, error) {
	if s == nil || s.store == nil {
		return domain.InsightsRecommendations{}, errors.New("analytics: post metric store is required")
	}
	windowDays = clampInsightsWindow(windowDays)
	platform = normalizePlatform(platform)
	now := s.currentTime()
	since := now.AddDate(0, 0, -windowDays)

	rows, err := s.loadRange(ctx, since, now.Add(time.Microsecond), platform)
	if err != nil {
		return domain.InsightsRecommendations{}, err
	}
	health, err := s.loadPipelineHealth(ctx, since, platform)
	if err != nil {
		return domain.InsightsRecommendations{}, err
	}

	return BuildInsightsRecommendations(rows, health, windowDays, platform, now, s.pillars()), nil
}

// BuildInsightsRecommendations is a pure deterministic builder for InsightsRecommendations.
func BuildInsightsRecommendations(
	rows []domain.PostMetricRow,
	health domain.PipelineHealthStats,
	windowDays int,
	platform string,
	now time.Time,
	pillars []brand.ContentPillar,
) domain.InsightsRecommendations {
	windowDays = clampInsightsWindow(windowDays)
	platform = normalizePlatform(platform)
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}

	enriched := enrichRows(rows, pillars)
	sampleSize := len(enriched)
	lowSample := sampleSize < minRecommendedSample

	out := domain.InsightsRecommendations{
		WindowDays:           windowDays,
		Platform:             platform,
		GeneratedAt:          now,
		SampleSize:           sampleSize,
		MinRecommendedSample: minRecommendedSample,
		LowSampleWarning:     lowSample,
		Items:                []domain.RecommendationItem{},
		TopPosts:             []domain.TopPost{},
		FlopPosts:            []domain.TopPost{},
		Anomalies:            []domain.PostAnomaly{},
	}

	// 1. Low-sample warning (n < 5).
	if lowSample {
		detail := fmt.Sprintf("Im gewählten Zeitraum liegen erst %d veröffentlichte Beiträge vor (empfohlen: mindestens %d). Alle Kennzahlen und Empfehlungen sind vorläufig.", sampleSize, minRecommendedSample)
		if sampleSize == 0 {
			detail = fmt.Sprintf("Im gewählten Zeitraum liegen noch keine veröffentlichten Beiträge vor (empfohlen: mindestens %d).", minRecommendedSample)
		} else if sampleSize == 1 {
			detail = fmt.Sprintf("Im gewählten Zeitraum liegt erst 1 veröffentlichter Beitrag vor (empfohlen: mindestens %d). Alle Kennzahlen und Empfehlungen sind vorläufig.", minRecommendedSample)
		}
		out.Items = append(out.Items, domain.RecommendationItem{
			ID:         "low-sample",
			Category:   "sample",
			Severity:   "warning",
			Title:      "Geringe Stichprobengröße",
			Detail:     detail,
			Metric:     fmt.Sprintf("%d/%d", sampleSize, minRecommendedSample),
			SampleSize: sampleSize,
		})
	}

	// 2. Strongest format (median comparison).
	byFormat := buildFormatPerformance(enriched)
	if len(byFormat) > 0 {
		best := byFormat[0]
		sev := "success"
		if lowSample || best.Posts < 2 {
			sev = "info"
		}
		detail := fmt.Sprintf("%s erzielt den höchsten Median-Score (%.2f bei %d Beiträgen, Ø Engagement-Rate %.2f %%).",
			best.Label, best.MedianScore, best.Posts, best.AvgEngagementRate*100)
		if len(byFormat) >= 2 && byFormat[1].MedianScore > 0 {
			runnerUp := byFormat[1]
			uplift := ((best.MedianScore - runnerUp.MedianScore) / runnerUp.MedianScore) * 100
			if math.Round(uplift) > 0 {
				detail = fmt.Sprintf("%s erzielt den höchsten Median-Score (%.2f, %d Beiträge) – %.0f %% über %s (Median %.2f).",
					best.Label, best.MedianScore, best.Posts, uplift, runnerUp.Label, runnerUp.MedianScore)
			}
		}
		out.Items = append(out.Items, domain.RecommendationItem{
			ID:         "best-format",
			Category:   "format",
			Severity:   sev,
			Title:      fmt.Sprintf("Stärkstes Format: %s", best.Label),
			Detail:     detail,
			Metric:     fmt.Sprintf("Median %.2f", best.MedianScore),
			SampleSize: best.Posts,
		})
	}

	// 3. Best publishing time slot (Europe/Berlin).
	heatmap := buildHeatmap(enriched, insightsLocation())
	if len(heatmap) > 0 {
		bestSlot := heatmap[0]
		for _, slot := range heatmap[1:] {
			if isBetterSlot(slot, bestSlot) {
				bestSlot = slot
			}
		}
		if bestSlot.Weekday >= 0 && bestSlot.Weekday < len(germanWeekdays) && bestSlot.Hour >= 0 && bestSlot.Hour <= 23 {
			sev := "info"
			if !lowSample && bestSlot.Posts >= 2 {
				sev = "success"
			}
			out.Items = append(out.Items, domain.RecommendationItem{
				ID:       "best-slot",
				Category: "timing",
				Severity: sev,
				Title: fmt.Sprintf("Bester Slot: %s um %02d:00 Uhr (%s)",
					germanWeekdays[bestSlot.Weekday], bestSlot.Hour, InsightsTimezone),
				Detail: fmt.Sprintf("Veröffentlichungen am %s um %02d:00 Uhr (%s) erreichen einen Median-Score von %.2f (Ø %.2f, %d Beiträge).",
					germanWeekdays[bestSlot.Weekday], bestSlot.Hour, InsightsTimezone, bestSlot.MedianScore, bestSlot.AvgScore, bestSlot.Posts),
				Metric:     fmt.Sprintf("Median %.2f", bestSlot.MedianScore),
				SampleSize: bestSlot.Posts,
			})
		}
	}

	// 4. Underrepresented content pillars.
	byPillar := buildPillarPerformance(enriched)
	if item := detectUnderrepresentedPillars(byPillar, pillars, sampleSize); item != nil {
		out.Items = append(out.Items, *item)
	}

	// Filter out unfetched zero-rows from anomaly and flop analysis only when
	// at least one post in the window has fetched metrics. This preserves
	// deterministic behavior for synthetic datasets without FetchedAt while
	// preventing freshly published, not-yet-synced posts in production from
	// appearing as false flop anomalies.
	anyFetched := false
	for _, ep := range enriched {
		if hasFetchedMetrics(ep.row) {
			anyFetched = true
			break
		}
	}
	evalPosts := enriched
	if anyFetched {
		evalPosts = make([]enrichedPost, 0, len(enriched))
		for _, ep := range enriched {
			if isUnfetchedZeroRow(ep) {
				continue
			}
			evalPosts = append(evalPosts, ep)
		}
	}

	// 5. Outlier / anomaly detection (>= 1.8x or <= 0.4x median when n >= 5).
	if len(evalPosts) >= minRecommendedSample {
		scores := make([]float64, 0, len(evalPosts))
		for _, ep := range evalPosts {
			scores = append(scores, ep.score)
		}
		med := medianFloat64(scores)
		if med > 0 {
			highCount, lowCount := 0, 0
			anomalies := make([]domain.PostAnomaly, 0)
			for _, ep := range evalPosts {
				ratio := round2(ep.score / med)
				dir := ""
				switch {
				case ep.score >= anomalyHighRatio*med:
					dir = "high"
					highCount++
				case ep.score <= anomalyLowRatio*med:
					dir = "low"
					lowCount++
				default:
					continue
				}
				anomalies = append(anomalies, domain.PostAnomaly{
					PublicationID: ep.row.PublicationID,
					DraftID:       ep.row.DraftID,
					Platform:      ep.platform,
					Format:        ep.format,
					TextSnippet:   truncateSnippet(ep.row.Text, maxInsightsSnippetRunes),
					Direction:     dir,
					Score:         ep.score,
					MedianScore:   round2(med),
					Ratio:         ratio,
					PublishedAt:   ep.row.PublishedAt,
				})
			}
			sort.Slice(anomalies, func(i, j int) bool {
				if anomalies[i].Direction != anomalies[j].Direction {
					return anomalies[i].Direction == "high"
				}
				if anomalies[i].Direction == "high" && anomalies[i].Ratio != anomalies[j].Ratio {
					return anomalies[i].Ratio > anomalies[j].Ratio
				}
				if anomalies[i].Direction == "low" && anomalies[i].Ratio != anomalies[j].Ratio {
					return anomalies[i].Ratio < anomalies[j].Ratio
				}
				if !anomalies[i].PublishedAt.Equal(anomalies[j].PublishedAt) {
					return anomalies[i].PublishedAt.After(anomalies[j].PublishedAt)
				}
				return anomalies[i].PublicationID.String() < anomalies[j].PublicationID.String()
			})
			if len(anomalies) > maxAnomalies {
				anomalies = anomalies[:maxAnomalies]
			}
			out.Anomalies = anomalies
			if len(anomalies) > 0 {
				out.Items = append(out.Items, domain.RecommendationItem{
					ID:         "anomalies",
					Category:   "anomaly",
					Severity:   "info",
					Title:      "Ausreißer erkannt",
					Detail:     fmt.Sprintf("%d positive Ausreißer (≥ %.1fx Median) und %d schwache Ausreißer (≤ %.1fx Median) gegenüber dem Fenster-Median %.2f.", highCount, anomalyHighRatio, lowCount, anomalyLowRatio, round2(med)),
					Metric:     fmt.Sprintf("%d Ausreißer", highCount+lowCount),
					SampleSize: len(evalPosts),
				})
			}
		}
	}

	// 6. Pipeline error warnings (> 10%).
	if health.TotalPublications > 0 && health.ErrorRate > pipelineErrorThreshold {
		out.Items = append(out.Items, domain.RecommendationItem{
			ID:         "pipeline-publish-errors",
			Category:   "pipeline",
			Severity:   "warning",
			Title:      "Erhöhte Publikations-Fehlerquote",
			Detail:     fmt.Sprintf("%.1f %% der Publikationen (%d von %d) sind im Zeitraum fehlgeschlagen. Prüfe Plattform-Tokens und Rate-Limits.", health.ErrorRate*100, health.FailedCount, health.TotalPublications),
			Metric:     fmt.Sprintf("%.1f %%", health.ErrorRate*100),
			SampleSize: health.TotalPublications,
		})
	}
	mediaTotal := health.MediaReadyCount + health.MediaFailedCount
	if mediaTotal > 0 {
		mediaErrRate := float64(health.MediaFailedCount) / float64(mediaTotal)
		if mediaErrRate > pipelineErrorThreshold {
			out.Items = append(out.Items, domain.RecommendationItem{
				ID:         "pipeline-media-errors",
				Category:   "pipeline",
				Severity:   "warning",
				Title:      "Erhöhte Medien-Fehlerquote",
				Detail:     fmt.Sprintf("%.1f %% der Medien-Generierungen (%d von %d) sind fehlgeschlagen.", mediaErrRate*100, health.MediaFailedCount, mediaTotal),
				Metric:     fmt.Sprintf("%.1f %%", mediaErrRate*100),
				SampleSize: mediaTotal,
			})
		}
	}
	if health.LLMTotalCalls > 0 && (1.0-health.LLMSuccessRate) > pipelineErrorThreshold {
		llmErrRate := 1.0 - health.LLMSuccessRate
		out.Items = append(out.Items, domain.RecommendationItem{
			ID:         "pipeline-llm-errors",
			Category:   "pipeline",
			Severity:   "warning",
			Title:      "Erhöhte LLM-Fehlerquote",
			Detail:     fmt.Sprintf("%.1f %% der LLM-Aufrufe (%d gesamt) lieferten keinen Erfolg.", llmErrRate*100, health.LLMTotalCalls),
			Metric:     fmt.Sprintf("%.1f %%", llmErrRate*100),
			SampleSize: health.LLMTotalCalls,
		})
	}

	// 7. Top-5 and strictly disjoint Flop-5 posts.
	out.TopPosts, out.FlopPosts = splitTopAndFlopPosts(evalPosts, topFlopLimit)
	return out
}

func splitTopAndFlopPosts(enriched []enrichedPost, limit int) (topPosts, flopPosts []domain.TopPost) {
	topPosts = []domain.TopPost{}
	flopPosts = []domain.TopPost{}
	if len(enriched) == 0 || limit <= 0 {
		return topPosts, flopPosts
	}

	ordered := make([]enrichedPost, len(enriched))
	copy(ordered, enriched)
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].score != ordered[j].score {
			return ordered[i].score > ordered[j].score
		}
		if !ordered[i].row.PublishedAt.Equal(ordered[j].row.PublishedAt) {
			return ordered[i].row.PublishedAt.After(ordered[j].row.PublishedAt)
		}
		return ordered[i].row.PublicationID.String() < ordered[j].row.PublicationID.String()
	})

	topN := min(limit, len(ordered))
	topPosts = make([]domain.TopPost, 0, topN)
	for _, ep := range ordered[:topN] {
		topPosts = append(topPosts, ep.toTopPost())
	}

	rest := ordered[topN:]
	if len(rest) == 0 {
		return topPosts, flopPosts
	}

	sort.Slice(rest, func(i, j int) bool {
		if rest[i].score != rest[j].score {
			return rest[i].score < rest[j].score
		}
		if !rest[i].row.PublishedAt.Equal(rest[j].row.PublishedAt) {
			return rest[i].row.PublishedAt.Before(rest[j].row.PublishedAt)
		}
		return rest[i].row.PublicationID.String() < rest[j].row.PublicationID.String()
	})

	flopN := min(limit, len(rest))
	flopPosts = make([]domain.TopPost, 0, flopN)
	for _, ep := range rest[:flopN] {
		flopPosts = append(flopPosts, ep.toTopPost())
	}
	return topPosts, flopPosts
}

func detectUnderrepresentedPillars(byPillar []domain.PillarPerformance, configured []brand.ContentPillar, sampleSize int) *domain.RecommendationItem {
	if sampleSize < minRecommendedSample {
		return nil
	}
	actualByID := make(map[string]domain.PillarPerformance, len(byPillar))
	for _, p := range byPillar {
		actualByID[strings.ToLower(p.PillarID)] = p
	}

	var under []string
	enabled := make([]brand.ContentPillar, 0, len(configured))
	totalWeight := 0
	for _, p := range configured {
		if !p.IsEnabled() || strings.TrimSpace(p.ID) == "" || strings.TrimSpace(p.Name) == "" {
			continue
		}
		enabled = append(enabled, p)
		totalWeight += p.Weight()
	}

	if len(enabled) > 0 && totalWeight > 0 {
		for _, p := range enabled {
			expectedPct := (float64(p.Weight()) / float64(totalWeight)) * 100.0
			actual := actualByID[strings.ToLower(strings.TrimSpace(p.ID))]
			if actual.Posts == 0 || actual.SharePct < expectedPct*0.5 {
				under = append(under, fmt.Sprintf("%s (%.1f %% statt Ziel ~%.0f %%)", strings.TrimSpace(p.Name), actual.SharePct, expectedPct))
			}
		}
	} else if len(byPillar) >= 2 {
		for _, p := range byPillar {
			if p.PillarID == pillarUnassignedID {
				continue
			}
			if p.SharePct < 10.0 {
				under = append(under, fmt.Sprintf("%s (%.1f %%)", p.PillarName, p.SharePct))
			}
		}
	}

	if len(under) == 0 {
		return nil
	}
	return &domain.RecommendationItem{
		ID:         "underrepresented-pillars",
		Category:   "pillar",
		Severity:   "info",
		Title:      "Unterrepräsentierte Inhaltssäulen",
		Detail:     "Folgende Inhaltssäulen sind im Zeitraum unterrepräsentiert: " + strings.Join(under, ", ") + ".",
		Metric:     fmt.Sprintf("%d Säule(n)", len(under)),
		SampleSize: sampleSize,
	}
}

func computeKPIs(posts []enrichedPost) (domain.InsightsKPIs, bool) {
	var k domain.InsightsKPIs
	if len(posts) == 0 {
		return k, false
	}
	var scoreSum float64
	var engWithDenom int64
	var totalDenom int64
	for _, ep := range posts {
		k.Posts++
		if hasFetchedMetrics(ep.row) {
			k.PostsWithMetrics++
		}
		k.Reach = satAdd(k.Reach, ep.row.Reach)
		k.Impressions = satAdd(k.Impressions, ep.row.Impressions)
		k.Likes = satAdd(k.Likes, ep.row.Likes)
		k.Comments = satAdd(k.Comments, ep.row.Comments)
		k.Shares = satAdd(k.Shares, ep.row.Shares)
		k.Saves = satAdd(k.Saves, ep.row.Saves)
		k.Clicks = satAdd(k.Clicks, ep.row.Clicks)
		k.Engagements = satAdd(k.Engagements, ep.engagements)
		scoreSum += ep.score
		if ep.denom > 0 {
			engWithDenom = satAdd(engWithDenom, ep.engagements)
			totalDenom = satAdd(totalDenom, ep.denom)
		}
	}
	k.AvgScore = round2(safeAvg(scoreSum, k.Posts))
	hasRate := totalDenom > 0
	if hasRate {
		k.EngagementRate = round4(float64(engWithDenom) / float64(totalDenom))
	}
	return k, hasRate
}

func computeDeltas(curr, prev domain.InsightsKPIs, currHasRate, prevHasRate bool) domain.InsightsDeltas {
	d := domain.InsightsDeltas{
		PostsPct:       pctDelta(float64(curr.Posts), float64(prev.Posts)),
		ReachPct:       pctDelta(float64(curr.Reach), float64(prev.Reach)),
		ImpressionsPct: pctDelta(float64(curr.Impressions), float64(prev.Impressions)),
		EngagementsPct: pctDelta(float64(curr.Engagements), float64(prev.Engagements)),
		LikesPct:       pctDelta(float64(curr.Likes), float64(prev.Likes)),
		CommentsPct:    pctDelta(float64(curr.Comments), float64(prev.Comments)),
		SharesPct:      pctDelta(float64(curr.Shares), float64(prev.Shares)),
		SavesPct:       pctDelta(float64(curr.Saves), float64(prev.Saves)),
		ClicksPct:      pctDelta(float64(curr.Clicks), float64(prev.Clicks)),
	}
	if currHasRate && prevHasRate {
		pp := round2((curr.EngagementRate - prev.EngagementRate) * 100)
		d.EngagementRatePp = &pp
	}
	return d
}

func pctDelta(current, previous float64) *float64 {
	if previous <= 0 || math.IsNaN(current) || math.IsNaN(previous) || math.IsInf(current, 0) || math.IsInf(previous, 0) {
		return nil
	}
	v := round2(((current - previous) / previous) * 100)
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return nil
	}
	return &v
}

func buildTrendSeries(posts []enrichedPost, granularity string, loc *time.Location) []domain.TrendSeriesPoint {
	type bucket struct {
		posts        int
		reach        int64
		impressions  int64
		engagements  int64
		engWithDenom int64
		totalDenom   int64
		scoreSum     float64
	}
	buckets := make(map[string]*bucket)
	for _, ep := range posts {
		if ep.row.PublishedAt.IsZero() {
			continue
		}
		ts := ep.row.PublishedAt.In(loc)
		var key string
		if granularity == "week" {
			offset := (int(ts.Weekday()) + 6) % 7 // Monday = 0 .. Sunday = 6
			monday := time.Date(ts.Year(), ts.Month(), ts.Day()-offset, 0, 0, 0, 0, loc)
			key = monday.Format("2006-01-02")
		} else {
			key = ts.Format("2006-01-02")
		}
		b, ok := buckets[key]
		if !ok {
			b = &bucket{}
			buckets[key] = b
		}
		b.posts++
		b.reach = satAdd(b.reach, ep.row.Reach)
		b.impressions = satAdd(b.impressions, ep.row.Impressions)
		b.engagements = satAdd(b.engagements, ep.engagements)
		b.scoreSum += ep.score
		if ep.denom > 0 {
			b.engWithDenom = satAdd(b.engWithDenom, ep.engagements)
			b.totalDenom = satAdd(b.totalDenom, ep.denom)
		}
	}

	out := make([]domain.TrendSeriesPoint, 0, len(buckets))
	for dateKey, b := range buckets {
		var rate float64
		if b.totalDenom > 0 {
			rate = round4(float64(b.engWithDenom) / float64(b.totalDenom))
		}
		out = append(out, domain.TrendSeriesPoint{
			Date:           dateKey,
			Posts:          b.posts,
			Reach:          b.reach,
			Impressions:    b.impressions,
			Engagements:    b.engagements,
			EngagementRate: rate,
			AvgScore:       round2(safeAvg(b.scoreSum, b.posts)),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Date < out[j].Date
	})
	return out
}

func buildFormatPerformance(posts []enrichedPost) []domain.FormatPerformance {
	type accum struct {
		label       string
		modelCounts map[string]int
		posts       int
		reach       int64
		impressions int64
		engagements int64
		scores      []float64
		rates       []float64
		reaches     []float64
		scoreSum    float64
		rateSum     float64
		reachSum    float64
	}
	groups := make(map[string]*accum)
	for _, ep := range posts {
		g, ok := groups[ep.format]
		if !ok {
			g = &accum{
				label:       ep.formatLabel,
				modelCounts: make(map[string]int),
			}
			groups[ep.format] = g
		}
		g.posts++
		g.reach = satAdd(g.reach, ep.row.Reach)
		g.impressions = satAdd(g.impressions, ep.row.Impressions)
		g.engagements = satAdd(g.engagements, ep.engagements)
		g.scores = append(g.scores, ep.score)
		g.scoreSum += ep.score
		g.reaches = append(g.reaches, float64(ep.row.Reach))
		g.reachSum += float64(ep.row.Reach)
		if ep.denom > 0 {
			g.rates = append(g.rates, ep.engagementRate)
			g.rateSum += ep.engagementRate
		}
		if m := strings.TrimSpace(ep.row.Model); m != "" {
			g.modelCounts[m]++
		}
	}

	out := make([]domain.FormatPerformance, 0, len(groups))
	for format, g := range groups {
		model := ""
		if len(g.modelCounts) == 1 {
			for m := range g.modelCounts {
				model = m
			}
		} else if format == formatBrowserReel {
			model = "zenit-browser-reel-v1"
		} else if format == formatMotionReel {
			model = "zenit-reel-v1"
		}
		out = append(out, domain.FormatPerformance{
			Format:               format,
			Label:                g.label,
			Model:                model,
			Posts:                g.posts,
			Reach:                g.reach,
			Impressions:          g.impressions,
			Engagements:          g.engagements,
			AvgScore:             round2(safeAvg(g.scoreSum, g.posts)),
			MedianScore:          round2(medianFloat64(g.scores)),
			AvgEngagementRate:    round4(safeAvg(g.rateSum, len(g.rates))),
			MedianEngagementRate: round4(medianFloat64(g.rates)),
			AvgReach:             round2(safeAvg(g.reachSum, g.posts)),
			MedianReach:          round2(medianFloat64(g.reaches)),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].MedianScore != out[j].MedianScore {
			return out[i].MedianScore > out[j].MedianScore
		}
		if out[i].AvgScore != out[j].AvgScore {
			return out[i].AvgScore > out[j].AvgScore
		}
		if out[i].Posts != out[j].Posts {
			return out[i].Posts > out[j].Posts
		}
		return out[i].Format < out[j].Format
	})
	return out
}

func buildPillarPerformance(posts []enrichedPost) []domain.PillarPerformance {
	type accum struct {
		name        string
		posts       int
		reach       int64
		impressions int64
		engagements int64
		scores      []float64
		rates       []float64
		scoreSum    float64
		rateSum     float64
	}
	groups := make(map[string]*accum)
	for _, ep := range posts {
		g, ok := groups[ep.pillarID]
		if !ok {
			g = &accum{name: ep.pillarName}
			groups[ep.pillarID] = g
		}
		g.posts++
		g.reach = satAdd(g.reach, ep.row.Reach)
		g.impressions = satAdd(g.impressions, ep.row.Impressions)
		g.engagements = satAdd(g.engagements, ep.engagements)
		g.scores = append(g.scores, ep.score)
		g.scoreSum += ep.score
		if ep.denom > 0 {
			g.rates = append(g.rates, ep.engagementRate)
			g.rateSum += ep.engagementRate
		}
	}

	total := len(posts)
	out := make([]domain.PillarPerformance, 0, len(groups))
	for id, g := range groups {
		share := 0.0
		if total > 0 {
			share = round2((float64(g.posts) / float64(total)) * 100)
		}
		out = append(out, domain.PillarPerformance{
			PillarID:             id,
			PillarName:           g.name,
			Posts:                g.posts,
			SharePct:             share,
			Reach:                g.reach,
			Impressions:          g.impressions,
			Engagements:          g.engagements,
			AvgScore:             round2(safeAvg(g.scoreSum, g.posts)),
			MedianScore:          round2(medianFloat64(g.scores)),
			AvgEngagementRate:    round4(safeAvg(g.rateSum, len(g.rates))),
			MedianEngagementRate: round4(medianFloat64(g.rates)),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].MedianScore != out[j].MedianScore {
			return out[i].MedianScore > out[j].MedianScore
		}
		if out[i].AvgScore != out[j].AvgScore {
			return out[i].AvgScore > out[j].AvgScore
		}
		if out[i].Posts != out[j].Posts {
			return out[i].Posts > out[j].Posts
		}
		return out[i].PillarID < out[j].PillarID
	})
	return out
}

func collectPlatformPerformance(posts []enrichedPost) []domain.PlatformPerformance {
	type accum struct {
		posts            int
		postsWithMetrics int
		reach            int64
		impressions      int64
		engagements      int64
		scores           []float64
		rates            []float64
		reaches          []float64
		scoreSum         float64
		rateSum          float64
		reachSum         float64
	}
	groups := make(map[string]*accum)
	for _, ep := range posts {
		g, ok := groups[ep.platform]
		if !ok {
			g = &accum{}
			groups[ep.platform] = g
		}
		g.posts++
		if hasFetchedMetrics(ep.row) {
			g.postsWithMetrics++
		}
		g.reach = satAdd(g.reach, ep.row.Reach)
		g.impressions = satAdd(g.impressions, ep.row.Impressions)
		g.engagements = satAdd(g.engagements, ep.engagements)
		g.scores = append(g.scores, ep.score)
		g.scoreSum += ep.score
		g.reaches = append(g.reaches, float64(ep.row.Reach))
		g.reachSum += float64(ep.row.Reach)
		if ep.denom > 0 {
			g.rates = append(g.rates, ep.engagementRate)
			g.rateSum += ep.engagementRate
		}
	}

	out := make([]domain.PlatformPerformance, 0, len(groups))
	for platform, g := range groups {
		out = append(out, domain.PlatformPerformance{
			Platform:             platform,
			Posts:                g.posts,
			PostsWithMetrics:     g.postsWithMetrics,
			Reach:                g.reach,
			Impressions:          g.impressions,
			Engagements:          g.engagements,
			AvgScore:             round2(safeAvg(g.scoreSum, g.posts)),
			MedianScore:          round2(medianFloat64(g.scores)),
			AvgEngagementRate:    round4(safeAvg(g.rateSum, len(g.rates))),
			MedianEngagementRate: round4(medianFloat64(g.rates)),
			AvgReach:             round2(safeAvg(g.reachSum, g.posts)),
			MedianReach:          round2(medianFloat64(g.reaches)),
		})
	}
	return out
}

func buildPlatformPerformance(posts []enrichedPost) []domain.PlatformPerformance {
	out := collectPlatformPerformance(posts)
	sort.Slice(out, func(i, j int) bool {
		if out[i].MedianScore != out[j].MedianScore {
			return out[i].MedianScore > out[j].MedianScore
		}
		if out[i].AvgScore != out[j].AvgScore {
			return out[i].AvgScore > out[j].AvgScore
		}
		if out[i].Posts != out[j].Posts {
			return out[i].Posts > out[j].Posts
		}
		return out[i].Platform < out[j].Platform
	})
	return out
}

func collectHashtagPerformance(posts []enrichedPost) []domain.HashtagPerformance {
	type accum struct {
		posts       int
		impressions int64
		reach       int64
		engagements int64
		scores      []float64
		rates       []float64
		scoreSum    float64
		rateSum     float64
	}
	groups := make(map[string]*accum)
	for _, ep := range posts {
		seen := make(map[string]struct{}, len(ep.row.Hashtags))
		for _, rawTag := range ep.row.Hashtags {
			tag := normalizeHashtag(rawTag)
			if tag == "" {
				continue
			}
			if _, exists := seen[tag]; exists {
				continue
			}
			seen[tag] = struct{}{}

			g, ok := groups[tag]
			if !ok {
				g = &accum{}
				groups[tag] = g
			}
			g.posts++
			g.impressions = satAdd(g.impressions, ep.row.Impressions)
			g.reach = satAdd(g.reach, ep.row.Reach)
			g.engagements = satAdd(g.engagements, ep.engagements)
			g.scores = append(g.scores, ep.score)
			g.scoreSum += ep.score
			if ep.denom > 0 {
				g.rates = append(g.rates, ep.engagementRate)
				g.rateSum += ep.engagementRate
			}
		}
	}

	out := make([]domain.HashtagPerformance, 0, len(groups))
	for tag, g := range groups {
		out = append(out, domain.HashtagPerformance{
			Tag:                  tag,
			Posts:                g.posts,
			Impressions:          g.impressions,
			Reach:                g.reach,
			AvgScore:             round2(safeAvg(g.scoreSum, g.posts)),
			MedianScore:          round2(medianFloat64(g.scores)),
			TotalEngagements:     g.engagements,
			AvgEngagementRate:    round4(safeAvg(g.rateSum, len(g.rates))),
			MedianEngagementRate: round4(medianFloat64(g.rates)),
		})
	}
	return out
}

func buildHashtagPerformance(posts []enrichedPost) []domain.HashtagPerformance {
	out := collectHashtagPerformance(posts)
	sort.Slice(out, func(i, j int) bool {
		if out[i].MedianScore != out[j].MedianScore {
			return out[i].MedianScore > out[j].MedianScore
		}
		if out[i].AvgScore != out[j].AvgScore {
			return out[i].AvgScore > out[j].AvgScore
		}
		if out[i].Posts != out[j].Posts {
			return out[i].Posts > out[j].Posts
		}
		return out[i].Tag < out[j].Tag
	})
	if len(out) > maxInsightsHashtags {
		out = out[:maxInsightsHashtags]
	}
	return out
}

func buildHeatmap(posts []enrichedPost, loc *time.Location) []domain.HeatmapSlot {
	type accum struct {
		posts    int
		scores   []float64
		scoreSum float64
		rateSum  float64
		rateN    int
		reachSum float64
	}
	slots := make(map[timeSlotKey]*accum)
	for _, ep := range posts {
		if ep.row.PublishedAt.IsZero() {
			continue
		}
		ts := ep.row.PublishedAt.In(loc)
		k := timeSlotKey{weekday: int(ts.Weekday()), hour: ts.Hour()}
		g, ok := slots[k]
		if !ok {
			g = &accum{}
			slots[k] = g
		}
		g.posts++
		g.scores = append(g.scores, ep.score)
		g.scoreSum += ep.score
		g.reachSum += float64(ep.row.Reach)
		if ep.denom > 0 {
			g.rateN++
			g.rateSum += ep.engagementRate
		}
	}

	out := make([]domain.HeatmapSlot, 0, len(slots))
	for k, g := range slots {
		out = append(out, domain.HeatmapSlot{
			Weekday:           k.weekday,
			Hour:              k.hour,
			Posts:             g.posts,
			AvgScore:          round2(safeAvg(g.scoreSum, g.posts)),
			MedianScore:       round2(medianFloat64(g.scores)),
			AvgEngagementRate: round4(safeAvg(g.rateSum, g.rateN)),
			AvgReach:          round2(safeAvg(g.reachSum, g.posts)),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Weekday != out[j].Weekday {
			return out[i].Weekday < out[j].Weekday
		}
		return out[i].Hour < out[j].Hour
	})
	return out
}

func isBetterSlot(a, b domain.HeatmapSlot) bool {
	if a.MedianScore != b.MedianScore {
		return a.MedianScore > b.MedianScore
	}
	if a.AvgScore != b.AvgScore {
		return a.AvgScore > b.AvgScore
	}
	if a.Posts != b.Posts {
		return a.Posts > b.Posts
	}
	if a.Weekday != b.Weekday {
		return a.Weekday < b.Weekday
	}
	return a.Hour < b.Hour
}

func medianFloat64(vals []float64) float64 {
	n := len(vals)
	if n == 0 {
		return 0
	}
	cp := make([]float64, n)
	copy(cp, vals)
	sort.Float64s(cp)
	mid := n / 2
	if n%2 == 1 {
		return cp[mid]
	}
	return (cp[mid-1] + cp[mid]) / 2.0
}
