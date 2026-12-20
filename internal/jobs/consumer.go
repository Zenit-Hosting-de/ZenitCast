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

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

// handlerTimeout bounds one handler call, which is not cancelled when the
// consumer's context ends.
const handlerTimeout = 2 * time.Minute

const (
	ackTimeout                = 5 * time.Second
	maxPoisonResultDeliveries = 3
)

// Handler processes the result of a finished job (DONE or FAILED). It runs
// after the job status, the result and the call records were committed.
// The job is marked handled (llm_job.handled_at) only after the handler
// returned, in a separate transaction: a crash in between runs the handler
// again on redelivery, so handlers must be idempotent per job.
type Handler func(ctx context.Context, job domain.LLMJob, result Result) error

// errHandlerBusy leaves a result message pending while another consumer
// runs its handler.
var errHandlerBusy = errors.New("jobs: result handler runs elsewhere")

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
	reclaimCursor := "0-0"
	for ctx.Err() == nil {
		if time.Since(lastReclaim) > 30*time.Second {
			lastReclaim = time.Now()
			if ds, next, err := rc.q.ReclaimMessagesFrom(ctx, rc.consumer, time.Minute, reclaimCursor, 50); err == nil {
				if next == "" {
					next = "0-0"
				}
				reclaimCursor = next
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
		if ctx.Err() != nil {
			return
		}
		if d.Err != nil {
			rc.log.Error("drop malformed result message", "id", d.StreamID, "err", d.Err)
			rc.ackMessageDetached(ctx, d.StreamID)
			continue
		}
		if err := rc.Handle(ctx, d.Message); err != nil {
			// Drop poison KindResult messages without Result after max delivery attempts.
			if d.Message.Kind == KindResult && d.Message.Result == nil {
				if n, derr := rc.q.MessageDeliveries(ctx, d.StreamID); derr == nil && n >= maxPoisonResultDeliveries {
					rc.log.Error("drop poison result message without result", "id", d.StreamID, "job", d.Message.JobID, "deliveries", n)
					rc.ackMessageDetached(ctx, d.StreamID)
					continue
				}
			}
			// Left pending; reclaimed and retried later.
			if errors.Is(err, errHandlerBusy) {
				rc.log.Info("result handler runs elsewhere, message left pending", "job", d.Message.JobID)
			} else {
				rc.log.Error("process result message", "kind", d.Message.Kind, "job", d.Message.JobID, "err", err)
			}
			continue
		}
		rc.ackMessageDetached(ctx, d.StreamID)
	}
}

func (rc *ResultConsumer) ackMessageDetached(ctx context.Context, streamID string) {
	ackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), ackTimeout)
	defer cancel()
	if err := rc.q.AckMessage(ackCtx, streamID); err != nil {
		rc.log.Warn("ack result message", "err", err)
	}
}

// Handle persists one message and, for a final result, calls the handler.
// It is idempotent: a result for a job that is already final is not stored
// again, and its handler only runs if it has not finished yet (e.g. after a
// crash between storing the result and handling it). While another
// consumer runs the handler, Handle returns an error so that the message
// stays pending.
func (rc *ResultConsumer) Handle(ctx context.Context, m Message) error {
	switch m.Kind {
	case KindStarted:
		_, err := rc.st.UpdateLLMJobStatus(ctx, m.JobID, domain.JobQueued, domain.JobRunning, nil)
		return ignoreGone(err)
	case KindDeferred:
		if err := rc.applyStates(ctx, m.States); err != nil {
			return err
		}
		// The status change guards the calls, so a redelivered message does
		// not store them twice.
		err := rc.st.WithTx(ctx, func(q *store.Store) error {
			if _, err := q.UpdateLLMJobStatus(ctx, m.JobID, domain.JobRunning, domain.JobQueued, nil); err != nil {
				return err
			}
			for _, c := range m.Calls {
				call := c.ToDomain(m.JobID)
				if err := q.InsertLLMCall(ctx, &call); err != nil {
					return fmt.Errorf("insert llm_call: %w", err)
				}
			}
			return nil
		})
		return ignoreGone(err)
	case KindState:
		return rc.applyStates(ctx, m.States)
	case KindResult:
		if m.Result == nil {
			return errors.New("jobs: result message without result")
		}
		job, claim, err := rc.persistResult(ctx, m.Result)
		if err != nil {
			return err
		}
		if err := rc.applyStates(ctx, m.States); err != nil {
			rc.log.Warn("apply adapter states", "err", err)
		}
		switch claim {
		case store.HandlerClaimed:
			return rc.dispatch(ctx, *job, *m.Result)
		case store.HandlerBusy:
			return errHandlerBusy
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

// handlerLease bounds how long a consumer may run a job's handler (all
// attempts) before a redelivery may run it again.
func (rc *ResultConsumer) handlerLease() time.Duration {
	lease, backoff := time.Minute, rc.HandlerBackoff
	for i := 0; i < max(rc.HandlerAttempts, 1); i++ {
		lease += handlerTimeout + backoff
		backoff *= 2
	}
	return lease
}

// persistResult stores status, result and calls in one transaction and
// takes the handler lease. For a job that was already final (duplicate
// delivery, or a redelivery after a crash) it only tries to take the lease
// of a result that is not handled yet. job is nil when there is nothing to
// handle.
func (rc *ResultConsumer) persistResult(ctx context.Context, r *Result) (*domain.LLMJob, store.HandlerClaim, error) {
	status := r.Status
	if status != domain.JobDone && status != domain.JobFailed {
		status = domain.JobFailed
	}
	stored, err := json.Marshal(StoredResult{Adapter: r.Adapter, Text: r.Text, JSON: r.JSON, Variants: r.Variants, Error: r.Error})
	if err != nil {
		return nil, store.HandlerNotPending, err
	}
	lease := rc.handlerLease()
	var job *domain.LLMJob
	claim := store.HandlerNotPending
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
		var cerr error
		claim, cerr = q.ClaimLLMJobHandler(ctx, r.JobID, lease)
		return cerr
	})
	if err != nil {
		return nil, store.HandlerNotPending, err
	}
	if job != nil {
		return job, claim, nil
	}
	// Already final: run the handler only if it has not finished.
	if claim, err = rc.st.ClaimLLMJobHandler(ctx, r.JobID, lease); err != nil {
		return nil, store.HandlerNotPending, err
	}
	switch claim {
	case store.HandlerNotPending:
		rc.log.Info("ignoring result for job that is handled or unknown", "job", r.JobID)
		return nil, claim, nil
	case store.HandlerBusy:
		return nil, claim, nil
	}
	if job, err = rc.st.GetLLMJob(ctx, r.JobID); err != nil {
		rc.releaseHandler(ctx, r.JobID)
		return nil, store.HandlerNotPending, err
	}
	rc.log.Info("handling result of a final job that was not handled", "job", r.JobID)
	return job, claim, nil
}

// dispatch runs the job's handler (retrying failures) under the handler
// lease and marks the job handled when it succeeded or gave up. A shutdown
// during the retries releases the lease and returns an error, so that the
// message stays pending and the handler runs again on redelivery.
func (rc *ResultConsumer) dispatch(ctx context.Context, job domain.LLMJob, r Result) error {
	rc.mu.RLock()
	h := rc.handlers[job.Task]
	rc.mu.RUnlock()
	if h != nil && !rc.runHandler(ctx, h, job, r) {
		rc.releaseHandler(ctx, job.ID)
		return fmt.Errorf("jobs: handler of job %s interrupted: %w", job.ID, context.Cause(ctx))
	}
	// The handler's writes are committed: they must be marked even during
	// a shutdown.
	if err := rc.st.MarkLLMJobHandled(context.WithoutCancel(ctx), job.ID); err != nil {
		return fmt.Errorf("jobs: mark job %s handled: %w", job.ID, err)
	}
	return nil
}

// runHandler calls h until it succeeds or HandlerAttempts are used up and
// returns true, or false when a shutdown interrupted the retries.
func (rc *ResultConsumer) runHandler(ctx context.Context, h Handler, job domain.LLMJob, r Result) bool {
	backoff := rc.HandlerBackoff
	attempts := max(rc.HandlerAttempts, 1)
	for i := 1; ; i++ {
		// A shutdown must not cut a running handler off: its writes may
		// be half done when it is not transactional.
		hctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), handlerTimeout)
		err := safeCall(hctx, h, job, r)
		cancel()
		if err == nil {
			return true
		}
		if i >= attempts {
			rc.log.Error("job handler failed", "job", job.ID, "task", job.Task, "attempts", i, "err", err)
			return true
		}
		if ctx.Err() != nil {
			rc.log.Warn("job handler failed during shutdown, retried on redelivery", "job", job.ID, "task", job.Task,
				"attempts", i, "err", err)
			return false
		}
		sleepCtx(ctx, backoff)
		if ctx.Err() != nil {
			rc.log.Warn("job handler retry interrupted during shutdown, retried on redelivery", "job", job.ID, "task", job.Task,
				"attempts", i, "err", err)
			return false
		}
		backoff *= 2
	}
}

// releaseHandler gives the handler lease up (best effort).
func (rc *ResultConsumer) releaseHandler(ctx context.Context, id uuid.UUID) {
	if err := rc.st.ReleaseLLMJobHandler(context.WithoutCancel(ctx), id); err != nil {
		rc.log.Warn("release job handler lease", "job", id, "err", err)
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
