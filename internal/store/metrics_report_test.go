package store_test

import (
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
)

// TestCampaignReportPagesPosts checks that the report lists one page of
// posts with the total count, while the per-platform sums cover all posts.
func TestCampaignReportPagesPosts(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := ctx(t)
	camp := &domain.Campaign{Slug: "paging", Name: "Paging", Active: true}
	must(t, s.CreateCampaign(c, camp))
	acc := &domain.PlatformAccount{Platform: domain.PlatformMastodon, DisplayName: "M",
		Settings: []byte(`{"instanceUrl":"https://m.example"}`), Status: "connected"}
	must(t, s.CreatePlatformAccount(c, acc))
	base := time.Now().UTC().Truncate(time.Microsecond)
	var ids []string
	for i := range 5 {
		d := newDraft(t, s, domain.PlatformMastodon, domain.DraftPublished, &camp.ID)
		e := &domain.ScheduleEntry{DraftID: d.ID, PlannedAt: base, Status: domain.ScheduleDone}
		must(t, s.CreateScheduleEntry(c, e))
		at := base.Add(-time.Duration(i) * time.Hour) // newest first
		p := &domain.Publication{ScheduleEntryID: e.ID, DraftID: d.ID, Platform: d.Platform, AccountID: acc.ID,
			IdempotencyKey: d.ID.String(), Status: domain.PublicationPublished, PublishedAt: &at, Attempts: 1}
		must(t, s.CreatePublication(c, p))
		must(t, s.InsertMetricSnapshot(c, &domain.MetricSnapshot{PublicationID: p.ID, FetchedAt: base, Likes: i64(1)}))
		ids = append(ids, p.ID.String())
	}

	r, err := s.CampaignReportPage(c, camp.ID, 2, 0)
	must(t, err)
	if r.TotalPosts != 5 || r.Limit != 2 || r.Offset != 0 || len(r.Posts) != 2 || r.Posts[0].Publication.ID.String() != ids[0] {
		t.Fatalf("first page: total %d limit %d offset %d posts %d", r.TotalPosts, r.Limit, r.Offset, len(r.Posts))
	}
	if len(r.ByPlatform) != 1 || r.ByPlatform[0].Posts != 5 || r.ByPlatform[0].Likes != 5 {
		t.Fatalf("byPlatform must cover all posts: %+v", r.ByPlatform)
	}
	r, err = s.CampaignReportPage(c, camp.ID, 2, 4)
	must(t, err)
	if len(r.Posts) != 1 || r.Posts[0].Publication.ID.String() != ids[4] {
		t.Fatalf("last page: %d posts", len(r.Posts))
	}
	r, err = s.CampaignReportPage(c, camp.ID, 10_000, -3)
	must(t, err)
	if r.Limit != store.MaxReportPosts || r.Offset != 0 || len(r.Posts) != 5 {
		t.Fatalf("clamped: limit %d offset %d posts %d", r.Limit, r.Offset, len(r.Posts))
	}
}

// TestCampaignReportMarksMixedImpressionMetrics checks that the report
// names the impression metrics summed per platform, also for Meta snapshots
// stored before the impressions_metric marker.
func TestCampaignReportMarksMixedImpressionMetrics(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := ctx(t)
	camp := &domain.Campaign{Slug: "meta-views", Name: "Meta", Active: true}
	must(t, s.CreateCampaign(c, camp))
	acc := &domain.PlatformAccount{Platform: domain.PlatformMeta, DisplayName: "Seite", Status: "connected"}
	must(t, s.CreatePlatformAccount(c, acc))
	now := time.Now().UTC()
	for i, raw := range []string{`{"post_impressions": 10}`, `{"post_media_view": 30, "impressions_metric": "views"}`, `{"reactions": 1}`} {
		d := newDraft(t, s, domain.PlatformMeta, domain.DraftPublished, &camp.ID)
		e := &domain.ScheduleEntry{DraftID: d.ID, PlannedAt: now, Status: domain.ScheduleDone}
		must(t, s.CreateScheduleEntry(c, e))
		p := &domain.Publication{ScheduleEntryID: e.ID, DraftID: d.ID, Platform: d.Platform, AccountID: acc.ID,
			IdempotencyKey: d.ID.String(), Status: domain.PublicationPublished, PublishedAt: &now, Attempts: 1}
		must(t, s.CreatePublication(c, p))
		var imp *int64
		if i < 2 {
			imp = i64(int64(10 + 20*i))
		}
		must(t, s.InsertMetricSnapshot(c, &domain.MetricSnapshot{PublicationID: p.ID, FetchedAt: now, Impressions: imp,
			Raw: []byte(raw)}))
	}
	r, err := s.CampaignReport(c, camp.ID)
	must(t, err)
	if len(r.ByPlatform) != 1 {
		t.Fatalf("byPlatform %+v", r.ByPlatform)
	}
	got := r.ByPlatform[0].ImpressionMetrics
	if len(got) != 2 || got[0] != "impressions" || got[1] != "views" || r.ByPlatform[0].Impressions != 40 {
		t.Fatalf("impression metrics %v, impressions %d", got, r.ByPlatform[0].Impressions)
	}
}

func TestListPerformanceSamples(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := ctx(t)
	acc := &domain.PlatformAccount{Platform: domain.PlatformYouTube, DisplayName: "YT", Status: "connected"}
	must(t, s.CreatePlatformAccount(c, acc))
	now := time.Now().UTC().Truncate(time.Microsecond)

	d := newDraft(t, s, domain.PlatformYouTube, domain.DraftPublished, nil)
	e := &domain.ScheduleEntry{DraftID: d.ID, PlannedAt: now, Status: domain.ScheduleDone}
	must(t, s.CreateScheduleEntry(c, e))
	p := &domain.Publication{
		ScheduleEntryID: e.ID, DraftID: d.ID, Platform: domain.PlatformYouTube, AccountID: acc.ID,
		IdempotencyKey: d.ID.String(), Status: domain.PublicationPublished, PublishedAt: &now,
		ExternalURL: "https://youtube.com/shorts/abc", Attempts: 1,
	}
	must(t, s.CreatePublication(c, p))
	must(t, s.InsertMetricSnapshot(c, &domain.MetricSnapshot{PublicationID: p.ID, FetchedAt: now.Add(-time.Minute), Likes: i64(10)}))
	must(t, s.InsertMetricSnapshot(c, &domain.MetricSnapshot{PublicationID: p.ID, FetchedAt: now, Impressions: i64(500), Likes: i64(42)}))

	samples, err := s.ListPerformanceSamples(c, store.PerformanceQuery{Since: now.Add(-time.Hour), Platform: domain.PlatformYouTube})
	must(t, err)
	if len(samples) != 1 {
		t.Fatalf("got %d samples, want 1", len(samples))
	}
	if samples[0].Metrics == nil || samples[0].Metrics.Likes == nil || *samples[0].Metrics.Likes != 42 {
		t.Fatalf("expected latest snapshot likes=42, got %+v", samples[0].Metrics)
	}
	if samples[0].ExternalURL != "https://youtube.com/shorts/abc" {
		t.Fatalf("ExternalURL = %q", samples[0].ExternalURL)
	}
}
