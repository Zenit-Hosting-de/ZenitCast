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

// TestCollectMetricsErrorBackoffByCode: how long a publication waits after
// a failed fetch depends on the error.
func TestCollectMetricsErrorBackoffByCode(t *testing.T) {
	t.Parallel()
	published := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	const day = 24 * time.Hour
	cases := []struct {
		name    string
		err     error
		wantErr bool
		first   time.Duration // when the failing fetch happens
		// probes after the failure (offsets since publication) and whether
		// the connector is asked again then
		probes []time.Duration
		fetch  []bool
	}{
		{"server error waits Interval", publish.Transient(publish.CodeServer, "boom", nil), true,
			time.Hour, []time.Duration{time.Hour + 4*time.Minute, time.Hour + 5*time.Minute}, []bool{false, true}},
		{"retry time beats Interval", &publish.Error{Kind: publish.KindTransient, Code: publish.CodeServer, RetryAfter: 3 * time.Hour}, true,
			time.Hour, []time.Duration{4*time.Hour - time.Minute, 4 * time.Hour}, []bool{false, true}},
		{"rate limit without retry time blocks for Interval", publish.Transient(publish.CodeRateLimit, "slow down", nil), true,
			time.Hour, []time.Duration{time.Hour + 4*time.Minute, time.Hour + 5*time.Minute}, []bool{false, true}},
		{"auth blocks the account for an hour", publish.Permanent(publish.CodeAuth, "revoked", nil), true,
			time.Hour, []time.Duration{time.Hour + 5*time.Minute, 2*time.Hour - time.Minute, 2 * time.Hour}, []bool{false, false, true}},
		{"invalid account blocks for an hour", publish.Permanent(publish.CodeInvalidAccount, "no token", nil), true,
			time.Hour, []time.Duration{time.Hour + 30*time.Minute, 2 * time.Hour}, []bool{false, true}},
		{"deleted post is deferred past the last checkpoint", publish.Permanent(publish.CodeNotFound, "gone", nil), false,
			time.Hour, []time.Duration{time.Hour + 5*time.Minute, 23 * time.Hour, day, 7 * day}, []bool{false, false, false, false}},
		{"deleted post after the last checkpoint is not fetched again", publish.Permanent(publish.CodeNotFound, "gone", nil), false,
			30 * day, []time.Duration{30*day + 5*time.Minute, 30*day + 7*time.Hour, 30*day + 20*time.Hour}, []bool{false, false, false}},
		{"plain error backs off like a server error", errors.New("dial tcp: refused"), true,
			time.Hour, []time.Duration{time.Hour + time.Minute, time.Hour + 5*time.Minute}, []bool{false, true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			st := storetest.New(t)
			ctx := context.Background()
			conn := newCounting("b")
			conn.MetricsErr = tc.err
			newPublication(t, st, "b", published)
			clock := &fakeClock{}
			c, err := analytics.New(analytics.Config{Store: st, Registry: publish.NewRegistry(conn), Accounts: resolver{},
				Clock: clock, Interval: 5 * time.Minute})
			if err != nil {
				t.Fatal(err)
			}
			clock.Set(published.Add(tc.first))
			if n, err := c.CollectMetrics(ctx); n != 0 || (err != nil) != tc.wantErr {
				t.Fatalf("first fetch: n=%d err=%v (wantErr=%v)", n, err, tc.wantErr)
			}
			if got := conn.Calls(); got != 1 {
				t.Fatalf("first fetch calls = %d, want 1", got)
			}
			calls := conn.Calls()
			for i, at := range tc.probes {
				clock.Set(published.Add(at))
				_, _ = c.CollectMetrics(ctx)
				got := conn.Calls() > calls
				calls = conn.Calls()
				if got != tc.fetch[i] {
					t.Fatalf("at %s: fetched=%v, want %v", at, got, tc.fetch[i])
				}
			}
		})
	}
}

type failingResolver struct{ err error }

func (r failingResolver) ResolveAccount(context.Context, string, *uuid.UUID) (publish.Account, error) {
	return publish.Account{}, r.err
}

func TestCollectMetricsSkipsUnusablePublications(t *testing.T) {
	t.Parallel()
	published := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	noMetrics := publishtest.New("nm") // Caps.Metrics false
	cases := []struct {
		name      string
		platform  string
		mod       func(p *domain.Publication)
		accounts  analytics.AccountResolver
		wantErr   bool
		wantCalls int
	}{
		{"platform without metrics", "nm", nil, resolver{}, false, 0},
		{"connector not registered", "gone", nil, resolver{}, false, 0},
		{"missing external post id", "s", func(p *domain.Publication) { p.ExternalPostID = "" }, resolver{}, false, 0},
		{"account cannot be resolved", "s", nil, failingResolver{errors.New("vault locked")}, true, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			st := storetest.New(t)
			ctx := context.Background()
			conn := newCounting("s")
			likes := int64(3)
			conn.Metrics = &publish.Metrics{Likes: &likes}
			p := newPublication(t, st, tc.platform, published)
			if tc.mod != nil {
				tc.mod(p)
				if err := st.UpdatePublication(ctx, p); err != nil {
					t.Fatal(err)
				}
			}
			clock := &fakeClock{t: published.Add(time.Hour)}
			c, err := analytics.New(analytics.Config{Store: st, Registry: publish.NewRegistry(conn, noMetrics),
				Accounts: tc.accounts, Clock: clock, Interval: 5 * time.Minute})
			if err != nil {
				t.Fatal(err)
			}
			n, err := c.CollectMetrics(ctx)
			if n != 0 || (err != nil) != tc.wantErr || conn.Calls() != tc.wantCalls {
				t.Fatalf("stored %d, err %v, calls %d", n, err, conn.Calls())
			}
			if _, err := st.LatestMetricSnapshot(ctx, p.ID); !errors.Is(err, store.ErrNotFound) {
				t.Fatalf("snapshot stored: %v", err)
			}
			if tc.wantErr {
				// The failed resolution backs off like a failed fetch.
				clock.Set(published.Add(time.Hour + time.Minute))
				if _, err := c.CollectMetrics(ctx); err != nil {
					t.Fatalf("retried during backoff: %v", err)
				}
			}
		})
	}
}

func TestNewRequiresDependencies(t *testing.T) {
	t.Parallel()
	st := &store.Store{}
	reg := publish.NewRegistry()
	for name, cfg := range map[string]analytics.Config{
		"no store":    {Registry: reg, Accounts: resolver{}},
		"no registry": {Store: st, Accounts: resolver{}},
		"no accounts": {Store: st, Registry: reg},
	} {
		if _, err := analytics.New(cfg); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
	if (analytics.NoopProvider{}).Name() == "" {
		t.Error("noop provider without name")
	}
	if rows, err := (analytics.NoopProvider{}).Clicks(context.Background(), domain.Campaign{}, time.Time{}, time.Time{}); rows != nil || err != nil {
		t.Errorf("noop provider returned %v %v", rows, err)
	}
}

// campaignProvider fails for one campaign slug and fills in nothing but
// clicks for the others.
type campaignProvider struct {
	failSlug string
}

func (campaignProvider) Name() string { return "campaign" }
func (p campaignProvider) Clicks(_ context.Context, camp domain.Campaign, _, _ time.Time) ([]store.AnalyticsSnapshot, error) {
	if camp.Slug == p.failSlug {
		return nil, errors.New("provider: campaign unknown")
	}
	n := int64(5)
	return []store.AnalyticsSnapshot{{UTMSource: "mastodon", Clicks: &n}}, nil
}

func TestCollectAnalyticsProviderErrorDoesNotStopOtherCampaigns(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	bad := &domain.Campaign{Slug: "bad", Name: "Bad", Active: true}
	good := &domain.Campaign{Slug: "good", Name: "Good", Active: true}
	off := &domain.Campaign{Slug: "off", Name: "Off", Active: false}
	for _, camp := range []*domain.Campaign{bad, good, off} {
		if err := st.CreateCampaign(ctx, camp); err != nil {
			t.Fatal(err)
		}
	}
	c, err := analytics.New(analytics.Config{Store: st, Registry: publish.NewRegistry(), Accounts: resolver{},
		Provider: campaignProvider{failSlug: "bad"}})
	if err != nil {
		t.Fatal(err)
	}
	n, err := c.CollectAnalytics(ctx, now)
	if n != 1 || err == nil {
		t.Fatalf("stored %d, err %v; want 1 and the provider error", n, err)
	}
	rows, err := st.ListAnalyticsSnapshots(ctx, good.ID)
	if err != nil || len(rows) != 1 {
		t.Fatalf("rows: %+v %v", rows, err)
	}
	from, to := analytics.AnalyticsPeriod(now, 24*time.Hour)
	if r := rows[0]; r.CampaignID != good.ID || !r.PeriodStart.Equal(from) || !r.PeriodEnd.Equal(to) {
		t.Fatalf("period or campaign not filled in: %+v", r)
	}
	for _, camp := range []*domain.Campaign{bad, off} {
		if rows, _ := st.ListAnalyticsSnapshots(ctx, camp.ID); len(rows) != 0 {
			t.Fatalf("%s: rows %+v", camp.Slug, rows)
		}
	}

	// The noop provider never touches the store.
	noop, err := analytics.New(analytics.Config{Store: st, Registry: publish.NewRegistry(), Accounts: resolver{}})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := noop.CollectAnalytics(ctx, now.Add(48*time.Hour)); n != 0 || err != nil {
		t.Fatalf("noop: %d %v", n, err)
	}
}

// signalProvider reports each Clicks call and fails while failing is set.
type signalProvider struct {
	mu      sync.Mutex
	failing bool
	calls   chan time.Time
}

func (*signalProvider) Name() string { return "signal" }
func (p *signalProvider) Clicks(_ context.Context, _ domain.Campaign, from, _ time.Time) ([]store.AnalyticsSnapshot, error) {
	p.mu.Lock()
	failing := p.failing
	p.mu.Unlock()
	p.calls <- from
	if failing {
		return nil, errors.New("provider down")
	}
	return nil, nil
}

func (p *signalProvider) setFailing(b bool) { p.mu.Lock(); p.failing = b; p.mu.Unlock() }

// TestRunRetriesFailedAnalyticsWithinAnHour: Run asks the provider again
// after an hour when the step failed, and only after AnalyticsInterval when
// it succeeded.
func TestRunRetriesFailedAnalyticsWithinAnHour(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	start := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	if err := st.CreateCampaign(context.Background(), &domain.Campaign{Slug: "run", Name: "Run", Active: true}); err != nil {
		t.Fatal(err)
	}
	prov := &signalProvider{failing: true, calls: make(chan time.Time, 100)}
	clock := &fakeClock{t: start}
	c, err := analytics.New(analytics.Config{Store: st, Registry: publish.NewRegistry(), Accounts: resolver{},
		Provider: prov, Clock: clock, Interval: 2 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- c.Run(ctx) }()

	expectCall := func(step string) {
		t.Helper()
		select {
		case <-prov.calls:
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: provider not asked", step)
		}
	}
	expectQuiet := func(step string) {
		t.Helper()
		select {
		case <-prov.calls:
			t.Fatalf("%s: provider asked too early", step)
		case <-time.After(50 * time.Millisecond):
		}
	}
	expectCall("first run")
	expectQuiet("before retry")
	clock.Set(start.Add(59 * time.Minute))
	expectQuiet("after 59 minutes")
	prov.setFailing(false)
	clock.Set(start.Add(time.Hour))
	expectCall("retry after an hour")
	clock.Set(start.Add(23 * time.Hour))
	expectQuiet("after success")
	clock.Set(start.Add(25 * time.Hour))
	expectCall("next day")

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run returned %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not stop")
	}
}
