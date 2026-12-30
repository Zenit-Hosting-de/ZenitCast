package analytics

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/brand"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

const (
	defaultInsightsWindowDays = 60
	minInsightsWindowDays     = 1
	maxInsightsWindowDays     = 365

	defaultInsightsTopLimit = 15
	minInsightsTopLimit     = 1
	maxInsightsTopLimit     = 100

	maxInsightsHashtags       = 20
	maxInsightsBestTimes      = 10
	maxInsightsSnippetRunes   = 140
	defaultInsightsFetchLimit = 5000

	defaultMediaKind = "text-only"
)

var germanWeekdays = [...]string{
	"Sonntag",
	"Montag",
	"Dienstag",
	"Mittwoch",
	"Donnerstag",
	"Freitag",
	"Samstag",
}

// PostMetricStore reads published post metrics for cross-platform insights.
type PostMetricStore interface {
	ListPublishedPostMetrics(ctx context.Context, since time.Time, platform string, limit int) ([]domain.PostMetricRow, error)
}

// InsightsService computes cross-platform Post Popularity Insights reports,
// period-over-period overviews, format/pillar breakdowns, deterministic
// recommendations, and CSV/JSON exports.
type InsightsService struct {
	store PostMetricStore
	now   func() time.Time

	mu             sync.RWMutex
	pillarProvider func() []brand.ContentPillar
}

// NewInsightsService constructs an InsightsService backed by st.
// If now is nil, time.Now is used.
func NewInsightsService(st PostMetricStore, now func() time.Time) *InsightsService {
	if now == nil {
		now = time.Now
	}
	return &InsightsService{
		store: st,
		now:   now,
	}
}

// SetPillarProvider configures a dynamic provider returning the active brand
// content pillars used for pillar classification and underrepresentation checks.
func (s *InsightsService) SetPillarProvider(fn func() []brand.ContentPillar) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.pillarProvider = fn
	s.mu.Unlock()
}

func (s *InsightsService) pillars() []brand.ContentPillar {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	fn := s.pillarProvider
	s.mu.RUnlock()
	if fn == nil {
		return nil
	}
	return fn()
}

func (s *InsightsService) currentTime() time.Time {
	if s != nil && s.now != nil {
		if t := s.now(); !t.IsZero() {
			return t.UTC()
		}
	}
	return time.Now().UTC()
}

// Report loads published post metrics for the requested window and platform
// and returns an aggregated PostInsightsReport.
func (s *InsightsService) Report(ctx context.Context, windowDays int, platform string, topLimit int) (domain.PostInsightsReport, error) {
	if s == nil || s.store == nil {
		return domain.PostInsightsReport{}, errors.New("analytics: post metric store is required")
	}

	windowDays = clampInsightsWindow(windowDays)
	topLimit = clampInsightsTopLimit(topLimit)
	platform = normalizePlatform(platform)

	now := time.Now().UTC()
	if s.now != nil {
		if t := s.now(); !t.IsZero() {
			now = t.UTC()
		}
	}
	since := now.AddDate(0, 0, -windowDays)

	rows, err := s.store.ListPublishedPostMetrics(ctx, since, platform, defaultInsightsFetchLimit)
	if err != nil {
		return domain.PostInsightsReport{}, err
	}

	return AnalyzePosts(rows, windowDays, platform, topLimit, now), nil
}

type scoredPost struct {
	row            domain.PostMetricRow
	platform       string
	mediaKind      string
	provider       string
	engagements    int64
	score          float64
	engagementRate float64
}

type groupAccum struct {
	posts       int
	ratePosts   int
	impressions int64
	engagements int64
	scoreSum    float64
	rateSum     float64
}

type timeSlotKey struct {
	weekday int
	hour    int
}

// AnalyzePosts is a pure deterministic aggregation turning published post metric
// rows into a cross-platform PostInsightsReport with German recommendations.
func AnalyzePosts(rows []domain.PostMetricRow, windowDays int, platform string, topLimit int, now time.Time) domain.PostInsightsReport {
	windowDays = clampInsightsWindow(windowDays)
	topLimit = clampInsightsTopLimit(topLimit)
	platform = normalizePlatform(platform)

	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}

	report := domain.PostInsightsReport{
		WindowDays:      windowDays,
		Platform:        platform,
		GeneratedAt:     now,
		TopPosts:        []domain.TopPost{},
		ByPlatform:      []domain.PlatformPerformance{},
		ByMediaKind:     []domain.MediaKindPerformance{},
		ByProvider:      []domain.ProviderPerformance{},
		TopHashtags:     []domain.HashtagPerformance{},
		BestTimes:       []domain.BestTimeSlot{},
		DailyTrend:      []domain.DailyTrendPoint{},
		Recommendations: []string{},
	}

	if len(rows) == 0 {
		report.Recommendations = buildRecommendations(report)
		return report
	}

	scored := make([]scoredPost, 0, len(rows))
	platformGroups := make(map[string]*groupAccum)
	mediaGroups := make(map[string]*groupAccum)
	providerGroups := make(map[string]*groupAccum)
	hashtagGroups := make(map[string]*groupAccum)
	timeGroups := make(map[timeSlotKey]*groupAccum)
	dailyGroups := make(map[string]*groupAccum)

	var totalScore float64

	for _, row := range rows {
		row = sanitizePostMetrics(row)
		eng := postEngagements(row)
		score := postScore(row)
		denom := postEngagementDenominator(row)
		rate := postEngagementRateForRow(eng, row.Reach, row.Impressions)
		plat := normalizePlatform(row.Platform)
		mediaKind := normalizeMediaKind(row.MediaKind)
		provider := strings.TrimSpace(row.Provider)

		report.TotalPosts++
		report.TotalImpressions = satAdd(report.TotalImpressions, row.Impressions)
		report.TotalEngagements = satAdd(report.TotalEngagements, eng)
		totalScore += score

		scored = append(scored, scoredPost{
			row:            row,
			platform:       plat,
			mediaKind:      mediaKind,
			provider:       provider,
			engagements:    eng,
			score:          score,
			engagementRate: rate,
		})

		addGroup(platformGroups, plat, row.Impressions, denom, eng, score, rate)
		addGroup(mediaGroups, mediaKind, row.Impressions, denom, eng, score, rate)

		if provider != "" {
			addGroup(providerGroups, provider, row.Impressions, denom, eng, score, rate)
		}

		// Deduplicate normalized hashtags per post so repeated tags don't inflate counts.
		seenTags := make(map[string]struct{}, len(row.Hashtags))
		for _, rawTag := range row.Hashtags {
			tag := normalizeHashtag(rawTag)
			if tag == "" {
				continue
			}
			if _, exists := seenTags[tag]; exists {
				continue
			}
			seenTags[tag] = struct{}{}
			addGroup(hashtagGroups, tag, row.Impressions, denom, eng, score, rate)
		}

		if !row.PublishedAt.IsZero() {
			ts := row.PublishedAt.UTC()
			slot := timeSlotKey{weekday: int(ts.Weekday()), hour: ts.Hour()}
			addGroup(timeGroups, slot, row.Impressions, denom, eng, score, rate)

			dayKey := ts.Format("2006-01-02")
			addGroup(dailyGroups, dayKey, row.Impressions, denom, eng, score, rate)
		}
	}

	report.AvgScore = round2(safeAvg(totalScore, report.TotalPosts))

	// TopPosts: Score desc, PublishedAt desc, PublicationID asc.
	sort.Slice(scored, func(i, j int) bool {
		if scored[i].score != scored[j].score {
			return scored[i].score > scored[j].score
		}
		if !scored[i].row.PublishedAt.Equal(scored[j].row.PublishedAt) {
			return scored[i].row.PublishedAt.After(scored[j].row.PublishedAt)
		}
		return scored[i].row.PublicationID.String() < scored[j].row.PublicationID.String()
	})
	if topLimit < len(scored) {
		scored = scored[:topLimit]
	}
	report.TopPosts = make([]domain.TopPost, 0, len(scored))
	for _, sp := range scored {
		tags := cleanHashtagSlice(sp.row.Hashtags)
		format, formatLabel := resolveRowFormat(sp.row)
		pillarID, pillarName := ClassifyPillar(sp.row, nil)
		report.TopPosts = append(report.TopPosts, domain.TopPost{
			PublicationID:  sp.row.PublicationID,
			DraftID:        sp.row.DraftID,
			Platform:       sp.platform,
			ExternalURL:    sp.row.ExternalURL,
			PublishedAt:    sp.row.PublishedAt,
			TextSnippet:    truncateSnippet(sp.row.Text, maxInsightsSnippetRunes),
			MediaKind:      sp.mediaKind,
			Provider:       sp.provider,
			Model:          sp.row.Model,
			Hashtags:       tags,
			Impressions:    sp.row.Impressions,
			Reach:          sp.row.Reach,
			Likes:          sp.row.Likes,
			Shares:         sp.row.Shares,
			Comments:       sp.row.Comments,
			Clicks:         sp.row.Clicks,
			Saves:          sp.row.Saves,
			Format:         format,
			FormatLabel:    formatLabel,
			PillarID:       pillarID,
			PillarName:     pillarName,
			Score:          sp.score,
			EngagementRate: sp.engagementRate,
		})
	}

	// ByPlatform: AvgScore desc, Posts desc, Platform asc.
	report.ByPlatform = make([]domain.PlatformPerformance, 0, len(platformGroups))
	for k, g := range platformGroups {
		report.ByPlatform = append(report.ByPlatform, domain.PlatformPerformance{
			Platform:          k,
			Posts:             g.posts,
			Impressions:       g.impressions,
			Engagements:       g.engagements,
			AvgScore:          round2(safeAvg(g.scoreSum, g.posts)),
			AvgEngagementRate: round4(safeAvg(g.rateSum, g.ratePosts)),
		})
	}
	sort.Slice(report.ByPlatform, func(i, j int) bool {
		if report.ByPlatform[i].AvgScore != report.ByPlatform[j].AvgScore {
			return report.ByPlatform[i].AvgScore > report.ByPlatform[j].AvgScore
		}
		if report.ByPlatform[i].Posts != report.ByPlatform[j].Posts {
			return report.ByPlatform[i].Posts > report.ByPlatform[j].Posts
		}
		return report.ByPlatform[i].Platform < report.ByPlatform[j].Platform
	})

	// ByMediaKind: AvgScore desc, Posts desc, MediaKind asc.
	report.ByMediaKind = make([]domain.MediaKindPerformance, 0, len(mediaGroups))
	for k, g := range mediaGroups {
		report.ByMediaKind = append(report.ByMediaKind, domain.MediaKindPerformance{
			MediaKind:         k,
			Posts:             g.posts,
			Impressions:       g.impressions,
			Engagements:       g.engagements,
			AvgScore:          round2(safeAvg(g.scoreSum, g.posts)),
			AvgEngagementRate: round4(safeAvg(g.rateSum, g.ratePosts)),
		})
	}
	sort.Slice(report.ByMediaKind, func(i, j int) bool {
		if report.ByMediaKind[i].AvgScore != report.ByMediaKind[j].AvgScore {
			return report.ByMediaKind[i].AvgScore > report.ByMediaKind[j].AvgScore
		}
		if report.ByMediaKind[i].Posts != report.ByMediaKind[j].Posts {
			return report.ByMediaKind[i].Posts > report.ByMediaKind[j].Posts
		}
		return report.ByMediaKind[i].MediaKind < report.ByMediaKind[j].MediaKind
	})

	// ByProvider: AvgScore desc, Posts desc, Provider asc.
	report.ByProvider = make([]domain.ProviderPerformance, 0, len(providerGroups))
	for k, g := range providerGroups {
		report.ByProvider = append(report.ByProvider, domain.ProviderPerformance{
			Provider:    k,
			Posts:       g.posts,
			Impressions: g.impressions,
			Engagements: g.engagements,
			AvgScore:    round2(safeAvg(g.scoreSum, g.posts)),
		})
	}
	sort.Slice(report.ByProvider, func(i, j int) bool {
		if report.ByProvider[i].AvgScore != report.ByProvider[j].AvgScore {
			return report.ByProvider[i].AvgScore > report.ByProvider[j].AvgScore
		}
		if report.ByProvider[i].Posts != report.ByProvider[j].Posts {
			return report.ByProvider[i].Posts > report.ByProvider[j].Posts
		}
		return report.ByProvider[i].Provider < report.ByProvider[j].Provider
	})

	// TopHashtags: AvgScore desc, Posts desc, Tag asc (top 20).
	report.TopHashtags = make([]domain.HashtagPerformance, 0, len(hashtagGroups))
	for k, g := range hashtagGroups {
		report.TopHashtags = append(report.TopHashtags, domain.HashtagPerformance{
			Tag:              k,
			Posts:            g.posts,
			AvgScore:         round2(safeAvg(g.scoreSum, g.posts)),
			TotalEngagements: g.engagements,
		})
	}
	sort.Slice(report.TopHashtags, func(i, j int) bool {
		if report.TopHashtags[i].AvgScore != report.TopHashtags[j].AvgScore {
			return report.TopHashtags[i].AvgScore > report.TopHashtags[j].AvgScore
		}
		if report.TopHashtags[i].Posts != report.TopHashtags[j].Posts {
			return report.TopHashtags[i].Posts > report.TopHashtags[j].Posts
		}
		return report.TopHashtags[i].Tag < report.TopHashtags[j].Tag
	})
	if len(report.TopHashtags) > maxInsightsHashtags {
		report.TopHashtags = report.TopHashtags[:maxInsightsHashtags]
	}

	// BestTimes: AvgScore desc, Posts desc, Weekday asc, Hour asc (top 10).
	report.BestTimes = make([]domain.BestTimeSlot, 0, len(timeGroups))
	for k, g := range timeGroups {
		report.BestTimes = append(report.BestTimes, domain.BestTimeSlot{
			Weekday:  k.weekday,
			Hour:     k.hour,
			Posts:    g.posts,
			AvgScore: round2(safeAvg(g.scoreSum, g.posts)),
		})
	}
	sort.Slice(report.BestTimes, func(i, j int) bool {
		if report.BestTimes[i].AvgScore != report.BestTimes[j].AvgScore {
			return report.BestTimes[i].AvgScore > report.BestTimes[j].AvgScore
		}
		if report.BestTimes[i].Posts != report.BestTimes[j].Posts {
			return report.BestTimes[i].Posts > report.BestTimes[j].Posts
		}
		if report.BestTimes[i].Weekday != report.BestTimes[j].Weekday {
			return report.BestTimes[i].Weekday < report.BestTimes[j].Weekday
		}
		return report.BestTimes[i].Hour < report.BestTimes[j].Hour
	})
	if len(report.BestTimes) > maxInsightsBestTimes {
		report.BestTimes = report.BestTimes[:maxInsightsBestTimes]
	}

	// DailyTrend: chronological YYYY-MM-DD ascending.
	report.DailyTrend = make([]domain.DailyTrendPoint, 0, len(dailyGroups))
	for k, g := range dailyGroups {
		report.DailyTrend = append(report.DailyTrend, domain.DailyTrendPoint{
			Date:        k,
			Posts:       g.posts,
			Impressions: g.impressions,
			Engagements: g.engagements,
			AvgScore:    round2(safeAvg(g.scoreSum, g.posts)),
		})
	}
	sort.Slice(report.DailyTrend, func(i, j int) bool {
		return report.DailyTrend[i].Date < report.DailyTrend[j].Date
	})

	report.Recommendations = buildRecommendations(report)
	return report
}

func buildRecommendations(report domain.PostInsightsReport) []string {
	recs := make([]string, 0, 4)
	if report.TotalPosts < 3 {
		switch report.TotalPosts {
		case 0:
			recs = append(recs, "Noch keine veröffentlichten Beiträge im ausgewählten Zeitraum. Sobald mindestens 3 Beiträge mit Metriken vorliegen, werden datenbasierte Empfehlungen erstellt.")
		case 1:
			recs = append(recs, "Bisher liegt nur 1 Beitrag mit Metriken vor (empfohlen: mindestens 3). Veröffentliche weitere Beiträge, um belastbare Empfehlungen zu erhalten.")
		default:
			recs = append(recs, fmt.Sprintf("Bisher liegen nur %d Beiträge mit Metriken vor (empfohlen: mindestens 3). Veröffentliche weitere Beiträge, um belastbare Empfehlungen zu erhalten.", report.TotalPosts))
		}
		return recs
	}

	if len(report.ByMediaKind) > 0 {
		best := report.ByMediaKind[0]
		label := mediaKindGermanLabel(best.MediaKind)
		var textOnly *domain.MediaKindPerformance
		for i := range report.ByMediaKind {
			if report.ByMediaKind[i].MediaKind == defaultMediaKind {
				textOnly = &report.ByMediaKind[i]
				break
			}
		}
		if best.MediaKind != defaultMediaKind && textOnly != nil && textOnly.AvgScore > 0 {
			uplift := ((best.AvgScore - textOnly.AvgScore) / textOnly.AvgScore) * 100
			if math.Round(uplift) > 0 {
				recs = append(recs, fmt.Sprintf(
					"Beiträge mit %s erzielen im Schnitt den höchsten Beliebtheits-Score (%.2f) – %.0f %% höher als reine Textbeiträge (%.2f).",
					label, best.AvgScore, uplift, textOnly.AvgScore,
				))
			} else {
				recs = append(recs, fmt.Sprintf(
					"Beiträge mit %s erzielen im Schnitt den höchsten Beliebtheits-Score (%.2f, %d Beiträge).",
					label, best.AvgScore, best.Posts,
				))
			}
		} else {
			recs = append(recs, fmt.Sprintf(
				"Beiträge mit %s erzielen im Schnitt den höchsten Beliebtheits-Score (%.2f, %d Beiträge).",
				label, best.AvgScore, best.Posts,
			))
		}
	}

	if len(report.ByPlatform) > 0 {
		best := report.ByPlatform[0]
		single := len(report.ByPlatform) == 1
		suffix := ""
		if single {
			suffix = " Weitere Plattformen ermöglichen einen direkten Kanalvergleich."
		}
		switch {
		case best.Impressions > 0 && !single:
			recs = append(recs, fmt.Sprintf(
				"Stärkste Plattform ist %s mit Ø Beliebtheits-Score %.2f (%d Beiträge, Ø Engagement-Rate %.2f %%).",
				best.Platform, best.AvgScore, best.Posts, best.AvgEngagementRate*100,
			))
		case best.Impressions > 0 && single:
			recs = append(recs, fmt.Sprintf(
				"Auf %s liegt der Ø Beliebtheits-Score bei %.2f (%d Beiträge, Ø Engagement-Rate %.2f %%).%s",
				best.Platform, best.AvgScore, best.Posts, best.AvgEngagementRate*100, suffix,
			))
		case best.Platform == domain.PlatformDiscord && !single:
			recs = append(recs, fmt.Sprintf(
				"Stärkste Plattform ist %s mit Ø Beliebtheits-Score %.2f (%d Beiträge, %d Reaktionen & Thread-Antworten).",
				best.Platform, best.AvgScore, best.Posts, best.Engagements,
			))
		case best.Platform == domain.PlatformDiscord && single:
			recs = append(recs, fmt.Sprintf(
				"Auf %s liegt der Ø Beliebtheits-Score bei %.2f (%d Beiträge, %d Reaktionen & Thread-Antworten).%s",
				best.Platform, best.AvgScore, best.Posts, best.Engagements, suffix,
			))
		case !single:
			recs = append(recs, fmt.Sprintf(
				"Stärkste Plattform ist %s mit Ø Beliebtheits-Score %.2f (%d Beiträge, %d Interaktionen; keine Impressions-Daten verfügbar).",
				best.Platform, best.AvgScore, best.Posts, best.Engagements,
			))
		default:
			recs = append(recs, fmt.Sprintf(
				"Auf %s liegt der Ø Beliebtheits-Score bei %.2f (%d Beiträge, %d Interaktionen; keine Impressions-Daten verfügbar).%s",
				best.Platform, best.AvgScore, best.Posts, best.Engagements, suffix,
			))
		}
	}

	if len(report.BestTimes) > 0 {
		slot := report.BestTimes[0]
		if slot.Weekday >= 0 && slot.Weekday < len(germanWeekdays) && slot.Hour >= 0 && slot.Hour <= 23 {
			recs = append(recs, fmt.Sprintf(
				"Bester Veröffentlichungszeitpunkt: %s um %02d:00 Uhr (Ø Score %.2f, %d Beiträge).",
				germanWeekdays[slot.Weekday], slot.Hour, slot.AvgScore, slot.Posts,
			))
		}
	}

	if len(report.TopHashtags) > 0 {
		if len(report.TopHashtags) == 1 {
			top := report.TopHashtags[0]
			recs = append(recs, fmt.Sprintf(
				"Top-Hashtag: #%s (Ø Score %.2f, %d Beiträge).",
				top.Tag, top.AvgScore, top.Posts,
			))
		} else {
			limit := 3
			if len(report.TopHashtags) < limit {
				limit = len(report.TopHashtags)
			}
			formatted := make([]string, 0, limit)
			for i := 0; i < limit; i++ {
				formatted = append(formatted, "#"+report.TopHashtags[i].Tag)
			}
			top := report.TopHashtags[0]
			recs = append(recs, fmt.Sprintf(
				"Top-Hashtags: %s (führend: #%s mit Ø Score %.2f).",
				strings.Join(formatted, ", "), top.Tag, top.AvgScore,
			))
		}
	}

	return recs
}

func addGroup[K comparable](groups map[K]*groupAccum, key K, impressions, denom, engagements int64, score, rate float64) {
	g, ok := groups[key]
	if !ok {
		g = &groupAccum{}
		groups[key] = g
	}
	g.posts++
	if denom > 0 {
		g.ratePosts++
		g.rateSum += rate
	}
	g.impressions = satAdd(g.impressions, impressions)
	g.engagements = satAdd(g.engagements, engagements)
	g.scoreSum += score
}

func sanitizePostMetrics(row domain.PostMetricRow) domain.PostMetricRow {
	row.Impressions = nonNegative(row.Impressions)
	row.Reach = nonNegative(row.Reach)
	row.Likes = nonNegative(row.Likes)
	row.Shares = nonNegative(row.Shares)
	row.Comments = nonNegative(row.Comments)
	row.Clicks = nonNegative(row.Clicks)
	row.Saves = nonNegative(row.Saves)
	return row
}

func nonNegative(v int64) int64 {
	if v < 0 {
		return 0
	}
	return v
}

func safeAvg(sum float64, count int) float64 {
	if count <= 0 || math.IsNaN(sum) || math.IsInf(sum, 0) {
		return 0
	}
	return sum / float64(count)
}

func clampInsightsWindow(days int) int {
	if days <= 0 {
		return defaultInsightsWindowDays
	}
	if days < minInsightsWindowDays {
		return minInsightsWindowDays
	}
	if days > maxInsightsWindowDays {
		return maxInsightsWindowDays
	}
	return days
}

func clampInsightsTopLimit(limit int) int {
	if limit <= 0 {
		return defaultInsightsTopLimit
	}
	if limit < minInsightsTopLimit {
		return minInsightsTopLimit
	}
	if limit > maxInsightsTopLimit {
		return maxInsightsTopLimit
	}
	return limit
}

func postEngagements(row domain.PostMetricRow) int64 {
	return satAdd(satAdd(satAdd(satAdd(row.Likes, row.Comments), row.Shares), row.Saves), row.Clicks)
}

func satAdd(a, b int64) int64 {
	if b > 0 && a > math.MaxInt64-b {
		return math.MaxInt64
	}
	if b < 0 && a < math.MinInt64-b {
		return math.MinInt64
	}
	return a + b
}

func postScore(row domain.PostMetricRow) float64 {
	raw := float64(row.Likes)*1.0 +
		float64(row.Comments)*3.0 +
		float64(row.Shares)*4.0 +
		float64(row.Saves)*3.0 +
		float64(row.Clicks)*2.0 +
		float64(row.Impressions)*0.01
	return round2(raw)
}

func postEngagementDenominator(row domain.PostMetricRow) int64 {
	if row.Reach > 0 {
		return row.Reach
	}
	if row.Impressions > 0 {
		return row.Impressions
	}
	return 0
}

func postEngagementRateForRow(engagements, reach, impressions int64) float64 {
	denom := reach
	if denom <= 0 {
		denom = impressions
	}
	if denom <= 0 || engagements <= 0 {
		return 0
	}
	return round4(float64(engagements) / float64(denom))
}

func postEngagementRate(engagements, impressions int64) float64 {
	return postEngagementRateForRow(engagements, 0, impressions)
}

func normalizePlatform(platform string) string {
	return strings.TrimSpace(strings.ToLower(platform))
}

func normalizeMediaKind(kind string) string {
	k := strings.TrimSpace(strings.ToLower(kind))
	if k == "" {
		return defaultMediaKind
	}
	return k
}

func normalizeHashtag(tag string) string {
	t := strings.TrimSpace(strings.ToLower(tag))
	t = strings.TrimLeft(t, "#")
	return strings.TrimSpace(t)
}

func cleanHashtagSlice(tags []string) []string {
	if len(tags) == 0 {
		return []string{}
	}
	out := make([]string, 0, len(tags))
	seen := make(map[string]struct{}, len(tags))
	for _, raw := range tags {
		tag := normalizeHashtag(raw)
		if tag == "" {
			continue
		}
		if _, exists := seen[tag]; exists {
			continue
		}
		seen[tag] = struct{}{}
		out = append(out, tag)
	}
	return out
}

func truncateSnippet(text string, maxRunes int) string {
	cleaned := strings.Join(strings.Fields(text), " ")
	if maxRunes <= 0 || cleaned == "" {
		return cleaned
	}
	if utf8.RuneCountInString(cleaned) <= maxRunes {
		return cleaned
	}
	runes := []rune(cleaned)
	return strings.TrimSpace(string(runes[:maxRunes])) + "…"
}

func mediaKindGermanLabel(kind string) string {
	switch kind {
	case "video":
		return "Video"
	case "image":
		return "Bild"
	case "audio":
		return "Audio"
	case "mux":
		return "Video + Audio (Mux)"
	case defaultMediaKind:
		return "reinem Text"
	default:
		return kind
	}
}

func round2(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	r := math.Round(v*100) / 100
	if r == 0 {
		return 0
	}
	return r
}

func round4(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	r := math.Round(v*10000) / 10000
	if r == 0 {
		return 0
	}
	return r
}
