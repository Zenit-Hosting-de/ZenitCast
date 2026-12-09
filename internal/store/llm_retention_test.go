package store_test

import (
	"context"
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

// Retention deletes in batches; every old job must go however the count
// divides into batches, and the kept jobs must stay.
func TestDeleteLLMJobsBeforeInBatches(t *testing.T) {
	t.Parallel()
	for _, n := range []int{4, 5} {
		s := storetest.New(t)
		c := ctx(t)
		old := time.Now().Add(-200 * 24 * time.Hour)
		for i := 0; i < n; i++ {
			j := &domain.LLMJob{Task: domain.TaskDrafts, CreatedAt: old}
			must(t, s.CreateLLMJob(c, j))
			_, err := s.UpdateLLMJobStatus(c, j.ID, domain.JobQueued, domain.JobDone, nil)
			must(t, err)
			must(t, s.MarkLLMJobHandled(c, j.ID))
		}
		kept := &domain.LLMJob{Task: domain.TaskDrafts, CreatedAt: old}
		must(t, s.CreateLLMJob(c, kept))

		got, err := s.DeleteLLMJobsBeforeBatch(c, time.Now().Add(-90*24*time.Hour), 2)
		must(t, err)
		if got != int64(n) {
			t.Fatalf("%d old jobs: deleted %d", n, got)
		}
		left, err := s.ListLLMJobs(c, store.LLMJobFilter{})
		must(t, err)
		if len(left) != 1 || left[0].ID != kept.ID {
			t.Fatalf("%d old jobs: left %+v", n, left)
		}
	}
}

// LLM call retention deletes in batches of 5000; every old call must go
// whether the count fills the last batch exactly or spills into one more,
// and recent calls must stay.
func TestDeleteLLMCallsBeforeInBatches(t *testing.T) {
	t.Parallel()
	for _, n := range []int{5000, 5001} {
		s := storetest.New(t)
		c := ctx(t)
		job := &domain.LLMJob{Task: domain.TaskDrafts}
		must(t, s.CreateLLMJob(c, job))
		old := time.Now().Add(-200 * 24 * time.Hour)
		_, err := s.Pool().Exec(c, `INSERT INTO llm_call (id, job_id, task, adapter, status, created_at)
			SELECT gen_random_uuid(), $1, 'drafts', 'a', 'SUCCESS', $2::timestamptz + g * interval '1 second'
			FROM generate_series(1, $3) AS g`, job.ID, old, n)
		must(t, err)
		recent := &domain.LLMCall{JobID: job.ID, Task: job.Task, Adapter: "a", Status: domain.CallSuccess}
		must(t, s.InsertLLMCall(c, recent))

		got, err := s.DeleteLLMCallsBefore(c, time.Now().Add(-90*24*time.Hour))
		must(t, err)
		if got != int64(n) {
			t.Fatalf("%d old calls: deleted %d", n, got)
		}
		left, err := s.ListLLMCalls(c, store.LLMCallFilter{JobID: &job.ID})
		must(t, err)
		if len(left) != 1 || left[0].ID != recent.ID {
			t.Fatalf("%d old calls: left %d calls", n, len(left))
		}
	}
}

// A cancelled context stops the retention instead of deleting on.
func TestDeleteLLMCallsBeforeCancelled(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c, cancel := context.WithCancel(ctx(t))
	cancel()
	if _, err := s.DeleteLLMCallsBefore(c, time.Now()); err == nil {
		t.Fatal("cancelled context: no error")
	}
}
