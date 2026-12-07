package schedule_test

import (
	"context"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/schedule"
)

// Cancelling an entry that lies after not yet materialised occurrences of
// the draft's recurrence must keep the draft SCHEDULED: those occurrences
// are still to come.
func TestCancelLateEntryKeepsEarlierRecurrence(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	s := e.service()
	ctx := context.Background()
	d := e.approvedDraft()
	now := e.clock.Now()
	late := now.Add(60 * 24 * time.Hour)
	oneOff, err := s.Schedule(ctx, d.ID, schedule.Request{PlannedAt: &late}, "rita")
	if err != nil {
		t.Fatal(err)
	}
	start := now.Add(35 * 24 * time.Hour)
	recEntries, err := s.Schedule(ctx, d.ID, schedule.Request{PlannedAt: &start, RRule: "FREQ=WEEKLY", MaxCount: ptr(4)}, "rita")
	if err != nil {
		t.Fatal(err)
	}
	if len(recEntries) != 0 {
		t.Fatalf("got %d entries within the horizon, want 0", len(recEntries))
	}
	if _, err := s.CancelEntry(ctx, oneOff[0].ID, "rita"); err != nil {
		t.Fatal(err)
	}
	if got := e.draft(d.ID); got.Status != domain.DraftScheduled {
		t.Fatalf("draft %s, want SCHEDULED", got.Status)
	}
	e.clock.Advance(10 * 24 * time.Hour)
	n, err := s.MaterializeRecurrences(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n == 0 {
		t.Fatal("no occurrence materialised")
	}
}
