package schedule_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/schedule"
)

// A platform turned off after its drafts were planned never gets posts: the
// due entry fails with a reason instead of calling the connector, and a
// disabled platform cannot be planned at all.
func TestDisabledPlatformIsNeverPublished(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	var disabled atomic.Bool
	s := e.service(func(c *schedule.Config) {
		c.PlatformEnabled = func(p string) bool { return p != platform || !disabled.Load() }
	})
	ctx := context.Background()
	d := e.approvedDraft()
	at := e.clock.Now()
	entries, err := s.Schedule(ctx, d.ID, schedule.Request{PlannedAt: &at}, "rita")
	if err != nil {
		t.Fatal(err)
	}
	disabled.Store(true)
	mustTick(t, s)
	if n := len(e.conn.Calls()); n != 0 {
		t.Fatalf("connector called %d times for a disabled platform", n)
	}
	if en := e.entry(entries[0].ID); en.Status != domain.ScheduleFailed {
		t.Fatalf("entry %s", en.Status)
	}
	if got := e.draft(d.ID); got.Status != domain.DraftFailed {
		t.Fatalf("draft %s", got.Status)
	}

	other := e.approvedDraft()
	if _, err := s.Schedule(ctx, other.ID, schedule.Request{PlannedAt: &at}, "rita"); !errors.Is(err, schedule.ErrPlatformDisabled) {
		t.Fatalf("schedule on a disabled platform: %v", err)
	}
	if got := e.draft(other.ID); got.Status != domain.DraftApproved {
		t.Fatalf("draft after refused schedule: %s", got.Status)
	}
}
