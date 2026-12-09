package schedule_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/review"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/schedule"
)

// overdueEntry plans a draft one minute ahead and moves the clock until the
// entry is late by the given duration.
func overdueEntry(t *testing.T, e *env, s *schedule.Service, late time.Duration) (*domain.PlatformDraft, domain.ScheduleEntry) {
	t.Helper()
	d := e.approvedDraft()
	at := e.clock.Now().Add(time.Minute)
	entries, err := s.Schedule(context.Background(), d.ID, schedule.Request{PlannedAt: &at}, "rita")
	if err != nil {
		t.Fatal(err)
	}
	e.clock.Advance(time.Minute + late)
	return d, entries[0]
}

func withMaxLateness(d time.Duration) func(*schedule.Config) {
	return func(c *schedule.Config) { c.MaxLateness = d }
}

// A post far past its planned time (downtime) is not sent but fails as
// missed, with the reason in the draft history.
func TestOverdueEntryFailsAsMissed(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	s := e.service(withMaxLateness(6 * time.Hour))
	d, entry := overdueEntry(t, e, s, 7*time.Hour)
	mustTick(t, s)

	if got := e.entry(entry.ID); got.Status != domain.ScheduleFailed {
		t.Fatalf("entry %s, want FAILED", got.Status)
	}
	if got := e.draft(d.ID); got.Status != domain.DraftFailed {
		t.Fatalf("draft %s, want FAILED", got.Status)
	}
	if code := failCode(t, e, entry.ID); code != publish.CodeMissed {
		t.Fatalf("code %q, want %q", code, publish.CodeMissed)
	}
	if n := e.conn.Published(); n != 0 || len(e.conn.Calls()) != 0 {
		t.Fatalf("published %d, calls %d, want none", n, len(e.conn.Calls()))
	}
	events, err := e.st.ListReviewEvents(context.Background(), d.ID)
	if err != nil {
		t.Fatal(err)
	}
	last := events[len(events)-1]
	// 09:01 UTC is 10:01 in Berlin.
	if last.Action != review.ActionFailed || !strings.HasPrefix(last.Comment, "Verpasst:") ||
		!strings.Contains(last.Comment, "(07.12.2026 10:01)") {
		t.Fatalf("last event: %+v", last)
	}
}

func TestOverdueEntryWithinLatenessIsPublished(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	s := e.service(withMaxLateness(6 * time.Hour))
	_, entry := overdueEntry(t, e, s, 5*time.Hour)
	mustTick(t, s)
	if got := e.entry(entry.ID); got.Status != domain.ScheduleDone {
		t.Fatalf("entry %s, want DONE", got.Status)
	}
	if n := e.conn.Published(); n != 1 {
		t.Fatalf("published %d, want 1", n)
	}
}

func TestOverdueCheckOffWithZeroMaxLateness(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	s := e.service(withMaxLateness(0))
	_, entry := overdueEntry(t, e, s, 72*time.Hour)
	mustTick(t, s)
	if got := e.entry(entry.ID); got.Status != domain.ScheduleDone {
		t.Fatalf("entry %s, want DONE", got.Status)
	}
	if n := e.conn.Published(); n != 1 {
		t.Fatalf("published %d, want 1", n)
	}
}

// "Jetzt senden" (RetryEntry) re-plans a missed entry for now, so it is
// published.
func TestRetryEntryPublishesMissedEntry(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	s := e.service(withMaxLateness(6 * time.Hour))
	d, entry := overdueEntry(t, e, s, 7*time.Hour)
	mustTick(t, s)
	pub, err := e.st.GetPublicationByIdempotencyKey(context.Background(), schedule.IdempotencyKey(entry.ID))
	if err == nil {
		t.Fatalf("missed entry has a publication: %+v", pub)
	}
	if _, err := s.RetryEntry(context.Background(), entry.ID, "rita"); err != nil {
		t.Fatal(err)
	}
	mustTick(t, s)
	if got := e.entry(entry.ID); got.Status != domain.ScheduleDone {
		t.Fatalf("entry %s, want DONE", got.Status)
	}
	if got := e.draft(d.ID); got.Status != domain.DraftPublished {
		t.Fatalf("draft %s, want PUBLISHED", got.Status)
	}
	if n := e.conn.Published(); n != 1 {
		t.Fatalf("published %d, want 1", n)
	}
}

// failCode returns the error code recorded in the audit log when the entry
// failed, or "".
func failCode(t *testing.T, e *env, entryID uuid.UUID) string {
	t.Helper()
	list, err := e.st.ListAudit(context.Background(), 500, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range list {
		var d struct {
			EntryID string `json:"entryId"`
			Code    string `json:"code"`
		}
		if json.Unmarshal(a.Details, &d) == nil && d.EntryID == entryID.String() && d.Code != "" {
			return d.Code
		}
	}
	return ""
}
