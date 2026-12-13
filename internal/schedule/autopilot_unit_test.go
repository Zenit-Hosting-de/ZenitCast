package schedule

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

func TestRetryPolicyBackoffWithJitter(t *testing.T) {
	p := RetryPolicy{
		MaxAttempts:    5,
		InitialBackoff: 100 * time.Second,
		Multiplier:     2,
		MaxBackoff:     10 * time.Minute,
		JitterFraction: 0.15,
	}
	// r=0.5 -> factor 1.0 (exact base backoff)
	if got := p.BackoffWithRand(1, func() float64 { return 0.5 }); got != 100*time.Second {
		t.Fatalf("r=0.5 attempt 1 = %s, want 100s", got)
	}
	// r=0.0 -> factor 0.85
	if got := p.BackoffWithRand(1, func() float64 { return 0.0 }); got != 85*time.Second {
		t.Fatalf("r=0.0 attempt 1 = %s, want 85s", got)
	}
	// r=0.999999 -> factor ~1.15
	gotHigh := p.BackoffWithRand(1, func() float64 { return 0.999999 })
	if gotHigh < 114*time.Second || gotHigh > 115*time.Second {
		t.Fatalf("r=1.0 attempt 1 = %s, want ~115s", gotHigh)
	}
	// Attempt 2 base = 200s, r=0.0 -> 170s
	if got := p.BackoffWithRand(2, func() float64 { return 0.0 }); got != 170*time.Second {
		t.Fatalf("r=0.0 attempt 2 = %s, want 170s", got)
	}
	// JitterFraction > 0.5 is clamped to 0.5.
	pExtreme := RetryPolicy{InitialBackoff: 100 * time.Second, Multiplier: 2, MaxBackoff: time.Hour, JitterFraction: 0.9}
	if got := pExtreme.BackoffWithRand(1, func() float64 { return 0.0 }); got != 50*time.Second {
		t.Fatalf("clamped jitter r=0.0 = %s, want 50s", got)
	}
}

func TestRetryQueueAndRateLimitsRedis(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	now := time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC)
	svc := &Service{
		cfg: Config{
			Redis:  rdb,
			Prefix: "zctest:",
			Clock:  ClockFunc(func() time.Time { return now }),
		},
		accountRefresh: map[uuid.UUID]accountRefreshInfo{},
	}
	svc.cfg.defaults()

	ctx := context.Background()
	e1, e2 := uuid.New(), uuid.New()
	d1, d2 := uuid.New(), uuid.New()
	acc1, acc2 := uuid.New(), uuid.New()

	svc.setRetryQueueEntry(ctx, RetryQueueEntry{
		EntryID: e2, DraftID: d2, Platform: domain.PlatformX, AccountID: &acc2,
		Excerpt: "Späterer Retry", Attempt: 2, MaxAttempts: 5,
		NextRetryAt: now.Add(10 * time.Minute), RateLimited: true, ErrorCode: publish.CodeRateLimit, LastError: "429",
	})
	svc.setRetryQueueEntry(ctx, RetryQueueEntry{
		EntryID: e1, DraftID: d1, Platform: domain.PlatformLinkedIn, AccountID: &acc1,
		Excerpt: "Früherer Retry", Attempt: 1, MaxAttempts: 5,
		NextRetryAt: now.Add(2 * time.Minute), RateLimited: false, ErrorCode: publish.CodeServer, LastError: "503",
	})

	queue, err := svc.ListRetryQueue(ctx)
	if err != nil {
		t.Fatalf("ListRetryQueue: %v", err)
	}
	if len(queue) != 2 || queue[0].EntryID != e1 || queue[1].EntryID != e2 {
		t.Fatalf("unexpected retry queue order/contents: %+v", queue)
	}

	svc.clearRetryQueueEntry(ctx, e1)
	queue, err = svc.ListRetryQueue(ctx)
	if err != nil {
		t.Fatalf("ListRetryQueue after clear: %v", err)
	}
	if len(queue) != 1 || queue[0].EntryID != e2 {
		t.Fatalf("expected only e2 remaining, got %+v", queue)
	}

	// Active vs expired rate-limit gates.
	svc.setRateLimitGate(ctx, domain.PlatformX, acc2, now.Add(20*time.Minute))
	svc.setRateLimitGate(ctx, domain.PlatformReddit, acc1, now.Add(5*time.Minute))
	// Manually store an already-expired timestamp to verify filtering.
	_ = rdb.Set(ctx, svc.rateLimitGateKey(domain.PlatformBluesky, uuid.New()), now.Add(-time.Minute).Unix(), time.Minute).Err()

	gates, err := svc.ListActiveRateLimits(ctx)
	if err != nil {
		t.Fatalf("ListActiveRateLimits: %v", err)
	}
	if len(gates) != 2 || gates[0].Platform != domain.PlatformReddit || gates[1].Platform != domain.PlatformX {
		t.Fatalf("unexpected active rate limits: %+v", gates)
	}
}

func TestTokenRefreshHeuristicsAndMetrics(t *testing.T) {
	now := time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC)
	svc := &Service{
		cfg: Config{
			Clock:                ClockFunc(func() time.Time { return now }),
			TokenRefreshLeadTime: 30 * time.Minute,
			TokenRefresher:       TokenRefresherFunc(func(context.Context, domain.PlatformAccount) (*time.Time, error) { return nil, nil }),
		},
		accountRefresh: map[uuid.UUID]accountRefreshInfo{},
	}
	svc.cfg.defaults()

	soon := now.Add(15 * time.Minute)
	later := now.Add(2 * time.Hour)
	past := now.Add(-5 * time.Minute)

	if !svc.needsProactiveRefresh(domain.PlatformAccount{Status: "connected", TokenExpiresAt: &soon}, now) {
		t.Fatal("account expiring in 15m should need refresh")
	}
	if !svc.needsProactiveRefresh(domain.PlatformAccount{Status: "connected", TokenExpiresAt: &past}, now) {
		t.Fatal("connected account with past expiry should need refresh")
	}
	if svc.needsProactiveRefresh(domain.PlatformAccount{Status: "connected", TokenExpiresAt: &later}, now) {
		t.Fatal("account expiring in 2h should not need proactive refresh")
	}
	if svc.needsProactiveRefresh(domain.PlatformAccount{Status: "connected", TokenExpiresAt: nil}, now) {
		t.Fatal("account without expiry should not need proactive refresh")
	}
	if svc.needsProactiveRefresh(domain.PlatformAccount{Status: accountExpired, TokenExpiresAt: &soon}, now) {
		t.Fatal("already expired account should be skipped in proactive sweep")
	}

	id := uuid.New()
	svc.recordAccountRefresh(id, &now, "")
	snap := svc.accountRefreshSnapshot()
	if info, ok := snap[id]; !ok || info.lastRefreshedAt == nil || !info.lastRefreshedAt.Equal(now) || info.lastError != "" {
		t.Fatalf("unexpected account refresh snapshot: %+v", snap)
	}

	tm := svc.TokenRefreshMetrics()
	if !tm.Enabled || tm.LeadTimeSeconds != 1800 {
		t.Fatalf("unexpected token refresh metrics: %+v", tm)
	}

	if got := textExcerpt("  Hallo   Welt  ", 50); got != "Hallo Welt" {
		t.Fatalf("textExcerpt = %q", got)
	}
	if got := textExcerpt("1234567890", 6); got != "12345…" {
		t.Fatalf("textExcerpt truncated = %q", got)
	}
}
