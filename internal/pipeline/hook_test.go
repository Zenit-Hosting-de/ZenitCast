package pipeline

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"testing"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs"
)

func TestNotifyDraftSubmittedHookUnit(t *testing.T) {
	t.Parallel()

	// Nil receiver, nil draft, and nil hook must all be safe no-ops.
	var nilSvc *Service
	nilSvc.notifyDraftSubmitted(context.Background(), &domain.PlatformDraft{ID: uuid.New()})
	emptySvc := &Service{}
	emptySvc.notifyDraftSubmitted(context.Background(), nil)
	emptySvc.notifyDraftSubmitted(context.Background(), &domain.PlatformDraft{ID: uuid.New()})

	// Hook fires with a detached context and a cloned draft snapshot.
	accID := uuid.New()
	jobID := uuid.New()
	approvedVer := 1
	orig := &domain.PlatformDraft{
		ID:              uuid.New(),
		PostID:          uuid.New(),
		Platform:        "mastodon",
		AccountID:       &accID,
		LLMJobID:        &jobID,
		ApprovedVersion: &approvedVer,
		Text:            "Hallo Welt {{link}}",
		Hashtags:        []string{"#Zenit"},
		Media:           json.RawMessage(`[]`),
		Warnings:        []domain.Warning{{Code: "info", Message: "test"}},
		Status:          domain.DraftInReview,
	}

	var got *domain.PlatformDraft
	var gotCtxErr error
	svc := &Service{
		log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		onDraftSubmitted: func(ctx context.Context, d *domain.PlatformDraft) {
			gotCtxErr = ctx.Err()
			got = d
			// Mutate callback copy to verify isolation from caller's draft.
			d.Text = "mutated"
			d.Hashtags[0] = "#Mutated"
			*d.AccountID = uuid.New()
			*d.LLMJobID = uuid.New()
			*d.ApprovedVersion = 99
			d.Warnings[0].Code = "mutated"
		},
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	svc.notifyDraftSubmitted(ctx, orig)

	if got == nil {
		t.Fatal("OnDraftSubmitted was not invoked")
	}
	if gotCtxErr != nil {
		t.Fatalf("expected detached context (nil err), got %v", gotCtxErr)
	}
	if got.ID != orig.ID || got.Platform != orig.Platform || got.Status != domain.DraftInReview {
		t.Fatalf("unexpected draft metadata passed to hook: %+v", got)
	}
	if orig.Text != "Hallo Welt {{link}}" || orig.Hashtags[0] != "#Zenit" || *orig.AccountID != accID ||
		*orig.LLMJobID != jobID || *orig.ApprovedVersion != 1 || orig.Warnings[0].Code != "info" {
		t.Fatalf("hook mutation leaked back into original draft: %+v", orig)
	}

	// Panicking callback must be recovered.
	panicSvc := &Service{
		log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		onDraftSubmitted: func(context.Context, *domain.PlatformDraft) {
			panic("boom")
		},
	}
	panicSvc.notifyDraftSubmitted(context.Background(), orig)
}

func TestHandleDraftsInvokesOnDraftSubmitted(t *testing.T) {
	t.Run("fires for submitted IN_REVIEW draft and not on duplicate delivery", func(t *testing.T) {
		f := newFixture(t)
		var got []*domain.PlatformDraft
		var err error
		f.svc, err = New(Options{
			Store:    f.st,
			Jobs:     f.jobs,
			Config:   testConfig(),
			Registry: testRegistry(),
			OnDraftSubmitted: func(_ context.Context, d *domain.PlatformDraft) {
				got = append(got, d)
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		_, item, camp := f.source(t, false)
		idea := f.idea(t, item, camp)
		ar, err := f.svc.AcceptIdea(f.ctx, idea.ID, []string{"mastodon"}, false, "alice")
		if err != nil {
			t.Fatal(err)
		}
		res := jobs.Result{Status: domain.JobDone, Adapter: "claude", JSON: json.RawMessage(`{"text":"Hallo {{link}}"}`)}
		job := f.finish(t, f.jobs.rows[0], res)
		if err := f.svc.HandleDrafts(f.ctx, job, res); err != nil {
			t.Fatal(err)
		}
		if err := f.svc.HandleDrafts(f.ctx, job, res); err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 {
			t.Fatalf("OnDraftSubmitted calls = %d, want 1", len(got))
		}
		if got[0].PostID != ar.PostID || got[0].Platform != "mastodon" || got[0].Status != domain.DraftInReview {
			t.Fatalf("unexpected submitted draft: %+v", got[0])
		}
	})

	t.Run("skips auto-approved draft", func(t *testing.T) {
		f := newFixture(t)
		var autoGot int
		svcAuto, err := New(Options{
			Store:    f.st,
			Jobs:     f.jobs,
			Config:   testConfig(),
			Registry: testRegistry(),
			OnDraftSubmitted: func(context.Context, *domain.PlatformDraft) {
				autoGot++
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		_, item, camp := f.source(t, true)
		idea := f.idea(t, item, camp)
		if _, err := svcAuto.AcceptIdea(f.ctx, idea.ID, []string{"mastodon"}, false, "alice"); err != nil {
			t.Fatal(err)
		}
		res := jobs.Result{Status: domain.JobDone, Adapter: "claude", JSON: json.RawMessage(`{"text":"Auto ok {{link}}"}`)}
		job := f.finish(t, f.jobs.rows[0], res)
		if err := svcAuto.HandleDrafts(f.ctx, job, res); err != nil {
			t.Fatal(err)
		}
		if autoGot != 0 {
			t.Fatalf("expected 0 callbacks for auto-approved draft, got %d", autoGot)
		}
	})

	t.Run("recovers callback panic without failing HandleDrafts", func(t *testing.T) {
		f := newFixture(t)
		svcPanic, err := New(Options{
			Store:    f.st,
			Jobs:     f.jobs,
			Config:   testConfig(),
			Registry: testRegistry(),
			Logger:   slog.New(slog.NewTextHandler(io.Discard, nil)),
			OnDraftSubmitted: func(context.Context, *domain.PlatformDraft) {
				panic("discord down")
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		_, item, camp := f.source(t, false)
		idea := f.idea(t, item, camp)
		if _, err := svcPanic.AcceptIdea(f.ctx, idea.ID, []string{"mastodon"}, false, "alice"); err != nil {
			t.Fatal(err)
		}
		res := jobs.Result{Status: domain.JobDone, Adapter: "claude", JSON: json.RawMessage(`{"text":"Panic safe {{link}}"}`)}
		job := f.finish(t, f.jobs.rows[0], res)
		if err := svcPanic.HandleDrafts(f.ctx, job, res); err != nil {
			t.Fatalf("HandleDrafts failed on callback panic: %v", err)
		}
	})

	t.Run("fires on HandleRewrite when DRAFT is submitted for review", func(t *testing.T) {
		f := newFixture(t)
		var got []*domain.PlatformDraft
		svc, err := New(Options{
			Store:    f.st,
			Jobs:     f.jobs,
			Config:   testConfig(),
			Registry: testRegistry(),
			OnDraftSubmitted: func(_ context.Context, d *domain.PlatformDraft) {
				got = append(got, d)
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		idea := &domain.Idea{Title: "I", Status: domain.IdeaAccepted, Origin: domain.OriginManual, CreatedBy: "alice"}
		if err := f.st.CreateIdea(f.ctx, idea); err != nil {
			t.Fatal(err)
		}
		post := &domain.Post{IdeaID: idea.ID, TargetURL: "https://example.org/artikel"}
		if err := f.st.CreatePost(f.ctx, post); err != nil {
			t.Fatal(err)
		}
		d := &domain.PlatformDraft{
			PostID: post.ID, Platform: "mastodon", Text: "Alt {{link}}",
			LinkURL: "https://example.org/artikel?utm_source=mastodon&utm_medium=social",
			Status:  domain.DraftRejected, UpdatedBy: "alice",
		}
		if err := f.st.CreateDraft(f.ctx, d); err != nil {
			t.Fatal(err)
		}
		row, err := svc.Regenerate(f.ctx, d.ID, "besser", "alice")
		if err != nil {
			t.Fatal(err)
		}
		res := jobs.Result{Status: domain.JobDone, Adapter: "claude", JSON: json.RawMessage(`{"text":"Neu {{link}}"}`)}
		job := f.finish(t, row, res)
		if err := svc.HandleRewrite(f.ctx, job, res); err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || got[0].ID != d.ID || got[0].Status != domain.DraftInReview {
			t.Fatalf("OnDraftSubmitted after rewrite = %+v, want 1 IN_REVIEW draft %s", got, d.ID)
		}
	})
}
