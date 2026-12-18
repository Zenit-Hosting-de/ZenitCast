package analytics_test

import (
	"context"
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
