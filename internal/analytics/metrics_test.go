package analytics

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

func TestAnalyticsMetrics_NilSafeAndRegistration(t *testing.T) {
	// Nil receiver must never panic.
	var nilM *AnalyticsMetrics
	nilM.ObserveSync("meta", OutcomeOK, time.Second)
	nilM.IncSnapshotsStored("meta")

	// RegisterMetrics(nil) returns (nil, nil).
	m, err := RegisterMetrics(nil)
	if err != nil || m != nil {
		t.Fatalf("RegisterMetrics(nil) = (%v, %v), want (nil, nil)", m, err)
	}

	// Typed nil *prometheus.Registry passed to NewMetrics must not panic.
	var typedNilReg *prometheus.Registry
	unreg := NewMetrics(typedNilReg)
	if unreg == nil {
		t.Fatal("NewMetrics(typedNil) returned nil")
	}
	unreg.ObserveSync("discord", OutcomeEmpty, 25*time.Millisecond)
	unreg.IncSnapshotsStored("discord")

	// Register on real Prometheus registry + verify names & idempotent NewMetrics reuse.
	reg := prometheus.NewRegistry()
	m1, err := RegisterMetrics(reg)
	if err != nil || m1 == nil {
		t.Fatalf("RegisterMetrics(reg) = (%v, %v)", m1, err)
	}
	m2 := NewMetrics(reg) // reuses registered collectors without panicking

	m1.ObserveSync("Meta", OutcomeOK, 150*time.Millisecond)
	m2.ObserveSync("meta", OutcomeRateLimited, 50*time.Millisecond)
	m2.IncSnapshotsStored("meta")

	families, err := reg.Gather()
	if err != nil {
		t.Fatalf("reg.Gather: %v", err)
	}
	found := map[string]bool{}
	var okCount, rlCount, snapCount float64
	var durationCount uint64
	for _, f := range families {
		found[f.GetName()] = true
		switch f.GetName() {
		case "zenitcast_analytics_sync_total":
			for _, metric := range f.GetMetric() {
				labels := map[string]string{}
				for _, lp := range metric.GetLabel() {
					labels[lp.GetName()] = lp.GetValue()
				}
				if labels["platform"] == "meta" && labels["outcome"] == OutcomeOK {
					okCount = metric.GetCounter().GetValue()
				}
				if labels["platform"] == "meta" && labels["outcome"] == OutcomeRateLimited {
					rlCount = metric.GetCounter().GetValue()
				}
			}
		case "zenitcast_analytics_sync_duration_seconds":
			for _, metric := range f.GetMetric() {
				durationCount += metric.GetHistogram().GetSampleCount()
			}
		case "zenitcast_analytics_snapshots_stored_total":
			for _, metric := range f.GetMetric() {
				snapCount += metric.GetCounter().GetValue()
			}
		}
	}
	for _, name := range []string{
		"zenitcast_analytics_sync_total",
		"zenitcast_analytics_sync_duration_seconds",
		"zenitcast_analytics_snapshots_stored_total",
	} {
		if !found[name] {
			t.Errorf("missing expected metric family %q", name)
		}
	}
	if okCount != 1 || rlCount != 1 || snapCount != 1 || durationCount != 2 {
		t.Fatalf("metrics values: ok=%v rl=%v snaps=%v durationCount=%d, want 1/1/1/2",
			okCount, rlCount, snapCount, durationCount)
	}
}

func TestClassifySyncAndResolveErrors(t *testing.T) {
	if got := classifyResolveAccountError(publish.Permanent(publish.CodeAuth, "revoked", nil)); got != OutcomeAuthError {
		t.Fatalf("resolve auth = %q, want %q", got, OutcomeAuthError)
	}
	if got := classifyResolveAccountError(errors.New("token not found")); got != OutcomeMissingToken {
		t.Fatalf("resolve plain = %q, want %q", got, OutcomeMissingToken)
	}
	if got := classifyResolveAccountError(context.DeadlineExceeded); got != OutcomeTimeout {
		t.Fatalf("resolve timeout = %q, want %q", got, OutcomeTimeout)
	}

	cases := []struct {
		name    string
		err     error
		fctxErr error
		want    string
	}{
		{"rate_limited", publish.Transient(publish.CodeRateLimit, "429", nil), nil, OutcomeRateLimited},
		{"auth_error", publish.Permanent(publish.CodeAuth, "401", nil), nil, OutcomeAuthError},
		{"missing_token", publish.Permanent(publish.CodeInvalidAccount, "no token", nil), nil, OutcomeMissingToken},
		{"not_found", publish.Permanent(publish.CodeNotFound, "404", nil), nil, OutcomeNotFound},
		{"timeout_err", context.DeadlineExceeded, nil, OutcomeTimeout},
		{"timeout_ctx", errors.New("canceled"), context.DeadlineExceeded, OutcomeTimeout},
		{"generic_error", publish.Transient(publish.CodeServer, "500", nil), nil, OutcomeError},
	}
	for _, tc := range cases {
		if got := classifySyncError(tc.err, tc.fctxErr); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestCollectorFailResilienceUnits(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	pubAt := now.Add(-time.Hour)
	c := &Collector{
		cfg: Config{
			Checkpoints: DefaultCheckpoints,
			Interval:    10 * time.Second, // intentionally < 60s
			MaxBackoff:  30 * time.Second,
		},
		pubs:     map[uuid.UUID]backoff{},
		accounts: map[accountKey]time.Time{},
	}

	// 1. Rate limit enforces >= 60s minimum floor even with 10s Interval and 5s RetryAfter.
	p1 := &domain.Publication{ID: uuid.New(), Platform: "meta", AccountID: uuid.New(), PublishedAt: &pubAt}
	k1 := accountKey{p1.Platform, p1.AccountID}
	c.fail(p1, k1, &publish.Error{Kind: publish.KindTransient, Code: publish.CodeRateLimit, RetryAfter: 5 * time.Second}, now)
	if got := c.accounts[k1].Sub(now); got < minRateLimitBackoff {
		t.Fatalf("rate-limit account backoff = %s, want >= %s", got, minRateLimitBackoff)
	}
	if got := c.pubs[p1.ID].until.Sub(now); got < minRateLimitBackoff {
		t.Fatalf("rate-limit pub backoff = %s, want >= %s", got, minRateLimitBackoff)
	}

	// 2. Rate limit respects later publish.RetryAt.
	p2 := &domain.Publication{ID: uuid.New(), Platform: "discord", AccountID: uuid.New(), PublishedAt: &pubAt}
	k2 := accountKey{p2.Platform, p2.AccountID}
	retryAt := now.Add(5 * time.Minute)
	c.fail(p2, k2, &publish.Error{Kind: publish.KindTransient, Code: publish.CodeRateLimit, RetryAt: retryAt}, now)
	if !c.accounts[k2].Equal(retryAt) {
		t.Fatalf("account backoff = %v, want RetryAt %v", c.accounts[k2], retryAt)
	}

	// 3. Deleted post (CodeNotFound) defers past the last checkpoint (30d + 24h after pubAt).
	p3 := &domain.Publication{ID: uuid.New(), Platform: "meta", AccountID: uuid.New(), PublishedAt: &pubAt}
	k3 := accountKey{p3.Platform, p3.AccountID}
	c.fail(p3, k3, publish.Permanent(publish.CodeNotFound, "deleted", nil), now)
	wantUntil := pubAt.Add(DefaultCheckpoints[len(DefaultCheckpoints)-1] + 24*time.Hour)
	if !c.pubs[p3.ID].until.Equal(wantUntil) {
		t.Fatalf("deleted post until = %v, want %v (past last checkpoint)", c.pubs[p3.ID].until, wantUntil)
	}

	// 4. Missing/invalid token during ResolveAccount blocks the whole account for authBackoff.
	p4 := &domain.Publication{ID: uuid.New(), Platform: "meta", AccountID: uuid.New(), PublishedAt: &pubAt}
	k4 := accountKey{p4.Platform, p4.AccountID}
	c.failAccountAuth(p4, k4, errors.New("missing token"), now)
	if got := c.accounts[k4].Sub(now); got < authBackoff {
		t.Fatalf("resolve-account backoff = %s, want >= %s", got, authBackoff)
	}
	if !c.blocked(uuid.New(), k4, now.Add(30*time.Minute)) {
		t.Fatal("expected sibling publication on same account to be blocked during authBackoff")
	}
}
