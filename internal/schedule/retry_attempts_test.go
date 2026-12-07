package schedule_test

import (
	"context"
	"encoding/json"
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

// Connector state saved during an attempt (publish.Attempt.SaveState) is
// stored with the publication and handed to the next attempt, which may run
// on another instance.
func TestPublishAttemptStatePersisted(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.conn.Errors = []error{publish.Transient(publish.CodeServer, "boom", nil)}
	e.conn.SaveStates = []json.RawMessage{json.RawMessage(`{"createdAt":"x"}`)}
	cfg := func(c *schedule.Config) {
		c.Retry = schedule.RetryPolicy{MaxAttempts: 3, InitialBackoff: time.Minute, Multiplier: 2, MaxBackoff: time.Hour}
	}
	s := e.service(cfg)
	d := e.approvedDraft()
	at := e.clock.Now()
	entries, err := s.Schedule(context.Background(), d.ID, schedule.Request{PlannedAt: &at}, "rita")
	if err != nil {
		t.Fatal(err)
	}
	mustTick(t, s)
	pub, err := e.st.GetPublicationByIdempotencyKey(context.Background(), schedule.IdempotencyKey(entries[0].ID))
	if err != nil {
		t.Fatal(err)
	}
	if string(pub.AttemptState) != `{"createdAt": "x"}` && string(pub.AttemptState) != `{"createdAt":"x"}` {
		t.Fatalf("stored attempt state %s", pub.AttemptState)
	}
	// The retry runs on another scheduler instance.
	e.clock.Advance(time.Hour)
	mustTick(t, e.service(cfg))
	calls := e.conn.Calls()
	if len(calls) != 2 {
		t.Fatalf("calls %d", len(calls))
	}
	if calls[0].Attempt.State != nil {
		t.Fatalf("first attempt state %s", calls[0].Attempt.State)
	}
	var st struct{ CreatedAt string }
	if err := json.Unmarshal(calls[1].Attempt.State, &st); err != nil || st.CreatedAt != "x" {
		t.Fatalf("retry state %s (%v)", calls[1].Attempt.State, err)
	}
}
