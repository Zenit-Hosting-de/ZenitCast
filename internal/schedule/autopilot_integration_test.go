package schedule_test

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/publishtest"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/schedule"
)

type refreshableFake struct {
	*publishtest.Fake
}

func (f *refreshableFake) RefreshToken(_ context.Context, _ publish.Account) (publish.OAuthResult, error) {
	return publish.OAuthResult{}, nil
}

func TestProactiveTokenRefreshWorker(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()

	connRefresh := &refreshableFake{Fake: publishtest.New("oauthplat")}
	connStatic := publishtest.New("staticplat")
	reg := publish.NewRegistry(e.conn, connRefresh, connStatic)

	soon := e.clock.Now().Add(10 * time.Minute)
	later := e.clock.Now().Add(4 * time.Hour)
	accExpiring := &domain.PlatformAccount{Platform: "oauthplat", DisplayName: "Expiring", Status: "connected", TokenExpiresAt: &soon}
	accHealthy := &domain.PlatformAccount{Platform: "oauthplat", DisplayName: "Healthy", Status: "connected", TokenExpiresAt: &later}
	accAuthFail := &domain.PlatformAccount{Platform: "oauthplat", DisplayName: "Revoked", Status: "connected", TokenExpiresAt: &soon}
	accTransient := &domain.PlatformAccount{Platform: "oauthplat", DisplayName: "Flaky", Status: "connected", TokenExpiresAt: &soon}
	accStatic := &domain.PlatformAccount{Platform: "staticplat", DisplayName: "Webhook", Status: "connected", TokenExpiresAt: &soon}
	for _, a := range []*domain.PlatformAccount{accExpiring, accHealthy, accAuthFail, accTransient, accStatic} {
		if err := e.st.CreatePlatformAccount(ctx, a); err != nil {
			t.Fatal(err)
		}
	}

	newExp := e.clock.Now().Add(6 * time.Hour)
	refresher := schedule.TokenRefresherFunc(func(ctx context.Context, acc domain.PlatformAccount) (*time.Time, error) {
		switch acc.ID {
		case accExpiring.ID:
			_ = e.st.UpdatePlatformAccountCredentials(ctx, acc.ID, []byte("new"), []byte("n"), 1, &newExp)
			return &newExp, nil
		case accAuthFail.ID:
			err := publish.Permanent(publish.CodeAuth, "Refresh-Token widerrufen", nil)
			err.Status = http.StatusUnauthorized
			return nil, err
		case accTransient.ID:
			return nil, publish.Transient(publish.CodeNetwork, "Zeitüberschreitung", nil)
		default:
			return &newExp, nil
		}
	})

	svc := e.service(func(c *schedule.Config) {
		c.Registry = reg
		c.TokenRefresher = refresher
		c.TokenRefreshLeadTime = 30 * time.Minute
	})

	summary, err := svc.RefreshExpiringTokens(ctx)
	if err != nil {
		t.Fatalf("RefreshExpiringTokens: %v", err)
	}
	if summary.Refreshed != 1 || summary.Failed != 2 {
		t.Fatalf("summary = %+v, want refreshed=1 failed=2", summary)
	}

	// Revoked account must be marked expired; transient account must stay connected.
	gotAuth, err := e.st.GetPlatformAccount(ctx, accAuthFail.ID)
	if err != nil || gotAuth.Status != "expired" {
		t.Fatalf("accAuthFail status = %q (err=%v), want expired", gotAuth.Status, err)
	}
	gotFlaky, err := e.st.GetPlatformAccount(ctx, accTransient.ID)
	if err != nil || gotFlaky.Status != "connected" {
		t.Fatalf("accTransient status = %q (err=%v), want connected", gotFlaky.Status, err)
	}
	tm := svc.TokenRefreshMetrics()
	if tm.LastRunAt == nil || tm.TotalRefreshed != 1 || tm.TotalFailed != 2 {
		t.Fatalf("metrics = %+v", tm)
	}
}

func TestPrePublishTokenRefresh(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()

	connRefresh := &refreshableFake{Fake: publishtest.New(platform)}
	reg := publish.NewRegistry(connRefresh)

	soon := e.clock.Now().Add(5 * time.Minute)
	if err := e.st.UpdatePlatformAccountCredentials(ctx, e.account.ID, []byte("old"), []byte("n"), 1, &soon); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	tokenVal := "old-token"
	refreshed := false
	svc := e.service(func(c *schedule.Config) {
		c.Registry = reg
		c.PrePublishRefreshWindow = 15 * time.Minute
		c.Accounts = schedule.AccountResolverFunc(func(_ context.Context, p string, _ *uuid.UUID) (publish.Account, error) {
			mu.Lock()
			tv := tokenVal
			mu.Unlock()
			creds, _ := json.Marshal(map[string]string{"accessToken": tv})
			return publish.Account{ID: e.account.ID, Platform: p, DisplayName: "Test", Credentials: creds}, nil
		})
		c.TokenRefresher = schedule.TokenRefresherFunc(func(ctx context.Context, acc domain.PlatformAccount) (*time.Time, error) {
			mu.Lock()
			tokenVal = "fresh-token"
			refreshed = true
			mu.Unlock()
			later := e.clock.Now().Add(2 * time.Hour)
			_ = e.st.UpdatePlatformAccountCredentials(ctx, acc.ID, []byte("new"), []byte("n"), 1, &later)
			return &later, nil
		})
	})

	d := e.approvedDraft()
	at := e.clock.Now()
	if _, err := svc.Schedule(ctx, d.ID, schedule.Request{PlannedAt: &at}, "rita"); err != nil {
		t.Fatal(err)
	}
	mustTick(t, svc)

	if !refreshed {
		t.Fatal("expected pre-publish token refresh to run")
	}
	calls := connRefresh.Calls()
	if len(calls) != 1 || string(calls[0].Account.Credentials) != `{"accessToken":"fresh-token"}` {
		t.Fatalf("publish should have used refreshed credentials, got calls = %+v", calls)
	}
}

func TestSmartRetryQueueAndBatchRetry(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()

	e.conn.Errors = []error{
		publish.Transient(publish.CodeServer, "Vorübergehend nicht erreichbar", nil),
		publish.Permanent(publish.CodeRejected, "Inhalt abgelehnt", nil),
	}
	svc := e.service(func(c *schedule.Config) {
		c.Retry = schedule.RetryPolicy{
			MaxAttempts:    3,
			InitialBackoff: time.Minute,
			Multiplier:     2,
			MaxBackoff:     10 * time.Minute,
			JitterFraction: 0.15,
		}
		c.RetryRand = func() float64 { return 0.5 }
	})

	d := e.approvedDraft()
	at := e.clock.Now()
	entries, err := svc.Schedule(ctx, d.ID, schedule.Request{PlannedAt: &at}, "rita")
	if err != nil {
		t.Fatal(err)
	}
	// First tick: transient error -> entry lands in Redis retry queue.
	mustTick(t, svc)
	rq, err := svc.ListRetryQueue(ctx)
	if err != nil || len(rq) != 1 || rq[0].EntryID != entries[0].ID || rq[0].Attempt != 1 {
		t.Fatalf("retry queue after transient error = %+v (err=%v)", rq, err)
	}

	// Second tick after backoff: permanent error -> cleared from retry queue, listed in failedPublications.
	e.clock.Advance(2 * time.Minute)
	mustTick(t, svc)
	rq, err = svc.ListRetryQueue(ctx)
	if err != nil || len(rq) != 0 {
		t.Fatalf("retry queue should be empty after permanent failure, got %+v", rq)
	}
	st, err := svc.AutopilotStatus(ctx)
	if err != nil {
		t.Fatalf("AutopilotStatus: %v", err)
	}
	if len(st.FailedPublications) != 1 || st.FailedPublications[0].EntryID != entries[0].ID || !st.FailedPublications[0].CanRetry {
		t.Fatalf("unexpected failedPublications: %+v", st.FailedPublications)
	}

	// 1-click batch retry puts entry back to PLANNED.
	batch, err := svc.RetryFailedBatch(ctx, nil, true, "rita")
	if err != nil {
		t.Fatalf("RetryFailedBatch: %v", err)
	}
	if len(batch.Retried) != 1 || batch.Retried[0] != entries[0].ID || len(batch.Failed) != 0 {
		t.Fatalf("unexpected batch result: %+v", batch)
	}
	if got := e.entry(entries[0].ID); got.Status != domain.SchedulePlanned {
		t.Fatalf("entry status after batch retry = %s, want PLANNED", got.Status)
	}
}
