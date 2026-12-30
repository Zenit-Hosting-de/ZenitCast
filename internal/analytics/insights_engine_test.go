package analytics

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/brand"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

type fakeRangeHealthStore struct {
	allRows    []domain.PostMetricRow
	health     domain.PipelineHealthStats
	rangeCalls int
	healthErr  error
	rangeErr   error
}

func (f *fakeRangeHealthStore) ListPublishedPostMetrics(_ context.Context, since time.Time, platform string, _ int) ([]domain.PostMetricRow, error) {
	if f.rangeErr != nil {
		return nil, f.rangeErr
	}
	var out []domain.PostMetricRow
	for _, r := range f.allRows {
		if !r.PublishedAt.Before(since) && (platform == "" || strings.EqualFold(r.Platform, platform)) {
			out = append(out, r)
		}
	}
	return out, nil
}

func (f *fakeRangeHealthStore) ListPublishedPostMetricsRange(_ context.Context, from, to time.Time, platform string, _ int) ([]domain.PostMetricRow, error) {
	f.rangeCalls++
	if f.rangeErr != nil {
		return nil, f.rangeErr
	}
	var out []domain.PostMetricRow
	for _, r := range f.allRows {
		if !r.PublishedAt.Before(from) && r.PublishedAt.Before(to) && (platform == "" || strings.EqualFold(r.Platform, platform)) {
			out = append(out, r)
		}
	}
	return out, nil
}

func (f *fakeRangeHealthStore) GetPipelineHealthStats(_ context.Context, _ time.Time, _ string) (domain.PipelineHealthStats, error) {
	if f.healthErr != nil {
		return domain.PipelineHealthStats{}, f.healthErr
	}
	return f.health, nil
}

func TestClassifyFormat(t *testing.T) {
	cases := []struct {
		mediaKind string
		model     string
		wantFmt   string
		wantLabel string
	}{
		{"video", "zenit-browser-reel-v1", "browser_reel", "Live-Chrome-Reel"},
		{"mux", "ZENIT-BROWSER-REEL-V1", "browser_reel", "Live-Chrome-Reel"},
		{"video", "zenit-reel-v1", "motion_reel", "Motion-Reel"},
		{"image", "gpt-image-1", "feed_post", "4:5 Feed-Post"},
		{"video", "veo-3", "video", "Video / Mux"},
		{"mux", "ffmpeg-mux", "video", "Video / Mux"},
		{"audio", "eleven_v3", "audio", "Audio"},
		{"text-only", "", "text_only", "Text-Post"},
		{"", "", "text_only", "Text-Post"},
	}
	for _, tc := range cases {
		gotFmt, gotLabel := ClassifyFormat(tc.mediaKind, tc.model)
		if gotFmt != tc.wantFmt || gotLabel != tc.wantLabel {
			t.Errorf("ClassifyFormat(%q, %q) = (%q, %q), want (%q, %q)",
				tc.mediaKind, tc.model, gotFmt, gotLabel, tc.wantFmt, tc.wantLabel)
		}
	}
}

func TestClassifyPillar(t *testing.T) {
	pillars := []brand.ContentPillar{
		{ID: "hardware", Name: "Hardware & Performance", CadenceWeight: 3},
		{ID: "guides", Name: "Hosting-Guides", CadenceWeight: 2},
		{ID: "tarife", Name: "Tarife & Deals", CadenceWeight: 1},
	}

	cases := []struct {
		name     string
		row      domain.PostMetricRow
		wantID   string
		wantName string
	}{
		{
			name:     "autopilot tag marker",
			row:      domain.PostMetricRow{AutopilotSummary: "Daily run [pillar:hardware] erstellt"},
			wantID:   "hardware",
			wantName: "Hardware & Performance",
		},
		{
			name:     "autopilot Saeule label",
			row:      domain.PostMetricRow{AutopilotSummary: "Säule: Hosting-Guides. 2 Drafts erstellt"},
			wantID:   "guides",
			wantName: "Hosting-Guides",
		},
		{
			name:     "idea notes Inhaltssaeule label",
			row:      domain.PostMetricRow{IdeaNotes: "Automatisch erstellt. Inhaltssäule: Tarife & Deals. Schwerpunkt: Angebote"},
			wantID:   "tarife",
			wantName: "Tarife & Deals",
		},
		{
			name:     "idea notes unknown pillar name",
			row:      domain.PostMetricRow{IdeaNotes: "Inhaltssäule: Sonderaktion Sommer."},
			wantID:   "sonderaktion-sommer",
			wantName: "Sonderaktion Sommer",
		},
		{
			name:     "keyword match changelog",
			row:      domain.PostMetricRow{Text: "Neues Changelog Release v2.4 Update mit frischem Feature"},
			wantID:   "changelog",
			wantName: "Changelog & Updates",
		},
		{
			name:     "keyword match community",
			row:      domain.PostMetricRow{Text: "Großes Discord Community Gewinnspiel für alle Spieler"},
			wantID:   "community",
			wantName: "Community",
		},
		{
			name:     "keyword match hardware uses configured name",
			row:      domain.PostMetricRow{Text: "Neue Ryzen EPYC NVMe Benchmark Werte"},
			wantID:   "hardware",
			wantName: "Hardware & Performance",
		},
		{
			name:     "fallback unassigned",
			row:      domain.PostMetricRow{Text: "Guten Morgen aus dem Büro"},
			wantID:   "unassigned",
			wantName: "Allgemein / Manuell",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotID, gotName := ClassifyPillar(tc.row, pillars)
			if gotID != tc.wantID || gotName != tc.wantName {
				t.Fatalf("ClassifyPillar = (%q, %q), want (%q, %q)", gotID, gotName, tc.wantID, tc.wantName)
			}
		})
	}
}

func TestInsightsOverview_PeriodOverPeriodDeltasAndBerlinSeries(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	st := &fakeRangeHealthStore{
		allRows: []domain.PostMetricRow{
			// Current window [Dec 13, Dec 20]:
			// 2026-12-18 23:30 UTC -> 2026-12-19 00:30 CET (Europe/Berlin)!
			{
				PublicationID: uuid.New(),
				Platform:      "meta",
				PublishedAt:   time.Date(2026, 12, 18, 23, 30, 0, 0, time.UTC),
				MediaKind:     "video",
				Model:         "zenit-browser-reel-v1",
				Reach:         1000,
				Impressions:   1500,
				Likes:         40,
				Comments:      10,
				Shares:        5,
				Saves:         15,
				Clicks:        10,
				// Engagements = 40+10+5+15+10 = 80; Denom = Reach(1000) -> Rate = 0.08
			},
			{
				PublicationID: uuid.New(),
				Platform:      "meta",
				PublishedAt:   time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC),
				MediaKind:     "image",
				Reach:         0, // fallback to Impressions
				Impressions:   500,
				Likes:         10,
				Comments:      5,
				Shares:        5,
				Saves:         0,
				Clicks:        0,
				// Engagements = 20; Denom = Impressions(500) -> Rate = 0.04
			},
			// Previous window [Dec 6, Dec 13):
			{
				PublicationID: uuid.New(),
				Platform:      "meta",
				PublishedAt:   time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC),
				MediaKind:     "image",
				Reach:         500,
				Impressions:   800,
				Likes:         20,
				Comments:      5,
				Shares:        0,
				Saves:         0,
				Clicks:        0,
				// Engagements = 25; Denom = 500 -> Rate = 0.05
			},
		},
	}

	svc := NewInsightsService(st, func() time.Time { return now })
	ov, err := svc.Overview(context.Background(), 7, "meta")
	if err != nil {
		t.Fatalf("Overview: %v", err)
	}
	if st.rangeCalls != 2 {
		t.Fatalf("rangeCalls = %d, want 2 (current + previous)", st.rangeCalls)
	}
	if ov.Timezone != "Europe/Berlin" || ov.Granularity != "day" {
		t.Fatalf("timezone/granularity = (%q, %q), want (Europe/Berlin, day)", ov.Timezone, ov.Granularity)
	}
	if ov.SampleSize != 2 || !ov.LowSampleWarning {
		t.Fatalf("sampleSize/lowSampleWarning = (%d, %v), want (2, true)", ov.SampleSize, ov.LowSampleWarning)
	}

	// Current totals: posts=2, reach=1000, impressions=2000, engagements=100, denom=1000+500=1500 -> rate=100/1500=0.0667
	if ov.Current.Posts != 2 || ov.Current.Reach != 1000 || ov.Current.Impressions != 2000 || ov.Current.Saves != 15 || ov.Current.Engagements != 100 {
		t.Fatalf("unexpected current KPIs: %+v", ov.Current)
	}
	if ov.Current.EngagementRate != 0.0667 {
		t.Fatalf("Current.EngagementRate = %v, want 0.0667", ov.Current.EngagementRate)
	}
	if ov.Previous.Posts != 1 || ov.Previous.EngagementRate != 0.05 {
		t.Fatalf("unexpected previous KPIs: %+v", ov.Previous)
	}

	// Deltas: posts +100%, reach +100%, engagements +300%, engagementRatePp = (0.0667 - 0.05)*100 = +1.67
	// Previous shares/saves/clicks are 0 -> nil (no division by zero!).
	if ov.Deltas.PostsPct == nil || *ov.Deltas.PostsPct != 100 {
		t.Fatalf("PostsPct = %v, want 100", ov.Deltas.PostsPct)
	}
	if ov.Deltas.ReachPct == nil || *ov.Deltas.ReachPct != 100 {
		t.Fatalf("ReachPct = %v, want 100", ov.Deltas.ReachPct)
	}
	if ov.Deltas.EngagementsPct == nil || *ov.Deltas.EngagementsPct != 300 {
		t.Fatalf("EngagementsPct = %v, want 300", ov.Deltas.EngagementsPct)
	}
	if ov.Deltas.EngagementRatePp == nil || *ov.Deltas.EngagementRatePp != 1.67 {
		t.Fatalf("EngagementRatePp = %v, want 1.67", ov.Deltas.EngagementRatePp)
	}
	if ov.Deltas.SharesPct != nil || ov.Deltas.SavesPct != nil || ov.Deltas.ClicksPct != nil {
		t.Fatalf("expected nil deltas for zero-baseline metrics, got %+v", ov.Deltas)
	}

	// Both current posts land on 2026-12-19 in Europe/Berlin!
	if len(ov.Series) != 1 || ov.Series[0].Date != "2026-12-19" || ov.Series[0].Posts != 2 {
		t.Fatalf("Berlin series = %+v, want single bucket 2026-12-19 with 2 posts", ov.Series)
	}
	if ov.TopFormat == nil || ov.TopFormat.Format != "browser_reel" {
		t.Fatalf("TopFormat = %+v, want browser_reel", ov.TopFormat)
	}

	// Weekly granularity (> 90 days) buckets to Monday in Europe/Berlin.
	ovLong, err := svc.Overview(context.Background(), 120, "")
	if err != nil {
		t.Fatalf("Overview(120d): %v", err)
	}
	if ovLong.Granularity != "week" {
		t.Fatalf("Granularity(120d) = %q, want week", ovLong.Granularity)
	}
	// 2026-12-19 is Saturday -> Monday is 2026-12-14; 2026-12-10 is Thursday -> Monday is 2026-12-07.
	if len(ovLong.Series) != 2 || ovLong.Series[0].Date != "2026-12-07" || ovLong.Series[1].Date != "2026-12-14" {
		t.Fatalf("weekly series = %+v, want Mondays 2026-12-07 and 2026-12-14", ovLong.Series)
	}

	// Verify zero NaN/Inf and exact JSON serialization.
	raw, err := json.Marshal(ov)
	if err != nil {
		t.Fatalf("json.Marshal overview: %v", err)
	}
	for _, key := range []string{`"windowDays"`, `"timezone"`, `"granularity"`, `"sampleSize"`, `"lowSampleWarning"`, `"engagementRate"`, `"engagementRatePp"`, `"topFormat"`, `"series"`} {
		if !strings.Contains(string(raw), key) {
			t.Errorf("missing expected JSON key %s in %s", key, string(raw))
		}
	}
}

func TestInsightsBreakdown_MediansHeatmapAndPipelineHealth(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	pillars := []brand.ContentPillar{
		{ID: "hardware", Name: "Hardware", CadenceWeight: 2},
		{ID: "guides", Name: "Guides", CadenceWeight: 1},
	}
	rows := []domain.PostMetricRow{
		{
			PublicationID:    uuid.New(),
			Platform:         "meta",
			PublishedAt:      time.Date(2026, 12, 16, 17, 0, 0, 0, time.UTC), // Wed 18:00 CET
			MediaKind:        "video",
			Model:            "zenit-reel-v1",
			AutopilotSummary: "[pillar:hardware]",
			Reach:            1000,
			Likes:            10, // score = 10
		},
		{
			PublicationID:    uuid.New(),
			Platform:         "meta",
			PublishedAt:      time.Date(2026, 12, 16, 17, 15, 0, 0, time.UTC), // Wed 18:15 CET -> same slot
			MediaKind:        "video",
			Model:            "zenit-reel-v1",
			AutopilotSummary: "[pillar:hardware]",
			Reach:            2000,
			Likes:            30, // score = 30
		},
		{
			PublicationID:    uuid.New(),
			Platform:         "meta",
			PublishedAt:      time.Date(2026, 12, 16, 17, 45, 0, 0, time.UTC), // Wed 18:45 CET -> same slot
			MediaKind:        "video",
			Model:            "zenit-reel-v1",
			AutopilotSummary: "[pillar:hardware]",
			Reach:            9000,
			Likes:            100, // outlier score = 100
		},
		{
			PublicationID: uuid.New(),
			Platform:      "meta",
			PublishedAt:   time.Date(2026, 12, 17, 8, 0, 0, 0, time.UTC), // Thu 09:00 CET
			MediaKind:     "image",
			IdeaNotes:     "Inhaltssäule: Guides.",
			Reach:         500,
			Likes:         20, // score = 20
		},
	}
	health := domain.PipelineHealthStats{
		TotalPublications: 10,
		PublishedCount:    8,
		FailedCount:       2,
		SuccessRate:       0.8,
		ErrorRate:         0.2,
		MediaReadyCount:   9,
		MediaFailedCount:  1,
		MediaCostHints:    []domain.MediaCostSummary{{Provider: "gemini", CostHint: "gemini:veo-3", Count: 5}},
		LLMTotalCalls:     20,
		LLMSuccessRate:    0.95,
		LLMAvgDurationMs:  850.5,
		LLMTotalCharsIn:   12000,
		LLMTotalCharsOut:  4000,
	}

	st := &fakeRangeHealthStore{allRows: rows, health: health}
	svc := NewInsightsService(st, func() time.Time { return now })
	svc.SetPillarProvider(func() []brand.ContentPillar { return pillars })

	bd, err := svc.Breakdown(context.Background(), 30, "")
	if err != nil {
		t.Fatalf("Breakdown: %v", err)
	}
	if bd.Timezone != "Europe/Berlin" {
		t.Fatalf("Timezone = %q, want Europe/Berlin", bd.Timezone)
	}
	if len(bd.ByFormat) != 2 {
		t.Fatalf("ByFormat len = %d, want 2: %+v", len(bd.ByFormat), bd.ByFormat)
	}
	// Motion-Reel: scores [10, 30, 100] -> Median=30, Avg=46.67; Reaches [1000, 2000, 9000] -> Median=2000, Avg=4000.
	mr := bd.ByFormat[0]
	if mr.Format != "motion_reel" || mr.Model != "zenit-reel-v1" || mr.Posts != 3 || mr.MedianScore != 30 || mr.AvgScore != 46.67 || mr.MedianReach != 2000 || mr.AvgReach != 4000 {
		t.Fatalf("unexpected Motion-Reel stats: %+v", mr)
	}
	// Pillars: hardware (75%), guides (25%).
	if len(bd.ByPillar) != 2 || bd.ByPillar[0].PillarID != "hardware" || bd.ByPillar[0].SharePct != 75 {
		t.Fatalf("unexpected ByPillar: %+v", bd.ByPillar)
	}
	// Heatmap: Wed 18:00 CET (weekday=3, hour=18, posts=3, median=30) and Thu 09:00 CET (weekday=4, hour=9, posts=1).
	if len(bd.Heatmap) != 2 {
		t.Fatalf("Heatmap len = %d, want 2: %+v", len(bd.Heatmap), bd.Heatmap)
	}
	if bd.Heatmap[0].Weekday != int(time.Wednesday) || bd.Heatmap[0].Hour != 18 || bd.Heatmap[0].Posts != 3 || bd.Heatmap[0].MedianScore != 30 {
		t.Fatalf("unexpected Wed 18:00 CET heatmap slot: %+v", bd.Heatmap[0])
	}
	if bd.PipelineHealth.TotalPublications != 10 || bd.PipelineHealth.LLMTotalCharsIn != 12000 {
		t.Fatalf("unexpected PipelineHealth: %+v", bd.PipelineHealth)
	}
}

func TestInsightsRecommendations_AnomaliesDisjointFlopsAndPipelineWarnings(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	pillars := []brand.ContentPillar{
		{ID: "hardware", Name: "Hardware", CadenceWeight: 1},
		{ID: "guides", Name: "Guides", CadenceWeight: 1},
		{ID: "community", Name: "Community", CadenceWeight: 1}, // 0 posts -> underrepresented!
	}

	// 7 posts: scores = [5, 45, 50, 50, 50, 55, 200] -> median = 50.
	// Outliers: 200 (>= 1.8*50=90 -> high, ratio 4.0) and 5 (<= 0.4*50=20 -> low, ratio 0.1).
	scores := []int64{5, 45, 50, 50, 50, 55, 200}
	rows := make([]domain.PostMetricRow, 0, len(scores))
	for i, likes := range scores {
		model := "zenit-reel-v1"
		mediaKind := "video"
		summary := "[pillar:hardware]"
		if i%2 == 1 {
			model = ""
			mediaKind = "image"
			summary = "[pillar:guides]"
		}
		rows = append(rows, domain.PostMetricRow{
			PublicationID:    uuid.New(),
			DraftID:          uuid.New(),
			Platform:         "meta",
			PublishedAt:      now.Add(-time.Duration(i+1) * 24 * time.Hour),
			Text:             "Beitrag",
			MediaKind:        mediaKind,
			Model:            model,
			AutopilotSummary: summary,
			Reach:            1000,
			Likes:            likes, // Impressions=0 -> score == likes
		})
	}
	health := domain.PipelineHealthStats{
		TotalPublications: 10,
		PublishedCount:    8,
		FailedCount:       2,
		SuccessRate:       0.8,
		ErrorRate:         0.2, // > 10% -> warning
		MediaReadyCount:   8,
		MediaFailedCount:  2, // 20% > 10% -> warning
		LLMTotalCalls:     10,
		LLMSuccessRate:    0.8, // 20% err > 10% -> warning
	}

	st := &fakeRangeHealthStore{allRows: rows, health: health}
	svc := NewInsightsService(st, func() time.Time { return now })
	svc.SetPillarProvider(func() []brand.ContentPillar { return pillars })

	rec, err := svc.Recommendations(context.Background(), 30, "")
	if err != nil {
		t.Fatalf("Recommendations: %v", err)
	}
	if rec.SampleSize != 7 || rec.MinRecommendedSample != 5 || rec.LowSampleWarning {
		t.Fatalf("unexpected sample metadata: %+v", rec)
	}

	// Top-5 and strictly disjoint Flop-5 (with 7 posts: 5 top + 2 flop).
	if len(rec.TopPosts) != 5 || len(rec.FlopPosts) != 2 {
		t.Fatalf("TopPosts=%d FlopPosts=%d, want 5 and 2", len(rec.TopPosts), len(rec.FlopPosts))
	}
	topIDs := map[uuid.UUID]bool{}
	for _, tp := range rec.TopPosts {
		topIDs[tp.PublicationID] = true
	}
	for _, fp := range rec.FlopPosts {
		if topIDs[fp.PublicationID] {
			t.Fatalf("FlopPost %s overlaps with TopPosts", fp.PublicationID)
		}
	}
	if rec.FlopPosts[0].Score != 5 || rec.FlopPosts[1].Score != 45 {
		t.Fatalf("FlopPosts scores = [%v, %v], want [5, 45]", rec.FlopPosts[0].Score, rec.FlopPosts[1].Score)
	}

	// Anomalies: high (200, ratio 4.0) and low (5, ratio 0.1).
	if len(rec.Anomalies) != 2 {
		t.Fatalf("Anomalies len = %d, want 2: %+v", len(rec.Anomalies), rec.Anomalies)
	}
	if rec.Anomalies[0].Direction != "high" || rec.Anomalies[0].Ratio != 4.0 {
		t.Fatalf("Anomalies[0] = %+v, want high ratio 4.0", rec.Anomalies[0])
	}
	if rec.Anomalies[1].Direction != "low" || rec.Anomalies[1].Ratio != 0.1 {
		t.Fatalf("Anomalies[1] = %+v, want low ratio 0.1", rec.Anomalies[1])
	}

	// Verify expected deterministic recommendation IDs are present.
	ids := map[string]bool{}
	for _, it := range rec.Items {
		ids[it.ID] = true
	}
	for _, wantID := range []string{
		"best-format",
		"best-slot",
		"underrepresented-pillars",
		"anomalies",
		"pipeline-publish-errors",
		"pipeline-media-errors",
		"pipeline-llm-errors",
	} {
		if !ids[wantID] {
			t.Errorf("missing recommendation item %q in %+v", wantID, rec.Items)
		}
	}

	// Low sample (< 5): triggers low-sample warning and suppresses anomalies.
	lowRec := BuildInsightsRecommendations(rows[:3], domain.PipelineHealthStats{}, 30, "", now, pillars)
	if !lowRec.LowSampleWarning || len(lowRec.Anomalies) != 0 || len(lowRec.FlopPosts) != 0 {
		t.Fatalf("unexpected low-sample recommendations: lowWarn=%v anomalies=%d flops=%d",
			lowRec.LowSampleWarning, len(lowRec.Anomalies), len(lowRec.FlopPosts))
	}
	if len(lowRec.Items) == 0 || lowRec.Items[0].ID != "low-sample" || lowRec.Items[0].Severity != "warning" {
		t.Fatalf("expected low-sample warning first, got %+v", lowRec.Items)
	}
}

func TestInsightsExport_CSVInjectionSanitizationAndJSONBundle(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	st := &fakeRangeHealthStore{
		allRows: []domain.PostMetricRow{
			{
				PublicationID: uuid.New(),
				DraftID:       uuid.New(),
				Platform:      "meta",
				PublishedAt:   now.Add(-2 * time.Hour),
				Text:          "=CMD|' /C calc'!A0",
				ExternalURL:   "  +https://example.com/?x=1",
				Provider:      "-evil-provider",
				Model:         "@evil-model",
				PillarID:      "p1",
				PillarName:    "  \t=SUM(A1:A2)",
				Hashtags:      []string{"ok"},
				MediaKind:     "image",
				Reach:         100,
				Likes:         10,
				Saves:         2,
			},
			{
				PublicationID: uuid.New(),
				DraftID:       uuid.New(),
				Platform:      "bluesky",
				PublishedAt:   now.Add(-4 * time.Hour),
				Text:          "   -2+3",
				ExternalURL:   "\r=HYPERLINK(\"http://evil\")",
				Provider:      "openai",
				Model:         "gpt-image",
				PillarID:      "p2",
				PillarName:    "Guides",
				MediaKind:     "text-only",
				Reach:         50,
				Likes:         5,
			},
		},
	}

	svc := NewInsightsService(st, func() time.Time { return now })

	// 1. CSV export.
	csvData, ct, fname, err := svc.Export(context.Background(), "csv", 30, "")
	if err != nil {
		t.Fatalf("Export(csv): %v", err)
	}
	if ct != "text/csv; charset=utf-8" || fname != "insights-30d.csv" {
		t.Fatalf("ct=%q fname=%q, want text/csv + insights-30d.csv", ct, fname)
	}
	if !bytes.HasPrefix(csvData, utf8BOM) {
		t.Fatalf("CSV missing UTF-8 BOM")
	}

	r := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(csvData, utf8BOM)))
	records, err := r.ReadAll()
	if err != nil {
		t.Fatalf("csv.ReadAll: %v", err)
	}
	if len(records) != 3 {
		t.Fatalf("CSV rows = %d, want 3 (header + 2 rows)", len(records))
	}

	// Verify dangerous cells are single-quote prefixed.
	colIdx := map[string]int{}
	for i, h := range records[0] {
		colIdx[h] = i
	}
	row1 := records[1]
	for col, wantPrefix := range map[string]string{
		"text_snippet": "'=CMD",
		"external_url": "'  +https://",
		"provider":     "'-evil-provider",
		"model":        "'@evil-model",
		"pillar_name":  "'=SUM",
	} {
		got := row1[colIdx[col]]
		if !strings.HasPrefix(got, wantPrefix) {
			t.Errorf("row1[%s] = %q, want prefix %q", col, got, wantPrefix)
		}
	}
	row2 := records[2]
	if !strings.HasPrefix(row2[colIdx["text_snippet"]], "'-2+3") && !strings.HasPrefix(row2[colIdx["text_snippet"]], "'   -2+3") {
		t.Errorf("row2[text_snippet] = %q, expected leading single quote", row2[colIdx["text_snippet"]])
	}
	if !strings.HasPrefix(row2[colIdx["external_url"]], "'\r=HYPERLINK") {
		t.Errorf("row2[external_url] = %q, expected leading single quote for \\r", row2[colIdx["external_url"]])
	}

	// Direct sanitizeCSVCell unit coverage for all vectors.
	for _, payload := range []string{
		"=1+1",
		"+1+1",
		"-1+1",
		"@SUM(A1)",
		"\tcmd",
		"\rcmd",
		"   =1+1",
		"   +1+1",
		"   -1+1",
		"   @SUM(A1)",
		"   \tcmd",
		"   \rcmd",
		"\u00a0=1+1",
	} {
		got := sanitizeCSVCell(payload)
		if !strings.HasPrefix(got, "'") {
			t.Errorf("sanitizeCSVCell(%q) = %q, expected leading quote", payload, got)
		}
	}
	if got := sanitizeCSVCell("Normaler Text mit Umlauten äöüß"); got != "Normaler Text mit Umlauten äöüß" {
		t.Errorf("sanitizeCSVCell altered benign text: %q", got)
	}

	// 2. JSON export.
	jsonData, jct, jfname, err := svc.Export(context.Background(), "json", 30, "")
	if err != nil {
		t.Fatalf("Export(json): %v", err)
	}
	if jct != "application/json; charset=utf-8" || jfname != "insights-30d.json" {
		t.Fatalf("json ct=%q fname=%q", jct, jfname)
	}
	var bundle domain.InsightsExportBundle
	if err := json.Unmarshal(jsonData, &bundle); err != nil {
		t.Fatalf("unmarshal InsightsExportBundle: %v", err)
	}
	if bundle.Overview.SampleSize != 2 || len(bundle.Posts) != 2 || bundle.Breakdown.Timezone != "Europe/Berlin" || bundle.Recommendations.SampleSize != 2 {
		t.Fatalf("unexpected bundle: overview=%d posts=%d", bundle.Overview.SampleSize, len(bundle.Posts))
	}

	// 3. Invalid export format.
	if _, _, _, err := svc.Export(context.Background(), "xlsx", 30, ""); !errors.Is(err, ErrInvalidExportFormat) {
		t.Fatalf("Export(xlsx) err = %v, want ErrInvalidExportFormat", err)
	}
}

func TestMedianAndPctDeltaSafety(t *testing.T) {
	if got := medianFloat64(nil); got != 0 {
		t.Fatalf("median(nil) = %v, want 0", got)
	}
	if got := medianFloat64([]float64{10, 30, 20}); got != 20 {
		t.Fatalf("median(odd) = %v, want 20", got)
	}
	if got := medianFloat64([]float64{10, 40, 20, 30}); got != 25 {
		t.Fatalf("median(even) = %v, want 25", got)
	}
	if got := pctDelta(10, 0); got != nil {
		t.Fatalf("pctDelta(10, 0) = %v, want nil", *got)
	}
	if got := pctDelta(math.NaN(), 10); got != nil {
		t.Fatalf("pctDelta(NaN, 10) = %v, want nil", *got)
	}
	if got := pctDelta(math.Inf(1), 10); got != nil {
		t.Fatalf("pctDelta(+Inf, 10) = %v, want nil", *got)
	}
}

func TestClassifyFormatWithProvider(t *testing.T) {
	cases := []struct {
		mediaKind string
		provider  string
		model     string
		wantFmt   string
		wantLabel string
	}{
		{"video", "social-card", "", "motion_reel", "Motion-Reel"},
		{"mux", "SOCIAL-CARD", "   ", "motion_reel", "Motion-Reel"},
		{"video", "social-card", "zenit-browser-reel-v1", "browser_reel", "Live-Chrome-Reel"},
		{"video", "social-card", "zenit-reel-v1", "motion_reel", "Motion-Reel"},
		{"video", "social-card", "custom-video-model", "video", "Video / Mux"},
		{"image", "social-card", "", "feed_post", "4:5 Feed-Post"},
		{"video", "gemini", "", "video", "Video / Mux"},
		{"mux", "ffmpeg", "", "video", "Video / Mux"},
		{"audio", "social-card", "", "audio", "Audio"},
		{"text-only", "social-card", "", "text_only", "Text-Post"},
	}
	for _, tc := range cases {
		gotFmt, gotLabel := ClassifyFormatWithProvider(tc.mediaKind, tc.provider, tc.model)
		if gotFmt != tc.wantFmt || gotLabel != tc.wantLabel {
			t.Errorf("ClassifyFormatWithProvider(%q, %q, %q) = (%q, %q), want (%q, %q)",
				tc.mediaKind, tc.provider, tc.model, gotFmt, gotLabel, tc.wantFmt, tc.wantLabel)
		}
	}

	// Verify resolveRowFormat & Breakdown group social-card video with empty model as motion_reel.
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	rows := []domain.PostMetricRow{
		{
			PublicationID: uuid.New(),
			Platform:      "meta",
			PublishedAt:   now.Add(-2 * time.Hour),
			MediaKind:     "video",
			Provider:      "social-card",
			Model:         "",
			Reach:         500,
			Likes:         25,
		},
	}
	bd := BuildInsightsBreakdown(rows, domain.PipelineHealthStats{}, 30, "", now, nil)
	if len(bd.ByFormat) != 1 || bd.ByFormat[0].Format != "motion_reel" || bd.ByFormat[0].Label != "Motion-Reel" {
		t.Fatalf("expected social-card empty-model video in motion_reel, got %+v", bd.ByFormat)
	}
}

func TestInsightsOverview_PostsWithMetricsAndLastMetricFetchedAt(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	berlin := time.FixedZone("CET", 3600)
	tOld := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	tLatest := time.Date(2026, 12, 19, 15, 30, 0, 0, berlin) // 14:30 UTC
	tPrev := time.Date(2026, 12, 12, 20, 0, 0, 0, time.UTC)

	curr := []domain.PostMetricRow{
		{
			PublicationID: uuid.New(),
			Platform:      "meta",
			PublishedAt:   now.Add(-48 * time.Hour),
			Reach:         400,
			Likes:         20,
			FetchedAt:     &tOld,
		},
		{
			PublicationID: uuid.New(),
			Platform:      "meta",
			PublishedAt:   now.Add(-24 * time.Hour),
			Reach:         600,
			Likes:         30,
			FetchedAt:     &tLatest,
		},
		{
			PublicationID: uuid.New(),
			Platform:      "meta",
			PublishedAt:   now.Add(-1 * time.Hour),
			FetchedAt:     nil, // unfetched
		},
	}
	prev := []domain.PostMetricRow{
		{
			PublicationID: uuid.New(),
			Platform:      "meta",
			PublishedAt:   now.Add(-9 * 24 * time.Hour),
			Reach:         200,
			Likes:         10,
			FetchedAt:     &tPrev,
		},
		{
			PublicationID: uuid.New(),
			Platform:      "meta",
			PublishedAt:   now.Add(-8 * 24 * time.Hour),
			FetchedAt:     nil,
		},
	}

	ov := BuildInsightsOverview(curr, prev, 7, "meta", now, nil)
	if ov.PostsWithMetrics != 2 || ov.Current.PostsWithMetrics != 2 || ov.Current.Posts != 3 {
		t.Fatalf("unexpected current PostsWithMetrics: overview=%d kpi=%d posts=%d",
			ov.PostsWithMetrics, ov.Current.PostsWithMetrics, ov.Current.Posts)
	}
	if ov.Previous.PostsWithMetrics != 1 || ov.Previous.Posts != 2 {
		t.Fatalf("unexpected previous PostsWithMetrics: kpi=%d posts=%d",
			ov.Previous.PostsWithMetrics, ov.Previous.Posts)
	}
	if ov.LastMetricFetchedAt == nil || !ov.LastMetricFetchedAt.Equal(tLatest.UTC()) {
		t.Fatalf("LastMetricFetchedAt = %v, want %v", ov.LastMetricFetchedAt, tLatest.UTC())
	}

	// No fetched rows -> PostsWithMetrics == 0 and LastMetricFetchedAt == nil (omitted in JSON).
	unfetchedOv := BuildInsightsOverview([]domain.PostMetricRow{{PublicationID: uuid.New(), Platform: "meta", PublishedAt: now.Add(-time.Hour)}}, nil, 7, "meta", now, nil)
	if unfetchedOv.PostsWithMetrics != 0 || unfetchedOv.LastMetricFetchedAt != nil {
		t.Fatalf("expected 0/nil for unfetched overview, got %d / %v", unfetchedOv.PostsWithMetrics, unfetchedOv.LastMetricFetchedAt)
	}
	raw, err := json.Marshal(unfetchedOv)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	if strings.Contains(string(raw), `"lastMetricFetchedAt"`) {
		t.Fatalf("expected lastMetricFetchedAt to be omitted when nil, got %s", string(raw))
	}

	// TopPost.FetchedAt populated on fetched posts and nil on unfetched posts.
	rec := BuildInsightsRecommendations(curr, domain.PipelineHealthStats{}, 7, "meta", now, nil)
	if len(rec.TopPosts) != 2 {
		t.Fatalf("expected 2 fetched TopPosts, got %d", len(rec.TopPosts))
	}
	if rec.TopPosts[0].FetchedAt == nil || !rec.TopPosts[0].FetchedAt.Equal(tLatest.UTC()) {
		t.Fatalf("TopPosts[0].FetchedAt = %v, want %v", rec.TopPosts[0].FetchedAt, tLatest.UTC())
	}
}

func TestInsightsBreakdown_ByPlatformAndByHashtag(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	fetched := now.Add(-30 * time.Minute)

	// Meta: scores [10, 20, 300] -> Median=20, Avg=110; Reaches [100, 200, 900] -> Median=200, Avg=400.
	// Mastodon: scores [40, 50, 60] -> Median=50, Avg=50; Reaches [500, 1000, 1500] -> Median=1000, Avg=1000.
	// Discord: 2 posts (1 fetched, 1 unfetched), scores [10, 0] -> Median=5, Reach=0, Impressions=0 -> rates=0.
	// Breakdown must rank Mastodon FIRST by MedianScore (50 > 20), even though Meta has higher AvgScore (110)!
	rows := []domain.PostMetricRow{
		{
			PublicationID: uuid.New(),
			Platform:      "meta",
			PublishedAt:   now.Add(-5 * time.Hour),
			Hashtags:      []string{"#Hosting", "hosting", "  ##HOSTING ", "", "#"},
			Reach:         100,
			Impressions:   150,
			Likes:         10, // score 11.5, rate 0.10
			FetchedAt:     &fetched,
		},
		{
			PublicationID: uuid.New(),
			Platform:      "meta",
			PublishedAt:   now.Add(-4 * time.Hour),
			Hashtags:      []string{"#hosting", "#Cloud"},
			Reach:         200,
			Impressions:   0,
			Likes:         20, // score 20, rate 0.10
			FetchedAt:     &fetched,
		},
		{
			PublicationID: uuid.New(),
			Platform:      "meta",
			PublishedAt:   now.Add(-3 * time.Hour),
			Hashtags:      []string{"#cloud"},
			Reach:         900,
			Impressions:   0,
			Likes:         300, // score 300, rate 0.3333
			FetchedAt:     nil,
		},
		{
			PublicationID: uuid.New(),
			Platform:      "mastodon",
			PublishedAt:   now.Add(-6 * time.Hour),
			Hashtags:      []string{"#zenit"},
			Reach:         500,
			Impressions:   600,
			Likes:         40, // score 46, rate 0.08
			FetchedAt:     &fetched,
		},
		{
			PublicationID: uuid.New(),
			Platform:      "mastodon",
			PublishedAt:   now.Add(-7 * time.Hour),
			Hashtags:      []string{"zenit"},
			Reach:         1000,
			Impressions:   0,
			Likes:         50, // score 50, rate 0.05
			FetchedAt:     &fetched,
		},
		{
			PublicationID: uuid.New(),
			Platform:      "mastodon",
			PublishedAt:   now.Add(-8 * time.Hour),
			Hashtags:      []string{"#ZENIT"},
			Reach:         1500,
			Impressions:   0,
			Likes:         60, // score 60, rate 0.04
			FetchedAt:     &fetched,
		},
		{
			PublicationID: uuid.New(),
			Platform:      "discord",
			PublishedAt:   now.Add(-2 * time.Hour),
			Likes:         10, // score 10
			FetchedAt:     &fetched,
		},
		{
			PublicationID: uuid.New(),
			Platform:      "discord",
			PublishedAt:   now.Add(-1 * time.Hour),
			FetchedAt:     nil,
		},
	}

	bd := BuildInsightsBreakdown(rows, domain.PipelineHealthStats{}, 30, "", now, nil)
	if len(bd.ByPlatform) != 3 {
		t.Fatalf("ByPlatform len = %d, want 3: %+v", len(bd.ByPlatform), bd.ByPlatform)
	}
	if bd.ByPlatform[0].Platform != "mastodon" || bd.ByPlatform[1].Platform != "meta" || bd.ByPlatform[2].Platform != "discord" {
		t.Fatalf("unexpected ByPlatform order (want mastodon, meta, discord by MedianScore DESC): %+v", bd.ByPlatform)
	}

	mast := bd.ByPlatform[0]
	if mast.Posts != 3 || mast.PostsWithMetrics != 3 || mast.Reach != 3000 || mast.Impressions != 600 ||
		mast.Engagements != 150 || mast.MedianScore != 50 || mast.AvgScore != 52 ||
		mast.MedianReach != 1000 || mast.AvgReach != 1000 ||
		mast.MedianEngagementRate != 0.05 || mast.AvgEngagementRate != 0.0567 {
		t.Fatalf("unexpected mastodon PlatformPerformance: %+v", mast)
	}

	meta := bd.ByPlatform[1]
	if meta.Posts != 3 || meta.PostsWithMetrics != 2 || meta.Reach != 1200 || meta.Impressions != 150 ||
		meta.Engagements != 330 || meta.MedianScore != 20 || meta.MedianReach != 200 || meta.AvgReach != 400 ||
		meta.MedianEngagementRate != 0.1 {
		t.Fatalf("unexpected meta PlatformPerformance: %+v", meta)
	}

	disc := bd.ByPlatform[2]
	if disc.Posts != 2 || disc.PostsWithMetrics != 1 || disc.AvgEngagementRate != 0 || disc.MedianEngagementRate != 0 {
		t.Fatalf("unexpected discord PlatformPerformance: %+v", disc)
	}

	// ByHashtag: cloud (scores [20, 300] -> median 160), zenit (scores [46, 50, 60] -> median 50),
	// hosting (deduplicated on post 1! 2 posts, scores [11.5, 20] -> median 15.75).
	if len(bd.ByHashtag) != 3 {
		t.Fatalf("ByHashtag len = %d, want 3: %+v", len(bd.ByHashtag), bd.ByHashtag)
	}
	if bd.ByHashtag[0].Tag != "cloud" || bd.ByHashtag[1].Tag != "zenit" || bd.ByHashtag[2].Tag != "hosting" {
		t.Fatalf("unexpected ByHashtag order: %+v", bd.ByHashtag)
	}
	hosting := bd.ByHashtag[2]
	if hosting.Posts != 2 || hosting.Reach != 300 || hosting.Impressions != 150 ||
		hosting.TotalEngagements != 30 || hosting.MedianScore != 15.75 ||
		hosting.AvgEngagementRate != 0.1 || hosting.MedianEngagementRate != 0.1 {
		t.Fatalf("unexpected hosting HashtagPerformance: %+v", hosting)
	}

	// Cap at top 20 hashtags.
	manyTags := make([]string, 25)
	for i := range manyTags {
		manyTags[i] = "#" + string(rune('a'+i)) + "tag"
	}
	capBD := BuildInsightsBreakdown([]domain.PostMetricRow{{
		PublicationID: uuid.New(),
		Platform:      "meta",
		PublishedAt:   now.Add(-time.Hour),
		Hashtags:      manyTags,
		Likes:         10,
	}}, domain.PipelineHealthStats{}, 30, "", now, nil)
	if len(capBD.ByHashtag) != 20 {
		t.Fatalf("ByHashtag len = %d, want capped at 20", len(capBD.ByHashtag))
	}
}

func TestClassifyPillar_UTF8Boundaries(t *testing.T) {
	// Direct containsBoundaryPhrase UTF-8 checks.
	if !containsBoundaryPhrase("alles über „tarife & preise“ im vergleich", "tarife & preise") {
		t.Fatal("expected UTF-8 quotes „…“ to act as valid boundaries")
	}
	if !containsBoundaryPhrase("tarife & preise–aktion", "tarife & preise") {
		t.Fatal("expected UTF-8 en-dash – to act as valid boundary")
	}
	if containsBoundaryPhrase("büro", "ro") {
		t.Fatal("must not match 'ro' inside 'büro' across multi-byte umlaut ü")
	}
	if containsBoundaryPhrase("tarife & preiseüberblick", "tarife & preise") {
		t.Fatal("must not match when immediately followed by multi-byte umlaut ü")
	}
	if !containsBoundaryPhrase("vortarife & preise, dann tarife & preise!", "tarife & preise") {
		t.Fatal("expected second boundary-aligned occurrence to match")
	}

	pillars := []brand.ContentPillar{
		{ID: "tarife", Name: "Tarife & Preise", CadenceWeight: 2},
		{ID: "ro", Name: "Ro", CadenceWeight: 1},
	}

	cases := []struct {
		name     string
		row      domain.PostMetricRow
		wantID   string
		wantName string
	}{
		{
			name:     "exact Saeule prefix with umlaut and ampersand",
			row:      domain.PostMetricRow{AutopilotSummary: "Säule: Tarife & Preise"},
			wantID:   "tarife",
			wantName: "Tarife & Preise",
		},
		{
			name:     "Saeule prefix followed by UTF-8 en-dash",
			row:      domain.PostMetricRow{AutopilotSummary: "Säule: Tarife & Preise – Sommeraktion"},
			wantID:   "tarife",
			wantName: "Tarife & Preise",
		},
		{
			name:     "Saeule prefix followed by parentheses",
			row:      domain.PostMetricRow{AutopilotSummary: "Säule: Tarife & Preise (KW 50)"},
			wantID:   "tarife",
			wantName: "Tarife & Preise",
		},
		{
			name:     "IdeaTitle surrounded by German UTF-8 quotation marks",
			row:      domain.PostMetricRow{IdeaTitle: "Alles über „Tarife & Preise“ bei Zenit"},
			wantID:   "tarife",
			wantName: "Tarife & Preise",
		},
		{
			name:     "umlaut preceding substring does not falsely match pillar",
			row:      domain.PostMetricRow{IdeaTitle: "Büro-Alltag im Team"},
			wantID:   "unassigned",
			wantName: "Allgemein / Manuell",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotID, gotName := ClassifyPillar(tc.row, pillars)
			if gotID != tc.wantID || gotName != tc.wantName {
				t.Fatalf("ClassifyPillar = (%q, %q), want (%q, %q)", gotID, gotName, tc.wantID, tc.wantName)
			}
		})
	}
}

func TestInsightsBerlinDST_HeatmapAndDailyTrend(t *testing.T) {
	loc := insightsLocation()
	if loc.String() != InsightsTimezone {
		t.Fatalf("insightsLocation() = %q, want %q (tzdata embedded)", loc.String(), InsightsTimezone)
	}

	// Verify DST offset difference:
	// - Winter (CET, UTC+1): 2026-01-15 22:30 UTC -> 2026-01-15 23:30 CET (Thu, hour 23)
	// - Summer (CEST, UTC+2): 2026-07-15 22:30 UTC -> 2026-07-16 00:30 CEST (Thu, hour 0)
	winterUTC := time.Date(2026, 1, 15, 22, 30, 0, 0, time.UTC)
	summerUTC := time.Date(2026, 7, 15, 22, 30, 0, 0, time.UTC)

	winterNow := time.Date(2026, 1, 20, 12, 0, 0, 0, time.UTC)
	winterRows := []domain.PostMetricRow{
		{PublicationID: uuid.New(), Platform: "meta", PublishedAt: winterUTC, Reach: 100, Likes: 10},
	}
	winterOv := BuildInsightsOverview(winterRows, nil, 30, "", winterNow, nil)
	if len(winterOv.Series) != 1 || winterOv.Series[0].Date != "2026-01-15" {
		t.Fatalf("winter CET DailyTrend = %+v, want 2026-01-15", winterOv.Series)
	}
	winterBD := BuildInsightsBreakdown(winterRows, domain.PipelineHealthStats{}, 30, "", winterNow, nil)
	if len(winterBD.Heatmap) != 1 || winterBD.Heatmap[0].Weekday != int(time.Thursday) || winterBD.Heatmap[0].Hour != 23 {
		t.Fatalf("winter CET Heatmap = %+v, want Thu 23:00", winterBD.Heatmap)
	}

	summerNow := time.Date(2026, 7, 20, 12, 0, 0, 0, time.UTC)
	summerRows := []domain.PostMetricRow{
		{PublicationID: uuid.New(), Platform: "meta", PublishedAt: summerUTC, Reach: 100, Likes: 20},
	}
	summerOv := BuildInsightsOverview(summerRows, nil, 30, "", summerNow, nil)
	if len(summerOv.Series) != 1 || summerOv.Series[0].Date != "2026-07-16" {
		t.Fatalf("summer CEST DailyTrend = %+v, want 2026-07-16", summerOv.Series)
	}
	summerBD := BuildInsightsBreakdown(summerRows, domain.PipelineHealthStats{}, 30, "", summerNow, nil)
	if len(summerBD.Heatmap) != 1 || summerBD.Heatmap[0].Weekday != int(time.Thursday) || summerBD.Heatmap[0].Hour != 0 {
		t.Fatalf("summer CEST Heatmap = %+v, want Thu 00:00", summerBD.Heatmap)
	}

	// Spring-forward DST transition day (2026-03-29):
	// 00:30 UTC -> 01:30 CET; 01:30 UTC -> 03:30 CEST (clock jumped 02:00 -> 03:00).
	dstRows := []domain.PostMetricRow{
		{PublicationID: uuid.New(), Platform: "meta", PublishedAt: time.Date(2026, 3, 29, 0, 30, 0, 0, time.UTC), Likes: 10},
		{PublicationID: uuid.New(), Platform: "meta", PublishedAt: time.Date(2026, 3, 29, 1, 30, 0, 0, time.UTC), Likes: 20},
	}
	dstBD := BuildInsightsBreakdown(dstRows, domain.PipelineHealthStats{}, 7, "", time.Date(2026, 3, 30, 12, 0, 0, 0, time.UTC), nil)
	if len(dstBD.Heatmap) != 2 || dstBD.Heatmap[0].Hour != 1 || dstBD.Heatmap[1].Hour != 3 {
		t.Fatalf("DST spring-forward Heatmap = %+v, want hours 1 and 3", dstBD.Heatmap)
	}
}

func TestInsightsRecommendations_UnfetchedZeroFilterAndAnomalyMetricCount(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	fetched := now.Add(-15 * time.Minute)

	// 5 fetched posts with scores [45, 50, 50, 55, 200] (median=50, 1 high outlier)
	// + 3 unfetched zero-rows (FetchedAt=nil, score=0, denom=0).
	mixedRows := []domain.PostMetricRow{
		{PublicationID: uuid.New(), Platform: "meta", PublishedAt: now.Add(-5 * 24 * time.Hour), Likes: 45, Reach: 500, FetchedAt: &fetched},
		{PublicationID: uuid.New(), Platform: "meta", PublishedAt: now.Add(-4 * 24 * time.Hour), Likes: 50, Reach: 500, FetchedAt: &fetched},
		{PublicationID: uuid.New(), Platform: "meta", PublishedAt: now.Add(-3 * 24 * time.Hour), Likes: 50, Reach: 500, FetchedAt: &fetched},
		{PublicationID: uuid.New(), Platform: "meta", PublishedAt: now.Add(-2 * 24 * time.Hour), Likes: 55, Reach: 500, FetchedAt: &fetched},
		{PublicationID: uuid.New(), Platform: "meta", PublishedAt: now.Add(-1 * 24 * time.Hour), Likes: 200, Reach: 500, FetchedAt: &fetched},
		{PublicationID: uuid.New(), Platform: "meta", PublishedAt: now.Add(-30 * time.Minute), FetchedAt: nil},
		{PublicationID: uuid.New(), Platform: "meta", PublishedAt: now.Add(-20 * time.Minute), FetchedAt: nil},
		{PublicationID: uuid.New(), Platform: "meta", PublishedAt: now.Add(-10 * time.Minute), FetchedAt: nil},
	}

	rec := BuildInsightsRecommendations(mixedRows, domain.PipelineHealthStats{}, 30, "", now, nil)
	if rec.SampleSize != 8 {
		t.Fatalf("SampleSize = %d, want 8", rec.SampleSize)
	}
	if len(rec.Anomalies) != 1 || rec.Anomalies[0].Direction != "high" || rec.Anomalies[0].MedianScore != 50 {
		t.Fatalf("unfetched zero-rows polluted anomalies: %+v", rec.Anomalies)
	}
	if len(rec.TopPosts) != 5 || len(rec.FlopPosts) != 0 {
		t.Fatalf("unfetched zero-rows leaked into FlopPosts: top=%d flop=%d", len(rec.TopPosts), len(rec.FlopPosts))
	}

	// A genuinely fetched zero-score post IS still flagged as a low anomaly and FlopPost.
	withRealZero := append([]domain.PostMetricRow{}, mixedRows...)
	realZeroID := uuid.New()
	withRealZero = append(withRealZero, domain.PostMetricRow{
		PublicationID: realZeroID,
		Platform:      "meta",
		PublishedAt:   now.Add(-6 * 24 * time.Hour),
		FetchedAt:     &fetched,
	})
	recRealZero := BuildInsightsRecommendations(withRealZero, domain.PipelineHealthStats{}, 30, "", now, nil)
	if len(recRealZero.Anomalies) != 2 || recRealZero.Anomalies[1].Direction != "low" || recRealZero.Anomalies[1].PublicationID != realZeroID {
		t.Fatalf("expected fetched zero-score post to be flagged as low anomaly, got %+v", recRealZero.Anomalies)
	}
	if len(recRealZero.FlopPosts) != 1 || recRealZero.FlopPosts[0].PublicationID != realZeroID {
		t.Fatalf("expected fetched zero-score post in FlopPosts, got %+v", recRealZero.FlopPosts)
	}

	// Anomaly recommendation Metric reports highCount+lowCount even when Anomalies is capped at maxAnomalies (20).
	// 25 baseline rows (score=10) + 22 high outliers (score=100) -> median=10, highCount=22, len(Anomalies)=20.
	manyRows := make([]domain.PostMetricRow, 0, 47)
	for i := 0; i < 25; i++ {
		manyRows = append(manyRows, domain.PostMetricRow{
			PublicationID: uuid.New(),
			Platform:      "meta",
			PublishedAt:   now.Add(-time.Duration(i+1) * time.Hour),
			Likes:         10,
			FetchedAt:     &fetched,
		})
	}
	for i := 0; i < 22; i++ {
		manyRows = append(manyRows, domain.PostMetricRow{
			PublicationID: uuid.New(),
			Platform:      "meta",
			PublishedAt:   now.Add(-time.Duration(i+30) * time.Hour),
			Likes:         100,
			FetchedAt:     &fetched,
		})
	}
	cappedRec := BuildInsightsRecommendations(manyRows, domain.PipelineHealthStats{}, 30, "", now, nil)
	if len(cappedRec.Anomalies) != maxAnomalies {
		t.Fatalf("len(Anomalies) = %d, want capped %d", len(cappedRec.Anomalies), maxAnomalies)
	}
	var anomalyItem *domain.RecommendationItem
	for i := range cappedRec.Items {
		if cappedRec.Items[i].ID == "anomalies" {
			anomalyItem = &cappedRec.Items[i]
			break
		}
	}
	if anomalyItem == nil {
		t.Fatalf("missing anomalies recommendation item in %+v", cappedRec.Items)
	}
	if anomalyItem.Metric != "22 Ausreißer" {
		t.Fatalf("anomalyItem.Metric = %q, want %q (highCount+lowCount)", anomalyItem.Metric, "22 Ausreißer")
	}
}
