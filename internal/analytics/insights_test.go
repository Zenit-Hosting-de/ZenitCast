package analytics

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

type fakePostMetricStore struct {
	gotSince    time.Time
	gotPlatform string
	gotLimit    int
	rows        []domain.PostMetricRow
	err         error
}

func (f *fakePostMetricStore) ListPublishedPostMetrics(_ context.Context, since time.Time, platform string, limit int) ([]domain.PostMetricRow, error) {
	f.gotSince = since
	f.gotPlatform = platform
	f.gotLimit = limit
	if f.err != nil {
		return nil, f.err
	}
	return f.rows, nil
}

func TestAnalyzePosts_EmptyReturnsNonNilSlicesAndLowDataRecommendation(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	report := AnalyzePosts(nil, 0, "  Mastodon ", 0, now)

	if report.WindowDays != 60 {
		t.Fatalf("WindowDays = %d, want 60", report.WindowDays)
	}
	if report.Platform != "mastodon" {
		t.Fatalf("Platform = %q, want %q", report.Platform, "mastodon")
	}
	if !report.GeneratedAt.Equal(now) {
		t.Fatalf("GeneratedAt = %v, want %v", report.GeneratedAt, now)
	}
	if report.TotalPosts != 0 || report.TotalImpressions != 0 || report.TotalEngagements != 0 || report.AvgScore != 0 {
		t.Fatalf("unexpected totals: %+v", report)
	}
	if report.TopPosts == nil || report.ByPlatform == nil || report.ByMediaKind == nil ||
		report.ByProvider == nil || report.TopHashtags == nil || report.BestTimes == nil ||
		report.DailyTrend == nil || report.Recommendations == nil {
		t.Fatalf("expected all report slices to be non-nil: %+v", report)
	}

	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	if strings.Contains(string(raw), ":null") {
		t.Fatalf("expected no null JSON slices, got: %s", string(raw))
	}

	if len(report.Recommendations) != 1 || !strings.Contains(report.Recommendations[0], "mindestens 3") {
		t.Fatalf("unexpected recommendations: %v", report.Recommendations)
	}
}

func TestAnalyzePosts_FormulasRankingAndSnippetTruncation(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	idLow := uuid.MustParse("00000000-0000-0000-0000-000000000001")
	idTieA := uuid.MustParse("00000000-0000-0000-0000-000000000002")
	idTieB := uuid.MustParse("00000000-0000-0000-0000-000000000003")

	// 155 runes containing multi-byte German umlauts and emoji.
	longText := strings.Repeat("Größe🚀 ", 25)

	rows := []domain.PostMetricRow{
		{
			PublicationID: idLow,
			DraftID:       uuid.New(),
			Platform:      "bluesky",
			PublishedAt:   time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC),
			Text:          "Short post",
			MediaKind:     "",
			Impressions:   0,
			Likes:         5,
			Comments:      2,
			Shares:        1,
			Clicks:        3,
		},
		{
			PublicationID: idTieB,
			DraftID:       uuid.New(),
			Platform:      "mastodon",
			PublishedAt:   time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC),
			Text:          longText,
			MediaKind:     "video",
			Provider:      "openart",
			Impressions:   1000,
			Likes:         10,
			Comments:      2,
			Shares:        3,
			Clicks:        4,
		},
		{
			PublicationID: idTieA,
			DraftID:       uuid.New(),
			Platform:      "mastodon",
			PublishedAt:   time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC),
			Text:          "Tie breaker winner",
			MediaKind:     "video",
			Provider:      "openart",
			Impressions:   1000,
			Likes:         10,
			Comments:      2,
			Shares:        3,
			Clicks:        4,
		},
	}

	report := AnalyzePosts(rows, 30, "", 2, now)
	if report.TotalPosts != 3 {
		t.Fatalf("TotalPosts = %d, want 3", report.TotalPosts)
	}
	if len(report.TopPosts) != 2 {
		t.Fatalf("len(TopPosts) = %d, want 2 (topLimit)", len(report.TopPosts))
	}

	// Score for tie posts: 10*1 + 2*3 + 3*4 + 4*2 + 1000*0.01 = 10 + 6 + 12 + 8 + 10 = 46.00
	// Engagements: 10 + 2 + 3 + 4 = 19, Rate: 19/1000 = 0.019
	if report.TopPosts[0].PublicationID != idTieA {
		t.Fatalf("expected PublicationID %s first on tie, got %s", idTieA, report.TopPosts[0].PublicationID)
	}
	if report.TopPosts[0].Score != 46 {
		t.Fatalf("Score = %v, want 46", report.TopPosts[0].Score)
	}
	if report.TopPosts[0].EngagementRate != 0.019 {
		t.Fatalf("EngagementRate = %v, want 0.019", report.TopPosts[0].EngagementRate)
	}

	// Verify rune-safe snippet truncation on second top post (idTieB).
	snippet := report.TopPosts[1].TextSnippet
	if !strings.HasSuffix(snippet, "…") {
		t.Fatalf("expected truncated snippet to end with ellipsis, got %q", snippet)
	}
	if !utf8.ValidString(snippet) {
		t.Fatalf("snippet is not valid UTF-8: %q", snippet)
	}
	if got := utf8.RuneCountInString(strings.TrimSuffix(snippet, "…")); got > 140 {
		t.Fatalf("snippet body length = %d runes, want <= 140", got)
	}

	// Verify zero-impressions post produces EngagementRate == 0 via full report.
	full := AnalyzePosts(rows, 30, "", 10, now)
	last := full.TopPosts[2]
	// Score for low post: 5*1 + 2*3 + 1*4 + 3*2 + 0*0.01 = 5 + 6 + 4 + 6 = 21
	if last.Score != 21 {
		t.Fatalf("low post Score = %v, want 21", last.Score)
	}
	if last.EngagementRate != 0 {
		t.Fatalf("low post EngagementRate = %v, want 0", last.EngagementRate)
	}
	if last.MediaKind != "text-only" {
		t.Fatalf("empty MediaKind normalized to %q, want %q", last.MediaKind, "text-only")
	}
	if last.Hashtags == nil {
		t.Fatalf("expected non-nil Hashtags on TopPost")
	}
}

func TestAnalyzePosts_AggregationsAndRecommendations(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	berlin := time.FixedZone("CET", 3600)

	rows := []domain.PostMetricRow{
		{
			PublicationID: uuid.New(),
			Platform:      "mastodon",
			PublishedAt:   time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC), // Wednesday 10:00 UTC
			MediaKind:     "video",
			Provider:      "openart",
			Hashtags:      []string{"#AI", "ai", "  #GoLang "},
			Impressions:   1000,
			Likes:         20,
			Comments:      5,
			Shares:        5,
			Clicks:        5,
			// Eng = 35, Score = 20 + 15 + 20 + 10 + 10 = 75
		},
		{
			PublicationID: uuid.New(),
			Platform:      "mastodon",
			PublishedAt:   time.Date(2026, 12, 16, 11, 0, 0, 0, berlin), // Wednesday 11:00 local
			MediaKind:     "video",
			Provider:      "gemini",
			Hashtags:      []string{"ai", "video"},
			Impressions:   500,
			Likes:         10,
			Comments:      2,
			Shares:        2,
			Clicks:        1,
			// Eng = 15, Score = 10 + 6 + 8 + 2 + 5 = 31
		},
		{
			PublicationID: uuid.New(),
			Platform:      "bluesky",
			PublishedAt:   time.Date(2026, 12, 15, 18, 0, 0, 0, time.UTC), // Tuesday 18:00 UTC
			MediaKind:     "",
			Provider:      "",
			Hashtags:      []string{"news"},
			Impressions:   500,
			Likes:         5,
			Comments:      1,
			Shares:        1,
			Clicks:        2,
			// Eng = 9, Score = 5 + 3 + 4 + 4 + 5 = 21
		},
		{
			PublicationID: uuid.New(),
			Platform:      "linkedin",
			PublishedAt:   time.Date(2026, 12, 17, 8, 0, 0, 0, time.UTC), // Thursday 08:00 UTC
			MediaKind:     "image",
			Provider:      "openai",
			Hashtags:      []string{"#news", "Cloud"},
			Impressions:   1000,
			Likes:         10,
			Comments:      2,
			Shares:        1,
			Clicks:        0,
			// Eng = 13, Score = 10 + 6 + 4 + 0 + 10 = 30
		},
	}

	report := AnalyzePosts(rows, 60, "", 15, now)

	// Overall totals: eng = 35+15+9+13 = 72, imp = 3000, scoreSum = 75+31+21+30 = 157, avg = 39.25
	if report.TotalEngagements != 72 {
		t.Fatalf("TotalEngagements = %d, want 72", report.TotalEngagements)
	}
	if report.TotalImpressions != 3000 {
		t.Fatalf("TotalImpressions = %d, want 3000", report.TotalImpressions)
	}
	if report.AvgScore != 39.25 {
		t.Fatalf("AvgScore = %v, want 39.25", report.AvgScore)
	}

	// ByPlatform: mastodon (avg 53) > linkedin (30) > bluesky (21)
	if len(report.ByPlatform) != 3 {
		t.Fatalf("len(ByPlatform) = %d, want 3", len(report.ByPlatform))
	}
	if report.ByPlatform[0].Platform != "mastodon" || report.ByPlatform[0].AvgScore != 53 {
		t.Fatalf("unexpected best platform: %+v", report.ByPlatform[0])
	}

	// ByMediaKind: video (avg 53) > image (30) > text-only (21)
	if len(report.ByMediaKind) != 3 {
		t.Fatalf("len(ByMediaKind) = %d, want 3", len(report.ByMediaKind))
	}
	if report.ByMediaKind[0].MediaKind != "video" || report.ByMediaKind[0].AvgScore != 53 {
		t.Fatalf("unexpected best media kind: %+v", report.ByMediaKind[0])
	}
	if report.ByMediaKind[2].MediaKind != "text-only" || report.ByMediaKind[2].AvgScore != 21 {
		t.Fatalf("unexpected text-only media kind: %+v", report.ByMediaKind[2])
	}

	// ByProvider: empty provider skipped! openart (75) > gemini (31) > openai (30)
	if len(report.ByProvider) != 3 {
		t.Fatalf("len(ByProvider) = %d, want 3 (empty provider skipped)", len(report.ByProvider))
	}
	if report.ByProvider[0].Provider != "openart" || report.ByProvider[0].AvgScore != 75 {
		t.Fatalf("unexpected best provider: %+v", report.ByProvider[0])
	}

	// TopHashtags: deduplicated per post (#AI + ai counted once on post 1 -> ai has 2 posts, avg 53).
	var aiTag domain.HashtagPerformance
	foundAI := false
	for _, ht := range report.TopHashtags {
		if ht.Tag == "ai" {
			aiTag = ht
			foundAI = true
			break
		}
	}
	if !foundAI || aiTag.Posts != 2 || aiTag.AvgScore != 53 || aiTag.TotalEngagements != 50 {
		t.Fatalf("unexpected #ai hashtag stats: found=%v %+v", foundAI, aiTag)
	}

	// BestTimes: Wednesday 10:00 UTC (11:00 Europe/Berlin CET) merges the UTC and CET (+01:00) rows (avg score 53, 2 posts).
	if len(report.BestTimes) != 3 {
		t.Fatalf("len(BestTimes) = %d, want 3", len(report.BestTimes))
	}
	if report.BestTimes[0].Weekday != int(time.Wednesday) || report.BestTimes[0].Hour != 11 || report.BestTimes[0].Posts != 2 {
		t.Fatalf("unexpected BestTimes[0]: %+v", report.BestTimes[0])
	}

	// DailyTrend: chronological 2026-12-15, 2026-12-16, 2026-12-17.
	if len(report.DailyTrend) != 3 {
		t.Fatalf("len(DailyTrend) = %d, want 3", len(report.DailyTrend))
	}
	if report.DailyTrend[0].Date != "2026-12-15" || report.DailyTrend[1].Date != "2026-12-16" || report.DailyTrend[2].Date != "2026-12-17" {
		t.Fatalf("DailyTrend not chronological: %+v", report.DailyTrend)
	}
	if report.DailyTrend[1].Posts != 2 || report.DailyTrend[1].AvgScore != 53 {
		t.Fatalf("unexpected DailyTrend[1]: %+v", report.DailyTrend[1])
	}

	// Recommendations: uplift = (53 - 21) / 21 * 100 = 152%
	joined := strings.Join(report.Recommendations, "\n")
	if !strings.Contains(joined, "Video") || !strings.Contains(joined, "152 %") {
		t.Fatalf("expected Video uplift recommendation (152 %%), got:\n%s", joined)
	}
	if !strings.Contains(joined, "mastodon") {
		t.Fatalf("expected platform recommendation mentioning mastodon, got:\n%s", joined)
	}
	if !strings.Contains(joined, "Mittwoch um 11:00 Uhr") {
		t.Fatalf("expected German weekday/hour slot recommendation, got:\n%s", joined)
	}
	if !strings.Contains(joined, "Top-Hashtags:") {
		t.Fatalf("expected hashtag recommendation, got:\n%s", joined)
	}
}

func TestAnalyzePosts_CapsHashtagsAndBestTimesAndLowDataTwoPosts(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)

	// Two posts -> low data recommendation.
	two := []domain.PostMetricRow{
		{PublicationID: uuid.New(), Platform: "mastodon", PublishedAt: now.Add(-24 * time.Hour), Likes: 5},
		{PublicationID: uuid.New(), Platform: "bluesky", PublishedAt: now.Add(-48 * time.Hour), Likes: 3},
	}
	lowReport := AnalyzePosts(two, 60, "", 15, now)
	if len(lowReport.Recommendations) != 1 || !strings.Contains(lowReport.Recommendations[0], "nur 2 Beiträge") {
		t.Fatalf("unexpected low-data recommendation for 2 posts: %v", lowReport.Recommendations)
	}

	// 25 unique hashtags across 12 distinct time slots -> caps at 20 hashtags and 10 time slots.
	rows := make([]domain.PostMetricRow, 0, 12)
	for i := 0; i < 12; i++ {
		rows = append(rows, domain.PostMetricRow{
			PublicationID: uuid.New(),
			Platform:      "mastodon",
			PublishedAt:   time.Date(2026, 12, 1+i%7, i, 0, 0, 0, time.UTC),
			Hashtags: []string{
				fmt.Sprintf("tag%02d", i*2),
				fmt.Sprintf("tag%02d", i*2+1),
				"extra",
			},
			Likes: int64(10 + i),
		})
	}
	capped := AnalyzePosts(rows, 999, "", 500, now)
	if capped.WindowDays != 365 {
		t.Fatalf("WindowDays = %d, want clamped 365", capped.WindowDays)
	}
	if len(capped.TopHashtags) != 20 {
		t.Fatalf("len(TopHashtags) = %d, want 20", len(capped.TopHashtags))
	}
	if len(capped.BestTimes) != 10 {
		t.Fatalf("len(BestTimes) = %d, want 10", len(capped.BestTimes))
	}
}

func TestInsightsService_ReportClampingAndStoreForwarding(t *testing.T) {
	fixedNow := time.Date(2026, 12, 18, 15, 30, 0, 0, time.UTC)
	st := &fakePostMetricStore{
		rows: []domain.PostMetricRow{
			{
				PublicationID: uuid.New(),
				Platform:      "mastodon",
				PublishedAt:   fixedNow.AddDate(0, 0, -2),
				MediaKind:     "image",
				Impressions:   200,
				Likes:         10,
			},
		},
	}

	svc := NewInsightsService(st, func() time.Time { return fixedNow })
	report, err := svc.Report(context.Background(), 500, "  Mastodon  ", 250)
	if err != nil {
		t.Fatalf("Report: %v", err)
	}

	wantSince := fixedNow.AddDate(0, 0, -365)
	if !st.gotSince.Equal(wantSince) {
		t.Fatalf("store since = %v, want %v", st.gotSince, wantSince)
	}
	if st.gotPlatform != "mastodon" {
		t.Fatalf("store platform = %q, want %q", st.gotPlatform, "mastodon")
	}
	if st.gotLimit != defaultInsightsFetchLimit {
		t.Fatalf("store limit = %d, want %d", st.gotLimit, defaultInsightsFetchLimit)
	}
	if report.WindowDays != 365 {
		t.Fatalf("report.WindowDays = %d, want 365", report.WindowDays)
	}
	if report.Platform != "mastodon" {
		t.Fatalf("report.Platform = %q, want %q", report.Platform, "mastodon")
	}
	if report.TotalPosts != 1 {
		t.Fatalf("report.TotalPosts = %d, want 1", report.TotalPosts)
	}

	// Default clamping when 0 / negative passed.
	_, err = svc.Report(context.Background(), -5, "", 0)
	if err != nil {
		t.Fatalf("Report defaults: %v", err)
	}
	if !st.gotSince.Equal(fixedNow.AddDate(0, 0, -60)) {
		t.Fatalf("default store since = %v, want %v", st.gotSince, fixedNow.AddDate(0, 0, -60))
	}

	// Propagate store errors.
	st.err = errors.New("boom")
	if _, err := svc.Report(context.Background(), 30, "", 10); err == nil {
		t.Fatalf("expected error from store to propagate")
	}
}

func TestAnalyzePosts_DiscordEngagementAndNoImpressions(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)

	// Discord-only: reactions -> Likes, thread replies -> Comments, Impressions == 0, FetchedAt == nil.
	discordOnly := []domain.PostMetricRow{
		{
			PublicationID: uuid.New(),
			Platform:      domain.PlatformDiscord,
			PublishedAt:   now.Add(-2 * time.Hour),
			MediaKind:     "image",
			Likes:         13,
			Comments:      6,
			// Eng = 19, Score = 13*1 + 6*3 = 31
		},
		{
			PublicationID: uuid.New(),
			Platform:      domain.PlatformDiscord,
			PublishedAt:   now.Add(-26 * time.Hour),
			MediaKind:     "image",
			Likes:         8,
			Comments:      4,
			// Eng = 12, Score = 8*1 + 4*3 = 20
		},
		{
			PublicationID: uuid.New(),
			Platform:      domain.PlatformDiscord,
			PublishedAt:   now.Add(-50 * time.Hour),
			MediaKind:     "text-only",
			Likes:         5,
			// Eng = 5, Score = 5
		},
	}

	report := AnalyzePosts(discordOnly, 30, domain.PlatformDiscord, 10, now)
	if report.TotalEngagements != 36 {
		t.Fatalf("TotalEngagements = %d, want 36", report.TotalEngagements)
	}
	if report.TotalImpressions != 0 {
		t.Fatalf("TotalImpressions = %d, want 0", report.TotalImpressions)
	}
	if len(report.ByPlatform) != 1 || report.ByPlatform[0].AvgEngagementRate != 0 {
		t.Fatalf("unexpected Discord ByPlatform: %+v", report.ByPlatform)
	}
	joined := strings.Join(report.Recommendations, "\n")
	if !strings.Contains(joined, "Reaktionen & Thread-Antworten") {
		t.Fatalf("expected Discord engagement wording, got:\n%s", joined)
	}
	if strings.Contains(joined, "0.00 %") {
		t.Fatalf("did not expect misleading 0.00 %% engagement rate for Discord:\n%s", joined)
	}

	// Mixed Discord + LinkedIn with same media kind "image":
	// Discord has no impressions, so LinkedIn's 0.05 rate must not be diluted to 0.025.
	mixed := append([]domain.PostMetricRow{}, discordOnly...)
	mixed = append(mixed, domain.PostMetricRow{
		PublicationID: uuid.New(),
		Platform:      domain.PlatformLinkedIn,
		PublishedAt:   now.Add(-4 * time.Hour),
		MediaKind:     "image",
		Impressions:   100,
		Likes:         5,
		// Eng = 5, Score = 6, Rate = 0.05
	})
	mixedReport := AnalyzePosts(mixed, 30, "", 10, now)
	var imagePerf *domain.MediaKindPerformance
	for i := range mixedReport.ByMediaKind {
		if mixedReport.ByMediaKind[i].MediaKind == "image" {
			imagePerf = &mixedReport.ByMediaKind[i]
			break
		}
	}
	if imagePerf == nil {
		t.Fatalf("missing image media kind in %+v", mixedReport.ByMediaKind)
	}
	if imagePerf.AvgEngagementRate != 0.05 {
		t.Fatalf("image AvgEngagementRate = %v, want 0.05 (not diluted by Discord)", imagePerf.AvgEngagementRate)
	}
	if !strings.Contains(strings.Join(mixedReport.Recommendations, "\n"), "Stärkste Plattform ist discord") {
		t.Fatalf("expected Discord multi-platform recommendation, got: %v", mixedReport.Recommendations)
	}

	// Non-Discord platform with no impressions uses neutral "Interaktionen" wording.
	noImpOther := []domain.PostMetricRow{
		{PublicationID: uuid.New(), Platform: "mastodon", PublishedAt: now.Add(-1 * time.Hour), Likes: 10},
		{PublicationID: uuid.New(), Platform: "mastodon", PublishedAt: now.Add(-2 * time.Hour), Likes: 8},
		{PublicationID: uuid.New(), Platform: "mastodon", PublishedAt: now.Add(-3 * time.Hour), Likes: 6},
	}
	otherReport := AnalyzePosts(noImpOther, 30, "", 10, now)
	otherJoined := strings.Join(otherReport.Recommendations, "\n")
	if !strings.Contains(otherJoined, "24 Interaktionen") {
		t.Fatalf("expected neutral interaction wording for zero-impression platform, got:\n%s", otherJoined)
	}
}

func TestAnalyzePosts_NegativeAndOptionalMetricsSafety(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	rows := []domain.PostMetricRow{
		{
			PublicationID: uuid.New(),
			Platform:      domain.PlatformDiscord,
			Impressions:   -50,
			Reach:         -10,
			Likes:         -3,
			Comments:      -2,
			Shares:        -1,
			Clicks:        -4,
			Hashtags:      nil,
			FetchedAt:     nil,
		},
	}
	report := AnalyzePosts(rows, 30, "", 10, now)
	if report.TotalImpressions != 0 || report.TotalEngagements != 0 || report.AvgScore != 0 {
		t.Fatalf("negative metrics were not clamped: %+v", report)
	}
	if report.TopPosts[0].Score != 0 || report.TopPosts[0].EngagementRate != 0 {
		t.Fatalf("negative top post metrics were not clamped: %+v", report.TopPosts[0])
	}
	if report.TopPosts[0].Impressions != 0 || report.TopPosts[0].Likes != 0 || report.TopPosts[0].Comments != 0 ||
		report.TopPosts[0].Shares != 0 || report.TopPosts[0].Clicks != 0 || report.TopPosts[0].Reach != 0 {
		t.Fatalf("expected zeroed TopPost metrics, got %+v", report.TopPosts[0])
	}

	if got := safeAvg(10, 0); got != 0 {
		t.Fatalf("safeAvg(10, 0) = %v, want 0", got)
	}
	if got := safeAvg(math.NaN(), 2); got != 0 {
		t.Fatalf("safeAvg(NaN, 2) = %v, want 0", got)
	}
	if got := round2(math.Inf(1)); got != 0 {
		t.Fatalf("round2(+Inf) = %v, want 0", got)
	}
	if got := round4(math.NaN()); got != 0 {
		t.Fatalf("round4(NaN) = %v, want 0", got)
	}
}

func TestInsightsService_NilNowSafety(t *testing.T) {
	st := &fakePostMetricStore{}
	svc := &InsightsService{store: st}
	report, err := svc.Report(context.Background(), 30, "", 10)
	if err != nil {
		t.Fatalf("Report with nil now returned error: %v", err)
	}
	if report.GeneratedAt.IsZero() {
		t.Fatal("expected non-zero GeneratedAt when svc.now is nil")
	}

	// Zero time returned by now func also falls back to current UTC time.
	svcZero := NewInsightsService(st, func() time.Time { return time.Time{} })
	zeroReport, err := svcZero.Report(context.Background(), 30, "", 10)
	if err != nil {
		t.Fatalf("Report with zero now returned error: %v", err)
	}
	if zeroReport.GeneratedAt.IsZero() {
		t.Fatal("expected non-zero GeneratedAt when now returns zero time")
	}

	// Nil receiver / nil store errors cleanly.
	var nilSvc *InsightsService
	if _, err := nilSvc.Report(context.Background(), 30, "", 10); err == nil {
		t.Fatal("expected error for nil InsightsService")
	}
	if _, err := NewInsightsService(nil, nil).Report(context.Background(), 30, "", 10); err == nil {
		t.Fatal("expected error for nil store")
	}
}

func TestAnalyzePosts_EmptyWindowsAndZeroTimestamps(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)

	// Non-nil empty slice with negative window and negative topLimit.
	empty := AnalyzePosts([]domain.PostMetricRow{}, -10, "  ", -3, now)
	if empty.WindowDays != defaultInsightsWindowDays || empty.Platform != "" || empty.TotalPosts != 0 {
		t.Fatalf("unexpected empty report: %+v", empty)
	}
	if len(empty.Recommendations) != 1 || !strings.Contains(empty.Recommendations[0], "Noch keine") {
		t.Fatalf("unexpected empty recommendation: %v", empty.Recommendations)
	}

	// Single post uses singular German grammar ("1 Beitrag").
	one := AnalyzePosts([]domain.PostMetricRow{{PublicationID: uuid.New(), Platform: "mastodon", Likes: 2}}, 1, "", 1, now)
	if one.WindowDays != 1 {
		t.Fatalf("WindowDays = %d, want 1", one.WindowDays)
	}
	if len(one.Recommendations) != 1 || !strings.Contains(one.Recommendations[0], "nur 1 Beitrag mit Metriken") {
		t.Fatalf("expected singular grammar for 1 post, got: %v", one.Recommendations)
	}

	// Three zero-value rows (zero PublishedAt, nil Hashtags, nil FetchedAt, empty Provider/MediaKind).
	zeroRows := []domain.PostMetricRow{
		{PublicationID: uuid.New(), Platform: "discord"},
		{PublicationID: uuid.New(), Platform: "discord"},
		{PublicationID: uuid.New(), Platform: "discord"},
	}
	zr := AnalyzePosts(zeroRows, 0, "", 0, time.Time{})
	if zr.GeneratedAt.IsZero() {
		t.Fatal("expected non-zero GeneratedAt when now is zero")
	}
	if len(zr.BestTimes) != 0 || len(zr.DailyTrend) != 0 || len(zr.ByProvider) != 0 || len(zr.TopHashtags) != 0 {
		t.Fatalf("expected empty time/trend/provider/tag slices for zero rows: %+v", zr)
	}
	if len(zr.Recommendations) == 0 {
		t.Fatal("expected recommendations for 3 zero rows")
	}
}

func TestAnalyzePosts_MixedImpressionsWithinSamePlatformAndTinyUplift(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	rows := []domain.PostMetricRow{
		{
			PublicationID: uuid.New(),
			Platform:      "linkedin",
			PublishedAt:   now.Add(-1 * time.Hour),
			MediaKind:     "image",
			Impressions:   100,
			Likes:         10, // eng=10, rate=0.10, score=11
		},
		{
			PublicationID: uuid.New(),
			Platform:      "linkedin",
			PublishedAt:   now.Add(-2 * time.Hour),
			MediaKind:     "image",
			Impressions:   0, // missing impressions must not dilute LinkedIn's 0.10 rate!
			Likes:         10,
		},
		{
			PublicationID: uuid.New(),
			Platform:      "mastodon",
			PublishedAt:   now.Add(-3 * time.Hour),
			MediaKind:     "text-only",
			Impressions:   0,
			Likes:         10,
			Comments:      0, // score = 10.0
		},
		{
			PublicationID: uuid.New(),
			Platform:      "mastodon",
			PublishedAt:   now.Add(-4 * time.Hour),
			MediaKind:     "video",
			Impressions:   1,
			Likes:         10, // score = 10.01 (0.1% uplift -> rounds to 0%, must not say "0 % höher")
		},
	}
	report := AnalyzePosts(rows, 30, "", 10, now)
	var li *domain.PlatformPerformance
	for i := range report.ByPlatform {
		if report.ByPlatform[i].Platform == "linkedin" {
			li = &report.ByPlatform[i]
			break
		}
	}
	if li == nil {
		t.Fatalf("missing linkedin platform entry: %+v", report.ByPlatform)
	}
	if li.AvgEngagementRate != 0.1 {
		t.Fatalf("linkedin AvgEngagementRate = %v, want 0.1 (zero-impression post excluded)", li.AvgEngagementRate)
	}
	// Tiny uplift check with video=10.01 vs text-only=10.00.
	tiny := AnalyzePosts(append(rows[2:], domain.PostMetricRow{
		PublicationID: uuid.New(), Platform: "mastodon", PublishedAt: now.Add(-5 * time.Hour),
		MediaKind: "video", Impressions: 1, Likes: 10,
	}), 30, "", 10, now)
	if strings.Contains(strings.Join(tiny.Recommendations, "\n"), "0 % höher") {
		t.Fatalf("did not expect misleading '0 %% höher' uplift message: %v", tiny.Recommendations)
	}
}

func TestAnalyzePosts_ExtremeCountsSaturateWithoutWrap(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	rows := []domain.PostMetricRow{
		{
			PublicationID: uuid.New(),
			Platform:      "mastodon",
			PublishedAt:   now.Add(-time.Hour),
			Impressions:   math.MaxInt64,
			Likes:         math.MaxInt64,
			Comments:      100,
			Shares:        50,
			Clicks:        25,
		},
		{
			PublicationID: uuid.New(),
			Platform:      "mastodon",
			PublishedAt:   now.Add(-2 * time.Hour),
			Impressions:   1000,
			Likes:         10,
		},
	}
	report := AnalyzePosts(rows, 30, "", 10, now)
	if report.TotalImpressions != math.MaxInt64 {
		t.Fatalf("TotalImpressions = %d, want math.MaxInt64", report.TotalImpressions)
	}
	if report.TotalEngagements != math.MaxInt64 {
		t.Fatalf("TotalEngagements = %d, want math.MaxInt64", report.TotalEngagements)
	}
	if report.ByPlatform[0].Engagements != math.MaxInt64 || report.ByPlatform[0].Impressions != math.MaxInt64 {
		t.Fatalf("platform group totals wrapped: %+v", report.ByPlatform[0])
	}
}

func TestAnalyzePosts_UTCBucketingSingularHashtagAndTextOnlyRecommendation(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	berlin := time.FixedZone("CET", 3600)

	// 2026-12-16 11:00 +0100 (CET) is 2026-12-16 10:00 UTC — same bucket as the UTC row.
	rows := []domain.PostMetricRow{
		{
			PublicationID: uuid.New(),
			Platform:      "mastodon",
			PublishedAt:   time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC),
			MediaKind:     "",
			Hashtags:      []string{"#Solo"},
			Impressions:   100,
			Likes:         10,
		},
		{
			PublicationID: uuid.New(),
			Platform:      "mastodon",
			PublishedAt:   time.Date(2026, 12, 16, 11, 0, 0, 0, berlin),
			MediaKind:     "text-only",
			Hashtags:      []string{"solo"},
			Impressions:   100,
			Likes:         20,
		},
		{
			PublicationID: uuid.New(),
			Platform:      "mastodon",
			PublishedAt:   time.Date(2026, 12, 16, 10, 30, 0, 0, time.UTC),
			MediaKind:     "text-only",
			Hashtags:      []string{"#solo"},
			Impressions:   100,
			Likes:         15,
		},
	}

	report := AnalyzePosts(rows, 30, "", 10, now)

	// All 3 rows must land in Wednesday 11:00 Europe/Berlin (10:00 UTC in December CET).
	if len(report.BestTimes) != 1 || report.BestTimes[0].Weekday != int(time.Wednesday) ||
		report.BestTimes[0].Hour != 11 || report.BestTimes[0].Posts != 3 {
		t.Fatalf("expected single Europe/Berlin bucket Wed 11:00 with 3 posts, got %+v", report.BestTimes)
	}

	// Single hashtag uses singular "Top-Hashtag:" wording.
	joined := strings.Join(report.Recommendations, "\n")
	if !strings.Contains(joined, "Top-Hashtag: #solo") {
		t.Fatalf("expected singular hashtag recommendation, got:\n%s", joined)
	}

	// text-only as best media kind uses the fallback branch ("reinem Text").
	if !strings.Contains(joined, "reinem Text") {
		t.Fatalf("expected text-only recommendation branch ('reinem Text'), got:\n%s", joined)
	}
}

func TestAnalyzePosts_ExtendedFieldsPreserveLegacyAvgScoreSort(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	fetched := now.Add(-10 * time.Minute)

	// Meta has higher AvgScore (110 vs 50) but lower MedianScore (20 vs 50).
	// Legacy AnalyzePosts MUST keep AvgScore DESC sort (meta before mastodon) while populating medians & reach.
	rows := []domain.PostMetricRow{
		{
			PublicationID: uuid.New(),
			Platform:      "meta",
			PublishedAt:   now.Add(-3 * time.Hour),
			MediaKind:     "video",
			Provider:      "social-card",
			Model:         "",
			Hashtags:      []string{"#Alpha", "alpha"},
			Reach:         100,
			Likes:         10, // score 10
			FetchedAt:     &fetched,
		},
		{
			PublicationID: uuid.New(),
			Platform:      "meta",
			PublishedAt:   now.Add(-2 * time.Hour),
			MediaKind:     "image",
			Hashtags:      []string{"#alpha"},
			Reach:         200,
			Likes:         20, // score 20
			FetchedAt:     &fetched,
		},
		{
			PublicationID: uuid.New(),
			Platform:      "meta",
			PublishedAt:   now.Add(-1 * time.Hour),
			MediaKind:     "image",
			Hashtags:      []string{"#alpha"},
			Reach:         900,
			Likes:         300, // score 300
			FetchedAt:     nil,
		},
		{
			PublicationID: uuid.New(),
			Platform:      "mastodon",
			PublishedAt:   now.Add(-4 * time.Hour),
			MediaKind:     "image",
			Hashtags:      []string{"#beta"},
			Reach:         500,
			Likes:         40,
			FetchedAt:     &fetched,
		},
		{
			PublicationID: uuid.New(),
			Platform:      "mastodon",
			PublishedAt:   now.Add(-5 * time.Hour),
			MediaKind:     "image",
			Hashtags:      []string{"#beta"},
			Reach:         1000,
			Likes:         50,
			FetchedAt:     &fetched,
		},
		{
			PublicationID: uuid.New(),
			Platform:      "mastodon",
			PublishedAt:   now.Add(-6 * time.Hour),
			MediaKind:     "image",
			Hashtags:      []string{"#beta"},
			Reach:         1500,
			Likes:         60,
			FetchedAt:     &fetched,
		},
	}

	report := AnalyzePosts(rows, 30, "", 10, now)
	if len(report.ByPlatform) != 2 {
		t.Fatalf("ByPlatform len = %d, want 2", len(report.ByPlatform))
	}
	if report.ByPlatform[0].Platform != "meta" || report.ByPlatform[1].Platform != "mastodon" {
		t.Fatalf("legacy AvgScore DESC sort broken: %+v", report.ByPlatform)
	}
	if report.ByPlatform[0].PostsWithMetrics != 2 || report.ByPlatform[0].Reach != 1200 ||
		report.ByPlatform[0].MedianScore != 20 || report.ByPlatform[0].MedianReach != 200 || report.ByPlatform[0].AvgReach != 400 {
		t.Fatalf("unexpected extended ByPlatform[0]: %+v", report.ByPlatform[0])
	}
	if len(report.TopHashtags) != 2 || report.TopHashtags[0].Tag != "alpha" || report.TopHashtags[0].MedianScore != 20 || report.TopHashtags[0].Reach != 1200 {
		t.Fatalf("unexpected extended TopHashtags: %+v", report.TopHashtags)
	}

	// Verify social-card empty-model video and FetchedAt on TopPosts.
	foundMotion := false
	for _, tp := range report.TopPosts {
		if tp.Provider == "social-card" {
			foundMotion = true
			if tp.Format != "motion_reel" || tp.FormatLabel != "Motion-Reel" {
				t.Fatalf("expected motion_reel for social-card video in AnalyzePosts, got (%q, %q)", tp.Format, tp.FormatLabel)
			}
			if tp.FetchedAt == nil || !tp.FetchedAt.Equal(fetched) {
				t.Fatalf("expected FetchedAt=%v on TopPost, got %v", fetched, tp.FetchedAt)
			}
		}
	}
	if !foundMotion {
		t.Fatal("missing social-card post in report.TopPosts")
	}
}
