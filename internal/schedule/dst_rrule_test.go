package schedule_test

import (
	"context"
	"strings"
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

// At the autumn DST change (Europe/Berlin, 2026-10-25, 03:00 CEST -> 02:00
// CET) occurrences follow the wall clock like every other frequency: each
// local hour gets exactly one post, the repeated hour 02:xx is not posted
// twice, so one real hour stays without a post.
func TestOccurrencesAutumnRepeatedHourOncePerWallClockHour(t *testing.T) {
	t.Parallel()
	loc := berlin(t)
	start := time.Date(2026, 10, 24, 22, 30, 0, 0, time.UTC) // 00:30 CEST
	for _, tc := range []struct {
		rule string
		want []string
	}{
		{"FREQ=HOURLY;COUNT=6", []string{"00:30", "01:30", "02:30", "03:30", "04:30", "05:30"}},
		{"FREQ=HOURLY;INTERVAL=2;COUNT=4", []string{"00:30", "02:30", "04:30", "06:30"}},
		{"FREQ=DAILY;BYHOUR=1,2,3;BYMINUTE=30;COUNT=3", []string{"01:30", "02:30", "03:30"}},
	} {
		rec, err := schedule.BuildRecurrence(tc.rule, start, loc, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		occ, err := schedule.Occurrences(rec, start, start.Add(24*time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for i, o := range occ {
			got = append(got, o.In(loc).Format("15:04"))
			if i > 0 && o.Sub(occ[i-1]) < time.Hour {
				t.Fatalf("%s: occurrences %s and %s less than an hour apart", tc.rule, occ[i-1], o)
			}
		}
		if strings.Join(got, " ") != strings.Join(tc.want, " ") {
			t.Fatalf("%s: wall clock %v, want %v", tc.rule, got, tc.want)
		}
	}
}

func TestScheduleHourlyAcrossAutumnChange(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.clock.Set(time.Date(2026, 10, 20, 9, 0, 0, 0, time.UTC))
	s := e.service()
	d := e.approvedDraft()
	at := time.Date(2026, 10, 24, 22, 30, 0, 0, time.UTC)
	entries, err := s.Schedule(context.Background(), d.ID, schedule.Request{PlannedAt: &at, RRule: "FREQ=HOURLY;COUNT=6"}, "rita")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, x := range entries {
		k := x.PlannedAt.In(berlin(t)).Format("15:04")
		if seen[k] {
			t.Fatalf("local time %s planned twice: %v", k, entries)
		}
		seen[k] = true
	}
	if len(entries) != 6 {
		t.Fatalf("entries %d, want 6", len(entries))
	}
}

// On a spring DST gap, rrule-go can yield a normalised nonexistent wall-clock
// time (02:30 -> 03:30 CEST / 01:30 UTC) before an earlier real time (03:00
// CEST / 01:00 UTC). Occurrences must keep walking past `to` far enough to
// include the earlier real instant without including the later one.
func TestOccurrencesSpringGapOutOfOrderUpperBound(t *testing.T) {
	t.Parallel()
	loc := berlin(t)
	start := time.Date(2026, 3, 29, 0, 30, 0, 0, time.UTC)
	rec, err := schedule.BuildRecurrence("FREQ=DAILY;BYHOUR=2,3;BYMINUTE=0,30", start, loc, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	from := time.Date(2026, 3, 29, 0, 30, 0, 0, time.UTC)
	to := time.Date(2026, 3, 29, 1, 15, 0, 0, time.UTC) // between 03:00 CEST (01:00Z) and 03:30 CEST (01:30Z)
	occ, err := schedule.Occurrences(rec, from, to)
	if err != nil {
		t.Fatal(err)
	}
	want := []time.Time{
		time.Date(2026, 3, 29, 1, 0, 0, 0, time.UTC), // 03:00 CEST
	}
	if len(occ) != len(want) || !occ[0].Equal(want[0]) {
		t.Fatalf("occurrences = %v, want %v", occ, want)
	}
}
