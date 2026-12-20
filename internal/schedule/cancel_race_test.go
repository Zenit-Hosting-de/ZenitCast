package schedule_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/review"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/schedule"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

// Cancelling the last entry while another transaction schedules further
// entries of the same draft must not move the draft back to APPROVED.
func TestCancelEntryWhileSchedulingKeepsDraftScheduled(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	s := e.service()
	ctx := context.Background()
	d := e.approvedDraft()
	at := e.clock.Now().Add(time.Hour)
	entries, err := s.Schedule(ctx, d.ID, schedule.Request{PlannedAt: &at}, "rita")
	if err != nil {
		t.Fatal(err)
	}
	rv := review.New(e.st, review.Options{})
	cancelDone := make(chan error, 1)
	err = e.st.WithTx(ctx, func(q *store.Store) error {
		if _, err := rv.WithStore(q).MarkScheduled(ctx, d.ID, "rita", nil); err != nil {
			return err
		}
		go func() {
			_, err := s.CancelEntry(ctx, entries[0].ID, "rita")
			cancelDone <- err
		}()
		time.Sleep(300 * time.Millisecond)
		x := domain.ScheduleEntry{DraftID: d.ID, PlannedAt: at.Add(time.Hour)}
		return q.CreateScheduleEntry(ctx, &x)
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-cancelDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for CancelEntry")
	}
	if got := e.draft(d.ID); got.Status != domain.DraftScheduled {
		t.Fatalf("draft %s, want SCHEDULED", got.Status)
	}
}

// CancelEntry must lock the draft before the entry, like Edit and
// Unschedule (draft, then its entries); the reverse order deadlocks.
func TestCancelEntryWhileEditingDoesNotDeadlock(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	s := e.service()
	ctx := context.Background()
	d := e.approvedDraft()
	at := e.clock.Now().Add(time.Hour)
	entries, err := s.Schedule(ctx, d.ID, schedule.Request{PlannedAt: &at}, "rita")
	if err != nil {
		t.Fatal(err)
	}
	cancelDone := make(chan error, 1)
	err = e.st.WithTx(ctx, func(q *store.Store) error {
		if _, err := q.GetDraftForUpdate(ctx, d.ID); err != nil {
			return err
		}
		go func() {
			_, err := s.CancelEntry(ctx, entries[0].ID, "rita")
			cancelDone <- err
		}()
		time.Sleep(300 * time.Millisecond)
		_, err := q.CancelDraftEntries(ctx, d.ID)
		return err
	})
	if err != nil {
		t.Fatalf("edit tx: %v", err)
	}
	select {
	case err := <-cancelDone:
		if err != nil && !errors.Is(err, schedule.ErrEntryState) {
			t.Fatalf("cancel: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for CancelEntry")
	}
}
