package review_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/review"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
)

func TestMissingAltTextWarningIsNonBlocking(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	ctx := context.Background()
	svc := review.New(st, review.Options{})

	d := newDraft(t, st, domain.DraftInReview)
	mediaBytes, err := json.Marshal([]domain.MediaAttachment{
		{AssetID: uuid.New(), Kind: domain.MediaKindImage, MIMEType: "image/png", AltText: ""},
	})
	if err != nil {
		t.Fatal(err)
	}
	mediaRaw := json.RawMessage(mediaBytes)
	warnings := []domain.Warning{
		{Code: "missing-alt-text", Message: "Für ein Bild (#1) fehlt der Alternativtext (Alt-Text)."},
	}
	d, err = svc.Edit(ctx, d.ID, review.EditInput{Media: &mediaRaw, Warnings: &warnings}, "alice")
	if err != nil {
		t.Fatalf("edit draft with missing-alt-text warning: %v", err)
	}
	if len(d.Warnings) != 1 || d.Warnings[0].Code != "missing-alt-text" {
		t.Fatalf("warnings = %+v, want missing-alt-text", d.Warnings)
	}

	// Approve, ApproveVersion, MarkScheduled and StartPublishing must not be
	// blocked by the non-blocking missing-alt-text warning.
	v := d.Version
	approved, err := svc.ApproveVersion(ctx, d.ID, &v, "rita", "trotzdem freigeben")
	if err != nil {
		t.Fatalf("ApproveVersion blocked by missing-alt-text warning: %v", err)
	}
	if approved.Status != domain.DraftApproved || !review.IsApproved(approved) {
		t.Fatalf("approved draft = %+v", approved)
	}
	scheduled, err := svc.MarkScheduled(ctx, d.ID, "rita", nil)
	if err != nil || scheduled.Status != domain.DraftScheduled {
		t.Fatalf("MarkScheduled = %+v, %v", scheduled, err)
	}
	publishing, err := svc.StartPublishing(ctx, d.ID, scheduled.Version, nil)
	if err != nil || publishing.Status != domain.DraftPublishing {
		t.Fatalf("StartPublishing = %+v, %v", publishing, err)
	}
}

func TestVariantSelectionAndRegenerateEdgeCases(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	ctx := context.Background()
	svc := review.New(st, review.Options{})

	t.Run("select moves off unscheduled approved variant and blocks scheduling it", func(t *testing.T) {
		a := newDraft(t, st, domain.DraftInReview)
		b := &domain.PlatformDraft{PostID: a.PostID, Platform: a.Platform, VariantNo: 2, Text: "B", Status: domain.DraftInReview}
		if err := st.CreateDraft(ctx, b); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.SelectVariant(ctx, a.ID, "alice"); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.Approve(ctx, a.ID, "rita", ""); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.SelectVariant(ctx, b.ID, "alice"); err != nil {
			t.Fatalf("moving selection off unscheduled APPROVED variant should succeed: %v", err)
		}
		if _, err := svc.MarkScheduled(ctx, a.ID, "rita", nil); !errors.Is(err, review.ErrNotSelected) {
			t.Fatalf("scheduling deselected approved variant: got %v, want ErrNotSelected", err)
		}
	})

	t.Run("select rejects moving off selected failed variant", func(t *testing.T) {
		a := approvedDraftIn(t, st, domain.DraftFailed)
		if _, err := st.Pool().Exec(ctx, `UPDATE platform_draft SET selected = true WHERE id = $1`, a.ID); err != nil {
			t.Fatal(err)
		}
		b := &domain.PlatformDraft{PostID: a.PostID, Platform: a.Platform, VariantNo: 2, Text: "B", Status: domain.DraftInReview}
		if err := st.CreateDraft(ctx, b); err != nil {
			t.Fatal(err)
		}
		var te *review.TransitionError
		if _, err := svc.SelectVariant(ctx, b.ID, "alice"); !errors.As(err, &te) || te.From != domain.DraftFailed || te.Action != review.ActionSelect {
			t.Fatalf("select off FAILED sibling: got %v, want TransitionError{select, FAILED}", err)
		}
	})

	t.Run("prepare regenerate checks approved, failed, rejected and publishing", func(t *testing.T) {
		for _, stName := range []domain.DraftStatus{domain.DraftApproved, domain.DraftFailed} {
			d := approvedDraftIn(t, st, stName)
			if _, err := svc.PrepareRegenerate(ctx, d.ID, nil, false, "alice", "neu"); !errors.Is(err, review.ErrResetRequired) {
				t.Fatalf("%s without confirmReset: got %v, want ErrResetRequired", stName, err)
			}
			upd, err := svc.PrepareRegenerate(ctx, d.ID, &d.Version, true, "alice", "neu")
			if err != nil || upd.Status != domain.DraftDraft || upd.ApprovedVersion != nil {
				t.Fatalf("%s with confirmReset: got %+v, %v", stName, upd, err)
			}
		}

		rej := newDraft(t, st, domain.DraftRejected)
		got, err := svc.PrepareRegenerate(ctx, rej.ID, nil, false, "alice", "neu")
		if err != nil || got.Status != domain.DraftRejected {
			t.Fatalf("REJECTED without confirmReset: got %+v, %v", got, err)
		}

		pub := approvedDraftIn(t, st, domain.DraftPublishing)
		if _, err := svc.PrepareRegenerate(ctx, pub.ID, nil, true, "alice", "neu"); !errors.Is(err, review.ErrInvalidTransition) {
			t.Fatalf("PUBLISHING with confirmReset: got %v, want ErrInvalidTransition", err)
		}
	})
}
