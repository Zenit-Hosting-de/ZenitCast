package store

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

// --- flow prompts -----------------------------------------------------------

const flowPromptCols = `id, source_id, source_item_id, context_entry_id, campaign_id, title, target_platform,
	aspect_ratio, duration_sec, scene, camera_movement, lighting, style, audio_cue, negative_prompt,
	full_prompt, voiceover_script, suggested_hashtags, source_context_summary, metadata, created_by, created_at`

func scanFlowPrompt(row pgx.Row) (*domain.FlowPrompt, error) {
	var x domain.FlowPrompt
	if err := row.Scan(
		&x.ID, &x.SourceID, &x.SourceItemID, &x.ContextEntryID, &x.CampaignID, &x.Title, &x.TargetPlatform,
		&x.AspectRatio, &x.DurationSec, &x.Scene, &x.CameraMovement, &x.Lighting, &x.Style, &x.AudioCue,
		&x.NegativePrompt, &x.FullPrompt, &x.VoiceoverScript, &x.SuggestedHashtags, &x.SourceContextSummary,
		&x.Metadata, &x.CreatedBy, &x.CreatedAt,
	); err != nil {
		return nil, notFound(err)
	}
	if x.SuggestedHashtags == nil {
		x.SuggestedHashtags = []string{}
	}
	return &x, nil
}

// CreateFlowPrompt persists a generated Google Flow / Veo-3 prompt.
func (s *Store) CreateFlowPrompt(ctx context.Context, x *domain.FlowPrompt) error {
	newID(&x.ID)
	return mapErr(s.db.QueryRow(ctx, `
		INSERT INTO flow_prompt (`+flowPromptCols+`)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, COALESCE($22, now()))
		RETURNING created_at`,
		x.ID, x.SourceID, x.SourceItemID, x.ContextEntryID, x.CampaignID, x.Title, x.TargetPlatform,
		x.AspectRatio, x.DurationSec, x.Scene, x.CameraMovement, x.Lighting, x.Style, x.AudioCue,
		x.NegativePrompt, x.FullPrompt, x.VoiceoverScript, strSlice(x.SuggestedHashtags), x.SourceContextSummary,
		jsonParam(x.Metadata), x.CreatedBy, tsOrNil(x.CreatedAt),
	).Scan(&x.CreatedAt))
}

// GetFlowPrompt loads a flow prompt by ID.
func (s *Store) GetFlowPrompt(ctx context.Context, id uuid.UUID) (*domain.FlowPrompt, error) {
	return scanFlowPrompt(s.db.QueryRow(ctx, `SELECT `+flowPromptCols+` FROM flow_prompt WHERE id = $1`, id))
}

// FlowPromptFilter selects flow prompts; zero values mean "any".
type FlowPromptFilter struct {
	CampaignID     *uuid.UUID
	TargetPlatform string
	AspectRatio    string
	Limit          int // default 50
}

// ListFlowPrompts returns generated flow prompts, newest first.
func (s *Store) ListFlowPrompts(ctx context.Context, f FlowPromptFilter) ([]domain.FlowPrompt, error) {
	rows, err := s.db.Query(ctx, `
		SELECT `+flowPromptCols+` FROM flow_prompt
		WHERE ($1::uuid IS NULL OR campaign_id = $1)
		  AND ($2 = '' OR target_platform = $2)
		  AND ($3 = '' OR aspect_ratio = $3)
		ORDER BY created_at DESC, id LIMIT $4`,
		f.CampaignID, f.TargetPlatform, f.AspectRatio, limitOr(f.Limit, 50))
	if err != nil {
		return nil, err
	}
	return collect(rows, scanFlowPrompt)
}

// DeleteFlowPrompt removes a flow prompt by ID.
func (s *Store) DeleteFlowPrompt(ctx context.Context, id uuid.UUID) error {
	return execOne(ctx, s.db, `DELETE FROM flow_prompt WHERE id = $1`, id)
}

// ListRecentSourceItems returns the newest source items across all sources (or
// one specific source when sourceID is non-nil).
func (s *Store) ListRecentSourceItems(ctx context.Context, sourceID *uuid.UUID, limit int) ([]domain.SourceItem, error) {
	rows, err := s.db.Query(ctx, `
		SELECT `+sourceItemCols+` FROM source_item
		WHERE ($1::uuid IS NULL OR source_id = $1)
		ORDER BY COALESCE(published_at, created_at) DESC, id LIMIT $2`,
		sourceID, limitOr(limit, 50))
	if err != nil {
		return nil, err
	}
	return collect(rows, scanSourceItem)
}

// --- media inbox ------------------------------------------------------------

const mediaInboxCols = `id, filename, original_name, mime_type, media_kind, size_bytes, sha256_hash,
	storage_path, voiceover_path, width, height, duration_sec, aspect_ratio, source, status, status_message,
	draft_id, campaign_id, flow_prompt_id, options, triggers, created_by, created_at, updated_at`

func scanMediaInboxItem(row pgx.Row) (*domain.MediaInboxItem, error) {
	var x domain.MediaInboxItem
	var kind, src, status string
	var optsRaw, trigRaw []byte
	if err := row.Scan(
		&x.ID, &x.Filename, &x.OriginalName, &x.MimeType, &kind, &x.SizeBytes, &x.SHA256Hash,
		&x.StoragePath, &x.VoiceoverPath, &x.Width, &x.Height, &x.DurationSec, &x.AspectRatio,
		&src, &status, &x.StatusMessage, &x.DraftID, &x.CampaignID, &x.FlowPromptID,
		&optsRaw, &trigRaw, &x.CreatedBy, &x.CreatedAt, &x.UpdatedAt,
	); err != nil {
		return nil, notFound(err)
	}
	x.MediaKind = domain.MediaKind(kind)
	x.Source = domain.MediaInboxSource(src)
	x.Status = domain.MediaInboxStatus(status)
	if len(optsRaw) > 0 {
		if err := json.Unmarshal(optsRaw, &x.Options); err != nil {
			return nil, fmt.Errorf("store: decode media inbox options: %w", err)
		}
	}
	if len(trigRaw) > 0 {
		if err := json.Unmarshal(trigRaw, &x.Triggers); err != nil {
			return nil, fmt.Errorf("store: decode media inbox triggers: %w", err)
		}
	}
	return &x, nil
}

// CreateMediaInboxItem inserts a validated media inbox item.
func (s *Store) CreateMediaInboxItem(ctx context.Context, x *domain.MediaInboxItem) error {
	newID(&x.ID)
	if x.Status == "" {
		x.Status = domain.MediaInboxPending
	}
	optsRaw, err := json.Marshal(x.Options)
	if err != nil {
		return err
	}
	trigRaw, err := json.Marshal(x.Triggers)
	if err != nil {
		return err
	}
	return mapErr(s.db.QueryRow(ctx, `
		INSERT INTO media_inbox_item (`+mediaInboxCols+`)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16,
		        $17, $18, $19, $20, $21, $22, COALESCE($23, now()), COALESCE($23, now()))
		RETURNING created_at, updated_at`,
		x.ID, x.Filename, x.OriginalName, x.MimeType, string(x.MediaKind), x.SizeBytes, x.SHA256Hash,
		x.StoragePath, x.VoiceoverPath, x.Width, x.Height, x.DurationSec, x.AspectRatio, string(x.Source),
		string(x.Status), x.StatusMessage, x.DraftID, x.CampaignID, x.FlowPromptID,
		string(optsRaw), string(trigRaw), x.CreatedBy, tsOrNil(x.CreatedAt),
	).Scan(&x.CreatedAt, &x.UpdatedAt))
}

// GetMediaInboxItem loads a media inbox item by ID.
func (s *Store) GetMediaInboxItem(ctx context.Context, id uuid.UUID) (*domain.MediaInboxItem, error) {
	return scanMediaInboxItem(s.db.QueryRow(ctx, `SELECT `+mediaInboxCols+` FROM media_inbox_item WHERE id = $1`, id))
}

// GetMediaInboxItemBySHA256 looks up an inbox item by its content hash.
func (s *Store) GetMediaInboxItemBySHA256(ctx context.Context, hash string) (*domain.MediaInboxItem, error) {
	return scanMediaInboxItem(s.db.QueryRow(ctx, `SELECT `+mediaInboxCols+` FROM media_inbox_item WHERE sha256_hash = $1`, hash))
}

// MediaInboxFilter selects media inbox items; zero values mean "any".
type MediaInboxFilter struct {
	Status     domain.MediaInboxStatus
	MediaKind  domain.MediaKind
	DraftID    *uuid.UUID
	CampaignID *uuid.UUID
	Limit      int // default 100
}

// ListMediaInboxItems returns media inbox items, newest first.
func (s *Store) ListMediaInboxItems(ctx context.Context, f MediaInboxFilter) ([]domain.MediaInboxItem, error) {
	rows, err := s.db.Query(ctx, `
		SELECT `+mediaInboxCols+` FROM media_inbox_item
		WHERE ($1 = '' OR status = $1)
		  AND ($2 = '' OR media_kind = $2)
		  AND ($3::uuid IS NULL OR draft_id = $3)
		  AND ($4::uuid IS NULL OR campaign_id = $4)
		ORDER BY created_at DESC, id LIMIT $5`,
		string(f.Status), string(f.MediaKind), f.DraftID, f.CampaignID, limitOr(f.Limit, 100))
	if err != nil {
		return nil, err
	}
	return collect(rows, scanMediaInboxItem)
}

// UpdateMediaInboxItem writes mutable processing state, links, voiceover path
// and automation trigger statuses.
func (s *Store) UpdateMediaInboxItem(ctx context.Context, x *domain.MediaInboxItem) error {
	optsRaw, err := json.Marshal(x.Options)
	if err != nil {
		return err
	}
	trigRaw, err := json.Marshal(x.Triggers)
	if err != nil {
		return err
	}
	return mapErr(s.db.QueryRow(ctx, `
		UPDATE media_inbox_item
		SET status = $2, status_message = $3, voiceover_path = $4,
		    draft_id = $5, campaign_id = $6, flow_prompt_id = $7,
		    options = $8, triggers = $9, updated_at = now()
		WHERE id = $1
		RETURNING updated_at`,
		x.ID, string(x.Status), x.StatusMessage, x.VoiceoverPath,
		x.DraftID, x.CampaignID, x.FlowPromptID, string(optsRaw), string(trigRaw),
	).Scan(&x.UpdatedAt))
}

// DeleteMediaInboxItem removes a media inbox row by ID.
func (s *Store) DeleteMediaInboxItem(ctx context.Context, id uuid.UUID) error {
	return execOne(ctx, s.db, `DELETE FROM media_inbox_item WHERE id = $1`, id)
}

// CountMediaInboxByStatus returns the number of inbox items per status.
func (s *Store) CountMediaInboxByStatus(ctx context.Context) (map[domain.MediaInboxStatus]int, error) {
	rows, err := s.db.Query(ctx, `SELECT status, count(*) FROM media_inbox_item GROUP BY status`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[domain.MediaInboxStatus]int{}
	for rows.Next() {
		var st string
		var n int
		if err := rows.Scan(&st, &n); err != nil {
			return nil, err
		}
		out[domain.MediaInboxStatus(st)] = n
	}
	return out, rows.Err()
}
