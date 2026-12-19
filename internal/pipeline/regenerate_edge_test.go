package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/review"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
)

type hookEnqueuer struct {
	st         *store.Store
	beforeHook func(ctx context.Context) error
}

func (h *hookEnqueuer) EnqueueSpec(ctx context.Context, s jobs.Spec) (*domain.LLMJob, error) {
	corr, err := json.Marshal(s.Correlation)
	if err != nil {
		return nil, err
	}
	row := &domain.LLMJob{Task: s.Task, Status: domain.JobQueued, Strategy: "primary-fallback", Correlation: corr}
	if err := h.st.CreateLLMJob(ctx, row); err != nil {
		return nil, err
	}
	if h.beforeHook != nil {
		if err := h.beforeHook(ctx); err != nil {
			return row, err
		}
	}
	if s.BeforePublish != nil {
		if err := s.BeforePublish(ctx, row); err != nil {
			return row, err
		}
	}
	return row, nil
}

func TestRegenerateBeforePublishRejectsPublishingAndPublished(t *testing.T) {
	ctx := context.Background()
	for _, finalStatus := range []domain.DraftStatus{domain.DraftPublishing, domain.DraftPublished} {
		t.Run(string(finalStatus), func(t *testing.T) {
			st := storetest.New(t)
			idea := &domain.Idea{Title: "I", Status: domain.IdeaAccepted, Origin: domain.OriginManual, CreatedBy: "alice"}
			if err := st.CreateIdea(ctx, idea); err != nil {
				t.Fatal(err)
			}
			post := &domain.Post{IdeaID: idea.ID, TargetURL: "https://example.org"}
			if err := st.CreatePost(ctx, post); err != nil {
				t.Fatal(err)
			}
			origJob := &domain.LLMJob{Task: domain.TaskDrafts, Status: domain.JobDone, Strategy: "primary-fallback"}
			if err := st.CreateLLMJob(ctx, origJob); err != nil {
				t.Fatal(err)
			}
			d := &domain.PlatformDraft{
				PostID: post.ID, Platform: "mastodon", Text: "alt", Adapter: "claude",
				LLMJobID: &origJob.ID, Status: domain.DraftInReview, UpdatedBy: "alice",
			}
			if err := st.CreateDraft(ctx, d); err != nil {
				t.Fatal(err)
			}
			enq := &hookEnqueuer{
				st: st,
				beforeHook: func(ctx context.Context) error {
					_, err := st.Pool().Exec(ctx, `UPDATE platform_draft SET status = $2 WHERE id = $1`, d.ID, string(finalStatus))
					return err
				},
			}
			svc, err := New(Options{Store: st, Jobs: enq, Config: testConfig(), Registry: testRegistry()})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := svc.Regenerate(ctx, d.ID, "kürzer", "alice"); !errors.Is(err, ErrNotRegenerable) || !errors.Is(err, review.ErrInvalidTransition) {
				t.Fatalf("Regenerate err = %v, want ErrNotRegenerable", err)
			}
			got, err := st.GetDraft(ctx, d.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got.LLMJobID == nil || *got.LLMJobID != origJob.ID {
				t.Fatalf("draft llm_job_id changed to %v, want original %s", got.LLMJobID, origJob.ID)
			}
		})
	}
}

func TestHandleRewritePreservesMissingAltTextWarning(t *testing.T) {
	f := newFixture(t)
	idea := &domain.Idea{Title: "I", Status: domain.IdeaAccepted, Origin: domain.OriginManual, CreatedBy: "alice"}
	if err := f.st.CreateIdea(f.ctx, idea); err != nil {
		t.Fatal(err)
	}
	post := &domain.Post{IdeaID: idea.ID, TargetURL: "https://example.org/artikel"}
	if err := f.st.CreatePost(f.ctx, post); err != nil {
		t.Fatal(err)
	}
	mediaRaw, err := json.Marshal([]domain.MediaAttachment{
		{AssetID: uuid.New(), Kind: domain.MediaKindImage, MIMEType: "image/png", AltText: ""},
	})
	if err != nil {
		t.Fatal(err)
	}
	d := &domain.PlatformDraft{
		PostID: post.ID, Platform: "mastodon", Text: "Alter Text",
		LinkURL: "https://example.org/artikel", Media: mediaRaw,
		Status: domain.DraftInReview, UpdatedBy: "alice",
	}
	if err := f.st.CreateDraft(f.ctx, d); err != nil {
		t.Fatal(err)
	}
	row, err := f.svc.Regenerate(f.ctx, d.ID, "frischer", "alice")
	if err != nil {
		t.Fatal(err)
	}
	res := jobs.Result{Status: domain.JobDone, Adapter: "claude", JSON: json.RawMessage(`{"text":"Neuer Text {{link}}"}`)}
	job := f.finish(t, row, res)
	if err := f.svc.HandleRewrite(f.ctx, job, res); err != nil {
		t.Fatal(err)
	}
	cur, err := f.st.GetDraft(f.ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	foundAlt := false
	for _, w := range cur.Warnings {
		if w.Code == WarningMissingAltText {
			foundAlt = true
		}
	}
	if !foundAlt {
		t.Fatalf("expected %s warning to survive rewrite, got %+v", WarningMissingAltText, cur.Warnings)
	}
	if cur.Text != "Neuer Text {{link}}" {
		t.Fatalf("text = %q, want %q", cur.Text, "Neuer Text {{link}}")
	}

	// Superseded rewrite job result is ignored after a newer regenerate runs.
	row2, err := f.svc.Regenerate(f.ctx, d.ID, "noch frischer", "alice")
	if err != nil {
		t.Fatal(err)
	}
	staleRes := jobs.Result{Status: domain.JobDone, Adapter: "claude", JSON: json.RawMessage(`{"text":"Veralteter Text {{link}}"}`)}
	if err := f.svc.HandleRewrite(f.ctx, job, staleRes); err != nil {
		t.Fatal(err)
	}
	afterStale, err := f.st.GetDraft(f.ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if afterStale.Text != "Neuer Text {{link}}" || afterStale.LLMJobID == nil || *afterStale.LLMJobID != row2.ID {
		t.Fatalf("superseded rewrite mutated draft: text=%q job=%v (want %s)", afterStale.Text, afterStale.LLMJobID, row2.ID)
	}
}
