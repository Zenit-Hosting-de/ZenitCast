package store

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

const autopilotRunCols = `id, run_date, trigger, status, idea_id, post_id, draft_ids, media_asset_ids,
	selected_media_kind, summary, error, triggered_by, started_at, finished_at`

func scanAutopilotRun(row pgx.Row) (*domain.AutopilotRun, error) {
	var x domain.AutopilotRun
	var trigger, status string
	err := row.Scan(
		&x.ID, &x.RunDate, &trigger, &status, &x.IdeaID, &x.PostID, &x.DraftIDs, &x.MediaAssetIDs,
		&x.SelectedMediaKind, &x.Summary, &x.Error, &x.TriggeredBy, &x.StartedAt, &x.FinishedAt,
	)
	if err != nil {
		return nil, notFound(err)
	}
	x.Trigger = domain.AutopilotTrigger(trigger)
	x.Status = domain.AutopilotRunStatus(status)
	if x.DraftIDs == nil {
		x.DraftIDs = []uuid.UUID{}
	}
	if x.MediaAssetIDs == nil {
		x.MediaAssetIDs = []uuid.UUID{}
	}
	return &x, nil
}

func uuidSlice(v []uuid.UUID) []uuid.UUID {
	if v == nil {
		return []uuid.UUID{}
	}
	return v
}

// CreateAutopilotRun inserts a new autopilot run, filling ID and StartedAt
// when zero and defaulting Status to running when empty.
func (s *Store) CreateAutopilotRun(ctx context.Context, x *domain.AutopilotRun) error {
	newID(&x.ID)
	if x.Status == "" {
		x.Status = domain.AutopilotRunRunning
	}
	return mapErr(s.db.QueryRow(ctx, `
		INSERT INTO autopilot_run (`+autopilotRunCols+`)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, COALESCE($13, now()), $14)
		RETURNING started_at`,
		x.ID, x.RunDate, string(x.Trigger), string(x.Status), x.IdeaID, x.PostID,
		uuidSlice(x.DraftIDs), uuidSlice(x.MediaAssetIDs),
		x.SelectedMediaKind, x.Summary, x.Error, x.TriggeredBy,
		tsOrNil(x.StartedAt), x.FinishedAt,
	).Scan(&x.StartedAt))
}

// UpdateAutopilotRun updates the mutable execution fields of an autopilot run.
// Returns ErrNotFound when the run does not exist, or ErrConflict when a
// unique index constraint is violated.
func (s *Store) UpdateAutopilotRun(ctx context.Context, x *domain.AutopilotRun) error {
	return execOne(ctx, s.db, `
		UPDATE autopilot_run SET
			status = $2, idea_id = $3, post_id = $4, draft_ids = $5, media_asset_ids = $6,
			selected_media_kind = $7, summary = $8, error = $9, finished_at = $10
		WHERE id = $1`,
		x.ID, string(x.Status), x.IdeaID, x.PostID,
		uuidSlice(x.DraftIDs), uuidSlice(x.MediaAssetIDs),
		x.SelectedMediaKind, x.Summary, x.Error, x.FinishedAt,
	)
}

// GetAutopilotRun loads an autopilot run by ID or returns ErrNotFound.
func (s *Store) GetAutopilotRun(ctx context.Context, id uuid.UUID) (*domain.AutopilotRun, error) {
	return scanAutopilotRun(s.db.QueryRow(ctx, `SELECT `+autopilotRunCols+` FROM autopilot_run WHERE id = $1`, id))
}

// ListAutopilotRuns returns recent autopilot runs, newest first.
func (s *Store) ListAutopilotRuns(ctx context.Context, limit int) ([]domain.AutopilotRun, error) {
	rows, err := s.db.Query(ctx, `SELECT `+autopilotRunCols+` FROM autopilot_run
		ORDER BY started_at DESC, id DESC LIMIT $1`, limitOr(limit, 20))
	if err != nil {
		return nil, err
	}
	return collect(rows, scanAutopilotRun)
}

// LatestAutopilotRun returns the most recent autopilot run or ErrNotFound.
func (s *Store) LatestAutopilotRun(ctx context.Context) (*domain.AutopilotRun, error) {
	return scanAutopilotRun(s.db.QueryRow(ctx, `SELECT `+autopilotRunCols+` FROM autopilot_run
		ORDER BY started_at DESC, id DESC LIMIT 1`))
}

// HasScheduledAutopilotRunOnDate reports whether a scheduled autopilot run is
// currently running or has completed for the given YYYY-MM-DD run date.
func (s *Store) HasScheduledAutopilotRunOnDate(ctx context.Context, runDate string) (bool, error) {
	var ok bool
	err := s.db.QueryRow(ctx, `SELECT EXISTS (
		SELECT 1 FROM autopilot_run
		WHERE run_date = $1 AND trigger = 'schedule' AND status IN ('running', 'completed')
	)`, runDate).Scan(&ok)
	return ok, err
}

// CountCompletedAutopilotRunsOnDate returns the number of completed autopilot
// runs recorded for the given YYYY-MM-DD run date.
func (s *Store) CountCompletedAutopilotRunsOnDate(ctx context.Context, runDate string) (int, error) {
	var count int
	err := s.db.QueryRow(ctx, `SELECT COUNT(*) FROM autopilot_run
		WHERE run_date = $1 AND status = 'completed'`, runDate).Scan(&count)
	return count, err
}

// RecoverStuckAutopilotRuns marks running autopilot_run rows older than
// staleBefore as failed so an ungraceful pod restart never permanently blocks
// the daily scheduled unique index.
func (s *Store) RecoverStuckAutopilotRuns(ctx context.Context, staleBefore time.Time, errMsg string) (int, error) {
	tag, err := s.db.Exec(ctx, `
		UPDATE autopilot_run SET
			status = 'failed',
			error = $2,
			finished_at = now()
		WHERE status = 'running' AND started_at < $1`,
		staleBefore.UTC(), errMsg,
	)
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

// CountUpcomingScheduledEntries counts upcoming SCHEDULED entries across the
// given platforms (all platforms when empty) starting at from.
func (s *Store) CountUpcomingScheduledEntries(ctx context.Context, platforms []string, from time.Time) (int, error) {
	var count int
	err := s.db.QueryRow(ctx, `SELECT COUNT(*)
		FROM schedule_entry e
		JOIN platform_draft d ON d.id = e.draft_id
		WHERE e.status = 'SCHEDULED'
		  AND e.planned_at >= $1
		  AND (cardinality($2::text[]) = 0 OR d.platform = ANY($2))`,
		from.UTC(), platforms,
	).Scan(&count)
	return count, err
}
