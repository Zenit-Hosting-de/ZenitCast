package analytics_test

import (
	"context"
	"errors"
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
	return newPublicationForAccount(t, st, platform, uuid.Nil, publishedAt)
}

func newPublicationForAccount(t *testing.T, st *store.Store, platform string, accID uuid.UUID, publishedAt time.Time) *domain.Publication {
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
	if accID == uuid.Nil {
		acc := &domain.PlatformAccount{Platform: platform, DisplayName: "a"}
		if err := st.CreatePlatformAccount(ctx, acc); err != nil {
			t.Fatal(err)
		}
		accID = acc.ID
	}
	e := &domain.ScheduleEntry{DraftID: d.ID, PlannedAt: publishedAt, Status: domain.ScheduleDone}
	if err := st.CreateScheduleEntry(ctx, e); err != nil {
		t.Fatal(err)
	}
	p := &domain.Publication{ScheduleEntryID: e.ID, DraftID: d.ID, Platform: platform, AccountID: accID,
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

func TestNextCheckpoint(t *testing.T) {
	t.Parallel()
	pub := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	cps := analytics.DefaultCheckpoints
	if next, ok := analytics.NextCheckpoint(cps, pub, pub.Add(time.Hour)); !ok || !next.Equal(pub.Add(24*time.Hour)) {
		t.Fatalf("after 1h: %s %v", next, ok)
	}
	if _, ok := analytics.NextCheckpoint(cps, pub, pub.Add(30*24*time.Hour)); ok {
		t.Fatal("after last checkpoint: want finished")
	}
}

func TestAnalyticsPeriod(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 7, 13, 45, 0, 0, time.UTC)
	from, to := analytics.AnalyticsPeriod(now, 24*time.Hour)
	if !from.Equal(time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC)) || !to.Equal(time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("period: %s – %s", from, to)
	}
}

// countingConn counts FetchMetrics calls of a fake connector.
type countingConn struct {
	*publishtest.Fake
	mu    sync.Mutex
	calls int
}

func (c *countingConn) FetchMetrics(ctx context.Context, acc publish.Account, id string) (*publish.Metrics, error) {
	c.mu.Lock()
	c.calls++
	c.mu.Unlock()
	return c.Fake.FetchMetrics(ctx, acc, id)
}

func (c *countingConn) Calls() int { c.mu.Lock(); defer c.mu.Unlock(); return c.calls }

func newCounting(platform string) *countingConn {
	f := publishtest.New(platform)
	f.Caps.Metrics = true
	return &countingConn{Fake: f}
}

func TestCollectMetricsRateLimitBackoff(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	ctx := context.Background()
	published := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	conn := newCounting("r")
	conn.MetricsErr = &publish.Error{Kind: publish.KindTransient, Code: publish.CodeRateLimit,
		RetryAt: published.Add(time.Hour + 30*time.Minute)}
	newPublication(t, st, "r", published)

	clock := &fakeClock{}
	c, err := analytics.New(analytics.Config{Store: st, Registry: publish.NewRegistry(conn), Accounts: resolver{},
		Clock: clock, Interval: 5 * time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	run := func(at time.Duration) (int, error) {
		clock.Set(published.Add(at))
		return c.CollectMetrics(ctx)
	}
	if _, err := run(time.Hour); err == nil {
		t.Fatal("want rate-limit error")
	}
	// Blocked until RetryAt (1h30m), although Interval is only 5 minutes.
	for _, at := range []time.Duration{time.Hour + 5*time.Minute, time.Hour + 29*time.Minute} {
		if n, err := run(at); n != 0 || err != nil {
			t.Fatalf("at %s: %d %v", at, n, err)
		}
	}
	if conn.Calls() != 1 {
		t.Fatalf("calls during backoff: %d", conn.Calls())
	}
	conn.MetricsErr = nil
	likes := int64(1)
	conn.Metrics = &publish.Metrics{Likes: &likes}
	if n, err := run(time.Hour + 30*time.Minute); n != 1 || err != nil {
		t.Fatalf("after retry time: %d %v", n, err)
	}
}

func TestCollectMetricsExponentialBackoff(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	ctx := context.Background()
	published := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	conn := newCounting("e")
	conn.MetricsErr = publish.Transient(publish.CodeServer, "boom", nil)
	newPublication(t, st, "e", published)

	clock := &fakeClock{}
	c, err := analytics.New(analytics.Config{Store: st, Registry: publish.NewRegistry(conn), Accounts: resolver{},
		Clock: clock, Interval: 5 * time.Minute, MaxBackoff: 20 * time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	// Every minute for two hours: fetches at +0, +5, +15 (5+10), +35 (+20,
	// capped), +55, +75, +95, +115.
	for m := 0; m < 120; m++ {
		clock.Set(published.Add(time.Hour + time.Duration(m)*time.Minute))
		_, _ = c.CollectMetrics(ctx)
	}
	if got := conn.Calls(); got != 8 {
		t.Fatalf("calls: %d, want 8", got)
	}
}

func TestCollectMetricsNoDataWaitsForNextCheckpoint(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	ctx := context.Background()
	published := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	conn := newCounting("z") // Metrics nil: nothing to report for the post
	newPublication(t, st, "z", published)

	clock := &fakeClock{}
	c, err := analytics.New(analytics.Config{Store: st, Registry: publish.NewRegistry(conn), Accounts: resolver{}, Clock: clock})
	if err != nil {
		t.Fatal(err)
	}
	for _, at := range []time.Duration{time.Hour, 2 * time.Hour, 23 * time.Hour, 24 * time.Hour, 25 * time.Hour} {
		clock.Set(published.Add(at))
		if n, err := c.CollectMetrics(ctx); n != 0 || err != nil {
			t.Fatalf("at %s: %d %v", at, n, err)
		}
	}
	if got := conn.Calls(); got != 2 { // 1h and 24h
		t.Fatalf("calls: %d, want 2", got)
	}
}

func TestCollectAnalyticsOncePerPeriod(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	p := newPublication(t, st, "m", now)
	c, err := analytics.New(analytics.Config{Store: st, Registry: publish.NewRegistry(publishtest.New("m")),
		Accounts: resolver{}, Provider: fakeProvider{}})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := c.CollectAnalytics(ctx, now); err != nil || n != 1 {
		t.Fatalf("first: %d %v", n, err)
	}
	// A restart later the same day asks for the same period again.
	if n, err := c.CollectAnalytics(ctx, now.Add(3*time.Hour)); err != nil || n != 0 {
		t.Fatalf("same period: %d %v", n, err)
	}
	if n, err := c.CollectAnalytics(ctx, now.Add(24*time.Hour)); err != nil || n != 1 {
		t.Fatalf("next period: %d %v", n, err)
	}
	d, _ := st.GetDraft(ctx, p.DraftID)
	post, _ := st.GetPost(ctx, d.PostID)
	rows, _ := st.ListAnalyticsSnapshots(ctx, *post.CampaignID)
	if len(rows) != 2 || !rows[0].PeriodStart.Equal(time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("rows: %+v", rows)
	}
}

func TestCollectMetricsBackoffDoesNotUseBatchSlots(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	ctx := context.Background()
	published := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	failing := newCounting("f")
	failing.MetricsErr = publish.Transient(publish.CodeServer, "boom", nil)
	ok := newCounting("o")
	likes := int64(1)
	ok.Metrics = &publish.Metrics{Likes: &likes}
	// The failing publication is older, so it sorts first with Batch 1.
	newPublication(t, st, "f", published.Add(-time.Minute))
	good := newPublication(t, st, "o", published)

	clock := &fakeClock{t: published.Add(time.Hour)}
	c, err := analytics.New(analytics.Config{Store: st, Registry: publish.NewRegistry(failing, ok),
		Accounts: resolver{}, Clock: clock, Batch: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.CollectMetrics(ctx); err == nil {
		t.Fatal("want fetch error")
	}
	// The failing publication backs off and leaves the slot to the other.
	clock.Set(published.Add(time.Hour + time.Minute))
	if n, err := c.CollectMetrics(ctx); n != 1 || err != nil {
		t.Fatalf("second run: %d %v", n, err)
	}
	if failing.Calls() != 1 || ok.Calls() != 1 {
		t.Fatalf("calls: failing %d, ok %d", failing.Calls(), ok.Calls())
	}
	if snaps, _ := st.ListMetricSnapshots(ctx, good.ID); len(snaps) != 1 {
		t.Fatalf("snapshots: %d", len(snaps))
	}
}

// funcProvider returns the rows of its function.
type funcProvider func(from time.Time) ([]store.AnalyticsSnapshot, error)

func (funcProvider) Name() string { return "func" }
func (f funcProvider) Clicks(_ context.Context, _ domain.Campaign, from, _ time.Time) ([]store.AnalyticsSnapshot, error) {
	return f(from)
}

func TestCollectAnalyticsPartialInsertFailureIsRetried(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	p := newPublication(t, st, "m", now)
	n := int64(1)
	second := "mastodon\x00" // rejected by the database: the second insert fails
	prov := funcProvider(func(time.Time) ([]store.AnalyticsSnapshot, error) {
		return []store.AnalyticsSnapshot{{UTMSource: "bluesky", Clicks: &n}, {UTMSource: second, Clicks: &n}}, nil
	})
	c, err := analytics.New(analytics.Config{Store: st, Registry: publish.NewRegistry(publishtest.New("m")),
		Accounts: resolver{}, Provider: prov})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.CollectAnalytics(ctx, now); err == nil {
		t.Fatal("want insert error")
	}
	second = "mastodon"
	if _, err := c.CollectAnalytics(ctx, now.Add(time.Hour)); err != nil {
		t.Fatalf("retry: %v", err)
	}
	d, _ := st.GetDraft(ctx, p.DraftID)
	post, _ := st.GetPost(ctx, d.PostID)
	rows, _ := st.ListAnalyticsSnapshots(ctx, *post.CampaignID)
	if len(rows) != 2 {
		t.Fatalf("rows after retry: %+v", rows)
	}
}

func TestRunAnalyticsBackfillsMissedPeriods(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	ctx := context.Background()
	day := func(d int, h int) time.Time { return time.Date(2026, 12, d, h, 0, 0, 0, time.UTC) }
	p := newPublication(t, st, "m", day(1, 0))
	var mu sync.Mutex
	failing := false
	prov := funcProvider(func(time.Time) ([]store.AnalyticsSnapshot, error) {
		mu.Lock()
		defer mu.Unlock()
		if failing {
			return nil, errors.New("provider down")
		}
		n := int64(1)
		return []store.AnalyticsSnapshot{{UTMSource: "mastodon", Clicks: &n}}, nil
	})
	c, err := analytics.New(analytics.Config{Store: st, Registry: publish.NewRegistry(publishtest.New("m")),
		Accounts: resolver{}, Provider: prov})
	if err != nil {
		t.Fatal(err)
	}
	// Late run on the 3rd fetches the 2nd; the next run happens only on the
	// 5th (drift or downtime of the provider across midnight).
	if err := c.RunAnalytics(ctx, day(3, 23)); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	failing = true
	mu.Unlock()
	for _, at := range []time.Time{day(4, 22), day(4, 23), day(5, 0)} {
		if err := c.RunAnalytics(ctx, at); err == nil {
			t.Fatalf("at %s: want provider error", at)
		}
	}
	mu.Lock()
	failing = false
	mu.Unlock()
	if err := c.RunAnalytics(ctx, day(5, 1)); err != nil {
		t.Fatal(err)
	}
	d, _ := st.GetDraft(ctx, p.DraftID)
	post, _ := st.GetPost(ctx, d.PostID)
	rows, _ := st.ListAnalyticsSnapshots(ctx, *post.CampaignID)
	var got []int
	for _, r := range rows {
		got = append(got, r.PeriodStart.Day())
	}
	if len(got) != 3 || got[0] != 2 || got[1] != 3 || got[2] != 4 {
		t.Fatalf("stored periods: %v, want [2 3 4]", got)
	}
}

func TestAnalyticsPeriodNonPositiveIntervalDefaultsToDay(t *testing.T) {
	now := time.Date(2026, 12, 18, 15, 30, 0, 0, time.UTC)
	from, to := analytics.AnalyticsPeriod(now, 0)
	wantTo := time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC)
	wantFrom := wantTo.Add(-24 * time.Hour)
	if !from.Equal(wantFrom) || !to.Equal(wantTo) {
		t.Fatalf("AnalyticsPeriod(now, 0) = [%v, %v), want [%v, %v)", from, to, wantFrom, wantTo)
	}
}
