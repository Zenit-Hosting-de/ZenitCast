package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

const mediaAssetCols = `id, draft_id, kind, status, source, provider, model, mcp_server_id, mcp_tool,
	prompt, negative_prompt, alt_text, transcript, aspect_ratio, voice_id, audio_mode,
	source_asset_id, attached_audio_asset_id, mime_type, size_bytes, width, height, duration_ms,
	storage_key, sha256, selected, sort_order, error, cost_hint, job_id, created_by, created_at, updated_at`

func scanMediaAsset(row pgx.Row) (*domain.MediaAsset, error) {
	var x domain.MediaAsset
	var kind, status, source, audioMode string
	err := row.Scan(
		&x.ID, &x.DraftID, &kind, &status, &source, &x.Provider, &x.Model, &x.MCPServerID, &x.MCPTool,
		&x.Prompt, &x.NegativePrompt, &x.AltText, &x.Transcript, &x.AspectRatio, &x.VoiceID, &audioMode,
		&x.SourceAssetID, &x.AttachedAudioAssetID, &x.MIMEType, &x.SizeBytes, &x.Width, &x.Height, &x.DurationMS,
		&x.StorageKey, &x.SHA256, &x.Selected, &x.SortOrder, &x.Error, &x.CostHint, &x.JobID, &x.CreatedBy,
		&x.CreatedAt, &x.UpdatedAt,
	)
	if err != nil {
		return nil, notFound(err)
	}
	x.Kind = domain.MediaKind(kind)
	x.Status = domain.MediaStatus(status)
	x.Source = domain.MediaSource(source)
	x.AudioMode = domain.AudioMode(audioMode)
	return &x, nil
}

// MediaAssetResult carries the completion fields written atomically by
// UpdateMediaAssetResult.
type MediaAssetResult struct {
	Status     domain.MediaStatus
	StorageKey string
	MIMEType   string
	SizeBytes  int64
	Width      int
	Height     int
	DurationMS int64
	SHA256     string
	Error      string
}

// MediaAssetMeta carries the editable metadata fields written by
// UpdateMediaAssetMeta.
type MediaAssetMeta struct {
	AltText   string
	Selected  bool
	SortOrder int
}

// CreateMediaAsset inserts a media asset, assigning ID and timestamps when
// unset. Status defaults to queued and AudioMode to none.
func (s *Store) CreateMediaAsset(ctx context.Context, x *domain.MediaAsset) error {
	newID(&x.ID)
	if x.Status == "" {
		x.Status = domain.MediaStatusQueued
	}
	if x.AudioMode == "" {
		x.AudioMode = domain.AudioModeNone
	}
	return mapErr(s.db.QueryRow(ctx, `
		INSERT INTO media_asset (`+mediaAssetCols+`)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9,
			$10, $11, $12, $13, $14, $15, $16,
			$17, $18, $19, $20, $21, $22, $23,
			$24, $25, $26, $27, $28, $29, $30, $31,
			COALESCE($32, now()), COALESCE($33, $32, now()))
		RETURNING created_at, updated_at`,
		x.ID, x.DraftID, string(x.Kind), string(x.Status), string(x.Source), x.Provider, x.Model, x.MCPServerID, x.MCPTool,
		x.Prompt, x.NegativePrompt, x.AltText, x.Transcript, x.AspectRatio, x.VoiceID, string(x.AudioMode),
		x.SourceAssetID, x.AttachedAudioAssetID, x.MIMEType, x.SizeBytes, x.Width, x.Height, x.DurationMS,
		x.StorageKey, x.SHA256, x.Selected, x.SortOrder, x.Error, x.CostHint, x.JobID, x.CreatedBy,
		tsOrNil(x.CreatedAt), tsOrNil(x.UpdatedAt),
	).Scan(&x.CreatedAt, &x.UpdatedAt))
}

// GetMediaAsset loads a media asset by ID.
func (s *Store) GetMediaAsset(ctx context.Context, id uuid.UUID) (*domain.MediaAsset, error) {
	return scanMediaAsset(s.db.QueryRow(ctx, `SELECT `+mediaAssetCols+` FROM media_asset WHERE id = $1`, id))
}

// ListMediaAssetsByDraft returns all media assets belonging to a draft,
// ordered by sort_order, created_at, id.
func (s *Store) ListMediaAssetsByDraft(ctx context.Context, draftID uuid.UUID) ([]domain.MediaAsset, error) {
	rows, err := s.db.Query(ctx, `SELECT `+mediaAssetCols+` FROM media_asset
		WHERE draft_id = $1 ORDER BY sort_order, created_at, id`, draftID)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanMediaAsset)
}

// UpdateMediaAssetStatus updates the status and error message of a media asset.
func (s *Store) UpdateMediaAssetStatus(ctx context.Context, id uuid.UUID, status domain.MediaStatus, errMsg string) (*domain.MediaAsset, error) {
	return scanMediaAsset(s.db.QueryRow(ctx, `
		UPDATE media_asset SET status = $2, error = $3, updated_at = now()
		WHERE id = $1 RETURNING `+mediaAssetCols,
		id, string(status), errMsg))
}

// UpdateMediaAssetResult atomically updates the generated/uploaded result
// fields of a media asset.
func (s *Store) UpdateMediaAssetResult(ctx context.Context, id uuid.UUID, r MediaAssetResult) (*domain.MediaAsset, error) {
	return scanMediaAsset(s.db.QueryRow(ctx, `
		UPDATE media_asset SET
			status = $2, storage_key = $3, mime_type = $4, size_bytes = $5,
			width = $6, height = $7, duration_ms = $8, sha256 = $9, error = $10,
			updated_at = now()
		WHERE id = $1 RETURNING `+mediaAssetCols,
		id, string(r.Status), r.StorageKey, r.MIMEType, r.SizeBytes,
		r.Width, r.Height, r.DurationMS, r.SHA256, r.Error))
}

// UpdateMediaAssetMeta updates the user-editable metadata of a media asset.
func (s *Store) UpdateMediaAssetMeta(ctx context.Context, id uuid.UUID, m MediaAssetMeta) (*domain.MediaAsset, error) {
	return scanMediaAsset(s.db.QueryRow(ctx, `
		UPDATE media_asset SET alt_text = $2, selected = $3, sort_order = $4, updated_at = now()
		WHERE id = $1 RETURNING `+mediaAssetCols,
		id, m.AltText, m.Selected, m.SortOrder))
}

// DeleteMediaAsset removes a media asset row.
func (s *Store) DeleteMediaAsset(ctx context.Context, id uuid.UUID) error {
	return execOne(ctx, s.db, `DELETE FROM media_asset WHERE id = $1`, id)
}

// CountMediaAssetsByDraft returns the number of media assets for a draft.
func (s *Store) CountMediaAssetsByDraft(ctx context.Context, draftID uuid.UUID) (int, error) {
	var n int
	if err := s.db.QueryRow(ctx, `SELECT count(*) FROM media_asset WHERE draft_id = $1`, draftID).Scan(&n); err != nil {
		return 0, err
	}
	return n, nil
}

// SyncDraftMedia writes all selected and ready media assets of draftID as
// []domain.MediaAttachment JSON into platform_draft.media (or NULL if none),
// ordered deterministically by sort_order, created_at, id. The draft row is
// locked first so concurrent syncs serialize cleanly and never overwrite a
// newer snapshot; identical states are skipped (idempotent).
func (s *Store) SyncDraftMedia(ctx context.Context, draftID uuid.UUID) error {
	return s.tx(ctx, func(q *Store) error {
		var exists int
		if err := q.db.QueryRow(ctx, `SELECT 1 FROM platform_draft WHERE id = $1 FOR UPDATE`, draftID).Scan(&exists); err != nil {
			return notFound(err)
		}
		rows, err := q.db.Query(ctx, `
			SELECT id, kind, mime_type, alt_text, transcript, width, height, duration_ms, sort_order
			FROM media_asset
			WHERE draft_id = $1 AND selected = true AND status = $2
			ORDER BY sort_order, created_at, id`,
			draftID, string(domain.MediaStatusReady))
		if err != nil {
			return err
		}
		atts, err := collect(rows, func(r pgx.Row) (*domain.MediaAttachment, error) {
			var a domain.MediaAttachment
			var kind string
			if err := r.Scan(&a.AssetID, &kind, &a.MIMEType, &a.AltText, &a.Transcript,
				&a.Width, &a.Height, &a.DurationMS, &a.SortOrder); err != nil {
				return nil, err
			}
			a.Kind = domain.MediaKind(kind)
			return &a, nil
		})
		if err != nil {
			return err
		}
		var raw []byte
		if len(atts) > 0 {
			raw, err = json.Marshal(atts)
			if err != nil {
				return fmt.Errorf("store: marshal draft media: %w", err)
			}
		}
		_, err = q.db.Exec(ctx, `
			UPDATE platform_draft SET media = $2::jsonb
			WHERE id = $1 AND media IS DISTINCT FROM $2::jsonb`,
			draftID, jsonParam(raw))
		return mapErr(err)
	})
}

// ListExpiredMediaAssets returns media assets created before the given time,
// oldest first, up to limit (default 100).
func (s *Store) ListExpiredMediaAssets(ctx context.Context, before time.Time, limit int) ([]domain.MediaAsset, error) {
	rows, err := s.db.Query(ctx, `SELECT `+mediaAssetCols+` FROM media_asset
		WHERE created_at < $1 ORDER BY created_at, id LIMIT $2`,
		before, limitOr(limit, 100))
	if err != nil {
		return nil, err
	}
	return collect(rows, scanMediaAsset)
}

// FailStuckMediaAssets marks queued or generating media assets last updated
// before olderThan as failed with message, returning the affected row count.
func (s *Store) FailStuckMediaAssets(ctx context.Context, olderThan time.Time, message string) (int, error) {
	tag, err := s.db.Exec(ctx, `
		UPDATE media_asset
		SET status = $2, error = $3, updated_at = now()
		WHERE status IN ($4, $5) AND updated_at < $1`,
		olderThan,
		string(domain.MediaStatusFailed),
		message,
		string(domain.MediaStatusQueued),
		string(domain.MediaStatusGenerating),
	)
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}
