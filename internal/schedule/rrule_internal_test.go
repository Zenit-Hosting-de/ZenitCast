package schedule

import (
	"testing"
	"time"
)

func TestNextOccurrenceSpringDSTGapOrder(t *testing.T) {
	t.Parallel()
	loc, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	// On 2026-03-29 Europe/Berlin springs forward 02:00 CET -> 03:00 CEST.
	// Wall-clock 02:30 normalises to 03:30 CEST (01:30 UTC), which rrule-go
	// yields before 03:00 CEST (01:00 UTC).
	start := time.Date(2026, 3, 29, 0, 30, 0, 0, time.UTC)
	rec, err := BuildRecurrence("FREQ=DAILY;BYHOUR=2,3;BYMINUTE=0,30", start, loc, nil, nil)
	if err != nil {
		t.Fatal(err)
	}

	got, ok, err := nextOccurrence(rec, time.Date(2026, 3, 29, 0, 30, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		t.Fatal("expected an occurrence")
	}
	want := time.Date(2026, 3, 29, 1, 0, 0, 0, time.UTC) // 03:00 CEST
	if !got.Equal(want) {
		t.Fatalf("nextOccurrence = %s (%s), want %s (%s)", got.UTC(), got.In(loc), want, want.In(loc))
	}
}

func TestPruneSeenBoundsSizeAndKeepsRecentDay(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC).Unix()
	seen := make(map[int64]bool, 1025)

	// 1024 entries or fewer are left untouched.
	for i := int64(0); i < 1024; i++ {
		seen[now-2*86400-i*3600] = true
	}
	pruneSeen(seen, now)
	if len(seen) != 1024 {
		t.Fatalf("len(seen) = %d, want 1024 (below threshold)", len(seen))
	}

	// Add one entry exactly at cutoff (kept) and one strictly older (pruned).
	exactCutoff := now - 86400
	justOlder := exactCutoff - 1
	seen[exactCutoff] = true
	seen[justOlder] = true
	recent := now - 3600
	seen[recent] = true

	pruneSeen(seen, now)
	if !seen[exactCutoff] {
		t.Fatal("expected exact cutoff timestamp to be retained")
	}
	if !seen[recent] {
		t.Fatal("expected recent timestamp to be retained")
	}
	if seen[justOlder] {
		t.Fatal("expected timestamp strictly older than cutoff to be pruned")
	}
	if len(seen) != 2 {
		t.Fatalf("len(seen) = %d, want 2", len(seen))
	}
}

func TestWalkMultiYearHourlyRecurrence(t *testing.T) {
	t.Parallel()
	loc, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	const wantCount = 2 * 365 * 24 // ~2 years (> 17x the prune threshold)
	maxCount := wantCount
	rec, err := BuildRecurrence("FREQ=HOURLY", start, loc, nil, &maxCount)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	var prev time.Time
	err = walk(rec, func(tm time.Time) bool {
		count++
		if !prev.IsZero() && tm.Equal(prev) {
			t.Fatalf("duplicate occurrence instant %s", tm)
		}
		prev = tm
		return true
	})
	if err != nil {
		t.Fatal(err)
	}
	if count != wantCount {
		t.Fatalf("walked %d occurrences, want %d", count, wantCount)
	}
}
