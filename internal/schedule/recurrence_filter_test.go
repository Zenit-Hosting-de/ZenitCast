package schedule_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/schedule"
)

// ListActiveRecurrencesFor filters by platform and account in SQL: a
// recurrence of another account is not returned, one without an account is.
func TestListActiveRecurrencesForFiltersPlatformAndAccount(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	s := e.service()
	ctx := context.Background()
	other := &domain.PlatformAccount{Platform: platform, DisplayName: "Andere"}
	if err := e.st.CreatePlatformAccount(ctx, other); err != nil {
		t.Fatal(err)
	}
	plan := func(acc *uuid.UUID) uuid.UUID {
		t.Helper()
		d := e.approvedDraft()
		if acc != nil {
			d = e.approvedDraft(*acc)
		}
		at := e.clock.Now().Add(48 * time.Hour)
		if _, err := s.Schedule(ctx, d.ID, schedule.Request{PlannedAt: &at, RRule: "FREQ=WEEKLY", MaxCount: ptr(2)}, "rita"); err != nil {
			t.Fatal(err)
		}
		return d.ID
	}
	mine, theirs, shared := plan(&e.account.ID), plan(&other.ID), plan(nil)

	drafts := func(platform string, acc *uuid.UUID) map[uuid.UUID]bool {
		t.Helper()
		recs, err := e.st.ListActiveRecurrencesFor(ctx, platform, acc)
		if err != nil {
			t.Fatal(err)
		}
		out := map[uuid.UUID]bool{}
		for _, r := range recs {
			out[r.DraftID] = true
		}
		return out
	}
	got := drafts(platform, &e.account.ID)
	if !got[mine] || !got[shared] || got[theirs] || len(got) != 2 {
		t.Fatalf("account filter: %v, want mine and shared", got)
	}
	if got := drafts(platform, nil); len(got) != 3 {
		t.Fatalf("no account: %d drafts, want 3", len(got))
	}
	if got := drafts("other", nil); len(got) != 0 {
		t.Fatalf("other platform: %d drafts, want 0", len(got))
	}
}
