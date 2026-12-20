package review_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/review"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
)

func TestConcurrentEditsAndApproves(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	ctx := context.Background()
	svc := review.New(st, review.Options{})

	t.Run("multiple edits race ApproveVersion on IN_REVIEW draft", func(t *testing.T) {
		for round := 0; round < 15; round++ {
			d := newDraft(t, st, domain.DraftInReview)
			seenVersion := d.Version
			const writers = 4
			editErrs := make([]error, writers)
			var approveErr error
			start := make(chan struct{})
			var wg sync.WaitGroup
			for i := 0; i < writers; i++ {
				wg.Add(1)
				go func(i int) {
					defer wg.Done()
					<-start
					txt := fmt.Sprintf("edit-%d-%d", round, i)
					_, editErrs[i] = svc.Edit(ctx, d.ID, review.EditInput{Text: &txt}, "alice")
				}(i)
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				_, approveErr = svc.ApproveVersion(ctx, d.ID, &seenVersion, "rita", "ok")
			}()
			close(start)
			wg.Wait()

			for i, err := range editErrs {
				if err != nil {
					t.Fatalf("round %d edit %d failed: %v", round, i, err)
				}
			}
			if approveErr != nil && !errors.Is(approveErr, store.ErrVersionConflict) {
				t.Fatalf("round %d approve unexpected error: %v", round, approveErr)
			}
			got, err := st.GetDraft(ctx, d.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got.Version != seenVersion+writers {
				t.Fatalf("round %d version = %d, want %d", round, got.Version, seenVersion+writers)
			}
			if got.Status != domain.DraftInReview || got.ApprovedVersion != nil {
				t.Fatalf("round %d final state = status=%s approved=%v, want IN_REVIEW with nil approval",
					round, got.Status, got.ApprovedVersion)
			}
			if approveErr == nil {
				var withdrawn int
				if err := st.Pool().QueryRow(ctx, `SELECT count(*) FROM audit_log
					WHERE target_id = $1 AND action = 'draft.edit'
					AND coalesce((details->>'approvalWithdrawn')::bool, false)`, d.ID.String()).Scan(&withdrawn); err != nil {
					t.Fatal(err)
				}
				if withdrawn != 1 {
					t.Fatalf("round %d approvalWithdrawn count = %d, want 1", round, withdrawn)
				}
			}
		}
	})

	t.Run("edit races StartPublishing on SCHEDULED draft", func(t *testing.T) {
		for round := 0; round < 15; round++ {
			d := approvedDraftIn(t, st, domain.DraftScheduled)
			start := make(chan struct{})
			var editErr, pubErr error
			var wg sync.WaitGroup
			wg.Add(2)
			go func() {
				defer wg.Done()
				<-start
				txt := "race-edit"
				_, editErr = svc.Edit(ctx, d.ID, review.EditInput{Text: &txt}, "alice")
			}()
			go func() {
				defer wg.Done()
				<-start
				_, pubErr = svc.StartPublishing(ctx, d.ID, d.Version, nil)
			}()
			close(start)
			wg.Wait()

			if (editErr == nil) == (pubErr == nil) {
				t.Fatalf("round %d: expected exactly one winner, editErr=%v pubErr=%v", round, editErr, pubErr)
			}
			got, err := st.GetDraft(ctx, d.ID)
			if err != nil {
				t.Fatal(err)
			}
			if pubErr == nil {
				if !errors.Is(editErr, review.ErrInvalidTransition) {
					t.Fatalf("round %d: editErr=%v, want ErrInvalidTransition", round, editErr)
				}
				if got.Status != domain.DraftPublishing || !review.IsApproved(got) {
					t.Fatalf("round %d: publishing winner corrupted state: %+v", round, got)
				}
			} else {
				if !errors.Is(pubErr, review.ErrInvalidTransition) {
					t.Fatalf("round %d: pubErr=%v, want ErrInvalidTransition", round, pubErr)
				}
				if got.Status != domain.DraftInReview || got.ApprovedVersion != nil || got.Version != d.Version+1 {
					t.Fatalf("round %d: edit winner corrupted state: %+v", round, got)
				}
			}
		}
	})
}

func TestConcurrentApproveAndSelectVariant(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	ctx := context.Background()
	svc := review.New(st, review.Options{})

	for round := 0; round < 15; round++ {
		a := newDraft(t, st, domain.DraftInReview)
		if _, err := st.Pool().Exec(ctx, `UPDATE platform_draft SET selected = true WHERE id = $1`, a.ID); err != nil {
			t.Fatal(err)
		}
		b := &domain.PlatformDraft{PostID: a.PostID, Platform: a.Platform, VariantNo: 2, Text: "B", Status: domain.DraftInReview}
		if err := st.CreateDraft(ctx, b); err != nil {
			t.Fatal(err)
		}

		start := make(chan struct{})
		var approveErr, selectErr error
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			_, approveErr = svc.Approve(ctx, a.ID, "rita", "go")
		}()
		go func() {
			defer wg.Done()
			<-start
			_, selectErr = svc.SelectVariant(ctx, b.ID, "alice")
		}()
		close(start)
		wg.Wait()

		if selectErr != nil {
			t.Fatalf("round %d: SelectVariant(b) failed: %v", round, selectErr)
		}
		ga, _ := st.GetDraft(ctx, a.ID)
		gb, _ := st.GetDraft(ctx, b.ID)
		if ga.Selected || !gb.Selected {
			t.Fatalf("round %d: selection a=%v b=%v, want a=false b=true", round, ga.Selected, gb.Selected)
		}
		if approveErr == nil {
			if ga.Status != domain.DraftApproved || !review.IsApproved(ga) {
				t.Fatalf("round %d: approved a has unexpected state: %+v", round, ga)
			}
			if _, err := svc.MarkScheduled(ctx, a.ID, "rita", nil); !errors.Is(err, review.ErrNotSelected) {
				t.Fatalf("round %d: deselected approved a must fail MarkScheduled with ErrNotSelected, got %v", round, err)
			}
		} else if !errors.Is(approveErr, review.ErrNotSelected) {
			t.Fatalf("round %d: unexpected approveErr=%v, want ErrNotSelected", round, approveErr)
		}
	}
}

func TestConcurrentMarkScheduledAndSelectVariant(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	ctx := context.Background()
	svc := review.New(st, review.Options{})

	for round := 0; round < 15; round++ {
		a := approvedDraftIn(t, st, domain.DraftApproved)
		if _, err := st.Pool().Exec(ctx, `UPDATE platform_draft SET selected = true WHERE id = $1`, a.ID); err != nil {
			t.Fatal(err)
		}
		b := &domain.PlatformDraft{PostID: a.PostID, Platform: a.Platform, VariantNo: 2, Text: "B", Status: domain.DraftInReview}
		if err := st.CreateDraft(ctx, b); err != nil {
			t.Fatal(err)
		}

		start := make(chan struct{})
		var schedErr, selectErr error
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			_, schedErr = svc.MarkScheduled(ctx, a.ID, "rita", nil)
		}()
		go func() {
			defer wg.Done()
			<-start
			_, selectErr = svc.SelectVariant(ctx, b.ID, "alice")
		}()
		close(start)
		wg.Wait()

		if (schedErr == nil) == (selectErr == nil) {
			t.Fatalf("round %d: expected exactly one winner, schedErr=%v selectErr=%v", round, schedErr, selectErr)
		}
		ga, _ := st.GetDraft(ctx, a.ID)
		gb, _ := st.GetDraft(ctx, b.ID)
		if schedErr == nil {
			if !errors.Is(selectErr, review.ErrInvalidTransition) {
				t.Fatalf("round %d: selectErr=%v, want ErrInvalidTransition", round, selectErr)
			}
			if ga.Status != domain.DraftScheduled || !ga.Selected || gb.Selected {
				t.Fatalf("round %d: schedule winner corrupted selection: a=(%s,%v) b=%v", round, ga.Status, ga.Selected, gb.Selected)
			}
		} else {
			if !errors.Is(schedErr, review.ErrNotSelected) {
				t.Fatalf("round %d: schedErr=%v, want ErrNotSelected", round, schedErr)
			}
			if ga.Status != domain.DraftApproved || ga.Selected || !gb.Selected {
				t.Fatalf("round %d: select winner corrupted state: a=(%s,%v) b=%v", round, ga.Status, ga.Selected, gb.Selected)
			}
		}
	}
}

func TestMarkScheduledAlreadyScheduledRejectsDeselected(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	ctx := context.Background()
	svc := review.New(st, review.Options{})

	a := approvedDraftIn(t, st, domain.DraftScheduled)
	b := &domain.PlatformDraft{PostID: a.PostID, Platform: a.Platform, VariantNo: 2, Text: "B", Selected: true, Status: domain.DraftInReview}
	if err := st.CreateDraft(ctx, b); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.MarkScheduled(ctx, a.ID, "rita", nil); !errors.Is(err, review.ErrNotSelected) {
		t.Fatalf("already-SCHEDULED deselected draft: got %v, want ErrNotSelected", err)
	}
}

func TestVariantSwitchingPreservesWarningsAndApprovalState(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	ctx := context.Background()
	svc := review.New(st, review.Options{})

	a := newDraft(t, st, domain.DraftInReview)
	warnA := []domain.Warning{{Code: "too-long", Message: "Text ist zu lang."}}
	a, err := svc.Edit(ctx, a.ID, review.EditInput{Warnings: &warnA}, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SelectVariant(ctx, a.ID, "alice"); err != nil {
		t.Fatal(err)
	}

	mediaRaw, err := json.Marshal([]domain.MediaAttachment{
		{AssetID: uuid.New(), Kind: domain.MediaKindImage, MIMEType: "image/png", AltText: ""},
	})
	if err != nil {
		t.Fatal(err)
	}
	warnB := []domain.Warning{
		{Code: "missing-alt-text", Message: "Für ein Bild (#1) fehlt der Alternativtext (Alt-Text)."},
		{Code: "forbidden-phrase", Message: "Verbotene Formulierung"},
	}
	b := &domain.PlatformDraft{
		PostID: a.PostID, Platform: a.Platform, VariantNo: 2, Text: "Variante B",
		Media: mediaRaw, Warnings: warnB, Status: domain.DraftDraft, UpdatedBy: "alice",
	}
	if err := st.CreateDraft(ctx, b); err != nil {
		t.Fatal(err)
	}
	// A PUBLISHED variant on a different platform must not block switching on a.Platform.
	other := &domain.PlatformDraft{
		PostID: a.PostID, Platform: "other-platform", VariantNo: 1, Text: "Other",
		Selected: true, Status: domain.DraftPublished, UpdatedBy: "alice",
	}
	if err := st.CreateDraft(ctx, other); err != nil {
		t.Fatal(err)
	}

	selB, err := svc.SelectVariant(ctx, b.ID, "alice")
	if err != nil {
		t.Fatalf("switch a -> b with warnings and other platform published: %v", err)
	}
	if !selB.Selected || selB.Status != domain.DraftDraft || len(selB.Warnings) != 2 {
		t.Fatalf("selected b = %+v", selB)
	}
	// Idempotent re-select keeps warnings.
	if again, err := svc.SelectVariant(ctx, b.ID, "alice"); err != nil || !again.Selected || len(again.Warnings) != 2 {
		t.Fatalf("idempotent SelectVariant(b): %+v, %v", again, err)
	}
	gotA, err := st.GetDraft(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotA.Selected || gotA.Status != domain.DraftInReview || len(gotA.Warnings) != 1 || gotA.Warnings[0].Code != "too-long" {
		t.Fatalf("deselected a lost warnings or state: %+v", gotA)
	}

	// Submit & approve b (warnings are non-blocking), then switch away to a, then back to b.
	if _, err := svc.Submit(ctx, b.ID, "alice"); err != nil {
		t.Fatal(err)
	}
	appB, err := svc.Approve(ctx, b.ID, "rita", "mit Warnung okay")
	if err != nil || len(appB.Warnings) != 2 {
		t.Fatalf("approve b with warnings: %+v, %v", appB, err)
	}
	if _, err := svc.SelectVariant(ctx, a.ID, "alice"); err != nil {
		t.Fatalf("switch off unscheduled approved b: %v", err)
	}
	if _, err := svc.MarkScheduled(ctx, b.ID, "rita", nil); !errors.Is(err, review.ErrNotSelected) {
		t.Fatalf("schedule deselected approved b: got %v, want ErrNotSelected", err)
	}
	if _, err := svc.SelectVariant(ctx, b.ID, "alice"); err != nil {
		t.Fatalf("switch back to b: %v", err)
	}
	schedB, err := svc.MarkScheduled(ctx, b.ID, "rita", nil)
	if err != nil || schedB.Status != domain.DraftScheduled || len(schedB.Warnings) != 2 {
		t.Fatalf("schedule re-selected b: %+v, %v", schedB, err)
	}
	entry := &domain.ScheduleEntry{DraftID: b.ID, PlannedAt: time.Now().Add(time.Hour)}
	if err := st.CreateScheduleEntry(ctx, entry); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SelectVariant(ctx, a.ID, "alice"); !errors.Is(err, review.ErrInvalidTransition) {
		t.Fatalf("switch off scheduled b: got %v, want ErrInvalidTransition", err)
	}
}

func TestIsApprovedNilDraft(t *testing.T) {
	if review.IsApproved(nil) {
		t.Fatal("IsApproved(nil) must return false")
	}
}

func TestMarkScheduledRequiresActor(t *testing.T) {
	svc := review.New(nil, review.Options{})
	if _, err := svc.MarkScheduled(context.Background(), uuid.New(), "   ", nil); !errors.Is(err, review.ErrActorRequired) {
		t.Fatalf("got %v, want ErrActorRequired", err)
	}
}
