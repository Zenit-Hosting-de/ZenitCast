package main

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

type fakeDraftWaitStore struct {
	mu     sync.Mutex
	polls  int
	drafts []domain.PlatformDraft
	jobs   map[uuid.UUID]domain.LLMJobStatus
	onPoll func(poll int, s *fakeDraftWaitStore)
}

func (f *fakeDraftWaitStore) ListDraftsByPost(_ context.Context, _ uuid.UUID) ([]domain.PlatformDraft, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.polls++
	if f.onPoll != nil {
		f.onPoll(f.polls, f)
	}
	return append([]domain.PlatformDraft(nil), f.drafts...), nil
}

func (f *fakeDraftWaitStore) GetLLMJob(_ context.Context, id uuid.UUID) (*domain.LLMJob, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return &domain.LLMJob{ID: id, Status: f.jobs[id]}, nil
}

func TestWaitForAutopilotDrafts(t *testing.T) {
	t.Run("polls until job finishes and draft exists", func(t *testing.T) {
		jobID := uuid.New()
		draftID := uuid.New()
		st := &fakeDraftWaitStore{
			jobs: map[uuid.UUID]domain.LLMJobStatus{jobID: domain.JobQueued},
			onPoll: func(poll int, s *fakeDraftWaitStore) {
				if poll == 2 {
					s.jobs[jobID] = domain.JobRunning
				}
				if poll == 3 {
					s.jobs[jobID] = domain.JobDone
					s.drafts = []domain.PlatformDraft{{ID: draftID}}
				}
			},
		}
		got := waitForAutopilotDrafts(context.Background(), st, uuid.New(), []uuid.UUID{jobID}, 5*time.Millisecond, time.Second, 50*time.Millisecond)
		if len(got) != 1 || got[0] != draftID {
			t.Fatalf("got draft IDs %v, want [%s]", got, draftID)
		}
	})

	t.Run("returns early when job fails", func(t *testing.T) {
		jobID := uuid.New()
		st := &fakeDraftWaitStore{
			jobs: map[uuid.UUID]domain.LLMJobStatus{jobID: domain.JobFailed},
		}
		start := time.Now()
		got := waitForAutopilotDrafts(context.Background(), st, uuid.New(), []uuid.UUID{jobID}, 5*time.Millisecond, time.Second, 500*time.Millisecond)
		if len(got) != 0 {
			t.Fatalf("expected no drafts, got %v", got)
		}
		if time.Since(start) > 200*time.Millisecond {
			t.Fatalf("expected immediate return on failed job, took %s", time.Since(start))
		}
	})

	t.Run("respects grace window after done without draft yet", func(t *testing.T) {
		jobID := uuid.New()
		draftID := uuid.New()
		st := &fakeDraftWaitStore{
			jobs: map[uuid.UUID]domain.LLMJobStatus{jobID: domain.JobDone},
			onPoll: func(poll int, s *fakeDraftWaitStore) {
				if poll == 3 {
					s.drafts = []domain.PlatformDraft{{ID: draftID}}
				}
			},
		}
		got := waitForAutopilotDrafts(context.Background(), st, uuid.New(), []uuid.UUID{jobID}, 5*time.Millisecond, time.Second, 200*time.Millisecond)
		if len(got) != 1 || got[0] != draftID {
			t.Fatalf("got draft IDs %v, want [%s]", got, draftID)
		}
	})
}
