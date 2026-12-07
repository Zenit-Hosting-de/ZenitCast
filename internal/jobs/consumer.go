package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

// handlerTimeout bounds one handler call, which is not cancelled when the
// consumer's context ends.
const handlerTimeout = 2 * time.Minute

// Handler processes the result of a finished job (DONE or FAILED). It runs
// after the job status, the result and the call records were committed.
type Handler func(ctx context.Context, job domain.LLMJob, result Result) error

// ResultConsumer persists worker messages (app side) and dispatches
// finished jobs to the handler registered for their task.
type ResultConsumer struct {
	q        *Queue
	st       *store.Store
	log      *slog.Logger
	consumer string

	mu       sync.RWMutex
	handlers map[string]Handler

	// HandlerAttempts is how often a failing handler is called (default 3).
	HandlerAttempts int
	// HandlerBackoff is the wait before the first handler retry (doubled
	// each time, default 1s).
	HandlerBackoff time.Duration
}

// NewResultConsumer returns a consumer in group "app".
func NewResultConsumer(q *Queue, st *store.Store, logger *slog.Logger) *ResultConsumer {
	if logger == nil {
		logger = slog.Default()
	}
	host, _ := os.Hostname()
	return &ResultConsumer{
		q: q, st: st, log: logger.With("component", "jobs-results"),
		consumer: host + "-" + strconv.Itoa(os.Getpid()),
		handlers: map[string]Handler{}, HandlerAttempts: 3, HandlerBackoff: time.Second,
	}
}

// Register sets the handler for a task (replacing an earlier one).
func (rc *ResultConsumer) Register(task string, h Handler) {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	rc.handlers[task] = h
}

// Run consumes the results stream until ctx ends.
func (rc *ResultConsumer) Run(ctx context.Context) error {
	if err := rc.q.EnsureGroups(ctx); err != nil {
		return err
	}
	lastReclaim := time.Time{}
	for ctx.Err() == nil {
		if time.Since(lastReclaim) > 30*time.Second {
			lastReclaim = time.Now()
			if ds, err := rc.q.ReclaimMessages(ctx, rc.consumer, time.Minute, 50); err == nil {
				rc.process(ctx, ds)
			}
		}
		ds, err := rc.q.ConsumeMessages(ctx, rc.consumer, 20, 2*time.Second)
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			rc.log.Warn("read results", "err", err)
			sleepCtx(ctx, 2*time.Second)
			continue
		}
		rc.process(ctx, ds)
	}
	return nil
}

func (rc *ResultConsumer) process(ctx context.Context, ds []MessageDelivery) {
	for _, d := range ds {
		if d.Err != nil {
			rc.log.Error("drop malformed result message", "id", d.StreamID, "err", d.Err)
			_ = rc.q.AckMessage(ctx, d.StreamID)
			continue
		}
		if err := rc.Handle(ctx, d.Message); err != nil {
			// Left pending; reclaimed and retried later.
			rc.log.Error("process result message", "kind", d.Message.Kind, "job", d.Message.JobID, "err", err)
			continue
		}
		if err := rc.q.AckMessage(ctx, d.StreamID); err != nil {
			rc.log.Warn("ack result message", "err", err)
		}
	}
}

// Handle persists one message and, for a final result, calls the handler.
// It is idempotent: a result for a job that is already final is ignored.
func (rc *ResultConsumer) Handle(ctx context.Context, m Message) error {
	switch m.Kind {
	case KindStarted:
		_, err := rc.st.UpdateLLMJobStatus(ctx, m.JobID, domain.JobQueued, domain.JobRunning, nil)
		return ignoreGone(err)
	case KindDeferred:
		if err := rc.applyStates(ctx, m.States); err != nil {
			return err
		}
		_, err := rc.st.UpdateLLMJobStatus(ctx, m.JobID, domain.JobRunning, domain.JobQueued, nil)
		return ignoreGone(err)
	case KindState:
		return rc.applyStates(ctx, m.States)
	case KindResult:
		if m.Result == nil {
			return errors.New("jobs: result message without result")
		}
		job, fresh, err := rc.persistResult(ctx, m.Result)
		if err != nil {
			return err
		}
		if err := rc.applyStates(ctx, m.States); err != nil {
			rc.log.Warn("apply adapter states", "err", err)
		}
		if fresh {
			rc.dispatch(ctx, *job, *m.Result)
		}
		return nil
	default:
		rc.log.Warn("unknown result message kind", "kind", m.Kind)
		return nil
	}
}

func ignoreGone(err error) error {
	if errors.Is(err, store.ErrConflict) || errors.Is(err, store.ErrNotFound) {
		return nil
	}
	return err
}

// persistResult stores status, result and calls in one transaction. fresh
// is false when the job was already final (duplicate delivery) or unknown.
func (rc *ResultConsumer) persistResult(ctx context.Context, r *Result) (*domain.LLMJob, bool, error) {
	status := r.Status
	if status != domain.JobDone && status != domain.JobFailed {
		status = domain.JobFailed
	}
	stored, err := json.Marshal(StoredResult{Adapter: r.Adapter, Text: r.Text, JSON: r.JSON, Variants: r.Variants, Error: r.Error})
	if err != nil {
		return nil, false, err
	}
	var job *domain.LLMJob
	err = rc.st.WithTx(ctx, func(q *store.Store) error {
		for _, from := range []domain.LLMJobStatus{domain.JobRunning, domain.JobQueued} {
			j, err := q.UpdateLLMJobStatus(ctx, r.JobID, from, status, stored)
			if err == nil {
				job = j
				break
			}
			if !errors.Is(err, store.ErrConflict) && !errors.Is(err, store.ErrNotFound) {
				return err
			}
		}
		if job == nil {
			return nil
		}
		for _, c := range r.Calls {
			call := c.ToDomain(r.JobID)
			if err := q.InsertLLMCall(ctx, &call); err != nil {
				return fmt.Errorf("insert llm_call: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	if job == nil {
		rc.log.Info("ignoring result for job that is final or unknown", "job", r.JobID)
		return nil, false, nil
	}
	return job, true, nil
}

func (rc *ResultConsumer) dispatch(ctx context.Context, job domain.LLMJob, r Result) {
	rc.mu.RLock()
	h := rc.handlers[job.Task]
	rc.mu.RUnlock()
	if h == nil {
		return
	}
	backoff := rc.HandlerBackoff
	attempts := max(rc.HandlerAttempts, 1)
	for i := 1; ; i++ {
		// The job is already final, so a redelivery does not run the
		// handler again: a shutdown must not cut a running handler off.
		hctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), handlerTimeout)
		err := safeCall(hctx, h, job, r)
		cancel()
		if err == nil {
			return
		}
		if i >= attempts || ctx.Err() != nil {
			rc.log.Error("job handler failed", "job", job.ID, "task", job.Task, "attempts", i, "err", err)
			return
		}
		sleepCtx(ctx, backoff)
		backoff *= 2
	}
}

func safeCall(ctx context.Context, h Handler, job domain.LLMJob, r Result) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("handler panic: %v", p)
		}
	}()
	return h(ctx, job, r)
}

// applyStates persists adapter state updates.
func (rc *ResultConsumer) applyStates(ctx context.Context, states []AdapterStateUpdate) error {
	for _, u := range states {
		if err := ApplyState(ctx, rc.st, u); err != nil {
			return fmt.Errorf("adapter state %s: %w", u.Adapter, err)
		}
	}
	return nil
}

// ApplyState writes one adapter state update into llm_adapter_state.
func ApplyState(ctx context.Context, st *store.Store, u AdapterStateUpdate) error {
	if u.Adapter == "" || u.Health == "" {
		return nil
	}
	if u.Health == domain.HealthPaused && u.PausedUntil != nil && u.Version == "" && !u.ClearVersion {
		return st.PauseAdapter(ctx, u.Adapter, *u.PausedUntil, u.Reason)
	}
	if u.Version == "" && !u.ClearVersion {
		return st.SetAdapterHealth(ctx, u.Adapter, u.Health, u.ProbedAt)
	}
	cur, err := st.GetAdapterState(ctx, u.Adapter)
	if errors.Is(err, store.ErrNotFound) {
		cur = &domain.AdapterState{Adapter: u.Adapter}
	} else if err != nil {
		return err
	}
	cur.Health = u.Health
	if u.ClearVersion {
		cur.InstalledVersion = ""
	}
	if u.Version != "" {
		cur.InstalledVersion = u.Version
	}
	if u.ProbedAt != nil {
		cur.LastProbeAt = u.ProbedAt
	}
	if u.Health == domain.HealthPaused {
		cur.PausedUntil, cur.PauseReason = u.PausedUntil, u.Reason
	} else {
		cur.PausedUntil, cur.PauseReason = nil, ""
	}
	return st.UpsertAdapterState(ctx, cur)
}

func sleepCtx(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}
