package schedule_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/schedule"
)

// NextSlot must treat future occurrences of a recurring plan that are not
// materialised yet as taken.
func TestNextSlotSkipsUnmaterialisedRecurrence(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	s := e.service()
	ctx := context.Background()
	sl := domain.TimeSlot{Platform: platform, Weekday: time.Monday, LocalTime: "18:30", Active: true}
	if err := e.st.CreateTimeSlot(ctx, &sl); err != nil {
		t.Fatal(err)
	}
	a := e.approvedDraft()
	entries, err := s.Schedule(ctx, a.ID, schedule.Request{UseNextSlot: true, RRule: "FREQ=WEEKLY", MaxCount: ptr(6)}, "rita")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 5 {
		t.Fatalf("materialised %d entries, want 5", len(entries))
	}
	// The sixth occurrence (2027-01-11) is not materialised yet but taken.
	got, err := s.NextSlot(ctx, platform, nil, e.clock.Now())
	if err != nil {
		t.Fatal(err)
	}
	if want := time.Date(2027, 1, 18, 17, 30, 0, 0, time.UTC); !got.Equal(want) {
		t.Fatalf("next slot %s, want %s", got, want)
	}
	// An endless weekly series occupies the only slot completely.
	b := e.approvedDraft()
	if _, err := s.Schedule(ctx, b.ID, schedule.Request{PlannedAt: &got, RRule: "FREQ=WEEKLY"}, "rita"); err != nil {
		t.Fatal(err)
	}
	if got, err := s.NextSlot(ctx, platform, nil, e.clock.Now()); !errors.Is(err, schedule.ErrNoSlot) {
		t.Fatalf("next slot %s %v, want ErrNoSlot", got, err)
	}
}
