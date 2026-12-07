package schedule_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/review"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/schedule"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

// setDraft overwrites status and approval of a draft directly in the
// database (states that review only reaches through several steps or races).
func (e *env) setDraft(id uuid.UUID, status domain.DraftStatus, approved bool) {
	e.t.Helper()
	q := `UPDATE platform_draft SET status = $2, approved_version = NULL WHERE id = $1`
	if approved {
		q = `UPDATE platform_draft SET status = $2, approved_version = version WHERE id = $1`
	}
	if _, err := e.st.Pool().Exec(context.Background(), q, id, string(status)); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) setEntry(id uuid.UUID, status domain.ScheduleStatus) {
	e.t.Helper()
	if _, err := e.st.Pool().Exec(context.Background(), `UPDATE schedule_entry SET status = $2 WHERE id = $1`,
		id, string(status)); err != nil {
		e.t.Fatal(err)
	}
}

// scheduledEntry schedules a new approved draft at now and returns it with
// its entry.
func (e *env) scheduledEntry(s *schedule.Service) (*domain.PlatformDraft, domain.ScheduleEntry) {
	e.t.Helper()
	d := e.approvedDraft()
	at := e.clock.Now()
	entries, err := s.Schedule(context.Background(), d.ID, schedule.Request{PlannedAt: &at}, "rita")
	if err != nil {
		e.t.Fatal(err)
	}
	return d, entries[0]
}

func TestNewRequiresStoreAndRedis(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	if _, err := schedule.New(schedule.Config{Redis: e.rdb}); err == nil {
		t.Error("missing Store accepted")
	}
	if _, err := schedule.New(schedule.Config{Store: e.st}); err == nil {
		t.Error("missing Redis accepted")
	}
}

// A DUE entry whose draft is no longer publishable is cancelled without
// calling the connector; a publishable one is published on recovery.
func TestRecoverDueEntryByDraftState(t *testing.T) {
	t.Parallel()
	cases := []struct {
		status    domain.DraftStatus
		approved  bool
		wantEntry domain.ScheduleStatus
		wantDraft domain.DraftStatus
		wantCalls int
	}{
		{domain.DraftScheduled, true, domain.ScheduleDone, domain.DraftPublished, 1},
		{domain.DraftPublishing, true, domain.ScheduleDone, domain.DraftPublished, 1},
		{domain.DraftScheduled, false, domain.ScheduleCancelled, domain.DraftScheduled, 0},
		{domain.DraftPublishing, false, domain.ScheduleCancelled, domain.DraftPublishing, 0},
		{domain.DraftDraft, false, domain.ScheduleCancelled, domain.DraftDraft, 0},
		{domain.DraftInReview, false, domain.ScheduleCancelled, domain.DraftInReview, 0},
		{domain.DraftApproved, true, domain.ScheduleCancelled, domain.DraftApproved, 0},
		{domain.DraftFailed, true, domain.ScheduleCancelled, domain.DraftFailed, 0},
		{domain.DraftPublished, true, domain.ScheduleCancelled, domain.DraftPublished, 0},
	}
	for _, c := range cases {
		name := string(c.status)
		if !c.approved {
			name += "/unapproved"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			s := e.service()
			ctx := context.Background()
			d, en := e.scheduledEntry(s)
			if _, err := e.st.ClaimDue(ctx, e.clock.Now(), 10); err != nil {
				t.Fatal(err)
			}
			e.setDraft(d.ID, c.status, c.approved)
			e.clock.Advance(5 * time.Minute)
			if n, err := s.RecoverStuck(ctx); err != nil || n != 1 {
				t.Fatalf("recover: %d %v", n, err)
			}
			if got := e.entry(en.ID).Status; got != c.wantEntry {
				t.Errorf("entry %s, want %s", got, c.wantEntry)
			}
			if got := e.draft(d.ID).Status; got != c.wantDraft {
				t.Errorf("draft %s, want %s", got, c.wantDraft)
			}
			if got := len(e.conn.Calls()); got != c.wantCalls {
				t.Errorf("connector calls %d, want %d", got, c.wantCalls)
			}
		})
	}
}

// An entry whose publication already carries the external post (crash after
// the connector call) is finalised without posting again.
func TestAlreadyPostedEntryIsFinalisedWithoutPublishing(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		pubStatus domain.PublicationStatus
		extID     string
		draft     domain.DraftStatus // draft status when the entry is processed
		wantDraft domain.DraftStatus
	}{
		{"published publication, scheduled draft", domain.PublicationPublished, "ext-1", domain.DraftScheduled, domain.DraftPublished},
		{"pending publication with external id", domain.PublicationPending, "ext-2", domain.DraftScheduled, domain.DraftPublished},
		{"draft withdrawn after posting", domain.PublicationPublished, "ext-3", domain.DraftDraft, domain.DraftDraft},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			s := e.service()
			ctx := context.Background()
			d, en := e.scheduledEntry(s)
			pub := &domain.Publication{ScheduleEntryID: en.ID, DraftID: d.ID, Platform: platform, AccountID: e.account.ID,
				IdempotencyKey: schedule.IdempotencyKey(en.ID), Attempts: 1, Status: c.pubStatus, ExternalPostID: c.extID,
				ExternalURL: "https://example.org/" + c.extID}
			if err := e.st.CreatePublication(ctx, pub); err != nil {
				t.Fatal(err)
			}
			if c.draft == domain.DraftScheduled {
				if n := mustTick(t, s); n != 1 {
					t.Fatalf("tick processed %d", n)
				}
			} else {
				if _, err := e.st.ClaimDue(ctx, e.clock.Now(), 10); err != nil {
					t.Fatal(err)
				}
				e.setDraft(d.ID, c.draft, false)
				e.clock.Advance(5 * time.Minute)
				if _, err := s.RecoverStuck(ctx); err != nil {
					t.Fatal(err)
				}
			}
			if got := len(e.conn.Calls()); got != 0 {
				t.Fatalf("connector called %d times for an already posted entry", got)
			}
			if got := e.entry(en.ID).Status; got != domain.ScheduleDone {
				t.Errorf("entry %s, want DONE", got)
			}
			if got := e.draft(d.ID).Status; got != c.wantDraft {
				t.Errorf("draft %s, want %s", got, c.wantDraft)
			}
			got, err := e.st.GetPublication(ctx, pub.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got.Status != domain.PublicationPublished || got.ExternalPostID != c.extID || got.PublishedAt == nil {
				t.Errorf("publication: %+v", got)
			}
		})
	}
}

func TestRetryEntryByState(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		entry     domain.ScheduleStatus
		draft     domain.DraftStatus
		approved  bool
		wantErr   error
		wantDraft domain.DraftStatus
	}{
		{"failed draft", domain.ScheduleFailed, domain.DraftFailed, true, nil, domain.DraftScheduled},
		{"approved draft (plan cancelled meanwhile)", domain.ScheduleFailed, domain.DraftApproved, true, nil, domain.DraftScheduled},
		{"recurring draft still scheduled", domain.ScheduleFailed, domain.DraftScheduled, true, nil, domain.DraftScheduled},
		{"scheduled draft edited since", domain.ScheduleFailed, domain.DraftScheduled, false, review.ErrNotApproved, domain.DraftScheduled},
		{"failed draft edited since", domain.ScheduleFailed, domain.DraftFailed, false, review.ErrNotApproved, domain.DraftFailed},
		{"draft withdrawn", domain.ScheduleFailed, domain.DraftDraft, false, schedule.ErrNotSchedulable, domain.DraftDraft},
		{"draft in review", domain.ScheduleFailed, domain.DraftInReview, false, schedule.ErrNotSchedulable, domain.DraftInReview},
		{"draft published", domain.ScheduleFailed, domain.DraftPublished, true, schedule.ErrNotSchedulable, domain.DraftPublished},
		{"planned entry", domain.SchedulePlanned, domain.DraftScheduled, true, schedule.ErrEntryState, domain.DraftScheduled},
		{"done entry", domain.ScheduleDone, domain.DraftScheduled, true, schedule.ErrEntryState, domain.DraftScheduled},
		{"cancelled entry", domain.ScheduleCancelled, domain.DraftFailed, true, schedule.ErrEntryState, domain.DraftFailed},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			s := e.service()
			ctx := context.Background()
			d, en := e.scheduledEntry(s)
			e.setEntry(en.ID, c.entry)
			e.setDraft(d.ID, c.draft, c.approved)
			pub := &domain.Publication{ScheduleEntryID: en.ID, DraftID: d.ID, Platform: platform, AccountID: e.account.ID,
				IdempotencyKey: schedule.IdempotencyKey(en.ID), Attempts: 5, Status: domain.PublicationFailed, LastError: "boom"}
			if err := e.st.CreatePublication(ctx, pub); err != nil {
				t.Fatal(err)
			}
			e.clock.Advance(time.Hour)
			if err := e.rdb.ZRem(ctx, s.IndexKey(), en.ID.String()).Err(); err != nil {
				t.Fatal(err)
			}

			got, err := s.RetryEntry(ctx, en.ID, "rita")
			if !errors.Is(err, c.wantErr) {
				t.Fatalf("err %v, want %v", err, c.wantErr)
			}
			if d := e.draft(d.ID); d.Status != c.wantDraft {
				t.Errorf("draft %s, want %s", d.Status, c.wantDraft)
			}
			p, _ := e.st.GetPublication(ctx, pub.ID)
			if c.wantErr != nil {
				if cur := e.entry(en.ID); cur.Status != c.entry {
					t.Errorf("entry changed to %s by a failed retry", cur.Status)
				}
				if p.Attempts != 5 || p.Status != domain.PublicationFailed {
					t.Errorf("publication reset by a failed retry: %+v", p)
				}
				return
			}
			if got.Status != domain.SchedulePlanned || !got.PlannedAt.Equal(e.clock.Now()) {
				t.Errorf("entry %s at %s, want PLANNED at now", got.Status, got.PlannedAt)
			}
			if p.Attempts != 0 || p.Status != domain.PublicationPending || p.LastError != "" {
				t.Errorf("publication not reset: %+v", p)
			}
			if _, err := e.rdb.ZScore(ctx, s.IndexKey(), en.ID.String()).Result(); err != nil {
				t.Errorf("entry not indexed: %v", err)
			}
			if n := mustTick(t, s); n != 1 || e.conn.Published() != 1 {
				t.Errorf("retried entry not published: tick %d, published %d", n, e.conn.Published())
			}
		})
	}
	t.Run("missing entry", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		if _, err := e.service().RetryEntry(context.Background(), uuid.New(), "rita"); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("err %v", err)
		}
	})
}

func TestRescheduleGuards(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		entry   domain.ScheduleStatus
		offset  time.Duration // new planned time relative to now
		wantErr error
	}{
		{"future", domain.SchedulePlanned, 2*time.Hour + 500*time.Millisecond, nil},
		{"slightly past within tolerance", domain.SchedulePlanned, -30 * time.Second, nil},
		{"past", domain.SchedulePlanned, -2 * time.Minute, schedule.ErrPastTime},
		{"due entry", domain.ScheduleDue, time.Hour, schedule.ErrEntryState},
		{"done entry", domain.ScheduleDone, time.Hour, schedule.ErrEntryState},
		{"cancelled entry", domain.ScheduleCancelled, time.Hour, schedule.ErrEntryState},
		{"failed entry", domain.ScheduleFailed, time.Hour, schedule.ErrEntryState},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			s := e.service()
			ctx := context.Background()
			_, en := e.scheduledEntry(s)
			e.setEntry(en.ID, c.entry)
			to := e.clock.Now().Add(c.offset)
			got, err := s.Reschedule(ctx, en.ID, to, "rita")
			if !errors.Is(err, c.wantErr) {
				t.Fatalf("err %v, want %v", err, c.wantErr)
			}
			cur := e.entry(en.ID)
			if c.wantErr != nil {
				if !cur.PlannedAt.Equal(en.PlannedAt) {
					t.Errorf("planned_at changed to %s", cur.PlannedAt)
				}
				return
			}
			want := to.UTC().Truncate(time.Second)
			if !got.PlannedAt.Equal(want) || !cur.PlannedAt.Equal(want) {
				t.Errorf("planned at %s (stored %s), want %s", got.PlannedAt, cur.PlannedAt, want)
			}
			if score, err := e.rdb.ZScore(ctx, s.IndexKey(), en.ID.String()).Result(); err != nil || int64(score) != want.UnixMilli() {
				t.Errorf("index score %v %v, want %d", score, err, want.UnixMilli())
			}
		})
	}
	t.Run("missing entry", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		s := e.service()
		if _, err := s.Reschedule(context.Background(), uuid.New(), e.clock.Now().Add(time.Hour), "rita"); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("err %v", err)
		}
	})
}

func TestCancelEntryStates(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	s := e.service()
	ctx := context.Background()
	d := e.approvedDraft()
	at := e.clock.Now().Add(time.Hour)
	first, err := s.Schedule(ctx, d.ID, schedule.Request{PlannedAt: &at}, "rita")
	if err != nil {
		t.Fatal(err)
	}
	at2 := at.Add(time.Hour)
	second, err := s.Schedule(ctx, d.ID, schedule.Request{PlannedAt: &at2}, "rita")
	if err != nil {
		t.Fatal(err)
	}

	// A DUE entry cannot be cancelled.
	e.setEntry(second[0].ID, domain.ScheduleDue)
	if _, err := s.CancelEntry(ctx, second[0].ID, "rita"); !errors.Is(err, schedule.ErrEntryState) {
		t.Fatalf("cancel DUE: %v", err)
	}
	e.setEntry(second[0].ID, domain.SchedulePlanned)

	// Another open entry remains: the draft stays SCHEDULED.
	if _, err := s.CancelEntry(ctx, first[0].ID, "rita"); err != nil {
		t.Fatal(err)
	}
	if got := e.draft(d.ID); got.Status != domain.DraftScheduled {
		t.Fatalf("draft %s after cancelling one of two entries", got.Status)
	}
	if _, err := e.rdb.ZScore(ctx, s.IndexKey(), first[0].ID.String()).Result(); err == nil {
		t.Error("cancelled entry still indexed")
	}
	// Cancelling twice is a state error, not a silent success.
	if _, err := s.CancelEntry(ctx, first[0].ID, "rita"); !errors.Is(err, schedule.ErrEntryState) {
		t.Fatalf("second cancel: %v", err)
	}

	// The last entry: back to APPROVED with the approval kept.
	got, err := s.CancelEntry(ctx, second[0].ID, "rita")
	if err != nil || got.Status != domain.ScheduleCancelled {
		t.Fatalf("cancel last: %v %+v", err, got)
	}
	dr := e.draft(d.ID)
	if dr.Status != domain.DraftApproved || !review.IsApproved(dr) {
		t.Fatalf("draft after last cancel: %s approved=%v", dr.Status, review.IsApproved(dr))
	}
	events, _ := e.st.ListReviewEvents(ctx, d.ID)
	if last := events[len(events)-1]; last.Action != review.ActionUnplanned || last.Actor != "rita" {
		t.Fatalf("last event: %+v", last)
	}
	// The draft can be scheduled again right away.
	if _, err := s.Schedule(ctx, d.ID, schedule.Request{PlannedAt: &at}, "rita"); err != nil {
		t.Fatalf("schedule again: %v", err)
	}

	// An entry of a draft that is not SCHEDULED (here FAILED) is cancelled
	// without touching the draft.
	f := e.approvedDraft()
	en := &domain.ScheduleEntry{DraftID: f.ID, PlannedAt: at}
	if err := e.st.CreateScheduleEntry(ctx, en); err != nil {
		t.Fatal(err)
	}
	e.setDraft(f.ID, domain.DraftFailed, true)
	if _, err := s.CancelEntry(ctx, en.ID, "rita"); err != nil {
		t.Fatal(err)
	}
	if got := e.draft(f.ID); got.Status != domain.DraftFailed {
		t.Fatalf("FAILED draft changed to %s", got.Status)
	}

	if _, err := s.CancelEntry(ctx, uuid.New(), "rita"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing entry: %v", err)
	}
}

func TestRunPublishesAndStopsOnCancel(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	if err := e.service(func(c *schedule.Config) { c.Registry = nil }).Run(context.Background()); err == nil {
		t.Fatal("Run without Registry must fail")
	}

	s := e.service(func(c *schedule.Config) {
		c.Tick = 10 * time.Millisecond
		c.MaintenanceInterval = 20 * time.Millisecond
	})
	d, en := e.scheduledEntry(s)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()
	deadline := time.Now().Add(10 * time.Second)
	for e.draft(d.ID).Status != domain.DraftPublished {
		if time.Now().After(deadline) {
			cancel()
			t.Fatalf("not published in time: entry %s", e.entry(en.ID).Status)
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run returned %v on cancellation", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not stop after cancellation")
	}
	if e.conn.Published() != 1 {
		t.Fatalf("published %d times", e.conn.Published())
	}
}

func TestBuildRecurrenceValidation(t *testing.T) {
	t.Parallel()
	loc := time.UTC
	start := time.Date(2026, 12, 7, 18, 30, 0, 0, loc)
	before := start.Add(-time.Hour)
	after := start.Add(30 * 24 * time.Hour)
	cases := []struct {
		name     string
		rule     string
		until    *time.Time
		maxCount *int
		wantErr  bool
		check    func(domain.Recurrence) bool
	}{
		{"empty", "  ", nil, nil, true, nil},
		{"dtstart given", "DTSTART:20261207T000000Z\nRRULE:FREQ=DAILY", nil, nil, true, nil},
		{"dtstart inline", "FREQ=DAILY;DTSTART=20261207T000000Z", nil, nil, true, nil},
		{"garbage", "FREQ=SOMETIMES", nil, nil, true, nil},
		{"zero max count", "FREQ=DAILY", nil, ptr(0), true, nil},
		{"until before start", "FREQ=DAILY", &before, nil, true, nil},
		{"too dense", "FREQ=MINUTELY", nil, nil, true, nil},
		{"rrule prefix accepted", "RRULE:FREQ=WEEKLY;BYDAY=MO", nil, nil, false,
			func(r domain.Recurrence) bool { return r.MaxCount == nil && r.Until == nil && r.Timezone == "UTC" }},
		{"count moved to MaxCount", "FREQ=DAILY;COUNT=3", nil, nil, false,
			func(r domain.Recurrence) bool { return r.MaxCount != nil && *r.MaxCount == 3 }},
		{"explicit MaxCount wins over COUNT", "FREQ=DAILY;COUNT=3", nil, ptr(7), false,
			func(r domain.Recurrence) bool { return r.MaxCount != nil && *r.MaxCount == 7 }},
		{"until moved to Until", "FREQ=DAILY;UNTIL=20261231T000000Z", nil, nil, false,
			func(r domain.Recurrence) bool {
				return r.Until != nil && r.Until.Equal(time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC))
			}},
		{"explicit Until wins", "FREQ=DAILY;UNTIL=20261231T000000Z", &after, nil, false,
			func(r domain.Recurrence) bool { return r.Until != nil && r.Until.Equal(after) }},
	}
	for _, c := range cases {
		r, err := schedule.BuildRecurrence(c.rule, start, loc, c.until, c.maxCount)
		if c.wantErr {
			if !errors.Is(err, schedule.ErrInvalidRule) {
				t.Errorf("%s: err %v, want ErrInvalidRule", c.name, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if c.check != nil && !c.check(r) {
			t.Errorf("%s: unexpected recurrence %+v", c.name, r)
		}
	}
}

func TestParseLocalTime(t *testing.T) {
	t.Parallel()
	cases := []struct {
		in      string
		h, m    int
		wantErr bool
	}{
		{"00:00", 0, 0, false},
		{" 23:59 ", 23, 59, false},
		{"09:05", 9, 5, false},
		{"24:00", 0, 0, true},
		{"12:60", 0, 0, true},
		{"9:05", 0, 0, true},
		{"09:5", 0, 0, true},
		{"0905", 0, 0, true},
		{"+1:05", 0, 0, true},
		{"09:05:00", 0, 0, true},
		{"", 0, 0, true},
	}
	for _, c := range cases {
		h, m, err := schedule.ParseLocalTime(c.in)
		if (err != nil) != c.wantErr || h != c.h || m != c.m {
			t.Errorf("ParseLocalTime(%q) = %d, %d, %v", c.in, h, m, err)
		}
	}
	slots := []domain.TimeSlot{{Weekday: time.Monday, LocalTime: "09:00", Timezone: "Mars/Olympus"}}
	from := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	if _, err := schedule.SlotTimes(slots, time.UTC, from, from.Add(7*24*time.Hour)); err == nil {
		t.Error("unknown slot timezone accepted")
	}
	slots[0].Timezone, slots[0].LocalTime = "", "9h"
	if _, err := schedule.SlotTimes(slots, time.UTC, from, from.Add(7*24*time.Hour)); err == nil {
		t.Error("invalid slot time accepted")
	}
}
