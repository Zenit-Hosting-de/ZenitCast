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

// The scheduler tells connectors whether a Publish call is a first attempt
// or a retry, so that connectors without platform idempotency only look for
// an earlier post on retries.
func TestPublishAttemptInContext(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.conn.Errors = []error{publish.Transient(publish.CodeServer, "boom", nil)}
	s := e.service(func(c *schedule.Config) {
		c.Retry = schedule.RetryPolicy{MaxAttempts: 3, InitialBackoff: time.Minute, Multiplier: 2, MaxBackoff: time.Hour}
	})
	d := e.approvedDraft()
	at := e.clock.Now()
	if _, err := s.Schedule(context.Background(), d.ID, schedule.Request{PlannedAt: &at}, "rita"); err != nil {
		t.Fatal(err)
	}
	mustTick(t, s)
	e.clock.Advance(time.Hour)
	mustTick(t, s)
	calls := e.conn.Calls()
	if len(calls) != 2 {
		t.Fatalf("calls %d", len(calls))
	}
	if calls[0].Attempt.Number != 1 || calls[1].Attempt.Number != 2 {
		t.Fatalf("attempts %+v, %+v", calls[0].Attempt, calls[1].Attempt)
	}
	// Both attempts carry the first attempt's time, so that connectors
	// can ignore posts older than this publication.
	if !calls[0].Attempt.FirstAttemptAt.Equal(at) || !calls[1].Attempt.FirstAttemptAt.Equal(at) {
		t.Fatalf("first attempt times %v, %v, want %v", calls[0].Attempt.FirstAttemptAt, calls[1].Attempt.FirstAttemptAt, at)
	}
}
