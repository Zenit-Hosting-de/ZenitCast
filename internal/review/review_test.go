package review_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/review"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
)

func newDraft(t *testing.T, st *store.Store, status domain.DraftStatus) *domain.PlatformDraft {
	t.Helper()
	ctx := context.Background()
	idea := &domain.Idea{Title: "Idee", Status: domain.IdeaAccepted, Origin: domain.OriginManual, CreatedBy: "alice"}
	if err := st.CreateIdea(ctx, idea); err != nil {
		t.Fatal(err)
	}
	post := &domain.Post{IdeaID: idea.ID, TargetURL: "https://example.org/a"}
	if err := st.CreatePost(ctx, post); err != nil {
		t.Fatal(err)
	}
	d := &domain.PlatformDraft{PostID: post.ID, Platform: "fake", Text: "Hallo", Status: status, UpdatedBy: "alice"}
	if err := st.CreateDraft(ctx, d); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestHappyPathAndEvents(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	svc := review.New(st, review.Options{})
	ctx := context.Background()
	d := newDraft(t, st, domain.DraftDraft)

	if _, err := svc.Approve(ctx, d.ID, "rita", ""); !errors.Is(err, review.ErrInvalidTransition) {
		t.Fatalf("approve DRAFT: want ErrInvalidTransition, got %v", err)
	}
	if _, err := svc.Submit(ctx, d.ID, "alice"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Reject(ctx, d.ID, "rita", "  "); !errors.Is(err, review.ErrCommentRequired) {
		t.Fatalf("reject without comment: %v", err)
	}
	got, err := svc.Approve(ctx, d.ID, "rita", "passt")
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != domain.DraftApproved || got.ApprovedVersion == nil || *got.ApprovedVersion != got.Version {
		t.Fatalf("approve: %+v", got)
	}
	got, err = svc.MarkScheduled(ctx, d.ID, "rita", nil)
	if err != nil || got.Status != domain.DraftScheduled {
		t.Fatalf("schedule: %v %+v", err, got)
	}
	got, err = svc.Unschedule(ctx, d.ID, "rita", "")
	if err != nil || got.Status != domain.DraftDraft || got.ApprovedVersion != nil {
		t.Fatalf("unschedule: %v %+v", err, got)
	}

	events, err := st.ListReviewEvents(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	wantActions := []string{"submit", "approve", "schedule", "unschedule"}
	if len(events) != len(wantActions) {
		t.Fatalf("events: %+v", events)
	}
	for i, e := range events {
		if e.Action != wantActions[i] {
			t.Errorf("event %d: %s, want %s", i, e.Action, wantActions[i])
		}
	}
	if events[1].Comment != "passt" || events[1].Actor != "rita" || events[1].ToStatus != domain.DraftApproved {
		t.Errorf("approve event: %+v", events[1])
	}
	audit, err := st.ListAudit(ctx, 100, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(audit) != 4 || audit[0].Action != "draft.unschedule" || audit[0].TargetID != d.ID.String() {
		t.Fatalf("audit: %+v", audit)
	}
}

func TestRejectReopen(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	svc := review.New(st, review.Options{})
	ctx := context.Background()
	d := newDraft(t, st, domain.DraftInReview)
	got, err := svc.Reject(ctx, d.ID, "rita", "zu lang")
	if err != nil || got.Status != domain.DraftRejected {
		t.Fatalf("reject: %v %+v", err, got)
	}
	if _, err := svc.MarkScheduled(ctx, d.ID, "rita", nil); !errors.Is(err, review.ErrInvalidTransition) {
		t.Fatalf("schedule rejected: %v", err)
	}
	got, err = svc.Reopen(ctx, d.ID, "alice", "")
	if err != nil || got.Status != domain.DraftDraft {
		t.Fatalf("reopen: %v %+v", err, got)
	}
}

func TestAutoApprove(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	svc := review.New(st, review.Options{})
	ctx := context.Background()
	d := newDraft(t, st, domain.DraftDraft)
	got, err := svc.AutoApprove(ctx, d.ID, "Quelle mit Auto-Freigabe")
	if err != nil || got.Status != domain.DraftApproved || !review.IsApproved(got) {
		t.Fatalf("auto-approve: %v %+v", err, got)
	}
	events, _ := st.ListReviewEvents(ctx, d.ID)
	if len(events) != 1 || events[0].Actor != review.ActorAutoApprove || events[0].Action != review.ActionAutoApprove {
		t.Fatalf("events: %+v", events)
	}
}

func TestApproveVersionGuard(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	svc := review.New(st, review.Options{})
	ctx := context.Background()
	d := newDraft(t, st, domain.DraftInReview)
	text := "neu"
	if _, err := svc.Edit(ctx, d.ID, review.EditInput{Text: &text}, "alice"); err != nil {
		t.Fatal(err)
	}
	old := 1
	if _, err := svc.ApproveVersion(ctx, d.ID, &old, "rita", ""); !errors.Is(err, store.ErrVersionConflict) {
		t.Fatalf("approve stale version: %v", err)
	}
	cur := 2
	got, err := svc.ApproveVersion(ctx, d.ID, &cur, "rita", "")
	if err != nil || *got.ApprovedVersion != 2 {
		t.Fatalf("approve v2: %v %+v", err, got)
	}
}

func TestEditAfterApproveResets(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	svc := review.New(st, review.Options{Validate: func(_ context.Context, d *domain.PlatformDraft) []domain.Warning {
		if len(d.Text) > 5 {
			return []domain.Warning{{Code: "too-long", Message: "zu lang"}}
		}
		return nil
	}})
	ctx := context.Background()
	d := newDraft(t, st, domain.DraftInReview)
	if _, err := svc.Approve(ctx, d.ID, "rita", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.MarkScheduled(ctx, d.ID, "rita", nil); err != nil {
		t.Fatal(err)
	}
	rec := &domain.Recurrence{DraftID: d.ID, RRule: "FREQ=DAILY", Timezone: "UTC"}
	if err := st.CreateRecurrence(ctx, rec); err != nil {
		t.Fatal(err)
	}
	entry := &domain.ScheduleEntry{DraftID: d.ID, PlannedAt: time.Now().Add(time.Hour), RecurrenceID: &rec.ID}
	if err := st.CreateScheduleEntry(ctx, entry); err != nil {
		t.Fatal(err)
	}

	text := "viel längerer Text"
	got, err := svc.Edit(ctx, d.ID, review.EditInput{Version: 1, Text: &text}, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != domain.DraftInReview || got.Version != 2 || got.ApprovedVersion != nil || got.Text != text {
		t.Fatalf("edit: %+v", got)
	}
	if len(got.Warnings) != 1 || got.Warnings[0].Code != "too-long" {
		t.Fatalf("warnings not recomputed: %+v", got.Warnings)
	}
	e, _ := st.GetScheduleEntry(ctx, entry.ID)
	if e.Status != domain.ScheduleCancelled {
		t.Fatalf("entry not cancelled: %s", e.Status)
	}
	if recs, _ := st.ListRecurrencesByDraft(ctx, d.ID); len(recs) != 0 {
		t.Fatalf("recurrences not removed: %+v", recs)
	}
	if _, err := svc.Edit(ctx, d.ID, review.EditInput{Version: 1, Text: &text}, "alice"); !errors.Is(err, store.ErrVersionConflict) {
		t.Fatalf("stale edit: %v", err)
	}
	if _, err := svc.MarkScheduled(ctx, d.ID, "rita", nil); !errors.Is(err, review.ErrInvalidTransition) {
		t.Fatalf("schedule unapproved: %v", err)
	}
}

func TestPublishingGuards(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	svc := review.New(st, review.Options{})
	ctx := context.Background()
	d := newDraft(t, st, domain.DraftInReview)
	if _, err := svc.Approve(ctx, d.ID, "rita", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.MarkScheduled(ctx, d.ID, "rita", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.StartPublishing(ctx, d.ID, 7, nil); !errors.Is(err, store.ErrVersionConflict) {
		t.Fatalf("wrong version: %v", err)
	}
	if _, err := svc.StartPublishing(ctx, d.ID, 1, nil); err != nil {
		t.Fatal(err)
	}
	text := "x"
	if _, err := svc.Edit(ctx, d.ID, review.EditInput{Text: &text}, "alice"); !errors.Is(err, review.ErrInvalidTransition) {
		t.Fatalf("edit while publishing: %v", err)
	}
	got, err := svc.FinishPublishing(ctx, d.ID, domain.DraftFailed, "", "boom", nil)
	if err != nil || got.Status != domain.DraftFailed {
		t.Fatalf("fail: %v %+v", err, got)
	}
	got, err = svc.Retry(ctx, d.ID, "rita", nil)
	if err != nil || got.Status != domain.DraftScheduled {
		t.Fatalf("retry: %v %+v", err, got)
	}
}

func TestSelectVariant(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	svc := review.New(st, review.Options{})
	ctx := context.Background()
	a := newDraft(t, st, domain.DraftInReview)
	b := &domain.PlatformDraft{PostID: a.PostID, Platform: a.Platform, VariantNo: 2, Text: "B", Selected: true}
	if err := st.CreateDraft(ctx, b); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SelectVariant(ctx, a.ID, "alice"); err != nil {
		t.Fatal(err)
	}
	ga, _ := st.GetDraft(ctx, a.ID)
	gb, _ := st.GetDraft(ctx, b.ID)
	if !ga.Selected || gb.Selected {
		t.Fatalf("selection: a=%v b=%v", ga.Selected, gb.Selected)
	}
}

func TestConcurrentApproveOnlyOnce(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	svc := review.New(st, review.Options{})
	ctx := context.Background()
	d := newDraft(t, st, domain.DraftInReview)
	var wg sync.WaitGroup
	errs := make([]error, 5)
	for i := range errs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = svc.Approve(ctx, d.ID, "rita", "")
		}(i)
	}
	wg.Wait()
	ok := 0
	for _, err := range errs {
		if err == nil {
			ok++
		} else if !errors.Is(err, review.ErrInvalidTransition) {
			t.Errorf("unexpected error: %v", err)
		}
	}
	if ok != 1 {
		t.Fatalf("%d approvals succeeded", ok)
	}
}

func TestCanTransition(t *testing.T) {
	t.Parallel()
	if review.CanTransition(domain.DraftPublished, domain.DraftScheduled) {
		t.Error("PUBLISHED must be final")
	}
	if !review.CanTransition(domain.DraftFailed, domain.DraftScheduled) {
		t.Error("FAILED -> SCHEDULED must be allowed")
	}
	if _, err := review.New(nil, review.Options{}).Submit(context.Background(), uuid.New(), ""); !errors.Is(err, review.ErrActorRequired) {
		t.Errorf("missing actor: %v", err)
	}
}

// MarkScheduled on an already SCHEDULED draft must lock it, so an Edit that
// runs while the caller's transaction adds entries also cancels those.
func TestMarkScheduledLocksScheduledDraft(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	svc := review.New(st, review.Options{})
	ctx := context.Background()
	d := newDraft(t, st, domain.DraftInReview)
	if _, err := svc.Approve(ctx, d.ID, "rita", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.MarkScheduled(ctx, d.ID, "rita", nil); err != nil {
		t.Fatal(err)
	}
	editDone := make(chan error, 1)
	var entry domain.ScheduleEntry
	err := st.WithTx(ctx, func(q *store.Store) error {
		if _, err := svc.WithStore(q).MarkScheduled(ctx, d.ID, "rita", nil); err != nil {
			return err
		}
		go func() {
			text := "Neu"
			_, err := svc.Edit(ctx, d.ID, review.EditInput{Text: &text}, "alice")
			editDone <- err
		}()
		time.Sleep(300 * time.Millisecond)
		select {
		case err := <-editDone:
			t.Errorf("edit finished while the draft was being scheduled: %v", err)
			editDone <- err
		default:
		}
		entry = domain.ScheduleEntry{DraftID: d.ID, PlannedAt: time.Now().Add(time.Hour)}
		return q.CreateScheduleEntry(ctx, &entry)
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-editDone; err != nil {
		t.Fatal(err)
	}
	got, err := st.GetScheduleEntry(ctx, entry.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != domain.ScheduleCancelled {
		t.Fatalf("entry %s, want CANCELLED", got.Status)
	}
}

// Concurrent selections of sibling variants must not deadlock: each
// transaction locks its own draft first and the selection rewrites all
// siblings, so the sibling locks have to be taken in a fixed order.
func TestConcurrentSelectVariantNoDeadlock(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	svc := review.New(st, review.Options{})
	ctx := context.Background()
	a := newDraft(t, st, domain.DraftInReview)
	b := &domain.PlatformDraft{PostID: a.PostID, Platform: a.Platform, VariantNo: 2, Text: "B"}
	if err := st.CreateDraft(ctx, b); err != nil {
		t.Fatal(err)
	}
	for round := 0; round < 30; round++ {
		var wg sync.WaitGroup
		errs := make([]error, 2)
		for i, id := range []uuid.UUID{a.ID, b.ID} {
			wg.Add(1)
			go func(i int, id uuid.UUID) {
				defer wg.Done()
				_, errs[i] = svc.SelectVariant(ctx, id, "alice")
			}(i, id)
		}
		wg.Wait()
		for _, err := range errs {
			if err != nil {
				t.Fatalf("round %d: %v", round, err)
			}
		}
		ga, _ := st.GetDraft(ctx, a.ID)
		gb, _ := st.GetDraft(ctx, b.ID)
		if ga.Selected == gb.Selected {
			t.Fatalf("round %d: selection a=%v b=%v", round, ga.Selected, gb.Selected)
		}
	}
}

func TestSelectVariantKeepsPublishedSelection(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	svc := review.New(st, review.Options{})
	ctx := context.Background()
	for _, status := range []domain.DraftStatus{domain.DraftPublishing, domain.DraftPublished} {
		a := newDraft(t, st, status)
		if _, err := st.Pool().Exec(ctx, `UPDATE platform_draft SET selected = true WHERE id = $1`, a.ID); err != nil {
			t.Fatal(err)
		}
		b := &domain.PlatformDraft{PostID: a.PostID, Platform: a.Platform, VariantNo: 2, Text: "B", Status: domain.DraftInReview}
		if err := st.CreateDraft(ctx, b); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.SelectVariant(ctx, b.ID, "alice"); !errors.Is(err, review.ErrInvalidTransition) {
			t.Fatalf("select next to %s variant: want ErrInvalidTransition, got %v", status, err)
		}
		ga, _ := st.GetDraft(ctx, a.ID)
		gb, _ := st.GetDraft(ctx, b.ID)
		if !ga.Selected || gb.Selected {
			t.Fatalf("%s: selection moved: a=%v b=%v", status, ga.Selected, gb.Selected)
		}
	}
}

func TestRejectAndUnscheduleVersionGuard(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	svc := review.New(st, review.Options{})
	ctx := context.Background()
	d := newDraft(t, st, domain.DraftInReview)
	stale := d.Version + 1
	if _, err := svc.RejectVersion(ctx, d.ID, &stale, "rita", "nein"); !errors.Is(err, store.ErrVersionConflict) {
		t.Fatalf("reject stale version: %v", err)
	}
	if got, _ := st.GetDraft(ctx, d.ID); got.Status != domain.DraftInReview {
		t.Fatalf("stale reject changed status: %s", got.Status)
	}
	cur := d.Version
	if got, err := svc.RejectVersion(ctx, d.ID, &cur, "rita", "nein"); err != nil || got.Status != domain.DraftRejected {
		t.Fatalf("reject current version: %v %+v", err, got)
	}

	a := approvedDraftIn(t, st, domain.DraftScheduled)
	stale = a.Version + 1
	if _, err := svc.UnscheduleVersion(ctx, a.ID, &stale, "rita", ""); !errors.Is(err, store.ErrVersionConflict) {
		t.Fatalf("unschedule stale version: %v", err)
	}
	if got, _ := st.GetDraft(ctx, a.ID); got.Status != domain.DraftScheduled || !review.IsApproved(got) {
		t.Fatalf("stale unschedule changed the draft: %+v", got)
	}
	cur = a.Version
	if got, err := svc.UnscheduleVersion(ctx, a.ID, &cur, "rita", ""); err != nil || got.Status != domain.DraftDraft {
		t.Fatalf("unschedule current version: %v %+v", err, got)
	}
}

func TestOnlySelectedVariantGoesOut(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	svc := review.New(st, review.Options{})
	ctx := context.Background()
	a := newDraft(t, st, domain.DraftInReview)
	b := &domain.PlatformDraft{PostID: a.PostID, Platform: a.Platform, VariantNo: 2, Text: "B", Status: domain.DraftInReview, Selected: true}
	if err := st.CreateDraft(ctx, b); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Approve(ctx, a.ID, "rita", ""); !errors.Is(err, review.ErrNotSelected) || !errors.Is(err, review.ErrInvalidTransition) {
		t.Fatalf("approve unselected variant: %v", err)
	}
	if _, err := svc.AutoApprove(ctx, a.ID, ""); !errors.Is(err, review.ErrNotSelected) {
		t.Fatalf("auto-approve unselected variant: %v", err)
	}
	if _, err := svc.Approve(ctx, b.ID, "rita", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.MarkScheduled(ctx, b.ID, "rita", nil); err != nil {
		t.Fatal(err)
	}
	// The plan of b keeps the selection.
	if _, err := svc.SelectVariant(ctx, a.ID, "alice"); !errors.Is(err, review.ErrInvalidTransition) {
		t.Fatalf("select away from a scheduled variant: %v", err)
	}
	// An unselected variant that is approved (e.g. selection moved after the
	// approval) cannot be scheduled, retried or published.
	c := &domain.PlatformDraft{PostID: a.PostID, Platform: a.Platform, VariantNo: 3, Text: "C", Status: domain.DraftApproved}
	if err := st.CreateDraft(ctx, c); err != nil {
		t.Fatal(err)
	}
	for _, status := range []domain.DraftStatus{domain.DraftApproved, domain.DraftScheduled, domain.DraftFailed} {
		if _, err := st.Pool().Exec(ctx, `UPDATE platform_draft SET status = $2, approved_version = version WHERE id = $1`,
			c.ID, string(status)); err != nil {
			t.Fatal(err)
		}
		var err error
		switch status {
		case domain.DraftApproved:
			_, err = svc.MarkScheduled(ctx, c.ID, "rita", nil)
		case domain.DraftScheduled:
			_, err = svc.StartPublishing(ctx, c.ID, c.Version, nil)
		case domain.DraftFailed:
			_, err = svc.Retry(ctx, c.ID, "rita", nil)
		}
		if !errors.Is(err, review.ErrNotSelected) {
			t.Fatalf("%s: want ErrNotSelected, got %v", status, err)
		}
	}
}

func TestPublishedIsFinal(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	svc := review.New(st, review.Options{})
	ctx := context.Background()
	d := approvedDraftIn(t, st, domain.DraftScheduled)
	if _, err := svc.StartPublishing(ctx, d.ID, d.Version, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.FinishPublishing(ctx, d.ID, domain.DraftPublished, "", "", nil); err != nil {
		t.Fatal(err)
	}
	text := "nochmal"
	checks := map[string]func() error{
		"retry":            func() error { _, err := svc.Retry(ctx, d.ID, "rita", nil); return err },
		"start publishing": func() error { _, err := svc.StartPublishing(ctx, d.ID, d.Version, nil); return err },
		"schedule":         func() error { _, err := svc.MarkScheduled(ctx, d.ID, "rita", nil); return err },
		"unschedule":       func() error { _, err := svc.Unschedule(ctx, d.ID, "rita", ""); return err },
		"finish again": func() error {
			_, err := svc.FinishPublishing(ctx, d.ID, domain.DraftPublished, "", "", nil)
			return err
		},
		"edit": func() error {
			_, err := svc.Edit(ctx, d.ID, review.EditInput{Text: &text}, "alice")
			return err
		},
	}
	for name, fn := range checks {
		if err := fn(); !errors.Is(err, review.ErrInvalidTransition) {
			t.Fatalf("%s on PUBLISHED: want ErrInvalidTransition, got %v", name, err)
		}
	}
	got, err := st.GetDraft(ctx, d.ID)
	if err != nil || got.Status != domain.DraftPublished || got.Version != d.Version {
		t.Fatalf("published draft changed: %v %+v", err, got)
	}
}

func TestEditValidatesOutsideTxAndFallback(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("uses ValidateLocal when version changes during pre-validation", func(t *testing.T) {
		st := storetest.New(t)
		d := newDraft(t, st, domain.DraftInReview)
		var remoteCalls, localCalls int
		svc := review.New(st, review.Options{
			Validate: func(ctx context.Context, cand *domain.PlatformDraft) []domain.Warning {
				remoteCalls++
				// Simulate a concurrent edit incrementing version before Tx starts.
				bumped := "concurrent"
				if _, err := st.UpdateDraftContent(ctx, d.ID, d.Version, store.DraftContent{Text: bumped}, "bob"); err != nil {
					t.Errorf("concurrent update: %v", err)
				}
				return []domain.Warning{{Code: "remote", Message: "stale"}}
			},
			ValidateLocal: func(_ context.Context, cand *domain.PlatformDraft) []domain.Warning {
				localCalls++
				return []domain.Warning{{Code: "local", Message: "fresh"}}
			},
		})
		text := "mine"
		got, err := svc.Edit(ctx, d.ID, review.EditInput{Text: &text}, "alice")
		if err != nil {
			t.Fatal(err)
		}
		if remoteCalls != 1 || localCalls != 1 {
			t.Fatalf("calls: remote=%d local=%d, want 1 and 1", remoteCalls, localCalls)
		}
		if len(got.Warnings) != 1 || got.Warnings[0].Code != "local" {
			t.Fatalf("warnings = %+v, want local", got.Warnings)
		}
	})

	t.Run("retries outer loop when ValidateLocal is nil", func(t *testing.T) {
		st := storetest.New(t)
		d := newDraft(t, st, domain.DraftInReview)
		var remoteCalls int
		svc := review.New(st, review.Options{
			Validate: func(ctx context.Context, cand *domain.PlatformDraft) []domain.Warning {
				remoteCalls++
				if remoteCalls == 1 {
					if _, err := st.UpdateDraftContent(ctx, d.ID, d.Version, store.DraftContent{Text: "bump"}, "bob"); err != nil {
						t.Errorf("concurrent update: %v", err)
					}
				}
				return []domain.Warning{{Code: "remote-v2", Message: "ok"}}
			},
		})
		text := "mine"
		got, err := svc.Edit(ctx, d.ID, review.EditInput{Text: &text}, "alice")
		if err != nil {
			t.Fatal(err)
		}
		if remoteCalls != 2 {
			t.Fatalf("remoteCalls = %d, want 2", remoteCalls)
		}
		if len(got.Warnings) != 1 || got.Warnings[0].Code != "remote-v2" {
			t.Fatalf("warnings = %+v, want remote-v2", got.Warnings)
		}
	})

	t.Run("fails with version conflict after max retries", func(t *testing.T) {
		st := storetest.New(t)
		d := newDraft(t, st, domain.DraftInReview)
		var remoteCalls int
		svc := review.New(st, review.Options{
			Validate: func(ctx context.Context, cand *domain.PlatformDraft) []domain.Warning {
				remoteCalls++
				if _, err := st.UpdateDraftContent(ctx, d.ID, cand.Version, store.DraftContent{Text: "bump"}, "bob"); err != nil {
					t.Errorf("concurrent update: %v", err)
				}
				return nil
			},
		})
		text := "mine"
		if _, err := svc.Edit(ctx, d.ID, review.EditInput{Text: &text}, "alice"); !errors.Is(err, store.ErrVersionConflict) {
			t.Fatalf("err = %v, want ErrVersionConflict", err)
		}
		if remoteCalls != 3 {
			t.Fatalf("remoteCalls = %d, want 3 (1 initial + 2 retries)", remoteCalls)
		}
	})

	t.Run("uses ValidateLocal when Validate is nil", func(t *testing.T) {
		st := storetest.New(t)
		d := newDraft(t, st, domain.DraftInReview)
		svc := review.New(st, review.Options{
			ValidateLocal: func(_ context.Context, cand *domain.PlatformDraft) []domain.Warning {
				return []domain.Warning{{Code: "only-local", Message: cand.Text}}
			},
		})
		text := "local-only"
		got, err := svc.Edit(ctx, d.ID, review.EditInput{Text: &text}, "alice")
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Warnings) != 1 || got.Warnings[0].Code != "only-local" {
			t.Fatalf("warnings = %+v, want only-local", got.Warnings)
		}
	})
}
