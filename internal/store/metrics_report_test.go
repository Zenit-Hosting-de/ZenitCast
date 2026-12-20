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

func TestCampaignReportClampsOverflowSums(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := ctx(t)
	camp := &domain.Campaign{Slug: "overflow", Name: "Overflow", Active: true}
	must(t, s.CreateCampaign(c, camp))
	acc := &domain.PlatformAccount{Platform: domain.PlatformMastodon, DisplayName: "M", Status: "connected"}
	must(t, s.CreatePlatformAccount(c, acc))
	now := time.Now().UTC()
	const maxI64 = int64(^uint64(0) >> 1)
	for range 2 {
		d := newDraft(t, s, domain.PlatformMastodon, domain.DraftPublished, &camp.ID)
		e := &domain.ScheduleEntry{DraftID: d.ID, PlannedAt: now, Status: domain.ScheduleDone}
		must(t, s.CreateScheduleEntry(c, e))
		p := &domain.Publication{ScheduleEntryID: e.ID, DraftID: d.ID, Platform: d.Platform, AccountID: acc.ID,
			IdempotencyKey: d.ID.String(), Status: domain.PublicationPublished, PublishedAt: &now, Attempts: 1}
		must(t, s.CreatePublication(c, p))
		must(t, s.InsertMetricSnapshot(c, &domain.MetricSnapshot{PublicationID: p.ID, FetchedAt: now, Likes: i64(maxI64)}))
	}
	r, err := s.CampaignReport(c, camp.ID)
	must(t, err)
	if len(r.ByPlatform) != 1 || r.ByPlatform[0].Likes != maxI64 {
		t.Fatalf("expected clamped max int64 %d, got %+v", maxI64, r.ByPlatform)
	}
}

func TestDashboardCountsFailedJobsUpperBound(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := ctx(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	must(t, s.CreateLLMJob(c, &domain.LLMJob{Task: "drafts", Status: domain.JobFailed, CreatedAt: now.Add(-time.Hour)}))
	must(t, s.CreateLLMJob(c, &domain.LLMJob{Task: "drafts", Status: domain.JobFailed, CreatedAt: now.Add(time.Hour)}))
	counts, err := s.DashboardCounts(c, now)
	must(t, err)
	if counts.FailedJobs != 1 {
		t.Fatalf("FailedJobs = %d, want 1 (future-dated job excluded)", counts.FailedJobs)
	}
}

func TestConfirmAdapterInstallAndUnpauseAdapter(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := ctx(t)
	at := time.Now().UTC().Truncate(time.Microsecond)
	must(t, s.ConfirmAdapterInstall(c, "claude", "admin", at))
	st, err := s.GetAdapterState(c, "claude")
	must(t, err)
	if st.Health != domain.HealthNotInstalled || st.InstallConfirmedBy != "admin" || st.InstallConfirmedAt == nil || !st.InstallConfirmedAt.Equal(at) {
		t.Fatalf("unexpected initial state: %+v", st)
	}
	until := at.Add(time.Hour)
	must(t, s.PauseAdapter(c, "claude", until, "rate limit"))
	at2 := at.Add(time.Minute)
	must(t, s.ConfirmAdapterInstall(c, "claude", "admin2", at2))
	st, err = s.GetAdapterState(c, "claude")
	must(t, err)
	if st.Health != domain.HealthPaused || st.InstallConfirmedBy != "admin2" || st.PauseReason != "rate limit" {
		t.Fatalf("ConfirmAdapterInstall overwrote pause state: %+v", st)
	}
	must(t, s.UnpauseAdapter(c, "claude"))
	st, err = s.GetAdapterState(c, "claude")
	must(t, err)
	if st.Health != domain.HealthUp || st.PausedUntil != nil || st.PauseReason != "" {
		t.Fatalf("UnpauseAdapter failed: %+v", st)
	}
}

func TestPutSecretIfAbsent(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := ctx(t)
	sec1 := &store.Secret{Scope: "oauth", Name: "client_secret", ValueEnc: []byte("enc1"), Nonce: []byte("n1"), KeyVersion: 1}
	must(t, s.PutSecretIfAbsent(c, sec1))
	sec2 := &store.Secret{Scope: "oauth", Name: "client_secret", ValueEnc: []byte("enc2"), Nonce: []byte("n2"), KeyVersion: 1}
	if err := s.PutSecretIfAbsent(c, sec2); err != store.ErrConflict {
		t.Fatalf("got %v, want store.ErrConflict", err)
	}
	got, err := s.GetSecret(c, "oauth", "client_secret")
	must(t, err)
	if string(got.ValueEnc) != "enc1" {
		t.Fatalf("existing secret overwritten: got %q, want enc1", got.ValueEnc)
	}
}
