package store

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

// --- llm_job ---------------------------------------------------------------

const jobCols = `id, task, status, strategy, request, result, correlation, created_at, finished_at`

func scanJob(row pgx.Row) (*domain.LLMJob, error) {
	var x domain.LLMJob
	var status string
	if err := row.Scan(&x.ID, &x.Task, &status, &x.Strategy, &x.Request, &x.Result, &x.Correlation,
		&x.CreatedAt, &x.FinishedAt); err != nil {
		return nil, notFound(err)
	}
	x.Status = domain.LLMJobStatus(status)
	return &x, nil
}

// CreateLLMJob inserts a job. ID and CreatedAt are filled when zero; an
// empty Status becomes QUEUED and an empty Request becomes {}.
func (s *Store) CreateLLMJob(ctx context.Context, x *domain.LLMJob) error {
	newID(&x.ID)
	if x.Status == "" {
		x.Status = domain.JobQueued
	}
	return mapErr(s.db.QueryRow(ctx, `
		INSERT INTO llm_job (id, task, status, strategy, request, result, correlation, created_at, finished_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, COALESCE($8, now()), $9) RETURNING created_at`,
		x.ID, x.Task, string(x.Status), x.Strategy, jsonParamDef(x.Request, "{}"), jsonParam(x.Result),
		jsonParam(x.Correlation), tsOrNil(x.CreatedAt), x.FinishedAt).Scan(&x.CreatedAt))
}

// GetLLMJob loads a job.
func (s *Store) GetLLMJob(ctx context.Context, id uuid.UUID) (*domain.LLMJob, error) {
	return scanJob(s.db.QueryRow(ctx, `SELECT `+jobCols+` FROM llm_job WHERE id = $1`, id))
}

// LLMJobFilter selects jobs for ListLLMJobs. Zero fields do not filter.
type LLMJobFilter struct {
	Status domain.LLMJobStatus
	Task   string
	Before *time.Time // created_at < Before (pagination)
	// BeforeID, with Before, continues after the job (Before, BeforeID):
	// jobs with the same created_at and a smaller id are included.
	BeforeID *uuid.UUID
	Limit    int // default 100
}

// ListLLMJobs returns jobs, newest first.
func (s *Store) ListLLMJobs(ctx context.Context, f LLMJobFilter) ([]domain.LLMJob, error) {
	rows, err := s.db.Query(ctx, `SELECT `+jobCols+` FROM llm_job
		WHERE ($1 = '' OR status = $1) AND ($2 = '' OR task = $2)
			AND ($3::timestamptz IS NULL OR created_at < $3 OR ($5::uuid IS NOT NULL AND created_at = $3 AND id < $5))
		ORDER BY created_at DESC, id DESC LIMIT $4`,
		string(f.Status), f.Task, f.Before, limitOr(f.Limit, 100), f.BeforeID)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanJob)
}

// UpdateLLMJobStatus moves a job from -> to (conditional, ErrConflict when
// the current status differs). When to is DONE or FAILED, finished_at is
// set and result (if non-empty) stored.
func (s *Store) UpdateLLMJobStatus(ctx context.Context, id uuid.UUID, from, to domain.LLMJobStatus, result json.RawMessage) (*domain.LLMJob, error) {
	x, err := scanJob(s.db.QueryRow(ctx, `
		UPDATE llm_job SET status = $3, result = COALESCE($4::jsonb, result),
			finished_at = CASE WHEN $3 IN ('DONE', 'FAILED') THEN now() ELSE NULL END
		WHERE id = $1 AND status = $2 RETURNING `+jobCols, id, string(from), string(to), jsonParam(result)))
	if err == ErrNotFound {
		return nil, s.conflictOrMissing(ctx, "llm_job", id)
	}
	return x, err
}

// RequeueLLMJob puts a FAILED job back to QUEUED (retry); ErrConflict when
// it is not FAILED.
func (s *Store) RequeueLLMJob(ctx context.Context, id uuid.UUID) (*domain.LLMJob, error) {
	x, err := scanJob(s.db.QueryRow(ctx, `
		UPDATE llm_job SET status = 'QUEUED', result = NULL, finished_at = NULL, handled_at = NULL, handler_lease_until = NULL
		WHERE id = $1 AND status = 'FAILED' RETURNING `+jobCols, id))
	if err == ErrNotFound {
		return nil, s.conflictOrMissing(ctx, "llm_job", id)
	}
	return x, err
}

// HandlerClaim is the outcome of ClaimLLMJobHandler.
type HandlerClaim int

const (
	// HandlerClaimed: the caller holds the lease and runs the handler.
	HandlerClaimed HandlerClaim = iota
	// HandlerBusy: another consumer holds an unexpired lease.
	HandlerBusy
	// HandlerNotPending: the job is unknown, not final or already handled.
	HandlerNotPending
)

// ClaimLLMJobHandler takes the handler lease of a final (DONE or FAILED)
// job whose result is not handled yet, for lease.
func (s *Store) ClaimLLMJobHandler(ctx context.Context, id uuid.UUID, lease time.Duration) (HandlerClaim, error) {
	var claimed, pending bool
	err := s.db.QueryRow(ctx, `WITH c AS (
			UPDATE llm_job SET handler_lease_until = now() + make_interval(secs => $2)
			WHERE id = $1 AND status IN ('DONE', 'FAILED') AND handled_at IS NULL
				AND (handler_lease_until IS NULL OR handler_lease_until < now())
			RETURNING id)
		SELECT EXISTS (SELECT 1 FROM c),
			EXISTS (SELECT 1 FROM llm_job WHERE id = $1 AND status IN ('DONE', 'FAILED') AND handled_at IS NULL)`,
		id, lease.Seconds()).Scan(&claimed, &pending)
	switch {
	case err != nil:
		return HandlerNotPending, err
	case claimed:
		return HandlerClaimed, nil
	case pending:
		return HandlerBusy, nil
	}
	return HandlerNotPending, nil
}

// ReleaseLLMJobHandler gives the handler lease up without marking the
// result handled, so that a redelivery can run the handler at once.
func (s *Store) ReleaseLLMJobHandler(ctx context.Context, id uuid.UUID) error {
	_, err := s.db.Exec(ctx, `UPDATE llm_job SET handler_lease_until = NULL WHERE id = $1 AND handled_at IS NULL`, id)
	return err
}

// MarkLLMJobHandled records that the result handler of a job finished.
func (s *Store) MarkLLMJobHandled(ctx context.Context, id uuid.UUID) error {
	_, err := s.db.Exec(ctx, `UPDATE llm_job SET handled_at = now(), handler_lease_until = NULL WHERE id = $1`, id)
	return err
}

// ResetStaleLLMJobs moves RUNNING jobs created before olderThan back to
// QUEUED (after a worker crash) and returns them.
func (s *Store) ResetStaleLLMJobs(ctx context.Context, olderThan time.Time) ([]domain.LLMJob, error) {
	rows, err := s.db.Query(ctx, `UPDATE llm_job SET status = 'QUEUED'
		WHERE status = 'RUNNING' AND created_at < $1 RETURNING `+jobCols, olderThan)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanJob)
}

// --- llm_call --------------------------------------------------------------

const callCols = `id, job_id, task, adapter, model, attempt, is_correction, prompt, response_raw, response_json,
	stderr_excerpt, status, error, duration_ms, created_at`

func scanCall(row pgx.Row) (*domain.LLMCall, error) {
	var x domain.LLMCall
	var status string
	if err := row.Scan(&x.ID, &x.JobID, &x.Task, &x.Adapter, &x.Model, &x.Attempt, &x.IsCorrection, &x.Prompt,
		&x.ResponseRaw, &x.ResponseJSON, &x.StderrExcerpt, &status, &x.Error, &x.DurationMs, &x.CreatedAt); err != nil {
		return nil, notFound(err)
	}
	x.Status = domain.LLMCallStatus(status)
	return &x, nil
}

// InsertLLMCall records one CLI invocation. ID and CreatedAt are filled
// when zero.
func (s *Store) InsertLLMCall(ctx context.Context, x *domain.LLMCall) error {
	newID(&x.ID)
	if x.Attempt == 0 {
		x.Attempt = 1
	}
	return mapErr(s.db.QueryRow(ctx, `
		INSERT INTO llm_call (id, job_id, task, adapter, model, attempt, is_correction, prompt, response_raw,
			response_json, stderr_excerpt, status, error, duration_ms, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, COALESCE($15, now())) RETURNING created_at`,
		x.ID, x.JobID, x.Task, x.Adapter, x.Model, x.Attempt, x.IsCorrection, x.Prompt, x.ResponseRaw,
		jsonParam(x.ResponseJSON), x.StderrExcerpt, string(x.Status), x.Error, x.DurationMs, tsOrNil(x.CreatedAt),
	).Scan(&x.CreatedAt))
}

// GetLLMCall loads a call.
func (s *Store) GetLLMCall(ctx context.Context, id uuid.UUID) (*domain.LLMCall, error) {
	return scanCall(s.db.QueryRow(ctx, `SELECT `+callCols+` FROM llm_call WHERE id = $1`, id))
}

// LLMCallFilter selects calls for ListLLMCalls. Zero fields do not filter.
type LLMCallFilter struct {
	Adapter string
	Status  domain.LLMCallStatus
	JobID   *uuid.UUID
	Before  *time.Time // created_at < Before (pagination)
	// BeforeID, with Before, continues after the call (Before, BeforeID):
	// calls with the same created_at and a smaller id are included.
	BeforeID *uuid.UUID
	Limit    int // default 100
}

// ListLLMCalls returns calls, newest first.
func (s *Store) ListLLMCalls(ctx context.Context, f LLMCallFilter) ([]domain.LLMCall, error) {
	rows, err := s.db.Query(ctx, `SELECT `+callCols+` FROM llm_call
		WHERE ($1 = '' OR adapter = $1) AND ($2 = '' OR status = $2) AND ($3::uuid IS NULL OR job_id = $3)
			AND ($4::timestamptz IS NULL OR created_at < $4 OR ($6::uuid IS NOT NULL AND created_at = $4 AND id < $6))
		ORDER BY created_at DESC, id DESC LIMIT $5`,
		f.Adapter, string(f.Status), f.JobID, f.Before, limitOr(f.Limit, 100), f.BeforeID)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanCall)
}

// llmCallDeleteBatch is the number of calls DeleteLLMCallsBefore deletes
// per statement, so each statement holds its locks only briefly.
const llmCallDeleteBatch = 5000

// DeleteLLMCallsBefore removes calls older than t (retention) in batches
// and returns the number of deleted rows.
func (s *Store) DeleteLLMCallsBefore(ctx context.Context, t time.Time) (int64, error) {
	return s.deleteLLMCallsBefore(ctx, t, llmCallDeleteBatch)
}

func (s *Store) deleteLLMCallsBefore(ctx context.Context, t time.Time, batch int64) (int64, error) {
	var total int64
	for {
		tag, err := s.db.Exec(ctx, `DELETE FROM llm_call WHERE id IN (SELECT id FROM llm_call
			WHERE created_at < $1 ORDER BY created_at LIMIT $2)`, t, batch)
		total += tag.RowsAffected()
		if err != nil || tag.RowsAffected() < batch {
			return total, err
		}
		if err := ctx.Err(); err != nil {
			return total, err
		}
	}
}

// DeleteLLMJobsBefore removes finished jobs created before t (retention:
// llm_job.request holds the prompt and llm_job.result the model output).
// Their calls go with them; ideas and drafts keep their row with
// llm_job_id cleared. Jobs whose result was not handled yet are kept
// unless they finished before t as well.
//
// Every deleted job clears llm_job_id on its ideas and drafts, so the jobs
// are deleted in batches of llmJobDeleteBatch: each statement then holds
// its locks briefly instead of for one long transaction.
func (s *Store) DeleteLLMJobsBefore(ctx context.Context, t time.Time) (int64, error) {
	return s.deleteLLMJobsBefore(ctx, t, llmJobDeleteBatch)
}

// llmJobDeleteBatch is the number of jobs DeleteLLMJobsBefore deletes per
// statement (about 0.1 s each with their ideas and drafts).
const llmJobDeleteBatch = 1000

func (s *Store) deleteLLMJobsBefore(ctx context.Context, t time.Time, batch int64) (int64, error) {
	var total int64
	for {
		tag, err := s.db.Exec(ctx, `DELETE FROM llm_job WHERE id IN (SELECT id FROM llm_job
			WHERE created_at < $1 AND status IN ('DONE', 'FAILED') AND (handled_at IS NOT NULL OR finished_at < $1)
			LIMIT $2)`, t, batch)
		total += tag.RowsAffected()
		if err != nil || tag.RowsAffected() < batch {
			return total, err
		}
		if err := ctx.Err(); err != nil {
			return total, err
		}
	}
}

// LLMStats is the per-adapter aggregate returned by LLMStatsByAdapter
// (GET /api/llm/stats).
type LLMStats struct {
	Adapter       string  `json:"adapter"`
	Calls         int64   `json:"calls"`
	Success       int64   `json:"success"`
	Errors        int64   `json:"errors"` // every non-SUCCESS call
	Limit         int64   `json:"limit"`
	Timeouts      int64   `json:"timeouts"`
	AvgDurationMs float64 `json:"avgDurationMs"`
}

// LLMStatsByAdapter aggregates the calls of the last days days (relative to
// now) per adapter, ordered by adapter. days <= 0 means 7.
func (s *Store) LLMStatsByAdapter(ctx context.Context, now time.Time, days int) ([]LLMStats, error) {
	since := now.Add(-time.Duration(limitOr(days, 7)) * 24 * time.Hour)
	rows, err := s.db.Query(ctx, `
		SELECT adapter, count(*),
			count(*) FILTER (WHERE status = 'SUCCESS'),
			count(*) FILTER (WHERE status <> 'SUCCESS'),
			count(*) FILTER (WHERE status = 'LIMIT'),
			count(*) FILTER (WHERE status = 'TIMEOUT'),
			COALESCE(avg(duration_ms), 0)::float8
		FROM llm_call WHERE created_at >= $1 GROUP BY adapter ORDER BY adapter`, since)
	if err != nil {
		return nil, err
	}
	return collect(rows, func(r pgx.Row) (*LLMStats, error) {
		var x LLMStats
		err := r.Scan(&x.Adapter, &x.Calls, &x.Success, &x.Errors, &x.Limit, &x.Timeouts, &x.AvgDurationMs)
		return &x, err
	})
}

// --- llm_adapter_state -----------------------------------------------------

const adapterStateCols = `adapter, installed_version, install_confirmed_by, install_confirmed_at, health, paused_until,
	pause_reason, last_probe_at, last_probe_message, updated_at`

func scanAdapterState(row pgx.Row) (*domain.AdapterState, error) {
	var x domain.AdapterState
	var health string
	if err := row.Scan(&x.Adapter, &x.InstalledVersion, &x.InstallConfirmedBy, &x.InstallConfirmedAt, &health,
		&x.PausedUntil, &x.PauseReason, &x.LastProbeAt, &x.LastProbeMessage, &x.UpdatedAt); err != nil {
		return nil, notFound(err)
	}
	x.Health = domain.AdapterHealth(health)
	return &x, nil
}

// GetAdapterState loads the state of one adapter.
func (s *Store) GetAdapterState(ctx context.Context, adapter string) (*domain.AdapterState, error) {
	return scanAdapterState(s.db.QueryRow(ctx, `SELECT `+adapterStateCols+` FROM llm_adapter_state WHERE adapter = $1`, adapter))
}

// ListAdapterStates returns all stored adapter states ordered by adapter.
func (s *Store) ListAdapterStates(ctx context.Context) ([]domain.AdapterState, error) {
	rows, err := s.db.Query(ctx, `SELECT `+adapterStateCols+` FROM llm_adapter_state ORDER BY adapter`)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanAdapterState)
}

// UpsertAdapterState inserts or fully replaces the state of x.Adapter;
// updated_at is set to now() and written back to x. An empty Health is
// stored as NOT_INSTALLED.
func (s *Store) UpsertAdapterState(ctx context.Context, x *domain.AdapterState) error {
	if x.Health == "" {
		x.Health = domain.HealthNotInstalled
	}
	return mapErr(s.db.QueryRow(ctx, `
		INSERT INTO llm_adapter_state (adapter, installed_version, install_confirmed_by, install_confirmed_at, health,
			paused_until, pause_reason, last_probe_at, last_probe_message, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, now())
		ON CONFLICT (adapter) DO UPDATE SET installed_version = EXCLUDED.installed_version,
			install_confirmed_by = EXCLUDED.install_confirmed_by, install_confirmed_at = EXCLUDED.install_confirmed_at,
			health = EXCLUDED.health, paused_until = EXCLUDED.paused_until, pause_reason = EXCLUDED.pause_reason,
			last_probe_at = EXCLUDED.last_probe_at, last_probe_message = EXCLUDED.last_probe_message, updated_at = now()
		RETURNING updated_at`,
		x.Adapter, x.InstalledVersion, x.InstallConfirmedBy, x.InstallConfirmedAt, string(x.Health), x.PausedUntil,
		x.PauseReason, x.LastProbeAt, x.LastProbeMessage).Scan(&x.UpdatedAt))
}

// SetAdapterProbeMessage stores the message of the last health probe of an
// adapter (empty clears it). Callers redact and shorten it; it is not
// written for an adapter without a stored state.
func (s *Store) SetAdapterProbeMessage(ctx context.Context, adapter, msg string) error {
	_, err := s.db.Exec(ctx, `UPDATE llm_adapter_state SET last_probe_message = $2 WHERE adapter = $1`, adapter, msg)
	return err
}

// SetAdapterHealth updates only the health (and last probe time) of an
// adapter, creating the row if needed. A non-PAUSED health clears the pause.
func (s *Store) SetAdapterHealth(ctx context.Context, adapter string, health domain.AdapterHealth, probedAt *time.Time) error {
	_, err := s.db.Exec(ctx, `
		INSERT INTO llm_adapter_state (adapter, health, last_probe_at, updated_at) VALUES ($1, $2, $3, now())
		ON CONFLICT (adapter) DO UPDATE SET health = EXCLUDED.health,
			last_probe_at = COALESCE(EXCLUDED.last_probe_at, llm_adapter_state.last_probe_at),
			paused_until = CASE WHEN EXCLUDED.health = 'PAUSED' THEN llm_adapter_state.paused_until ELSE NULL END,
			pause_reason = CASE WHEN EXCLUDED.health = 'PAUSED' THEN llm_adapter_state.pause_reason ELSE '' END,
			updated_at = now()`, adapter, string(health), probedAt)
	return err
}

// PauseAdapter sets health PAUSED until the given time with a reason,
// creating the row if needed.
func (s *Store) PauseAdapter(ctx context.Context, adapter string, until time.Time, reason string) error {
	_, err := s.db.Exec(ctx, `
		INSERT INTO llm_adapter_state (adapter, health, paused_until, pause_reason, updated_at)
		VALUES ($1, 'PAUSED', $2, $3, now())
		ON CONFLICT (adapter) DO UPDATE SET health = 'PAUSED', paused_until = EXCLUDED.paused_until,
			pause_reason = EXCLUDED.pause_reason, updated_at = now()`, adapter, until, reason)
	return err
}

// ConfirmAdapterInstall records install confirmation for an adapter without
// overwriting unrelated columns such as health or pause state.
func (s *Store) ConfirmAdapterInstall(ctx context.Context, adapter, actor string, at time.Time) error {
	_, err := s.db.Exec(ctx, `
		INSERT INTO llm_adapter_state (adapter, health, install_confirmed_by, install_confirmed_at, updated_at)
		VALUES ($1, 'NOT_INSTALLED', $2, $3, now())
		ON CONFLICT (adapter) DO UPDATE SET install_confirmed_by = EXCLUDED.install_confirmed_by,
			install_confirmed_at = EXCLUDED.install_confirmed_at, updated_at = now()`, adapter, actor, at)
	return err
}

// UnpauseAdapter clears pause state for an adapter only when it is currently
// PAUSED.
func (s *Store) UnpauseAdapter(ctx context.Context, adapter string) error {
	_, err := s.db.Exec(ctx, `
		UPDATE llm_adapter_state SET health = 'UP', paused_until = NULL, pause_reason = '', updated_at = now()
		WHERE adapter = $1 AND health = 'PAUSED'`, adapter)
	return err
}
