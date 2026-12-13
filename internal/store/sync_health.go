package store

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

// SourceSyncHealthUpdate describes one completed poll outcome to fold into
// source_sync_health atomically.
type SourceSyncHealthUpdate struct {
	SourceID     uuid.UUID
	Success      bool
	UsedFallback bool
	Deduplicated int
	DurationMs   int64
	PrimaryError string
	At           time.Time
}

const sourceSyncHealthCols = `source_id, status, using_fallback, consecutive_failures,
	total_syncs, total_errors, total_fallback_syncs, total_deduplicated,
	last_success_at, last_fallback_at, last_duration_ms`

func scanSourceSyncHealth(row pgx.Row) (*domain.SourceSyncHealth, error) {
	var x domain.SourceSyncHealth
	var status string
	if err := row.Scan(&x.SourceID, &status, &x.UsingFallback, &x.ConsecutiveFailures,
		&x.TotalSyncs, &x.TotalErrors, &x.TotalFallbackSyncs, &x.TotalDeduplicated,
		&x.LastSuccessAt, &x.LastFallbackAt, &x.LastDurationMs); err != nil {
		return nil, notFound(err)
	}
	x.Status = domain.SyncHealthStatus(status)
	return &x, nil
}

// RecordSourceSyncHealth inserts or updates the per-source sync health row
// atomically for one poll run.
func (s *Store) RecordSourceSyncHealth(ctx context.Context, u SourceSyncHealthUpdate) (*domain.SourceSyncHealth, error) {
	at := u.At
	if at.IsZero() {
		at = time.Now().UTC()
	}
	dedup := u.Deduplicated
	if dedup < 0 {
		dedup = 0
	}
	durMs := u.DurationMs
	if durMs < 0 {
		durMs = 0
	}
	status := domain.SyncHealthHealthy
	usingFallback := false
	errInc := 0
	fallbackInc := 0
	var lastSuccess, lastFallback *time.Time
	primaryErr := ""
	switch {
	case !u.Success:
		status = domain.SyncHealthError
		errInc = 1
		primaryErr = u.PrimaryError
	case u.UsedFallback:
		status = domain.SyncHealthDegraded
		usingFallback = true
		fallbackInc = 1
		lastSuccess = &at
		lastFallback = &at
		primaryErr = u.PrimaryError
	default:
		status = domain.SyncHealthHealthy
		lastSuccess = &at
	}

	return scanSourceSyncHealth(s.db.QueryRow(ctx, `
		INSERT INTO source_sync_health (
			source_id, status, using_fallback, consecutive_failures,
			total_syncs, total_errors, total_fallback_syncs, total_deduplicated,
			last_success_at, last_fallback_at, last_duration_ms, primary_error, updated_at
		) VALUES (
			$1, $2, $3, $4,
			1, $5, $6, $7,
			$8, $9, $10, $11, $12
		)
		ON CONFLICT (source_id) DO UPDATE SET
			status               = EXCLUDED.status,
			using_fallback       = EXCLUDED.using_fallback,
			consecutive_failures = CASE WHEN $4 > 0 THEN source_sync_health.consecutive_failures + 1 ELSE 0 END,
			total_syncs          = source_sync_health.total_syncs + 1,
			total_errors         = source_sync_health.total_errors + EXCLUDED.total_errors,
			total_fallback_syncs = source_sync_health.total_fallback_syncs + EXCLUDED.total_fallback_syncs,
			total_deduplicated   = source_sync_health.total_deduplicated + EXCLUDED.total_deduplicated,
			last_success_at      = COALESCE(EXCLUDED.last_success_at, source_sync_health.last_success_at),
			last_fallback_at     = COALESCE(EXCLUDED.last_fallback_at, source_sync_health.last_fallback_at),
			last_duration_ms     = EXCLUDED.last_duration_ms,
			primary_error        = EXCLUDED.primary_error,
			updated_at           = EXCLUDED.updated_at
		RETURNING `+sourceSyncHealthCols,
		u.SourceID, string(status), usingFallback, errInc,
		errInc, fallbackInc, dedup,
		lastSuccess, lastFallback, durMs, primaryErr, at))
}

// GetSourceSyncHealth loads the sync health of one source or ErrNotFound.
func (s *Store) GetSourceSyncHealth(ctx context.Context, sourceID uuid.UUID) (*domain.SourceSyncHealth, error) {
	return scanSourceSyncHealth(s.db.QueryRow(ctx,
		`SELECT `+sourceSyncHealthCols+` FROM source_sync_health WHERE source_id = $1`, sourceID))
}

// ListSourceSyncHealth loads all stored sync health entries keyed by source_id.
func (s *Store) ListSourceSyncHealth(ctx context.Context) (map[uuid.UUID]domain.SourceSyncHealth, error) {
	rows, err := s.db.Query(ctx, `SELECT `+sourceSyncHealthCols+` FROM source_sync_health`)
	if err != nil {
		return nil, err
	}
	list, err := collect(rows, scanSourceSyncHealth)
	if err != nil {
		return nil, err
	}
	out := make(map[uuid.UUID]domain.SourceSyncHealth, len(list))
	for _, h := range list {
		out[h.SourceID] = h
	}
	return out, nil
}
