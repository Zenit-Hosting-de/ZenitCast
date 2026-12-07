package store_test

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
)

// LLM log retention must also remove the prompt and output stored with
// the job, not only the llm_call rows.
func TestDeleteLLMJobsBefore(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := ctx(t)
	old := time.Now().Add(-200 * 24 * time.Hour)
	newJob := func(created time.Time, finish domain.LLMJobStatus, handled bool) *domain.LLMJob {
		j := &domain.LLMJob{Task: domain.TaskDrafts, Request: json.RawMessage(`{"prompt":"secret"}`), CreatedAt: created}
		must(t, s.CreateLLMJob(c, j))
		if finish != "" {
			_, err := s.UpdateLLMJobStatus(c, j.ID, domain.JobQueued, finish, json.RawMessage(`{"text":"out"}`))
			must(t, err)
		}
		if handled {
			must(t, s.MarkLLMJobHandled(c, j.ID))
		}
		return j
	}
	gone := newJob(old, domain.JobDone, true)
	must(t, s.InsertLLMCall(c, &domain.LLMCall{JobID: gone.ID, Task: gone.Task, Adapter: "a", Status: domain.CallSuccess}))
	idea := &domain.Idea{Title: "I", Status: domain.IdeaNew, Origin: domain.OriginLLM, LLMJobID: &gone.ID}
	must(t, s.CreateIdea(c, idea))
	queued := newJob(old, "", false)
	unhandled := newJob(old, domain.JobDone, false) // finished just now, result not handled yet
	recent := newJob(time.Now(), domain.JobDone, true)

	n, err := s.DeleteLLMJobsBefore(c, time.Now().Add(-90*24*time.Hour))
	must(t, err)
	if n != 1 {
		t.Fatalf("deleted %d jobs, want 1", n)
	}
	if _, err := s.GetLLMJob(c, gone.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("old job still there: %v", err)
	}
	for _, j := range []*domain.LLMJob{queued, unhandled, recent} {
		if _, err := s.GetLLMJob(c, j.ID); err != nil {
			t.Fatalf("job %s removed: %v", j.ID, err)
		}
	}
	got, err := s.GetIdea(c, idea.ID)
	must(t, err)
	if got.LLMJobID != nil {
		t.Fatalf("idea keeps llm_job_id %v", got.LLMJobID)
	}
}
