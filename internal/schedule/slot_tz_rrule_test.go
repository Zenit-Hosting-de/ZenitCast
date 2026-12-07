package schedule_test

import (
	"context"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/schedule"
)

// A recurring plan started from a slot with its own timezone keeps the
// slot's wall-clock time across DST changes.
func TestRecurrenceFromSlotUsesSlotTimezone(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.clock.Set(time.Date(2026, 2, 20, 9, 0, 0, 0, time.UTC))
	s := e.service()
	ctx := context.Background()
	sl := domain.TimeSlot{Platform: platform, Weekday: time.Monday, LocalTime: "09:00", Timezone: "America/New_York", Active: true}
	if err := e.st.CreateTimeSlot(ctx, &sl); err != nil {
		t.Fatal(err)
	}
	d := e.approvedDraft()
	entries, err := s.Schedule(ctx, d.ID, schedule.Request{UseNextSlot: true, RRule: "FREQ=WEEKLY"}, "rita")
	if err != nil {
		t.Fatal(err)
	}
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) < 4 {
		t.Fatalf("entries %d", len(entries))
	}
	for _, en := range entries {
		if lt := en.PlannedAt.In(ny); lt.Hour() != 9 || lt.Minute() != 0 || lt.Weekday() != time.Monday {
			t.Errorf("entry at %s, want Monday 09:00 New York", lt)
		}
	}
}
