package analytics_test

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"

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

type logEntry struct {
	level slog.Level
	msg   string
}

type recordingLogHandler struct {
	mu      *sync.Mutex
	entries *[]logEntry
}

func newRecordingLogger() (*slog.Logger, func() []logEntry) {
	mu := &sync.Mutex{}
	var entries []logEntry
	h := &recordingLogHandler{mu: mu, entries: &entries}
	return slog.New(h), func() []logEntry {
		mu.Lock()
		defer mu.Unlock()
		out := make([]logEntry, len(entries))
		copy(out, entries)
		return out
	}
}

func (h *recordingLogHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h *recordingLogHandler) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	*h.entries = append(*h.entries, logEntry{level: r.Level, msg: r.Message})
	h.mu.Unlock()
	return nil
}
func (h *recordingLogHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *recordingLogHandler) WithGroup(string) slog.Handler      { return h }

type funcConn struct {
	*publishtest.Fake
	mu    sync.Mutex
	calls int
	fn    func(ctx context.Context, acc publish.Account, id string) (*publish.Metrics, error)
}

func newFuncConn(platform string, fn func(ctx context.Context, acc publish.Account, id string) (*publish.Metrics, error)) *funcConn {
	f := publishtest.New(platform)
	f.Caps.Metrics = true
	return &funcConn{Fake: f, fn: fn}
}

func (c *funcConn) FetchMetrics(ctx context.Context, acc publish.Account, id string) (*publish.Metrics, error) {
	c.mu.Lock()
	c.calls++
	c.mu.Unlock()
	return c.fn(ctx, acc, id)
}

func (c *funcConn) Calls() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

func counterValue(t *testing.T, reg *prometheus.Registry, family string, wantLabels map[string]string) float64 {
	t.Helper()
	fams, err := reg.Gather()
	if err != nil {
		t.Fatalf("reg.Gather: %v", err)
	}
	for _, f := range fams {
		if f.GetName() != family {
			continue
		}
		for _, m := range f.GetMetric() {
			match := true
			labels := map[string]string{}
			for _, lp := range m.GetLabel() {
				labels[lp.GetName()] = lp.GetValue()
			}
			for k, v := range wantLabels {
				if labels[k] != v {
					match = false
					break
				}
			}
			if match {
				return m.GetCounter().GetValue()
			}
		}
	}
	return 0
}

func TestCollectMetricsNotFoundLogsInfoWithoutError(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	ctx := context.Background()
	published := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

	conn := newCounting("x")
	conn.MetricsErr = publish.Permanent(publish.CodeNotFound, "deleted upstream", nil)
	newPublication(t, st, "x", published)

	logger, logs := newRecordingLogger()
	reg := prometheus.NewRegistry()
	metrics := analytics.NewMetrics(reg)
	clock := &fakeClock{t: published.Add(time.Hour)}

	c, err := analytics.New(analytics.Config{
		Store:    st,
		Registry: publish.NewRegistry(conn),
		Accounts: resolver{},
		Clock:    clock,
		Logger:   logger,
		Metrics:  metrics,
	})
	if err != nil {
		t.Fatal(err)
	}

	n, err := c.CollectMetrics(ctx)
	if n != 0 || err != nil {
		t.Fatalf("CollectMetrics on CodeNotFound = (%d, %v), want (0, nil)", n, err)
	}
	if got := conn.Calls(); got != 1 {
		t.Fatalf("calls = %d, want 1", got)
	}

	var infoCount, warnOrErrCount int
	for _, e := range logs() {
		if e.level == slog.LevelInfo {
			infoCount++
		}
		if e.level >= slog.LevelWarn {
			warnOrErrCount++
		}
	}
	if infoCount == 0 || warnOrErrCount != 0 {
		t.Fatalf("logs: info=%d warn/err=%d, want info>=1 and warn/err==0 (%+v)", infoCount, warnOrErrCount, logs())
	}
	if got := counterValue(t, reg, "zenitcast_analytics_sync_total", map[string]string{
		"platform": "x", "outcome": analytics.OutcomeNotFound,
	}); got != 1 {
		t.Fatalf("not_found counter = %v, want 1", got)
	}
	if got := counterValue(t, reg, "zenitcast_analytics_snapshots_stored_total", map[string]string{
		"platform": "x",
	}); got != 0 {
		t.Fatalf("snapshots stored counter = %v, want 0", got)
	}

	// Deferred past the last checkpoint: subsequent ticks do not call connector.
	for _, at := range []time.Duration{time.Hour + 5*time.Minute, 24 * time.Hour, 7 * 24 * time.Hour} {
		clock.Set(published.Add(at))
		if n, err := c.CollectMetrics(ctx); n != 0 || err != nil {
			t.Fatalf("at %s: (%d, %v), want (0, nil)", at, n, err)
		}
	}
	if got := conn.Calls(); got != 1 {
		t.Fatalf("calls after defer = %d, want 1", got)
	}
}

func TestSyncNowRefreshesBetweenCheckpointsAndBeforeFirst(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 10, 14, 0, 0, 0, time.UTC)

	conn := newCounting("m")
	likes := int64(42)
	conn.Metrics = &publish.Metrics{Likes: &likes}

	// Pub 1: published 10m ago (before first 1h checkpoint).
	pYoung := newPublication(t, st, "m", now.Add(-10*time.Minute))
	// Pub 2: published 2h ago, already fetched at 1h checkpoint (next is 24h).
	pMid := newPublication(t, st, "m", now.Add(-2*time.Hour))
	oldLikes := int64(5)
	if err := st.InsertMetricSnapshot(ctx, &domain.MetricSnapshot{
		PublicationID: pMid.ID,
		FetchedAt:     now.Add(-time.Hour),
		Likes:         &oldLikes,
	}); err != nil {
		t.Fatal(err)
	}

	reg := prometheus.NewRegistry()
	metrics := analytics.NewMetrics(reg)
	clock := &fakeClock{t: now}
	c, err := analytics.New(analytics.Config{
		Store:    st,
		Registry: publish.NewRegistry(conn),
		Accounts: resolver{},
		Clock:    clock,
		Metrics:  metrics,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Regular CollectMetrics finds neither publication due.
	if n, err := c.CollectMetrics(ctx); n != 0 || err != nil {
		t.Fatalf("CollectMetrics = (%d, %v), want (0, nil)", n, err)
	}
	if got := conn.Calls(); got != 0 {
		t.Fatalf("CollectMetrics calls = %d, want 0", got)
	}

	// SyncNow bypasses checkpoints and refreshes both publications.
	res, err := c.SyncNow(ctx)
	if err != nil {
		t.Fatalf("SyncNow: %v", err)
	}
	if res.Checked != 2 || res.Stored != 2 || res.Skipped != 0 || res.Errors != 0 || res.CooldownSeconds != 0 {
		t.Fatalf("SyncNow result = %+v, want Checked=2 Stored=2 Skipped=0 Errors=0 Cooldown=0", res)
	}
	if !res.SyncedAt.Equal(now) {
		t.Fatalf("SyncedAt = %v, want %v", res.SyncedAt, now)
	}
	if res.DurationMS < 0 {
		t.Fatalf("DurationMS = %d, want >= 0", res.DurationMS)
	}
	if got := conn.Calls(); got != 2 {
		t.Fatalf("calls = %d, want 2", got)
	}

	youngSnaps, err := st.ListMetricSnapshots(ctx, pYoung.ID)
	if err != nil || len(youngSnaps) != 1 || youngSnaps[0].Likes == nil || *youngSnaps[0].Likes != 42 {
		t.Fatalf("young snapshots = %+v, err=%v", youngSnaps, err)
	}
	midSnaps, err := st.ListMetricSnapshots(ctx, pMid.ID)
	if err != nil || len(midSnaps) != 2 || midSnaps[0].Likes == nil || *midSnaps[0].Likes != 42 {
		t.Fatalf("mid snapshots = %+v, err=%v", midSnaps, err)
	}
	if got := counterValue(t, reg, "zenitcast_analytics_sync_total", map[string]string{
		"platform": "m", "outcome": analytics.OutcomeOK,
	}); got != 2 {
		t.Fatalf("ok sync counter = %v, want 2", got)
	}
	if got := counterValue(t, reg, "zenitcast_analytics_snapshots_stored_total", map[string]string{
		"platform": "m",
	}); got != 2 {
		t.Fatalf("snapshots stored counter = %v, want 2", got)
	}
}

func TestSyncNowCooldownEnforced(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	ctx := context.Background()
	t0 := time.Date(2026, 12, 10, 15, 0, 0, 0, time.UTC)

	conn := newCounting("m")
	likes := int64(10)
	conn.Metrics = &publish.Metrics{Likes: &likes}
	newPublication(t, st, "m", t0.Add(-5*time.Minute))

	clock := &fakeClock{t: t0}
	// SyncCooldown omitted -> defaults to 30s.
	c, err := analytics.New(analytics.Config{
		Store:    st,
		Registry: publish.NewRegistry(conn),
		Accounts: resolver{},
		Clock:    clock,
	})
	if err != nil {
		t.Fatal(err)
	}

	res1, err := c.SyncNow(ctx)
	if err != nil || res1.Stored != 1 || res1.CooldownSeconds != 0 || !res1.SyncedAt.Equal(t0) {
		t.Fatalf("first SyncNow = (%+v, %v)", res1, err)
	}

	// 10s later -> 20s remaining cooldown, no provider call.
	clock.Set(t0.Add(10 * time.Second))
	res2, err := c.SyncNow(ctx)
	if err != nil {
		t.Fatalf("cooldown SyncNow err: %v", err)
	}
	if res2.CooldownSeconds != 20 || !res2.SyncedAt.Equal(t0) || res2.Checked != 0 || res2.Stored != 0 {
		t.Fatalf("cooldown SyncNow at +10s = %+v, want CooldownSeconds=20 SyncedAt=%v", res2, t0)
	}
	if got := conn.Calls(); got != 1 {
		t.Fatalf("calls during cooldown = %d, want 1", got)
	}

	// 29.9s later -> ceil(0.1s) = 1s remaining cooldown, still no provider call.
	clock.Set(t0.Add(29*time.Second + 900*time.Millisecond))
	res3, err := c.SyncNow(ctx)
	if err != nil || res3.CooldownSeconds != 1 || !res3.SyncedAt.Equal(t0) {
		t.Fatalf("cooldown SyncNow at +29.9s = (%+v, %v), want CooldownSeconds=1", res3, err)
	}
	if got := conn.Calls(); got != 1 {
		t.Fatalf("calls at +29.9s = %d, want 1", got)
	}

	// Exactly 30s later -> cooldown elapsed; partial error still records lastSyncAt.
	t1 := t0.Add(30 * time.Second)
	clock.Set(t1)
	conn.MetricsErr = publish.Transient(publish.CodeServer, "upstream 500", nil)
	res4, err := c.SyncNow(ctx)
	if err != nil {
		t.Fatalf("SyncNow with partial error returned err=%v, want nil", err)
	}
	if res4.Checked != 1 || res4.Errors != 1 || res4.Stored != 0 || res4.CooldownSeconds != 0 || !res4.SyncedAt.Equal(t1) {
		t.Fatalf("partial error SyncNow = %+v", res4)
	}
	if got := conn.Calls(); got != 2 {
		t.Fatalf("calls at +30s = %d, want 2", got)
	}

	// 5s after partial-error sweep -> cooldown still enforced (25s left).
	clock.Set(t1.Add(5 * time.Second))
	res5, err := c.SyncNow(ctx)
	if err != nil || res5.CooldownSeconds != 25 || !res5.SyncedAt.Equal(t1) {
		t.Fatalf("cooldown after partial error = (%+v, %v), want CooldownSeconds=25 SyncedAt=%v", res5, err, t1)
	}
	if got := conn.Calls(); got != 2 {
		t.Fatalf("calls after partial error cooldown = %d, want 2", got)
	}
}

func TestSyncNowSingleflightCoalescingAndCallerCancel(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	now := time.Date(2026, 12, 10, 16, 0, 0, 0, time.UTC)

	started := make(chan struct{})
	release := make(chan struct{})
	var startOnce sync.Once
	conn := newFuncConn("m", func(ctx context.Context, _ publish.Account, _ string) (*publish.Metrics, error) {
		startOnce.Do(func() { close(started) })
		select {
		case <-release:
			likes := int64(99)
			return &publish.Metrics{Likes: &likes}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	})
	newPublication(t, st, "m", now.Add(-15*time.Minute))

	clock := &fakeClock{t: now}
	c, err := analytics.New(analytics.Config{
		Store:        st,
		Registry:     publish.NewRegistry(conn),
		Accounts:     resolver{},
		Clock:        clock,
		SyncCooldown: 30 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Pre-cancelled context must fail fast without starting a sweep.
	canceledCtx, cancelImmediate := context.WithCancel(context.Background())
	cancelImmediate()
	if _, err := c.SyncNow(canceledCtx); !errors.Is(err, context.Canceled) {
		t.Fatalf("SyncNow(canceled) err = %v, want context.Canceled", err)
	}
	if got := conn.Calls(); got != 0 {
		t.Fatalf("calls after pre-canceled ctx = %d, want 0", got)
	}

	// Launch leader with cancellable ctx.
	leaderCtx, cancelLeader := context.WithCancel(context.Background())
	leaderErrCh := make(chan error, 1)
	go func() {
		_, err := c.SyncNow(leaderCtx)
		leaderErrCh <- err
	}()

	// Wait until the leader's sweep is inside FetchMetrics.
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("leader sweep did not start")
	}

	// Launch 4 concurrent followers while sweep is in flight.
	const followers = 4
	type syncOut struct {
		res domain.InsightsSyncResult
		err error
	}
	followerCh := make(chan syncOut, followers)
	var launched sync.WaitGroup
	launched.Add(followers)
	for range followers {
		go func() {
			launched.Done()
			res, err := c.SyncNow(context.Background())
			followerCh <- syncOut{res: res, err: err}
		}()
	}
	launched.Wait()
	// Give followers a brief moment to park on fl.done before cancelling leader.
	time.Sleep(20 * time.Millisecond)

	// Cancel leader mid-sweep: leader must exit with context.Canceled, while
	// the detached sweep completes and delivers the fresh result to followers.
	cancelLeader()
	select {
	case err := <-leaderErrCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("leader err = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("leader did not exit after cancellation")
	}

	close(release)

	for i := range followers {
		select {
		case out := <-followerCh:
			if out.err != nil {
				t.Fatalf("follower %d err = %v, want nil", i, out.err)
			}
			if out.res.Checked != 1 || out.res.Stored != 1 || out.res.Errors != 0 || out.res.CooldownSeconds != 0 {
				t.Fatalf("follower %d res = %+v, want Checked=1 Stored=1 Errors=0 Cooldown=0", i, out.res)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("follower %d did not complete", i)
		}
	}

	if got := conn.Calls(); got != 1 {
		t.Fatalf("singleflight calls = %d, want 1", got)
	}

	// Immediate follow-up call hits cooldown rather than starting another sweep.
	resAfter, err := c.SyncNow(context.Background())
	if err != nil || resAfter.CooldownSeconds <= 0 {
		t.Fatalf("follow-up SyncNow = (%+v, %v), want cooldown > 0", resAfter, err)
	}
	if got := conn.Calls(); got != 1 {
		t.Fatalf("calls after cooldown check = %d, want 1", got)
	}
}

func TestSyncNowPanicRecoveryCleansUpInFlight(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 10, 17, 0, 0, 0, time.UTC)

	var attempt atomic.Int32
	conn := newFuncConn("m", func(_ context.Context, _ publish.Account, _ string) (*publish.Metrics, error) {
		if attempt.Add(1) == 1 {
			panic("connector exploded")
		}
		likes := int64(7)
		return &publish.Metrics{Likes: &likes}, nil
	})
	newPublication(t, st, "m", now.Add(-10*time.Minute))

	clock := &fakeClock{t: now}
	c, err := analytics.New(analytics.Config{
		Store:    st,
		Registry: publish.NewRegistry(conn),
		Accounts: resolver{},
		Clock:    clock,
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := c.SyncNow(ctx); err == nil {
		t.Fatal("expected error from recovered panic, got nil")
	}

	// Subsequent call must not deadlock or stay wedged on syncInFlight.
	res, err := c.SyncNow(ctx)
	if err != nil || res.Stored != 1 {
		t.Fatalf("post-panic SyncNow = (%+v, %v), want Stored=1 err=nil", res, err)
	}
}

func TestSyncNowConcurrentWithCollectMetricsRace(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 10, 18, 0, 0, 0, time.UTC)

	conn := newCounting("m")
	likes := int64(11)
	conn.Metrics = &publish.Metrics{Likes: &likes}
	newPublication(t, st, "m", now.Add(-2*time.Hour))

	clock := &fakeClock{t: now}
	c, err := analytics.New(analytics.Config{
		Store:        st,
		Registry:     publish.NewRegistry(conn),
		Accounts:     resolver{},
		Clock:        clock,
		SyncCooldown: time.Nanosecond,
	})
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	for i := range 6 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			for j := range 3 {
				if idx%2 == 0 {
					if _, err := c.SyncNow(ctx); err != nil {
						t.Errorf("SyncNow %d/%d: %v", idx, j, err)
					}
				} else {
					if _, err := c.CollectMetrics(ctx); err != nil {
						t.Errorf("CollectMetrics %d/%d: %v", idx, j, err)
					}
				}
			}
		}(i)
	}
	wg.Wait()
}
