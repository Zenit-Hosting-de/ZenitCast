package schedule_test

import (
	"context"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/schedule"
)

// A nonexistent wall-clock time in the spring DST gap must not produce a
// duplicate instant, and COUNT must count distinct instants.
func TestOccurrencesSpringGapNoDuplicates(t *testing.T) {
	t.Parallel()
	loc := berlin(t)
	start := time.Date(2026, 3, 28, 22, 30, 0, 0, time.UTC)
	for _, rule := range []string{"FREQ=HOURLY;COUNT=6", "FREQ=DAILY;BYHOUR=2,3;BYMINUTE=30;COUNT=6"} {
		rec, err := schedule.BuildRecurrence(rule, start, loc, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		occ, err := schedule.Occurrences(rec, start, start.Add(10*24*time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		if len(occ) != 6 {
			t.Fatalf("%s: %d occurrences, want 6: %v", rule, len(occ), occ)
		}
		for i := 1; i < len(occ); i++ {
			if !occ[i].After(occ[i-1]) {
				t.Fatalf("%s: not strictly increasing: %v", rule, occ)
			}
		}
	}
}

func TestScheduleHourlyAcrossSpringGap(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.clock.Set(time.Date(2026, 3, 20, 9, 0, 0, 0, time.UTC))
	s := e.service()
	d := e.approvedDraft()
	at := time.Date(2026, 3, 28, 22, 30, 0, 0, time.UTC)
	entries, err := s.Schedule(context.Background(), d.ID, schedule.Request{PlannedAt: &at, RRule: "FREQ=HOURLY;COUNT=6"}, "rita")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 6 {
		t.Fatalf("entries %d, want 6", len(entries))
	}
}
