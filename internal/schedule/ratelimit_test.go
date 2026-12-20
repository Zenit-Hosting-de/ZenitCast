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

type hookConnector struct {
	publish.Connector
	beforePublish func(context.Context)
}

func (h hookConnector) Publish(ctx context.Context, acc publish.Account, c publish.PostContent, key string) (publish.PublishResult, error) {
	if h.beforePublish != nil {
		h.beforePublish(ctx)
	}
	return h.Connector.Publish(ctx, acc, c, key)
}

// A shorter rate-limit response must not shorten an existing gate, while a
// longer one must extend it monotonically.
func TestRateLimitGateIsMonotonic(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.conn.Errors = []error{rateLimited(2 * time.Hour)}
	s := e.service(func(c *schedule.Config) { c.Workers = 1 })
	ctx := context.Background()
	at := e.clock.Now()

	// Entry 1 hits a 2h rate limit.
	d1 := e.approvedDraft()
	e1, err := s.Schedule(ctx, d1.ID, schedule.Request{PlannedAt: &at}, "rita")
	if err != nil {
		t.Fatal(err)
	}
	mustTick(t, s)
	longGate := e.clock.Now().Add(2 * time.Hour)
	if got := e.entry(e1[0].ID); !got.PlannedAt.Equal(longGate) {
		t.Fatalf("entry1 planned at %s, want %s", got.PlannedAt, longGate)
	}

	// Verify a 2h rate limit sets the gate in Redis.
	key := e.prefix + "schedule:ratelimit:fake:" + e.account.ID.String()
	gateBefore, err := e.rdb.Get(ctx, key).Int64()
	if err != nil {
		t.Fatalf("reading gate key %s: %v", key, err)
	}
	if gateBefore != longGate.Unix() {
		t.Fatalf("gateBefore = %d, want %d", gateBefore, longGate.Unix())
	}

	// Simulate another worker already having recorded a longer (3h) gate after
	// this call's pre-check passed and right before its shorter (10m) 429 is
	// stored: the gate must stay at 3h.
	e.conn.Errors = []error{rateLimited(10 * time.Minute)}
	d2 := e.approvedDraft()
	longer := e.clock.Now().Add(3 * time.Hour)
	s2 := e.service(func(c *schedule.Config) {
		c.Workers = 1
		c.Registry = publish.NewRegistry(hookConnector{
			Connector: e.conn,
			beforePublish: func(rctx context.Context) {
				if err := e.rdb.Set(rctx, key, longer.Unix(), 4*time.Hour).Err(); err != nil {
					t.Errorf("set longer gate: %v", err)
				}
			},
		})
	})
	// Clear gate first so s2 passes the pre-check and hits the connector.
	if err := e.rdb.Del(ctx, key).Err(); err != nil {
		t.Fatal(err)
	}
	if _, err := s2.Schedule(ctx, d2.ID, schedule.Request{PlannedAt: &at}, "rita"); err != nil {
		t.Fatal(err)
	}
	callsBefore := len(e.conn.Calls())
	mustTick(t, s2)
	if got := len(e.conn.Calls()); got != callsBefore+1 {
		t.Fatalf("s2 publish calls = %d, want %d", got, callsBefore+1)
	}
	gateAfter, err := e.rdb.Get(ctx, key).Int64()
	if err != nil {
		t.Fatalf("reading gate after shorter 429: %v", err)
	}
	if gateAfter != longer.Unix() {
		t.Fatalf("shorter 429 overwrote longer gate: got %d, want %d", gateAfter, longer.Unix())
	}

	// Now verify a longer 429 (5h) extends the existing 3h gate.
	e.conn.Errors = []error{rateLimited(5 * time.Hour)}
	d3 := e.approvedDraft()
	wantExtended := e.clock.Now().Add(5 * time.Hour)
	s3 := e.service(func(c *schedule.Config) {
		c.Workers = 1
		c.Registry = publish.NewRegistry(hookConnector{
			Connector: e.conn,
			beforePublish: func(rctx context.Context) {
				if err := e.rdb.Set(rctx, key, longer.Unix(), 4*time.Hour).Err(); err != nil {
					t.Errorf("set existing gate: %v", err)
				}
			},
		})
	})
	if err := e.rdb.Del(ctx, key).Err(); err != nil {
		t.Fatal(err)
	}
	if _, err := s3.Schedule(ctx, d3.ID, schedule.Request{PlannedAt: &at}, "rita"); err != nil {
		t.Fatal(err)
	}
	callsBefore = len(e.conn.Calls())
	mustTick(t, s3)
	if got := len(e.conn.Calls()); got != callsBefore+1 {
		t.Fatalf("s3 publish calls = %d, want %d", got, callsBefore+1)
	}
	gateExtended, err := e.rdb.Get(ctx, key).Int64()
	if err != nil {
		t.Fatalf("reading gate after longer 429: %v", err)
	}
	if gateExtended != wantExtended.Unix() {
		t.Fatalf("longer 429 did not extend gate: got %d, want %d", gateExtended, wantExtended.Unix())
	}
}
