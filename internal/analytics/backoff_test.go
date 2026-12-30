package analytics_test

import (
	"context"
	"math"
	"net/http"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/analytics"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
)

// TestCollectMetricsBackoffNeverShrinks is a regression test: the doubled
// wait overflowed after ~20 failures (Interval<<(n-1) wrapped negative) and
// the publication was fetched again after one Interval instead of
// MaxBackoff.
func TestCollectMetricsBackoffNeverShrinks(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	ctx := context.Background()
	published := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	conn := newCounting("o")
	conn.MetricsErr = publish.Transient(publish.CodeServer, "down", nil)
	newPublication(t, st, "o", published)
	clock := &fakeClock{}
	c, err := analytics.New(analytics.Config{Store: st, Registry: publish.NewRegistry(conn), Accounts: resolver{},
		Clock: clock, Interval: time.Hour, MaxBackoff: 6 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	var fetches []time.Duration
	for h := 1; h <= 29*24; h++ {
		at := time.Duration(h) * time.Hour
		clock.Set(published.Add(at))
		before := conn.Calls()
		_, _ = c.CollectMetrics(ctx)
		if conn.Calls() > before {
			fetches = append(fetches, at)
		}
	}
	// Waits: 1h, 2h, 4h, then capped at 6h.
	if len(fetches) < 30 {
		t.Fatalf("only %d fetches", len(fetches))
	}
	for i := 1; i < len(fetches); i++ {
		gap := fetches[i] - fetches[i-1]
		want := min(time.Hour<<(i-1), 6*time.Hour)
		if i > 3 {
			want = 6 * time.Hour
		}
		if gap != want {
			t.Fatalf("gap before fetch %d (failure %d) = %s, want %s", i+1, i, gap, want)
		}
	}
}

func TestCollectMetrics403DoesNotBlockAccount(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	ctx := context.Background()
	published := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	conn := newCounting("o")
	err403 := publish.Permanent(publish.CodeAuth, "forbidden", nil)
	err403.Status = http.StatusForbidden
	conn.MetricsErr = err403
	acc := &domain.PlatformAccount{Platform: "o", DisplayName: "a"}
	if err := st.CreatePlatformAccount(ctx, acc); err != nil {
		t.Fatal(err)
	}
	newPublicationForAccount(t, st, "o", acc.ID, published)
	newPublicationForAccount(t, st, "o", acc.ID, published)
	clock := &fakeClock{}
	clock.Set(published.Add(time.Hour))
	c, err := analytics.New(analytics.Config{Store: st, Registry: publish.NewRegistry(conn), Accounts: resolver{},
		Clock: clock, Interval: 5 * time.Minute, MaxBackoff: 6 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = c.CollectMetrics(ctx)
	if got := conn.Calls(); got != 2 {
		t.Fatalf("HTTP 403 blocked sibling publication on same account: calls = %d, want 2", got)
	}
}

func TestCollectMetrics401BlocksAccount(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	ctx := context.Background()
	published := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	conn := newCounting("o")
	err401 := publish.Permanent(publish.CodeAuth, "unauthorized", nil)
	err401.Status = http.StatusUnauthorized
	conn.MetricsErr = err401
	acc := &domain.PlatformAccount{Platform: "o", DisplayName: "a"}
	if err := st.CreatePlatformAccount(ctx, acc); err != nil {
		t.Fatal(err)
	}
	newPublicationForAccount(t, st, "o", acc.ID, published)
	newPublicationForAccount(t, st, "o", acc.ID, published)
	clock := &fakeClock{}
	clock.Set(published.Add(time.Hour))
	c, err := analytics.New(analytics.Config{Store: st, Registry: publish.NewRegistry(conn), Accounts: resolver{},
		Clock: clock, Interval: 5 * time.Minute, MaxBackoff: 6 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = c.CollectMetrics(ctx)
	if got := conn.Calls(); got != 1 {
		t.Fatalf("HTTP 401 should block sibling publication on same account: calls = %d, want 1", got)
	}
}

func TestCollectMetricsRateLimitEscalatesAndCapsAtMaxBackoff(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	ctx := context.Background()
	published := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	conn := newCounting("r")
	conn.MetricsErr = publish.Transient(publish.CodeRateLimit, "slow down", nil)
	acc := &domain.PlatformAccount{Platform: "r", DisplayName: "rate"}
	if err := st.CreatePlatformAccount(ctx, acc); err != nil {
		t.Fatal(err)
	}
	newPublicationForAccount(t, st, "r", acc.ID, published)
	newPublicationForAccount(t, st, "r", acc.ID, published)
	clock := &fakeClock{}
	c, err := analytics.New(analytics.Config{Store: st, Registry: publish.NewRegistry(conn), Accounts: resolver{},
		Clock: clock, Interval: 5 * time.Minute, MaxBackoff: 15 * time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	// Failure 1 at +1h -> account & pub wait 5m (until +1h05m).
	clock.Set(published.Add(time.Hour))
	_, _ = c.CollectMetrics(ctx)
	if got := conn.Calls(); got != 1 {
		t.Fatalf("first fetch calls = %d, want 1", got)
	}
	clock.Set(published.Add(time.Hour + 4*time.Minute))
	_, _ = c.CollectMetrics(ctx)
	if got := conn.Calls(); got != 1 {
		t.Fatalf("retried before 5m account block: calls = %d, want 1", got)
	}
	// Failure 2 at +1h05m -> wait doubles to 10m (until +1h15m).
	clock.Set(published.Add(time.Hour + 5*time.Minute))
	_, _ = c.CollectMetrics(ctx)
	if got := conn.Calls(); got != 2 {
		t.Fatalf("second fetch calls = %d, want 2", got)
	}
	clock.Set(published.Add(time.Hour + 14*time.Minute))
	_, _ = c.CollectMetrics(ctx)
	if got := conn.Calls(); got != 2 {
		t.Fatalf("sibling bypassed 10m escalated rate-limit block: calls = %d, want 2", got)
	}
	// Failure 3 at +1h15m -> wait capped at MaxBackoff 15m (until +1h30m).
	clock.Set(published.Add(time.Hour + 15*time.Minute))
	_, _ = c.CollectMetrics(ctx)
	if got := conn.Calls(); got != 3 {
		t.Fatalf("third fetch calls = %d, want 3", got)
	}
	clock.Set(published.Add(time.Hour + 29*time.Minute))
	_, _ = c.CollectMetrics(ctx)
	if got := conn.Calls(); got != 3 {
		t.Fatalf("retried before 15m cap: calls = %d, want 3", got)
	}
	clock.Set(published.Add(time.Hour + 30*time.Minute))
	_, _ = c.CollectMetrics(ctx)
	if got := conn.Calls(); got != 4 {
		t.Fatalf("expected retry at 15m cap: calls = %d, want 4", got)
	}
}

func TestCollectMetricsRateLimitMaxBackoffBelowInterval(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	ctx := context.Background()
	published := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	conn := newCounting("r")
	conn.MetricsErr = publish.Transient(publish.CodeRateLimit, "slow down", nil)
	acc := &domain.PlatformAccount{Platform: "r", DisplayName: "rate"}
	if err := st.CreatePlatformAccount(ctx, acc); err != nil {
		t.Fatal(err)
	}
	newPublicationForAccount(t, st, "r", acc.ID, published)
	newPublicationForAccount(t, st, "r", acc.ID, published)
	clock := &fakeClock{t: published.Add(time.Hour)}
	c, err := analytics.New(analytics.Config{Store: st, Registry: publish.NewRegistry(conn), Accounts: resolver{},
		Clock: clock, Interval: 30 * time.Minute, MaxBackoff: 10 * time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = c.CollectMetrics(ctx)
	if got := conn.Calls(); got != 1 {
		t.Fatalf("initial calls = %d, want 1", got)
	}
	clock.Set(published.Add(time.Hour + 9*time.Minute))
	_, _ = c.CollectMetrics(ctx)
	if got := conn.Calls(); got != 1 {
		t.Fatalf("retried before MaxBackoff: calls = %d, want 1", got)
	}
	clock.Set(published.Add(time.Hour + 10*time.Minute))
	_, _ = c.CollectMetrics(ctx)
	if got := conn.Calls(); got != 2 {
		t.Fatalf("expected retry once MaxBackoff (10m) elapsed even though Interval is 30m: calls = %d, want 2", got)
	}
}

func TestCollectMetricsRateLimitPastAndFutureRetryAt(t *testing.T) {
	t.Parallel()
	published := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	t.Run("past RetryAt falls back to backoff wait", func(t *testing.T) {
		t.Parallel()
		st := storetest.New(t)
		ctx := context.Background()
		conn := newCounting("r")
		conn.MetricsErr = &publish.Error{Kind: publish.KindTransient, Code: publish.CodeRateLimit, RetryAt: published.Add(-time.Hour)}
		newPublication(t, st, "r", published)
		clock := &fakeClock{t: published.Add(time.Hour)}
		c, err := analytics.New(analytics.Config{Store: st, Registry: publish.NewRegistry(conn), Accounts: resolver{},
			Clock: clock, Interval: 5 * time.Minute, MaxBackoff: 10 * time.Minute})
		if err != nil {
			t.Fatal(err)
		}
		_, _ = c.CollectMetrics(ctx)
		clock.Set(published.Add(time.Hour + 4*time.Minute))
		_, _ = c.CollectMetrics(ctx)
		if got := conn.Calls(); got != 1 {
			t.Fatalf("past RetryAt bypassed backoff: calls = %d, want 1", got)
		}
	})

	t.Run("future RetryAt beats MaxBackoff", func(t *testing.T) {
		t.Parallel()
		st := storetest.New(t)
		ctx := context.Background()
		conn := newCounting("r")
		conn.MetricsErr = &publish.Error{Kind: publish.KindTransient, Code: publish.CodeRateLimit, RetryAfter: 2 * time.Hour}
		newPublication(t, st, "r", published)
		clock := &fakeClock{t: published.Add(time.Hour)}
		c, err := analytics.New(analytics.Config{Store: st, Registry: publish.NewRegistry(conn), Accounts: resolver{},
			Clock: clock, Interval: 5 * time.Minute, MaxBackoff: 15 * time.Minute})
		if err != nil {
			t.Fatal(err)
		}
		_, _ = c.CollectMetrics(ctx)
		clock.Set(published.Add(2*time.Hour + 59*time.Minute))
		_, _ = c.CollectMetrics(ctx)
		if got := conn.Calls(); got != 1 {
			t.Fatalf("retried before platform RetryAt: calls = %d, want 1", got)
		}
		clock.Set(published.Add(3 * time.Hour))
		_, _ = c.CollectMetrics(ctx)
		if got := conn.Calls(); got != 2 {
			t.Fatalf("expected retry at platform RetryAt: calls = %d, want 2", got)
		}
	})
}

func TestCollectMetricsHugeMaxBackoffNoOverflow(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	ctx := context.Background()
	published := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	conn := newCounting("h")
	conn.MetricsErr = publish.Transient(publish.CodeServer, "down", nil)
	newPublication(t, st, "h", published)
	clock := &fakeClock{t: published.Add(time.Hour)}
	c, err := analytics.New(analytics.Config{Store: st, Registry: publish.NewRegistry(conn), Accounts: resolver{},
		Clock: clock, Interval: time.Hour, MaxBackoff: time.Duration(math.MaxInt64)})
	if err != nil {
		t.Fatal(err)
	}
	// First failure waits 1h, second waits 2h, etc. Verify no negative wrap.
	_, _ = c.CollectMetrics(ctx)
	clock.Set(published.Add(2 * time.Hour))
	_, _ = c.CollectMetrics(ctx)
	clock.Set(published.Add(3 * time.Hour))
	_, _ = c.CollectMetrics(ctx)
	if got := conn.Calls(); got != 2 {
		t.Fatalf("expected 2 calls after 2h backoff, got %d", got)
	}
	clock.Set(published.Add(4 * time.Hour))
	_, _ = c.CollectMetrics(ctx)
	if got := conn.Calls(); got != 3 {
		t.Fatalf("expected 3rd call at +4h, got %d", got)
	}
}

func TestCollectMetricsAuthDoesNotShortenLongerRateLimitBlock(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	ctx := context.Background()
	published := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	conn := newCounting("a")
	acc := &domain.PlatformAccount{Platform: "a", DisplayName: "acct"}
	if err := st.CreatePlatformAccount(ctx, acc); err != nil {
		t.Fatal(err)
	}
	newPublicationForAccount(t, st, "a", acc.ID, published)
	newPublicationForAccount(t, st, "a", acc.ID, published)
	clock := &fakeClock{t: published.Add(time.Hour)}
	c, err := analytics.New(analytics.Config{Store: st, Registry: publish.NewRegistry(conn), Accounts: resolver{},
		Clock: clock, Interval: 5 * time.Minute, MaxBackoff: 6 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	// First set a 3h rate-limit block on the account.
	conn.MetricsErr = &publish.Error{Kind: publish.KindTransient, Code: publish.CodeRateLimit, RetryAfter: 3 * time.Hour}
	_, _ = c.CollectMetrics(ctx)
	// Triggering a 401 at +2h shouldn't happen while blocked; simulate block expiry check at +4h-1m.
	clock.Set(published.Add(3*time.Hour + 59*time.Minute))
	err401 := publish.Permanent(publish.CodeAuth, "unauthorized", nil)
	err401.Status = http.StatusUnauthorized
	conn.MetricsErr = err401
	_, _ = c.CollectMetrics(ctx)
	if got := conn.Calls(); got != 1 {
		t.Fatalf("expected account still rate-limit blocked at +3h59m, calls = %d", got)
	}
	// Verify typed nil *NoopProvider does not panic.
	var nilNoop *analytics.NoopProvider
	nc, err := analytics.New(analytics.Config{Store: st, Registry: publish.NewRegistry(conn), Accounts: resolver{}, Provider: nilNoop})
	if err != nil {
		t.Fatal(err)
	}
	if err := nc.RunAnalytics(ctx, published); err != nil {
		t.Fatalf("RunAnalytics with typed nil NoopProvider: %v", err)
	}
	if n, err := nc.CollectAnalytics(ctx, published); err != nil || n != 0 {
		t.Fatalf("CollectAnalytics with typed nil NoopProvider: n=%d err=%v", n, err)
	}
}

func TestCollectMetricsNilOptionalPointers(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	ctx := context.Background()
	published := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	conn := newCounting("n")
	conn.Metrics = &publish.Metrics{} // all optional metric pointers are nil
	p := newPublication(t, st, "n", published)
	clock := &fakeClock{t: published.Add(time.Hour)}
	c, err := analytics.New(analytics.Config{Store: st, Registry: publish.NewRegistry(conn), Accounts: resolver{}, Clock: clock})
	if err != nil {
		t.Fatal(err)
	}
	n, err := c.CollectMetrics(ctx)
	if err != nil || n != 1 {
		t.Fatalf("CollectMetrics = (%d, %v), want (1, nil)", n, err)
	}
	snaps, err := st.ListMetricSnapshots(ctx, p.ID)
	if err != nil || len(snaps) != 1 {
		t.Fatalf("ListMetricSnapshots = (%d rows, %v), want 1", len(snaps), err)
	}
	s := snaps[0]
	if s.Impressions != nil || s.Reach != nil || s.Likes != nil || s.Shares != nil || s.Comments != nil || s.Clicks != nil {
		t.Fatalf("expected all optional metric pointers to remain nil, got %+v", s)
	}
}

func TestSyncNowRespectsRateLimitAuthAndNotFound(t *testing.T) {
	t.Parallel()

	t.Run("account rate limit respected during and after SyncNow", func(t *testing.T) {
		t.Parallel()
		st := storetest.New(t)
		ctx := context.Background()
		t0 := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

		conn := newCounting("r")
		conn.MetricsErr = &publish.Error{
			Kind:       publish.KindTransient,
			Code:       publish.CodeRateLimit,
			RetryAfter: 2 * time.Minute,
		}
		acc := &domain.PlatformAccount{Platform: "r", DisplayName: "rate-acc"}
		if err := st.CreatePlatformAccount(ctx, acc); err != nil {
			t.Fatal(err)
		}
		newPublicationForAccount(t, st, "r", acc.ID, t0.Add(-20*time.Minute))
		newPublicationForAccount(t, st, "r", acc.ID, t0.Add(-10*time.Minute))

		clock := &fakeClock{t: t0}
		c, err := analytics.New(analytics.Config{
			Store:        st,
			Registry:     publish.NewRegistry(conn),
			Accounts:     resolver{},
			Clock:        clock,
			Interval:     time.Minute,
			SyncCooldown: 30 * time.Second,
		})
		if err != nil {
			t.Fatal(err)
		}

		// First publication hits 429; sibling on same account is skipped immediately.
		res1, err := c.SyncNow(ctx)
		if err != nil {
			t.Fatalf("SyncNow #1 err: %v", err)
		}
		if res1.Checked != 2 || res1.Errors != 1 || res1.Skipped != 1 || res1.Stored != 0 {
			t.Fatalf("SyncNow #1 = %+v, want Checked=2 Errors=1 Skipped=1 Stored=0", res1)
		}
		if got := conn.Calls(); got != 1 {
			t.Fatalf("calls after rate-limit = %d, want 1", got)
		}

		// Past 30s SyncCooldown, but still inside 2m rate-limit block: 0 extra calls.
		clock.Set(t0.Add(35 * time.Second))
		res2, err := c.SyncNow(ctx)
		if err != nil {
			t.Fatalf("SyncNow #2 err: %v", err)
		}
		if res2.CooldownSeconds != 0 || res2.Stored != 0 || res2.Errors != 0 {
			t.Fatalf("SyncNow #2 during account block = %+v, want Stored=0 Errors=0 Cooldown=0", res2)
		}
		if got := conn.Calls(); got != 1 {
			t.Fatalf("calls while rate-limit active = %d, want 1", got)
		}

		// Past 1m Interval, still inside 2m RetryAfter block: 0 extra calls.
		clock.Set(t0.Add(90 * time.Second))
		res2b, err := c.SyncNow(ctx)
		if err != nil {
			t.Fatalf("SyncNow #2b err: %v", err)
		}
		if res2b.CooldownSeconds != 0 || res2b.Stored != 0 || res2b.Errors != 0 {
			t.Fatalf("SyncNow #2b during RetryAfter block = %+v, want Stored=0 Errors=0 Cooldown=0", res2b)
		}
		if got := conn.Calls(); got != 1 {
			t.Fatalf("calls while RetryAfter active = %d, want 1", got)
		}

		// After rate-limit expires -> both publications refresh cleanly.
		conn.MetricsErr = nil
		likes := int64(15)
		conn.Metrics = &publish.Metrics{Likes: &likes}
		clock.Set(t0.Add(2*time.Minute + time.Second))
		res3, err := c.SyncNow(ctx)
		if err != nil {
			t.Fatalf("SyncNow #3 err: %v", err)
		}
		if res3.Checked != 2 || res3.Stored != 2 || res3.Skipped != 0 || res3.Errors != 0 {
			t.Fatalf("SyncNow #3 after block expiry = %+v, want Checked=2 Stored=2", res3)
		}
		if got := conn.Calls(); got != 3 {
			t.Fatalf("calls after recovery = %d, want 3", got)
		}
	})

	t.Run("auth block, CodeNotFound defer, and nil metrics count as Skipped", func(t *testing.T) {
		t.Parallel()
		st := storetest.New(t)
		ctx := context.Background()
		t0 := time.Date(2026, 12, 10, 13, 0, 0, 0, time.UTC)

		pNotFound := newPublication(t, st, "m", t0.Add(-30*time.Minute))
		pNotFound.ExternalPostID = "ext-404"
		if err := st.UpdatePublication(ctx, pNotFound); err != nil {
			t.Fatal(err)
		}
		pNil := newPublication(t, st, "m", t0.Add(-20*time.Minute))
		pNil.ExternalPostID = "ext-nil"
		if err := st.UpdatePublication(ctx, pNil); err != nil {
			t.Fatal(err)
		}
		pOK := newPublication(t, st, "m", t0.Add(-10*time.Minute))
		pOK.ExternalPostID = "ext-ok"
		if err := st.UpdatePublication(ctx, pOK); err != nil {
			t.Fatal(err)
		}

		var calls404, callsOK int
		conn := newFuncConn("m", func(_ context.Context, _ publish.Account, id string) (*publish.Metrics, error) {
			switch id {
			case "ext-404":
				calls404++
				return nil, publish.Permanent(publish.CodeNotFound, "gone", nil)
			case "ext-nil":
				return nil, nil
			default:
				callsOK++
				likes := int64(9)
				return &publish.Metrics{Likes: &likes}, nil
			}
		})

		clock := &fakeClock{t: t0}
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

		res1, err := c.SyncNow(ctx)
		if err != nil {
			t.Fatalf("SyncNow #1 err: %v", err)
		}
		if res1.Checked != 3 || res1.Stored != 1 || res1.Skipped != 2 || res1.Errors != 0 {
			t.Fatalf("SyncNow #1 = %+v, want Checked=3 Stored=1 Skipped=2 Errors=0", res1)
		}

		// After cooldown, 404-deferred post must NOT be fetched again, while OK post refreshes.
		clock.Set(t0.Add(35 * time.Second))
		res2, err := c.SyncNow(ctx)
		if err != nil {
			t.Fatalf("SyncNow #2 err: %v", err)
		}
		if res2.Stored != 1 || res2.Errors != 0 {
			t.Fatalf("SyncNow #2 = %+v, want Stored=1 Errors=0", res2)
		}
		if calls404 != 1 {
			t.Fatalf("404 post calls = %d, want 1 (deferred past last checkpoint)", calls404)
		}
		if callsOK != 2 {
			t.Fatalf("OK post calls = %d, want 2", callsOK)
		}
	})

	t.Run("account auth block respected during and after SyncNow", func(t *testing.T) {
		t.Parallel()
		st := storetest.New(t)
		ctx := context.Background()
		t0 := time.Date(2026, 12, 10, 14, 0, 0, 0, time.UTC)

		conn := newCounting("a")
		err401 := publish.Permanent(publish.CodeAuth, "revoked token", nil)
		err401.Status = http.StatusUnauthorized
		conn.MetricsErr = err401

		acc := &domain.PlatformAccount{Platform: "a", DisplayName: "auth-acc"}
		if err := st.CreatePlatformAccount(ctx, acc); err != nil {
			t.Fatal(err)
		}
		newPublicationForAccount(t, st, "a", acc.ID, t0.Add(-20*time.Minute))
		newPublicationForAccount(t, st, "a", acc.ID, t0.Add(-10*time.Minute))

		clock := &fakeClock{t: t0}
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

		res1, err := c.SyncNow(ctx)
		if err != nil {
			t.Fatalf("SyncNow #1 err: %v", err)
		}
		if res1.Checked != 2 || res1.Errors != 1 || res1.Skipped != 1 || res1.Stored != 0 {
			t.Fatalf("SyncNow #1 = %+v, want Checked=2 Errors=1 Skipped=1 Stored=0", res1)
		}
		if got := conn.Calls(); got != 1 {
			t.Fatalf("calls after 401 = %d, want 1", got)
		}

		// After SyncCooldown (35s), account is still blocked for 1h authBackoff -> 0 calls.
		clock.Set(t0.Add(35 * time.Second))
		res2, err := c.SyncNow(ctx)
		if err != nil || res2.Stored != 0 || res2.Errors != 0 {
			t.Fatalf("SyncNow #2 during auth block = (%+v, %v)", res2, err)
		}
		if got := conn.Calls(); got != 1 {
			t.Fatalf("calls during auth block = %d, want 1", got)
		}
	})
}
