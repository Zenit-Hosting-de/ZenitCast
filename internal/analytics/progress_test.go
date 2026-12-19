package analytics_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/analytics"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/publishtest"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
)

// recordingProvider returns one row per call and records the asked periods.
type recordingProvider struct {
	mu    sync.Mutex
	asked []time.Time
}

func (*recordingProvider) Name() string { return "recording" }
func (p *recordingProvider) Clicks(_ context.Context, _ domain.Campaign, from, _ time.Time) ([]store.AnalyticsSnapshot, error) {
	p.mu.Lock()
	p.asked = append(p.asked, from)
	p.mu.Unlock()
	n := int64(1)
	return []store.AnalyticsSnapshot{{UTMSource: "mastodon", Clicks: &n}}, nil
}

func campaignOf(t *testing.T, st *store.Store, p *domain.Publication) *domain.Campaign {
	t.Helper()
	ctx := context.Background()
	d, err := st.GetDraft(ctx, p.DraftID)
	if err != nil {
		t.Fatal(err)
	}
	post, err := st.GetPost(ctx, d.PostID)
	if err != nil {
		t.Fatal(err)
	}
	camp, err := st.GetCampaign(ctx, *post.CampaignID)
	if err != nil {
		t.Fatal(err)
	}
	return camp
}

func storedDays(t *testing.T, st *store.Store, campaignID uuid.UUID) []int {
	t.Helper()
	rows, err := st.ListAnalyticsSnapshots(context.Background(), campaignID)
	if err != nil {
		t.Fatal(err)
	}
	var out []int
	for _, r := range rows {
		out = append(out, r.PeriodStart.Day())
	}
	return out
}

// TestRunAnalyticsCatchesUpAfterRestart checks that the collected periods
// are persisted, so a new Collector (process restart) fetches the days it
// missed while it was not running, and nothing twice.
func TestRunAnalyticsCatchesUpAfterRestart(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	ctx := context.Background()
	day := func(d int, h int) time.Time { return time.Date(2026, 12, d, h, 0, 0, 0, time.UTC) }
	camp := campaignOf(t, st, newPublication(t, st, "m", day(1, 0)))
	newCollector := func(p *recordingProvider) *analytics.Collector {
		c, err := analytics.New(analytics.Config{Store: st, Registry: publish.NewRegistry(publishtest.New("m")),
			Accounts: resolver{}, Provider: p})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	first := &recordingProvider{}
	if err := newCollector(first).RunAnalytics(ctx, day(3, 1)); err != nil {
		t.Fatal(err)
	}
	// Stopped from the 3rd until the 6th; the new process catches up the
	// 3rd, 4th and 5th.
	second := &recordingProvider{}
	if err := newCollector(second).RunAnalytics(ctx, day(6, 1)); err != nil {
		t.Fatal(err)
	}
	if len(second.asked) != 3 || second.asked[0].Day() != 3 || second.asked[2].Day() != 5 {
		t.Fatalf("asked after restart: %v", second.asked)
	}
	if got := storedDays(t, st, camp.ID); len(got) != 4 || got[0] != 2 || got[3] != 5 {
		t.Fatalf("stored periods %v, want [2 3 4 5]", got)
	}
	// Another restart on the same day asks for nothing.
	third := &recordingProvider{}
	if err := newCollector(third).RunAnalytics(ctx, day(6, 2)); err != nil {
		t.Fatal(err)
	}
	if len(third.asked) != 0 {
		t.Fatalf("asked again: %v", third.asked)
	}
}

// TestRunAnalyticsStopsAfterCampaignGracePeriod checks that clicks of an
// ended campaign are collected for ClickGracePeriod after its end only.
func TestRunAnalyticsStopsAfterCampaignGracePeriod(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	ctx := context.Background()
	day := func(d int) time.Time { return time.Date(2026, 11, d, 0, 0, 0, 0, time.UTC) }
	camp := campaignOf(t, st, newPublication(t, st, "m", day(1)))
	end := day(2)
	camp.EndsAt = &end
	if err := st.UpdateCampaign(ctx, camp); err != nil {
		t.Fatal(err)
	}
	prov := &recordingProvider{}
	c, err := analytics.New(analytics.Config{Store: st, Registry: publish.NewRegistry(publishtest.New("m")),
		Accounts: resolver{}, Provider: prov})
	if err != nil {
		t.Fatal(err)
	}
	lastDay := end.Add(analytics.ClickGracePeriod - 24*time.Hour) // period starting 1 day before the limit
	for _, now := range []time.Time{lastDay.Add(25 * time.Hour), lastDay.Add(49 * time.Hour), lastDay.Add(30 * 24 * time.Hour)} {
		if err := c.RunAnalytics(ctx, now); err != nil {
			t.Fatal(err)
		}
	}
	if len(prov.asked) != 1 || !prov.asked[0].Equal(lastDay) {
		t.Fatalf("asked %v, want only %s", prov.asked, lastDay)
	}
	if n, err := c.CollectAnalytics(ctx, lastDay.Add(49*time.Hour)); err != nil || n != 0 || len(prov.asked) != 1 {
		t.Fatalf("CollectAnalytics after grace period: %d %v %v", n, err, prov.asked)
	}
}

func TestRunAnalyticsCapsBackfillAt31Periods(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	ctx := context.Background()
	day := func(d int, h int) time.Time { return time.Date(2026, 12, d, h, 0, 0, 0, time.UTC) }
	camp := campaignOf(t, st, newPublication(t, st, "m", day(1, 0)))
	// Persist progress 60 days prior to target date.
	if err := st.SetCampaignAnalyticsCollected(ctx, camp.ID, day(15, 0).AddDate(0, 0, -60)); err != nil {
		t.Fatal(err)
	}
	prov := &recordingProvider{}
	c, err := analytics.New(analytics.Config{Store: st, Registry: publish.NewRegistry(publishtest.New("m")),
		Accounts: resolver{}, Provider: prov})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.RunAnalytics(ctx, day(15, 1)); err != nil {
		t.Fatal(err)
	}
	if len(prov.asked) != 31 {
		t.Fatalf("asked %d periods, want backfill cap 31", len(prov.asked))
	}
	wantLast := day(14, 0)
	if !prov.asked[len(prov.asked)-1].Equal(wantLast) {
		t.Fatalf("last asked = %s, want %s", prov.asked[len(prov.asked)-1], wantLast)
	}
}

func TestCheckpointsEmptySlice(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	if cp, due := analytics.DueCheckpoint(nil, now.Add(-time.Hour), nil, now); cp != 0 || due {
		t.Fatalf("DueCheckpoint(nil) = (%s, %v), want (0, false)", cp, due)
	}
	if cp, due := analytics.DueCheckpoint([]time.Duration{}, now.Add(-time.Hour), nil, now); cp != 0 || due {
		t.Fatalf("DueCheckpoint(empty) = (%s, %v), want (0, false)", cp, due)
	}
	if next, ok := analytics.NextCheckpoint(nil, now, now); !next.IsZero() || ok {
		t.Fatalf("NextCheckpoint(nil) = (%v, %v), want (zero, false)", next, ok)
	}
}
