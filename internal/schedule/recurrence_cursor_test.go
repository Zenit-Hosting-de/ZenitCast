package schedule_test

import (
	"context"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/schedule"
)

// Moving the latest entry of a recurrence earlier must not make the
// generator create that occurrence again.
func TestRescheduleLatestRecurrenceEntryNoDuplicate(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	s := e.service()
	ctx := context.Background()
	d := e.approvedDraft()
	at := e.clock.Now().Add(time.Hour)
	entries, err := s.Schedule(ctx, d.ID, schedule.Request{PlannedAt: &at, RRule: "FREQ=DAILY"}, "rita")
	if err != nil {
		t.Fatal(err)
	}
	last := entries[len(entries)-1]
	if _, err := s.Reschedule(ctx, last.ID, last.PlannedAt.Add(-18*time.Hour), "rita"); err != nil {
		t.Fatal(err)
	}
	if n, err := s.MaterializeRecurrences(ctx); err != nil || n != 0 {
		t.Fatalf("materialize after moving the latest entry: %d %v", n, err)
	}
}

// Moving an entry far into the future must not stop the generator from
// creating the occurrences in between.
func TestRescheduleRecurrenceEntryFarAheadKeepsOccurrences(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	s := e.service()
	ctx := context.Background()
	d := e.approvedDraft()
	at := e.clock.Now().Add(time.Hour)
	entries, err := s.Schedule(ctx, d.ID, schedule.Request{PlannedAt: &at, RRule: "FREQ=DAILY"}, "rita")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 30 {
		t.Fatalf("entries %d", len(entries))
	}
	moved := entries[1]
	if _, err := s.Reschedule(ctx, moved.ID, entries[29].PlannedAt.Add(30*24*time.Hour), "rita"); err != nil {
		t.Fatal(err)
	}
	e.clock.Advance(7 * 24 * time.Hour)
	if n, err := s.MaterializeRecurrences(ctx); err != nil || n != 7 {
		t.Fatalf("materialize: %d %v, want 7", n, err)
	}
}
