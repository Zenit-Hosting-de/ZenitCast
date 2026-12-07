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

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) Set(t time.Time) {
	c.mu.Lock()
	c.t = t
	c.mu.Unlock()
}

type resolver struct{}

func (resolver) ResolveAccount(_ context.Context, platform string, id *uuid.UUID) (publish.Account, error) {
	return publish.Account{ID: *id, Platform: platform}, nil
}

func TestDueCheckpoint(t *testing.T) {
	t.Parallel()
	pub := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	cps := analytics.DefaultCheckpoints
	at := func(d time.Duration) time.Time { return pub.Add(d) }
	ptr := func(t time.Time) *time.Time { return &t }
	cases := []struct {
		now  time.Time
		last *time.Time
		cp   time.Duration
		due  bool
	}{
		{at(30 * time.Minute), nil, 0, false},
		{at(time.Hour), nil, time.Hour, true},
		{at(2 * time.Hour), ptr(at(time.Hour)), time.Hour, false},
		{at(25 * time.Hour), ptr(at(time.Hour)), 24 * time.Hour, true},
		{at(10 * 24 * time.Hour), nil, 7 * 24 * time.Hour, true},
		{at(15 * 24 * time.Hour), ptr(at(8 * 24 * time.Hour)), 14 * 24 * time.Hour, true},
		{at(31 * 24 * time.Hour), ptr(at(30 * 24 * time.Hour)), 30 * 24 * time.Hour, false},
	}
	for i, c := range cases {
		cp, due := analytics.DueCheckpoint(cps, pub, c.last, c.now)
		if cp != c.cp || due != c.due {
			t.Errorf("case %d: got (%s, %v), want (%s, %v)", i, cp, due, c.cp, c.due)
		}
	}
}

func newPublication(t *testing.T, st *store.Store, platform string, publishedAt time.Time) *domain.Publication {
	t.Helper()
	ctx := context.Background()
	camp := &domain.Campaign{Slug: "c-" + uuid.NewString()[:8], Name: "Kampagne", Active: true}
	if err := st.CreateCampaign(ctx, camp); err != nil {
		t.Fatal(err)
	}
	idea := &domain.Idea{Title: "Idee", Status: domain.IdeaAccepted, Origin: domain.OriginManual, CampaignID: &camp.ID}
	if err := st.CreateIdea(ctx, idea); err != nil {
		t.Fatal(err)
	}
	post := &domain.Post{IdeaID: idea.ID, CampaignID: &camp.ID}
	if err := st.CreatePost(ctx, post); err != nil {
		t.Fatal(err)
	}
	d := &domain.PlatformDraft{PostID: post.ID, Platform: platform, Text: "x", Status: domain.DraftPublished}
	if err := st.CreateDraft(ctx, d); err != nil {
		t.Fatal(err)
	}
	acc := &domain.PlatformAccount{Platform: platform, DisplayName: "a"}
	if err := st.CreatePlatformAccount(ctx, acc); err != nil {
		t.Fatal(err)
	}
	e := &domain.ScheduleEntry{DraftID: d.ID, PlannedAt: publishedAt, Status: domain.ScheduleDone}
	if err := st.CreateScheduleEntry(ctx, e); err != nil {
		t.Fatal(err)
	}
	p := &domain.Publication{ScheduleEntryID: e.ID, DraftID: d.ID, Platform: platform, AccountID: acc.ID,
		IdempotencyKey: uuid.NewString(), ExternalPostID: "ext-1", Status: domain.PublicationPublished, PublishedAt: &publishedAt}
	if err := st.CreatePublication(ctx, p); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCollectMetricsStaggered(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	ctx := context.Background()
	published := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

	withMetrics := publishtest.New("m")
	withMetrics.Caps.Metrics = true
	likes := int64(7)
	withMetrics.Metrics = &publish.Metrics{Likes: &likes}
	noMetrics := publishtest.New("n")

	p := newPublication(t, st, "m", published)
	newPublication(t, st, "n", published)

	clock := &fakeClock{t: published.Add(30 * time.Minute)}
	c, err := analytics.New(analytics.Config{Store: st, Registry: publish.NewRegistry(withMetrics, noMetrics),
		Accounts: resolver{}, Clock: clock})
	if err != nil {
		t.Fatal(err)
	}
	step := func(at time.Duration, want int) {
		t.Helper()
		clock.Set(published.Add(at))
		n, err := c.CollectMetrics(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if n != want {
			t.Fatalf("at %s: stored %d, want %d", at, n, want)
		}
	}
	step(30*time.Minute, 0)
	step(time.Hour, 1)
	step(2*time.Hour, 0)
	step(24*time.Hour, 1)
	step(3*24*time.Hour, 0)
	step(9*24*time.Hour, 1)  // 7d
	step(29*24*time.Hour, 1) // 28d (14d and 21d collapse)
	step(30*24*time.Hour, 1)
	step(40*24*time.Hour, 0)

	snaps, err := st.ListMetricSnapshots(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(snaps) != 5 || snaps[0].Likes == nil || *snaps[0].Likes != 7 {
		t.Fatalf("snapshots: %+v", snaps)
	}
}

type fakeProvider struct{}

func (fakeProvider) Name() string { return "fake" }
func (fakeProvider) Clicks(_ context.Context, _ domain.Campaign, _, _ time.Time) ([]store.AnalyticsSnapshot, error) {
	n := int64(3)
	return []store.AnalyticsSnapshot{{UTMSource: "mastodon", Clicks: &n}}, nil
}

func TestCollectAnalytics(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	p := newPublication(t, st, "m", now)
	reg := publish.NewRegistry(publishtest.New("m"))

	noop, err := analytics.New(analytics.Config{Store: st, Registry: reg, Accounts: resolver{}})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := noop.CollectAnalytics(ctx, now); err != nil || n != 0 {
		t.Fatalf("noop: %d %v", n, err)
	}
	c, err := analytics.New(analytics.Config{Store: st, Registry: reg, Accounts: resolver{}, Provider: fakeProvider{}})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := c.CollectAnalytics(ctx, now); err != nil || n != 1 {
		t.Fatalf("collect: %d %v", n, err)
	}
	d, _ := st.GetDraft(ctx, p.DraftID)
	post, _ := st.GetPost(ctx, d.PostID)
	rows, err := st.ListAnalyticsSnapshots(ctx, *post.CampaignID)
	if err != nil || len(rows) != 1 || *rows[0].Clicks != 3 || !rows[0].PeriodEnd.Equal(now) {
		t.Fatalf("rows: %+v %v", rows, err)
	}
}
