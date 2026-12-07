package schedule_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/schedule"
)

// RetryEntry must reset the attempt counter that is kept in Redis while no
// publication exists, so a retried entry gets the full retry budget again.
func TestRetryEntryResetsAttemptCounter(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	resolveErr := true
	s := e.service(func(c *schedule.Config) {
		c.Retry = schedule.RetryPolicy{MaxAttempts: 2, InitialBackoff: time.Minute, Multiplier: 2, MaxBackoff: time.Hour}
		c.Accounts = schedule.AccountResolverFunc(func(_ context.Context, p string, _ *uuid.UUID) (publish.Account, error) {
			if resolveErr {
				return publish.Account{}, publish.Transient(publish.CodeServer, "vault down", nil)
			}
			return publish.Account{ID: e.account.ID, Platform: p, DisplayName: "Test", Credentials: []byte(`{}`)}, nil
		})
	})
	ctx := context.Background()
	d := e.approvedDraft()
	at := e.clock.Now()
	entries, err := s.Schedule(ctx, d.ID, schedule.Request{PlannedAt: &at}, "rita")
	if err != nil {
		t.Fatal(err)
	}
	mustTick(t, s)
	e.clock.Advance(time.Minute)
	mustTick(t, s)
	if en := e.entry(entries[0].ID); en.Status != domain.ScheduleFailed {
		t.Fatalf("entry %s", en.Status)
	}
	if _, err := s.RetryEntry(ctx, entries[0].ID, "rita"); err != nil {
		t.Fatal(err)
	}
	// One more transient failure after the retry is retried with backoff.
	mustTick(t, s)
	if en := e.entry(entries[0].ID); en.Status != domain.SchedulePlanned {
		t.Fatalf("entry after first failure following retry: %s", en.Status)
	}
	resolveErr = false
	e.clock.Advance(time.Hour)
	mustTick(t, s)
	if got := e.draft(d.ID); got.Status != domain.DraftPublished {
		t.Fatalf("draft %s", got.Status)
	}
}
