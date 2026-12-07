package schedule_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/schedule"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

// When another worker (e.g. without the Redis lock) moves the draft to
// PUBLISHING first, a second due entry of the same draft is left DUE for
// recovery instead of being cancelled.
func TestConcurrentDueEntryNotCancelled(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	s := e.service()
	ctx := context.Background()
	d := e.approvedDraft()
	at := e.clock.Now()
	entries, err := s.Schedule(ctx, d.ID, schedule.Request{PlannedAt: &at, RRule: "FREQ=DAILY", MaxCount: ptr(3)}, "rita")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	err = e.st.WithTx(ctx, func(q *store.Store) error {
		cur, err := q.GetDraftForUpdate(ctx, d.ID)
		if err != nil {
			return err
		}
		go func() {
			_, err := s.Tick(ctx)
			done <- err
		}()
		time.Sleep(500 * time.Millisecond)
		v := cur.Version
		_, err = q.UpdateDraftStatus(ctx, d.ID, domain.DraftScheduled, domain.DraftPublishing,
			store.DraftStatusUpdate{By: "other-worker", ExpectVersion: &v})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if en := e.entry(entries[0].ID); en.Status != domain.ScheduleDue {
		t.Fatalf("entry %s, want DUE", en.Status)
	}
	if e.conn.Published() != 0 {
		t.Fatalf("published %d", e.conn.Published())
	}
}
