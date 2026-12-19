package schedule_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/review"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/schedule"
)

func mustTick(t *testing.T, s *schedule.Service) int {
	t.Helper()
	n, err := s.Tick(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestDuePublishing(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	s := e.service()
	ctx := context.Background()
	d := e.approvedDraft()

	at := e.clock.Now().Add(10 * time.Minute)
	entries, err := s.Schedule(ctx, d.ID, schedule.Request{PlannedAt: &at}, "rita")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || !entries[0].PlannedAt.Equal(at) {
		t.Fatalf("entries: %+v", entries)
	}
	if got := e.draft(d.ID); got.Status != domain.DraftScheduled {
		t.Fatalf("draft status %s", got.Status)
	}
	if score, err := e.rdb.ZScore(ctx, s.IndexKey(), entries[0].ID.String()).Result(); err != nil || int64(score) != at.UnixMilli() {
		t.Fatalf("index: %v %v", score, err)
	}

	if n := mustTick(t, s); n != 0 {
		t.Fatalf("published too early: %d", n)
	}
	e.clock.Advance(10 * time.Minute)
	if n := mustTick(t, s); n != 1 {
		t.Fatalf("tick processed %d", n)
	}
	calls := e.conn.Calls()
	if len(calls) != 1 || calls[0].IdempotencyKey != schedule.IdempotencyKey(entries[0].ID) || calls[0].Content.Text != "Hallo Welt" {
		t.Fatalf("calls: %+v", calls)
	}
	if got := e.draft(d.ID); got.Status != domain.DraftPublished {
		t.Fatalf("draft status %s", got.Status)
	}
	if got := e.entry(entries[0].ID); got.Status != domain.ScheduleDone {
		t.Fatalf("entry status %s", got.Status)
	}
	pub, err := e.st.GetPublicationByScheduleEntry(ctx, entries[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if pub.Status != domain.PublicationPublished || pub.ExternalPostID == "" || pub.Attempts != 1 || pub.PublishedAt == nil {
		t.Fatalf("publication: %+v", pub)
	}
	if n, _ := e.rdb.ZCard(ctx, s.IndexKey()).Result(); n != 0 {
		t.Fatalf("index not cleaned: %d", n)
	}
	// Nothing left.
	e.clock.Advance(time.Hour)
	if n := mustTick(t, s); n != 0 || e.conn.Published() != 1 {
		t.Fatalf("second tick: %d, published %d", n, e.conn.Published())
	}
}

func TestScheduleRequiresApproval(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	s := e.service()
	ctx := context.Background()
	d := e.approvedDraft()
	past := e.clock.Now().Add(-time.Hour)
	if _, err := s.Schedule(ctx, d.ID, schedule.Request{PlannedAt: &past}, "rita"); !errors.Is(err, schedule.ErrPastTime) {
		t.Fatalf("past: %v", err)
	}
	rv := review.New(e.st, review.Options{})
	text := "geändert"
	if _, err := rv.Edit(ctx, d.ID, review.EditInput{Text: &text}, "alice"); err != nil {
		t.Fatal(err)
	}
	at := e.clock.Now().Add(time.Minute)
	if _, err := s.Schedule(ctx, d.ID, schedule.Request{PlannedAt: &at}, "rita"); !errors.Is(err, schedule.ErrNotSchedulable) {
		t.Fatalf("unapproved: %v", err)
	}
}

func TestVersionGuardOnPublish(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	s := e.service()
	ctx := context.Background()
	d := e.approvedDraft()
	// A SCHEDULED draft whose current version is not the approved one
	// (cannot happen through review, but the publisher must still refuse).
	if _, err := e.st.UpdateDraftStatus(ctx, d.ID, domain.DraftApproved, domain.DraftScheduled, storeUpdate()); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.UpdateDraftContent(ctx, d.ID, 1, contentOf(d, "manipuliert"), "mallory"); err != nil {
		t.Fatal(err)
	}
	en := &domain.ScheduleEntry{DraftID: d.ID, PlannedAt: e.clock.Now()}
	if err := e.st.CreateScheduleEntry(ctx, en); err != nil {
		t.Fatal(err)
	}
	if n := mustTick(t, s); n != 1 {
		t.Fatalf("processed %d", n)
	}
	if e.conn.Published() != 0 {
		t.Fatal("published an unapproved version")
	}
	if got := e.entry(en.ID); got.Status != domain.ScheduleCancelled {
		t.Fatalf("entry %s", got.Status)
	}
}

func TestEditAfterScheduleResets(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	s := e.service()
	ctx := context.Background()
	d := e.approvedDraft()
	at := e.clock.Now().Add(time.Minute)
	entries, err := s.Schedule(ctx, d.ID, schedule.Request{PlannedAt: &at}, "rita")
	if err != nil {
		t.Fatal(err)
	}
	text := "neuer Text"
	got, err := review.New(e.st, review.Options{}).Edit(ctx, d.ID, review.EditInput{Text: &text}, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != domain.DraftInReview || got.ApprovedVersion != nil {
		t.Fatalf("draft after edit: %+v", got)
	}
	e.clock.Advance(2 * time.Minute)
	mustTick(t, s)
	if e.conn.Published() != 0 {
		t.Fatal("published after edit")
	}
	if en := e.entry(entries[0].ID); en.Status != domain.ScheduleCancelled {
		t.Fatalf("entry %s", en.Status)
	}
}

func TestNoDoublePublishWithTwoSchedulers(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	a, b := e.service(), e.service()
	ctx := context.Background()
	const n = 8
	for i := 0; i < n; i++ {
		d := e.approvedDraft()
		at := e.clock.Now().Add(time.Minute)
		if _, err := a.Schedule(ctx, d.ID, schedule.Request{PlannedAt: &at}, "rita"); err != nil {
			t.Fatal(err)
		}
	}
	e.clock.Advance(2 * time.Minute)
	var wg sync.WaitGroup
	for _, s := range []*schedule.Service{a, b, a, b} {
		wg.Add(1)
		go func(s *schedule.Service) {
			defer wg.Done()
			if _, err := s.Tick(ctx); err != nil {
				t.Error(err)
			}
			if _, err := s.RecoverStuck(ctx); err != nil {
				t.Error(err)
			}
		}(s)
	}
	wg.Wait()
	if got := len(e.conn.Calls()); got != n {
		t.Fatalf("%d publish calls for %d drafts", got, n)
	}
	if e.conn.Published() != n {
		t.Fatalf("published %d", e.conn.Published())
	}
}

func TestTransientRetryRespectsRetryAfter(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	s := e.service()
	ctx := context.Background()
	d := e.approvedDraft()
	rl := publish.Transient(publish.CodeRateLimit, "Zu viele Anfragen", nil)
	rl.RetryAfter = 2 * time.Minute
	e.conn.Errors = []error{rl}
	at := e.clock.Now()
	entries, err := s.Schedule(ctx, d.ID, schedule.Request{PlannedAt: &at}, "rita")
	if err != nil {
		t.Fatal(err)
	}
	mustTick(t, s)
	en := e.entry(entries[0].ID)
	if en.Status != domain.SchedulePlanned || !en.PlannedAt.Equal(at.Add(2*time.Minute)) {
		t.Fatalf("entry after transient error: %+v", en)
	}
	if got := e.draft(d.ID); got.Status != domain.DraftScheduled {
		t.Fatalf("draft %s", got.Status)
	}
	pub, _ := e.st.GetPublicationByScheduleEntry(ctx, en.ID)
	if pub.Status != domain.PublicationPending || pub.Attempts != 1 || pub.LastError == "" {
		t.Fatalf("pub: %+v", pub)
	}
	e.clock.Advance(time.Minute)
	mustTick(t, s)
	if len(e.conn.Calls()) != 1 {
		t.Fatal("retried before Retry-After")
	}
	e.clock.Advance(time.Minute)
	mustTick(t, s)
	pub, _ = e.st.GetPublicationByScheduleEntry(ctx, en.ID)
	if pub.Status != domain.PublicationPublished || pub.Attempts != 2 {
		t.Fatalf("pub after retry: %+v", pub)
	}
	calls := e.conn.Calls()
	if len(calls) != 2 || calls[0].IdempotencyKey != calls[1].IdempotencyKey {
		t.Fatalf("calls: %+v", calls)
	}
	if got := e.draft(d.ID); got.Status != domain.DraftPublished {
		t.Fatalf("draft %s", got.Status)
	}
}

func TestTransientRetryRespectsRetryAt(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	s := e.service()
	ctx := context.Background()
	d := e.approvedDraft()
	at := e.clock.Now()
	reset := at.Add(45 * time.Minute) // beyond the default backoff of 30s
	rl := publish.Transient(publish.CodeRateLimit, "Zu viele Anfragen", nil)
	rl.RetryAt = reset
	e.conn.Errors = []error{rl}
	entries, err := s.Schedule(ctx, d.ID, schedule.Request{PlannedAt: &at}, "rita")
	if err != nil {
		t.Fatal(err)
	}
	mustTick(t, s)
	en := e.entry(entries[0].ID)
	if en.Status != domain.SchedulePlanned || !en.PlannedAt.Equal(reset) {
		t.Fatalf("entry after rate limit: %+v", en)
	}
	e.clock.Advance(44 * time.Minute)
	mustTick(t, s)
	if len(e.conn.Calls()) != 1 {
		t.Fatal("retried before the rate limit reset")
	}
	e.clock.Advance(time.Minute)
	mustTick(t, s)
	if got := e.draft(d.ID); got.Status != domain.DraftPublished || len(e.conn.Calls()) != 2 {
		t.Fatalf("draft %s after %d calls", got.Status, len(e.conn.Calls()))
	}
}

func TestRetriesExhaustedAndManualRetry(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	s := e.service(func(c *schedule.Config) {
		c.Retry = schedule.RetryPolicy{MaxAttempts: 2, InitialBackoff: time.Minute, Multiplier: 2, MaxBackoff: time.Hour}
	})
	ctx := context.Background()
	d := e.approvedDraft()
	e.conn.Errors = []error{
		publish.Transient(publish.CodeServer, "Serverfehler", nil),
		publish.Transient(publish.CodeServer, "Serverfehler", nil),
	}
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
	if got := e.draft(d.ID); got.Status != domain.DraftFailed {
		t.Fatalf("draft %s", got.Status)
	}
	if _, err := s.RetryEntry(ctx, entries[0].ID, "rita"); err != nil {
		t.Fatal(err)
	}
	if got := e.draft(d.ID); got.Status != domain.DraftScheduled {
		t.Fatalf("draft after retry %s", got.Status)
	}
	mustTick(t, s)
	if got := e.draft(d.ID); got.Status != domain.DraftPublished {
		t.Fatalf("draft %s", got.Status)
	}
}

func TestPermanentErrorFails(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	s := e.service()
	ctx := context.Background()
	d := e.approvedDraft()
	e.conn.Errors = []error{publish.Permanent(publish.CodeAuth, "Zugang ungültig", nil)}
	at := e.clock.Now()
	entries, err := s.Schedule(ctx, d.ID, schedule.Request{PlannedAt: &at}, "rita")
	if err != nil {
		t.Fatal(err)
	}
	mustTick(t, s)
	if got := e.draft(d.ID); got.Status != domain.DraftFailed {
		t.Fatalf("draft %s", got.Status)
	}
	pub, _ := e.st.GetPublicationByScheduleEntry(ctx, entries[0].ID)
	if pub.Status != domain.PublicationFailed || pub.LastError != "Zugang ungültig" {
		t.Fatalf("pub: %+v", pub)
	}
	events, _ := e.st.ListReviewEvents(ctx, d.ID)
	last := events[len(events)-1]
	if last.Action != review.ActionFailed || last.Comment != "Zugang ungültig" || last.Actor != review.ActorScheduler {
		t.Fatalf("last event: %+v", last)
	}
}

func TestStuckRecovery(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		externalID  string
		wantPublish int
	}{
		{"already posted", "fake-ext-1", 0},
		{"not posted", "", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			s := e.service()
			ctx := context.Background()
			d := e.approvedDraft()
			at := e.clock.Now()
			entries, err := s.Schedule(ctx, d.ID, schedule.Request{PlannedAt: &at}, "rita")
			if err != nil {
				t.Fatal(err)
			}
			// Simulate a crash after claiming and starting to publish.
			if _, err := e.st.ClaimDue(ctx, at, 10); err != nil {
				t.Fatal(err)
			}
			if _, err := review.New(e.st, review.Options{}).StartPublishing(ctx, d.ID, 1, nil); err != nil {
				t.Fatal(err)
			}
			pub := &domain.Publication{ScheduleEntryID: entries[0].ID, DraftID: d.ID, Platform: platform,
				AccountID: e.account.ID, IdempotencyKey: schedule.IdempotencyKey(entries[0].ID), Attempts: 1,
				ExternalPostID: tc.externalID}
			if err := e.st.CreatePublication(ctx, pub); err != nil {
				t.Fatal(err)
			}
			// Not yet stuck.
			if n, err := s.RecoverStuck(ctx); err != nil || n != 0 {
				t.Fatalf("early recovery: %d %v", n, err)
			}
			e.clock.Advance(5 * time.Minute)
			if n, err := s.RecoverStuck(ctx); err != nil || n != 1 {
				t.Fatalf("recovery: %d %v", n, err)
			}
			if got := len(e.conn.Calls()); got != tc.wantPublish {
				t.Fatalf("publish calls %d, want %d", got, tc.wantPublish)
			}
			if got := e.draft(d.ID); got.Status != domain.DraftPublished {
				t.Fatalf("draft %s", got.Status)
			}
			got, _ := e.st.GetPublication(ctx, pub.ID)
			if got.Status != domain.PublicationPublished || got.ExternalPostID == "" {
				t.Fatalf("pub: %+v", got)
			}
			if en := e.entry(entries[0].ID); en.Status != domain.ScheduleDone {
				t.Fatalf("entry %s", en.Status)
			}
		})
	}
}

func TestRecurringDraftStaysScheduled(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	s := e.service()
	ctx := context.Background()
	d := e.approvedDraft()
	at := e.clock.Now().Add(time.Hour)
	entries, err := s.Schedule(ctx, d.ID, schedule.Request{PlannedAt: &at, RRule: "FREQ=DAILY", MaxCount: ptr(3)}, "rita")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 {
		t.Fatalf("entries %d", len(entries))
	}
	for i := 0; i < 3; i++ {
		e.clock.Set(entries[i].PlannedAt)
		if n := mustTick(t, s); n != 1 {
			t.Fatalf("occurrence %d: processed %d", i, n)
		}
		want := domain.DraftScheduled
		if i == 2 {
			want = domain.DraftPublished
		}
		if got := e.draft(d.ID); got.Status != want {
			t.Fatalf("after occurrence %d: %s, want %s", i, got.Status, want)
		}
	}
	if e.conn.Published() != 3 {
		t.Fatalf("published %d", e.conn.Published())
	}
}

func TestRecurrenceMaterializedRolling(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	s := e.service()
	ctx := context.Background()
	d := e.approvedDraft()
	at := e.clock.Now().Add(time.Hour)
	entries, err := s.Schedule(ctx, d.ID, schedule.Request{PlannedAt: &at, RRule: "RRULE:FREQ=WEEKLY"}, "rita")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 5 { // start + 4 weeks within 30 days
		t.Fatalf("entries %d", len(entries))
	}
	if n, err := s.MaterializeRecurrences(ctx); err != nil || n != 0 {
		t.Fatalf("idempotent materialize: %d %v", n, err)
	}
	e.clock.Advance(14 * 24 * time.Hour)
	n, err := s.MaterializeRecurrences(ctx)
	if err != nil || n != 2 {
		t.Fatalf("rolling materialize: %d %v", n, err)
	}
}

func TestRRuleKeepsWallClockAcrossDST(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	loc := berlin(t)
	// Sunday 2027-03-21 18:30 CET; DST starts 2027-03-28.
	start := time.Date(2027, 3, 21, 18, 30, 0, 0, loc)
	e.clock.Set(start.Add(-time.Hour).UTC())
	s := e.service()
	d := e.approvedDraft()
	entries, err := s.Schedule(context.Background(), d.ID, schedule.Request{PlannedAt: &start, RRule: "FREQ=WEEKLY;BYDAY=SU", Until: ptr(time.Date(2027, 4, 5, 0, 0, 0, 0, time.UTC))}, "rita")
	if err != nil {
		t.Fatal(err)
	}
	want := []time.Time{
		time.Date(2027, 3, 21, 17, 30, 0, 0, time.UTC),
		time.Date(2027, 3, 28, 16, 30, 0, 0, time.UTC),
		time.Date(2027, 4, 4, 16, 30, 0, 0, time.UTC),
	}
	if len(entries) != len(want) {
		t.Fatalf("entries: %+v", entries)
	}
	for i, en := range entries {
		if !en.PlannedAt.Equal(want[i]) {
			t.Errorf("occurrence %d: %s, want %s", i, en.PlannedAt.UTC(), want[i])
		}
		if lt := en.PlannedAt.In(loc); lt.Hour() != 18 || lt.Minute() != 30 {
			t.Errorf("occurrence %d local time %s", i, lt)
		}
	}
	// DST end in autumn as well.
	rec, err := schedule.BuildRecurrence("FREQ=DAILY", time.Date(2027, 10, 30, 9, 0, 0, 0, loc), loc, nil, ptr(2))
	if err != nil {
		t.Fatal(err)
	}
	occ, err := schedule.Occurrences(rec, time.Time{}, time.Date(2028, 1, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if len(occ) != 2 || occ[0].Hour() != 7 || occ[1].Hour() != 8 {
		t.Fatalf("autumn occurrences: %v", occ)
	}
}

// Without configured time slots, NextSlot falls back to the platform's
// default slots (from the "platforms" document) in the configured timezone.
func TestNextSlotDefaultSlots(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	s := e.service(func(c *schedule.Config) {
		c.DefaultSlots = func(p string) []domain.TimeSlot {
			if p != platform {
				return nil
			}
			return []domain.TimeSlot{{Platform: p, Weekday: time.Tuesday, LocalTime: "18:00", Active: true}}
		}
	})
	ctx := context.Background()
	// Monday 2026-12-07 09:00 UTC -> Tuesday 18:00 Berlin = 17:00 UTC.
	got, err := s.NextSlot(ctx, platform, nil, e.clock.Now())
	if err != nil {
		t.Fatal(err)
	}
	if want := time.Date(2026, 12, 8, 17, 0, 0, 0, time.UTC); !got.Equal(want) {
		t.Fatalf("default slot %s, want %s", got, want)
	}
	if _, err := s.NextSlot(ctx, "none", nil, e.clock.Now()); !errors.Is(err, schedule.ErrNoSlot) {
		t.Fatalf("no default slots: %v", err)
	}
	// A configured slot takes precedence over the defaults.
	if err := e.st.CreateTimeSlot(ctx, &domain.TimeSlot{Platform: platform, Weekday: time.Wednesday, LocalTime: "08:00", Active: true}); err != nil {
		t.Fatal(err)
	}
	got, err = s.NextSlot(ctx, platform, nil, e.clock.Now())
	if err != nil {
		t.Fatal(err)
	}
	if want := time.Date(2026, 12, 9, 7, 0, 0, 0, time.UTC); !got.Equal(want) {
		t.Fatalf("configured slot %s, want %s", got, want)
	}
}

func TestNextSlotAndCancel(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	s := e.service()
	ctx := context.Background()
	// Monday 2026-12-07 09:00 UTC; slots Monday 18:30 and Wednesday 08:00 Berlin.
	for _, sl := range []domain.TimeSlot{
		{Platform: platform, Weekday: time.Monday, LocalTime: "18:30", Active: true},
		{Platform: platform, Weekday: time.Wednesday, LocalTime: "08:00", Timezone: "Europe/Berlin", Active: true},
		{Platform: "other", Weekday: time.Monday, LocalTime: "10:00", Active: true},
	} {
		sl := sl
		if err := e.st.CreateTimeSlot(ctx, &sl); err != nil {
			t.Fatal(err)
		}
	}
	first, err := s.NextSlot(ctx, platform, nil, e.clock.Now())
	if err != nil {
		t.Fatal(err)
	}
	if want := time.Date(2026, 12, 7, 17, 30, 0, 0, time.UTC); !first.Equal(want) {
		t.Fatalf("first slot %s, want %s", first, want)
	}
	d := e.approvedDraft()
	entries, err := s.Schedule(ctx, d.ID, schedule.Request{UseNextSlot: true}, "rita")
	if err != nil {
		t.Fatal(err)
	}
	if !entries[0].PlannedAt.Equal(first) {
		t.Fatalf("scheduled at %s", entries[0].PlannedAt)
	}
	second, err := s.NextSlot(ctx, platform, nil, e.clock.Now())
	if err != nil {
		t.Fatal(err)
	}
	if want := time.Date(2026, 12, 9, 7, 0, 0, 0, time.UTC); !second.Equal(want) {
		t.Fatalf("second slot %s, want %s", second, want)
	}
	if _, err := s.NextSlot(ctx, "none", nil, e.clock.Now()); !errors.Is(err, schedule.ErrNoSlot) {
		t.Fatalf("no slots: %v", err)
	}

	// Reschedule, then cancel the only entry: the draft returns to APPROVED.
	moved, err := s.Reschedule(ctx, entries[0].ID, second.Add(time.Hour), "rita")
	if err != nil || !moved.PlannedAt.Equal(second.Add(time.Hour)) {
		t.Fatalf("reschedule: %v %+v", err, moved)
	}
	if _, err := s.CancelEntry(ctx, entries[0].ID, "rita"); err != nil {
		t.Fatal(err)
	}
	if got := e.draft(d.ID); got.Status != domain.DraftApproved || !review.IsApproved(got) {
		t.Fatalf("draft after cancel: %+v", got)
	}
	if _, err := s.CancelEntry(ctx, entries[0].ID, "rita"); !errors.Is(err, schedule.ErrEntryState) {
		t.Fatalf("double cancel: %v", err)
	}
}

func TestRebuildIndex(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	s := e.service()
	ctx := context.Background()
	d := e.approvedDraft()
	at := e.clock.Now().Add(time.Hour)
	entries, err := s.Schedule(ctx, d.ID, schedule.Request{PlannedAt: &at}, "rita")
	if err != nil {
		t.Fatal(err)
	}
	e.rdb.Del(ctx, s.IndexKey())
	e.rdb.ZAdd(ctx, s.IndexKey(), redisZ("stale", 1))
	if err := s.RebuildIndex(ctx); err != nil {
		t.Fatal(err)
	}
	members, _ := e.rdb.ZRange(ctx, s.IndexKey(), 0, -1).Result()
	if len(members) != 1 || members[0] != entries[0].ID.String() {
		t.Fatalf("index: %v", members)
	}
}

func TestScheduleImmediateJSON(t *testing.T) {
	t.Parallel()
	var req schedule.Request
	if err := json.Unmarshal([]byte(`{"immediate":true}`), &req); err != nil {
		t.Fatal(err)
	}
	if !req.Immediate {
		t.Fatalf("expected Immediate=true, got %+v", req)
	}
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != `{"immediate":true}` {
		t.Fatalf("unexpected json: %s", raw)
	}
	rawEmpty, err := json.Marshal(schedule.Request{})
	if err != nil {
		t.Fatal(err)
	}
	if string(rawEmpty) != `{}` {
		t.Fatalf("expected immediate omitted when false, got %s", rawEmpty)
	}
}

func TestScheduleImmediateRejectsRRule(t *testing.T) {
	t.Parallel()
	var s schedule.Service // zero-initialized must be safe for validation
	_, err := s.Schedule(context.Background(), uuid.New(), schedule.Request{
		Immediate: true,
		RRule:     "FREQ=DAILY",
	}, "rita")
	if !errors.Is(err, schedule.ErrInvalidRule) {
		t.Fatalf("err = %v, want ErrInvalidRule", err)
	}
}

func TestScheduleImmediateAndWake(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	s := e.service(func(c *schedule.Config) {
		// Long intervals ensure publishing only fires via the wake channel.
		c.Tick = 10 * time.Minute
		c.MaintenanceInterval = 10 * time.Minute
		c.FallbackPoll = 10 * time.Minute
	})
	ctx := context.Background()

	// Incompatible Immediate + RRule is rejected even for a valid approved draft.
	dBad := e.approvedDraft()
	if _, err := s.Schedule(ctx, dBad.ID, schedule.Request{Immediate: true, RRule: "FREQ=WEEKLY"}, "rita"); !errors.Is(err, schedule.ErrInvalidRule) {
		t.Fatalf("immediate+rrule: err = %v, want ErrInvalidRule", err)
	}

	// Scheduling immediately creates a due entry at now and skips future-slot calculation.
	future := e.clock.Now().Add(2 * time.Hour)
	d1 := e.approvedDraft()
	entries1, err := s.Schedule(ctx, d1.ID, schedule.Request{
		Immediate:   true,
		PlannedAt:   &future,
		UseNextSlot: true,
	}, "rita")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries1) != 1 || !entries1[0].PlannedAt.Equal(e.clock.Now()) {
		t.Fatalf("immediate entry: %+v, want plannedAt=%s", entries1, e.clock.Now())
	}

	// A second immediate schedule while wake already holds a signal must not block.
	d2 := e.approvedDraft()
	done := make(chan error, 1)
	go func() {
		_, err := s.Schedule(ctx, d2.ID, schedule.Request{Immediate: true}, "rita")
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("second immediate schedule blocked on wake channel")
	}

	runCtx, cancel := context.WithCancel(ctx)
	runErr := make(chan error, 1)
	go func() { runErr <- s.Run(runCtx) }()
	defer func() {
		cancel()
		if err := <-runErr; err != nil {
			t.Errorf("Run: %v", err)
		}
	}()

	// Wait for the pre-queued immediate entries to publish via wake.
	deadline := time.Now().Add(10 * time.Second)
	for e.conn.Published() < 2 {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for immediate publish via wake; published=%d", e.conn.Published())
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Scheduling a third immediate entry while Run is blocked in select also wakes it.
	d3 := e.approvedDraft()
	entries3, err := s.Schedule(ctx, d3.ID, schedule.Request{Immediate: true}, "rita")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries3) != 1 || !entries3[0].PlannedAt.Equal(e.clock.Now()) {
		t.Fatalf("third immediate entry: %+v", entries3)
	}
	deadline = time.Now().Add(10 * time.Second)
	for e.conn.Published() < 3 {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for third immediate publish via wake; published=%d", e.conn.Published())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestRetryEntryConcurrentOnlyOneSucceeds(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	s := e.service()
	ctx := context.Background()
	d := e.approvedDraft()
	e.conn.Errors = []error{publish.Permanent(publish.CodeServer, "boom", nil)}
	at := e.clock.Now()
	entries, err := s.Schedule(ctx, d.ID, schedule.Request{PlannedAt: &at}, "rita")
	if err != nil {
		t.Fatal(err)
	}
	mustTick(t, s)
	if en := e.entry(entries[0].ID); en.Status != domain.ScheduleFailed {
		t.Fatalf("entry %s, want FAILED", en.Status)
	}

	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range errs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			_, errs[i] = s.RetryEntry(ctx, entries[0].ID, "rita")
		}(i)
	}
	close(start)
	wg.Wait()

	okCount, stateErrCount := 0, 0
	for _, err := range errs {
		switch {
		case err == nil:
			okCount++
		case errors.Is(err, schedule.ErrEntryState):
			stateErrCount++
		default:
			t.Fatalf("unexpected retry error: %v", err)
		}
	}
	if okCount != 1 || stateErrCount != 1 {
		t.Fatalf("got ok=%d errEntryState=%d (errs=%v), want 1 and 1", okCount, stateErrCount, errs)
	}
	if en := e.entry(entries[0].ID); en.Status != domain.SchedulePlanned {
		t.Fatalf("entry %s, want PLANNED", en.Status)
	}
	if dr := e.draft(d.ID); dr.Status != domain.DraftScheduled {
		t.Fatalf("draft %s, want SCHEDULED", dr.Status)
	}
}
