package analytics

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/brand"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

// RunAnalytics runs the analytics step of Run at now.
func (c *Collector) RunAnalytics(ctx context.Context, now time.Time) error {
	return c.runAnalytics(ctx, now)
}

func TestExport_JSONAndCSVWithMetricsBreakdownAndSocialCardFormat(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	fetchedAt := time.Date(2026, 12, 20, 11, 15, 0, 0, time.UTC)

	st := &fakeRangeHealthStore{
		allRows: []domain.PostMetricRow{
			{
				PublicationID:    uuid.New(),
				DraftID:          uuid.New(),
				Platform:         "meta",
				PublishedAt:      now.Add(-4 * time.Hour),
				Text:             "Motion Reel Post",
				MediaKind:        "video",
				Provider:         "social-card",
				Model:            "",
				AutopilotSummary: "Säule: Tarife & Preise",
				Hashtags:         []string{"#Tarife", "tarife", "#Zenit"},
				Reach:            800,
				Impressions:      1000,
				Likes:            40,
				Comments:         5,
				Saves:            5,
				FetchedAt:        &fetchedAt,
			},
			{
				PublicationID: uuid.New(),
				DraftID:       uuid.New(),
				Platform:      "discord",
				PublishedAt:   now.Add(-1 * time.Hour),
				Text:          "Frischer Discord Post",
				MediaKind:     "text-only",
				Hashtags:      []string{"#zenit"},
				FetchedAt:     nil,
			},
		},
	}

	svc := NewInsightsService(st, func() time.Time { return now })
	svc.SetPillarProvider(func() []brand.ContentPillar {
		return []brand.ContentPillar{{ID: "tarife", Name: "Tarife & Preise", CadenceWeight: 1}}
	})

	// JSON bundle assertions.
	jsonData, ct, fname, err := svc.Export(context.Background(), "json", 30, "")
	if err != nil {
		t.Fatalf("Export(json): %v", err)
	}
	if ct != "application/json; charset=utf-8" || fname != "insights-30d.json" {
		t.Fatalf("json ct=%q fname=%q", ct, fname)
	}
	var bundle domain.InsightsExportBundle
	if err := json.Unmarshal(jsonData, &bundle); err != nil {
		t.Fatalf("unmarshal bundle: %v", err)
	}
	if bundle.Overview.PostsWithMetrics != 1 || bundle.Overview.Current.PostsWithMetrics != 1 {
		t.Fatalf("unexpected bundle PostsWithMetrics: overview=%d current=%d",
			bundle.Overview.PostsWithMetrics, bundle.Overview.Current.PostsWithMetrics)
	}
	if bundle.Overview.LastMetricFetchedAt == nil || !bundle.Overview.LastMetricFetchedAt.Equal(fetchedAt) {
		t.Fatalf("bundle LastMetricFetchedAt = %v, want %v", bundle.Overview.LastMetricFetchedAt, fetchedAt)
	}
	if len(bundle.Breakdown.ByPlatform) != 2 || bundle.Breakdown.ByPlatform[0].Platform != "meta" || bundle.Breakdown.ByPlatform[0].PostsWithMetrics != 1 {
		t.Fatalf("unexpected bundle ByPlatform: %+v", bundle.Breakdown.ByPlatform)
	}
	if len(bundle.Breakdown.ByHashtag) != 2 {
		t.Fatalf("unexpected bundle ByHashtag: %+v", bundle.Breakdown.ByHashtag)
	}
	if len(bundle.Posts) != 2 {
		t.Fatalf("bundle Posts len = %d, want 2", len(bundle.Posts))
	}
	if bundle.Posts[0].Format != "motion_reel" || bundle.Posts[0].FormatLabel != "Motion-Reel" {
		t.Fatalf("bundle Posts[0] format = (%q, %q), want (motion_reel, Motion-Reel)",
			bundle.Posts[0].Format, bundle.Posts[0].FormatLabel)
	}
	if bundle.Posts[0].FetchedAt == nil || !bundle.Posts[0].FetchedAt.Equal(fetchedAt) {
		t.Fatalf("bundle Posts[0].FetchedAt = %v, want %v", bundle.Posts[0].FetchedAt, fetchedAt)
	}
	if bundle.Posts[1].FetchedAt != nil {
		t.Fatalf("expected nil FetchedAt on unfetched post, got %v", bundle.Posts[1].FetchedAt)
	}

	// CSV assertions.
	csvData, cct, cfname, err := svc.Export(context.Background(), "csv", 30, "")
	if err != nil {
		t.Fatalf("Export(csv): %v", err)
	}
	if cct != "text/csv; charset=utf-8" || cfname != "insights-30d.csv" {
		t.Fatalf("csv ct=%q fname=%q", cct, cfname)
	}
	if !bytes.HasPrefix(csvData, utf8BOM) {
		t.Fatal("CSV missing UTF-8 BOM")
	}
	records, err := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(csvData, utf8BOM))).ReadAll()
	if err != nil {
		t.Fatalf("csv.ReadAll: %v", err)
	}
	if len(records) != 3 {
		t.Fatalf("CSV rows = %d, want 3", len(records))
	}
	colIdx := map[string]int{}
	for i, h := range records[0] {
		colIdx[h] = i
	}
	if got := records[1][colIdx["fetched_at"]]; got != fetchedAt.Format(time.RFC3339) {
		t.Fatalf("row1[fetched_at] = %q, want %q", got, fetchedAt.Format(time.RFC3339))
	}
	if got := records[2][colIdx["fetched_at"]]; got != "" {
		t.Fatalf("row2[fetched_at] = %q, want empty", got)
	}
	if got := records[1][colIdx["format"]]; got != "motion_reel" {
		t.Fatalf("row1[format] = %q, want motion_reel", got)
	}
	if got := records[1][colIdx["pillar_name"]]; got != "Tarife & Preise" {
		t.Fatalf("row1[pillar_name] = %q, want 'Tarife & Preise'", got)
	}
	if got := records[1][colIdx["hashtags"]]; !strings.Contains(got, "#tarife") || strings.Count(got, "#tarife") != 1 {
		t.Fatalf("row1[hashtags] = %q, expected deduplicated #tarife", got)
	}
}
