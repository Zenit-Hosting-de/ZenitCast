package schedule_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/review"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/schedule"
)

func rateLimited(after time.Duration) error {
	err := publish.Transient(publish.CodeRateLimit, "Zu viele Anfragen.", nil)
	err.Status, err.RetryAfter = 429, after
	return err
}

// Rate-limited runs with a known retry time are not attempts: an entry the
// platform keeps throttling stays planned instead of failing.
func TestRateLimitedRunsDoNotCountAsAttempts(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	const maxAttempts = 3
	for range maxAttempts + 2 {
		e.conn.Errors = append(e.conn.Errors, rateLimited(time.Hour))
	}
	s := e.service(func(c *schedule.Config) {
		c.Retry = schedule.RetryPolicy{MaxAttempts: maxAttempts, InitialBackoff: time.Minute, Multiplier: 2, MaxBackoff: time.Hour}
	})
	d := e.approvedDraft()
	at := e.clock.Now()
	entries, err := s.Schedule(context.Background(), d.ID, schedule.Request{PlannedAt: &at}, "rita")
	if err != nil {
		t.Fatal(err)
	}
	for i := range maxAttempts + 2 {
		mustTick(t, s)
		if got := e.entry(entries[0].ID); got.Status != domain.SchedulePlanned {
			t.Fatalf("run %d: entry %s, want PLANNED", i+1, got.Status)
		}
		e.clock.Advance(time.Hour + time.Second)
	}
	if n := len(e.conn.Calls()); n != maxAttempts+2 {
		t.Fatalf("calls %d, want %d", n, maxAttempts+2)
	}
	// The throttling is over: the next run publishes.
	mustTick(t, s)
	if got := e.entry(entries[0].ID); got.Status != domain.ScheduleDone {
		t.Fatalf("entry %s, want DONE", got.Status)
	}
}

// After a 429 the account waits: a second due entry of the same account is
// re-planned for the end of the rate limit without calling the platform.
func TestRateLimitGateHoldsOtherEntriesOfAccount(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.conn.Errors = []error{rateLimited(time.Hour)}
	// One worker: the entries run one after the other.
	s := e.service(func(c *schedule.Config) { c.Workers = 1 })
	ctx := context.Background()
	at := e.clock.Now()
	d1, d2 := e.approvedDraft(), e.approvedDraft()
	first, err := s.Schedule(ctx, d1.ID, schedule.Request{PlannedAt: &at}, "rita")
	if err != nil {
		t.Fatal(err)
	}
	later := at.Add(time.Second)
	second, err := s.Schedule(ctx, d2.ID, schedule.Request{PlannedAt: &later}, "rita")
	if err != nil {
		t.Fatal(err)
	}
	e.clock.Advance(time.Second)
	mustTick(t, s)

	if n := len(e.conn.Calls()); n != 1 {
		t.Fatalf("calls %d, want 1", n)
	}
	gate := e.clock.Now().Add(time.Hour) // Retry-After of the 429
	for _, id := range []domain.ScheduleEntry{first[0], second[0]} {
		got := e.entry(id.ID)
		if got.Status != domain.SchedulePlanned {
			t.Fatalf("entry %s, want PLANNED", got.Status)
		}
	}
	if got := e.entry(second[0].ID); !got.PlannedAt.Equal(gate) {
		t.Fatalf("second entry planned at %s, want the end of the rate limit %s", got.PlannedAt, gate)
	}
	pubs, err := e.st.GetPublicationByIdempotencyKey(ctx, schedule.IdempotencyKey(second[0].ID))
	if err == nil {
		t.Fatalf("held entry has a publication: %+v", pubs)
	}
	events, err := e.st.ListReviewEvents(ctx, d2.ID)
	if err != nil {
		t.Fatal(err)
	}
	last := events[len(events)-1]
	if last.Action != review.ActionRequeue || !strings.HasPrefix(last.Comment, "Wartet auf das Rate-Limit von fake bis ") {
		t.Fatalf("last event of the held draft: %+v", last)
	}
}
