package schedule_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/schedule"
)

// Two drafts of the same platform scheduled into the next free slot at the
// same time must get different slots.
func TestConcurrentNextSlotGetsDistinctSlots(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	s := e.service(func(c *schedule.Config) {
		c.DefaultSlots = func(string) []domain.TimeSlot {
			var out []domain.TimeSlot
			for wd := time.Sunday; wd <= time.Saturday; wd++ {
				out = append(out, domain.TimeSlot{Platform: platform, Weekday: wd, LocalTime: "18:30", Active: true})
			}
			return out
		}
	})
	ctx := context.Background()
	seen := map[time.Time]bool{}
	for round := 0; round < 10; round++ {
		a, b := e.approvedDraft(), e.approvedDraft()
		var wg sync.WaitGroup
		res := make([][]domain.ScheduleEntry, 2)
		errs := make([]error, 2)
		for i, id := range [2]domain.PlatformDraft{*a, *b} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				res[i], errs[i] = s.Schedule(ctx, id.ID, schedule.Request{UseNextSlot: true}, "rita")
			}()
		}
		wg.Wait()
		for i := range res {
			if errs[i] != nil {
				t.Fatal(errs[i])
			}
			at := res[i][0].PlannedAt
			if seen[at] {
				t.Fatalf("round %d: slot %s handed out twice", round, at)
			}
			seen[at] = true
		}
	}
}
