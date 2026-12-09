package schedule_test

import (
	"context"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/review"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/schedule"
)

// A credential error marks the account expired; further posts of that
// account fail at once without calling the platform.
func TestAuthErrorMarksAccountExpired(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.conn.Errors = []error{publish.Permanent(publish.CodeAuth, "Zugang ungültig", nil)}
	s := e.service()
	ctx := context.Background()
	d1 := e.approvedDraft(e.account.ID)
	at := e.clock.Now()
	first, err := s.Schedule(ctx, d1.ID, schedule.Request{PlannedAt: &at}, "rita")
	if err != nil {
		t.Fatal(err)
	}
	mustTick(t, s)
	if got := e.entry(first[0].ID); got.Status != domain.ScheduleFailed {
		t.Fatalf("first entry %s, want FAILED", got.Status)
	}
	if code := failCode(t, e, first[0].ID); code != publish.CodeAuth {
		t.Fatalf("first entry code %q, want %q", code, publish.CodeAuth)
	}
	acc, err := e.st.GetPlatformAccount(ctx, e.account.ID)
	if err != nil {
		t.Fatal(err)
	}
	if acc.Status != "expired" {
		t.Fatalf("account status %q, want expired", acc.Status)
	}

	d2 := e.approvedDraft(e.account.ID)
	at2 := e.clock.Now().Add(time.Minute)
	second, err := s.Schedule(ctx, d2.ID, schedule.Request{PlannedAt: &at2}, "rita")
	if err != nil {
		t.Fatal(err)
	}
	e.clock.Advance(time.Minute)
	mustTick(t, s)
	if n := len(e.conn.Calls()); n != 1 {
		t.Fatalf("connector calls %d, want 1 (none for the expired account)", n)
	}
	if got := e.entry(second[0].ID); got.Status != domain.ScheduleFailed {
		t.Fatalf("second entry %s, want FAILED", got.Status)
	}
	if code := failCode(t, e, second[0].ID); code != publish.CodeAuth {
		t.Fatalf("second entry code %q, want %q", code, publish.CodeAuth)
	}
	events, err := e.st.ListReviewEvents(ctx, d2.ID)
	if err != nil {
		t.Fatal(err)
	}
	last := events[len(events)-1]
	want := "Das Konto ist abgelaufen oder wurde getrennt. Klick auf der Seite Konten bei diesem Konto auf „Testen“ und danach hier auf „Erneut versuchen“. " +
		"Schlägt der Test fehl, verbinde das Konto neu, stell den Entwurf auf das neue Konto um und plane ihn neu."
	if last.Action != review.ActionFailed || last.Comment != want {
		t.Fatalf("last event: %+v", last)
	}

	// Reconnecting (here: a successful account test) sets the account back
	// to connected; the post can then be sent again.
	if err := e.st.SetPlatformAccountStatus(ctx, e.account.ID, "connected"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RetryEntry(ctx, second[0].ID, "rita"); err != nil {
		t.Fatal(err)
	}
	mustTick(t, s)
	if got := e.entry(second[0].ID); got.Status != domain.ScheduleDone {
		t.Fatalf("second entry after reconnect %s, want DONE", got.Status)
	}
}
