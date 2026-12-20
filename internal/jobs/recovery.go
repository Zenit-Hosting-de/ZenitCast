package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

// Recovery defaults.
const (
	DefaultRecoveryInterval = 5 * time.Minute
	DefaultRecoveryMinAge   = 10 * time.Minute
	recoveryBatch           = 500
)

// RecoveryOptions configure RunRecovery.
type RecoveryOptions struct {
	// Interval between two scans (default 5m).
	Interval time.Duration
	// MinAge: only jobs created at least this long ago are considered
	// (default 10m).
	MinAge time.Duration
}

// recovery remembers jobs that were missing from Redis in the previous scan;
// only jobs missing in two consecutive scans are resubmitted, which rules
// out the short windows in which a job is legitimately in neither place
// (e.g. acknowledged by the worker, result not yet persisted).
type recovery struct {
	mu      sync.Mutex
	suspect map[uuid.UUID]struct{}
}

// RunRecovery calls RecoverLost every interval until ctx ends.
func (c *Client) RunRecovery(ctx context.Context, o RecoveryOptions) {
	if o.Interval <= 0 {
		o.Interval = DefaultRecoveryInterval
	}
	t := time.NewTicker(o.Interval)
	defer t.Stop()
	for {
		if n, err := c.RecoverLost(ctx, o.MinAge); err != nil && ctx.Err() == nil {
			c.log.Warn("recover lost jobs", "err", err)
		} else if n > 0 {
			c.log.Info("lost jobs resubmitted", "count", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// RecoverLost finds llm_job rows that are QUEUED or RUNNING, older than
// minAge (default 10m) and no longer in Redis (neither in the jobs stream
// nor in the delayed set), e.g. after a Redis restart without persistence or
// a publish that was lost. A job is resubmitted with the same id once it
// was found missing in two consecutive calls; RUNNING jobs are put back to
// QUEUED first. A Redis claim per job id keeps several app instances from
// resubmitting the same job. It returns the number of resubmitted jobs.
func (c *Client) RecoverLost(ctx context.Context, minAge time.Duration) (int, error) {
	if minAge <= 0 {
		minAge = DefaultRecoveryMinAge
	}
	before, err := c.opts.Queue.InFlightJobIDs(ctx)
	if err != nil {
		return 0, err
	}
	cutoff := time.Now().Add(-minAge)
	var rows []domain.LLMJob
	for _, status := range []domain.LLMJobStatus{domain.JobQueued, domain.JobRunning} {
		list, err := c.opts.Store.ListLLMJobs(ctx, store.LLMJobFilter{Status: status, Before: &cutoff, Limit: recoveryBatch})
		if err != nil {
			return 0, err
		}
		rows = append(rows, list...)
	}
	// Second snapshot: a job that moved between stream and delayed set
	// while the rows were read shows up in one of the two.
	after, err := c.opts.Queue.InFlightJobIDs(ctx)
	if err != nil {
		return 0, err
	}
	missing := map[uuid.UUID]struct{}{}
	for _, r := range rows {
		_, b := before[r.ID]
		_, a := after[r.ID]
		if !a && !b {
			missing[r.ID] = struct{}{}
		}
	}

	c.rec.mu.Lock()
	prev := c.rec.suspect
	c.rec.suspect = missing
	c.rec.mu.Unlock()

	n := 0
	var errs []error
	for _, r := range rows {
		if _, ok := missing[r.ID]; !ok {
			continue
		}
		if _, ok := prev[r.ID]; !ok {
			continue
		}
		ok, err := c.resubmit(ctx, r, minAge)
		if err != nil {
			errs = append(errs, fmt.Errorf("job %s: %w", r.ID, err))
			continue
		}
		if ok {
			n++
			c.rec.mu.Lock()
			delete(c.rec.suspect, r.ID)
			c.rec.mu.Unlock()
		}
	}
	return n, errors.Join(errs...)
}

// resubmit publishes a lost job again with its stored request.
func (c *Client) resubmit(ctx context.Context, row domain.LLMJob, claimTTL time.Duration) (ok bool, err error) {
	claimed, err := c.opts.Queue.ClaimResubmit(ctx, row.ID, claimTTL)
	if err != nil || !claimed {
		return false, err
	}
	defer func() {
		if err != nil {
			rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			if rerr := c.opts.Queue.ReleaseResubmit(rctx, row.ID); rerr != nil {
				c.log.Warn("release resubmit claim", "job", row.ID, "err", rerr)
			}
		}
	}()
	var req storedRequest
	if err := json.Unmarshal(row.Request, &req); err != nil {
		return false, fmt.Errorf("stored request: %w", err)
	}
	if row.Status == domain.JobRunning {
		if _, err := c.opts.Store.UpdateLLMJobStatus(ctx, row.ID, domain.JobRunning, domain.JobQueued, nil); err != nil {
			if errors.Is(err, store.ErrConflict) || errors.Is(err, store.ErrNotFound) {
				return false, nil // finished in the meantime
			}
			return false, err
		}
	}
	cfg := c.opts.Config()
	route := cfg.Route(row.Task)
	if req.Route != nil {
		route = *req.Route
	}
	if len(route.Adapters) == 0 {
		res, _ := json.Marshal(StoredResult{Error: fmt.Sprintf("Für die Aufgabe %q ist kein Adapter konfiguriert.", row.Task)})
		_, err := c.opts.Store.UpdateLLMJobStatus(ctx, row.ID, domain.JobQueued, domain.JobFailed, res)
		return false, ignoreGone(err)
	}
	if err := c.opts.Queue.Publish(ctx, c.buildJob(ctx, row.ID, row.Task, req, cfg, route)); err != nil {
		return false, err
	}
	c.log.Warn("lost job resubmitted", "job", row.ID, "task", row.Task, "status", row.Status)
	return true, nil
}
