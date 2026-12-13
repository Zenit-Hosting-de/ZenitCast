package store

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

const campaignSuggestionCols = `id, source_id, source_item_id, template_id, template_name,
	suggested_name, suggested_slug, description, reason, tags, status, campaign_id, created_at, resolved_at`

func scanCampaignSuggestion(row pgx.Row) (*domain.CampaignSuggestion, error) {
	var x domain.CampaignSuggestion
	var status string
	if err := row.Scan(&x.ID, &x.SourceID, &x.SourceItemID, &x.TemplateID, &x.TemplateName,
		&x.SuggestedName, &x.SuggestedSlug, &x.Description, &x.Reason, &x.Tags,
		&status, &x.CampaignID, &x.CreatedAt, &x.ResolvedAt); err != nil {
		return nil, notFound(err)
	}
	x.Status = domain.CampaignSuggestionStatus(status)
	if x.Tags == nil {
		x.Tags = []string{}
	}
	return &x, nil
}

// InsertCampaignSuggestion inserts a suggestion idempotently (unique per
// source_item_id). It reports whether a new row was inserted.
func (s *Store) InsertCampaignSuggestion(ctx context.Context, x *domain.CampaignSuggestion) (bool, error) {
	newID(&x.ID)
	if x.Status == "" {
		x.Status = domain.SuggestionPending
	}
	err := s.db.QueryRow(ctx, `
		INSERT INTO campaign_suggestion (
			id, source_id, source_item_id, template_id, template_name,
			suggested_name, suggested_slug, description, reason, tags, status, campaign_id, created_at, resolved_at
		) VALUES (
			$1, $2, $3, $4, $5,
			$6, $7, $8, $9, $10, $11, $12, COALESCE($13, now()), $14
		)
		ON CONFLICT (source_item_id) DO NOTHING
		RETURNING created_at`,
		x.ID, x.SourceID, x.SourceItemID, x.TemplateID, x.TemplateName,
		x.SuggestedName, x.SuggestedSlug, x.Description, x.Reason, strSlice(x.Tags),
		string(x.Status), x.CampaignID, tsOrNil(x.CreatedAt), x.ResolvedAt).Scan(&x.CreatedAt)
	if err == nil {
		if x.Tags == nil {
			x.Tags = []string{}
		}
		return true, nil
	}
	if err != pgx.ErrNoRows {
		return false, mapErr(err)
	}
	existing, err := scanCampaignSuggestion(s.db.QueryRow(ctx,
		`SELECT `+campaignSuggestionCols+` FROM campaign_suggestion WHERE source_item_id = $1`, x.SourceItemID))
	if err != nil {
		return false, err
	}
	*x = *existing
	return false, nil
}

// GetCampaignSuggestion loads a suggestion by ID.
func (s *Store) GetCampaignSuggestion(ctx context.Context, id uuid.UUID) (*domain.CampaignSuggestion, error) {
	return scanCampaignSuggestion(s.db.QueryRow(ctx,
		`SELECT `+campaignSuggestionCols+` FROM campaign_suggestion WHERE id = $1`, id))
}

// GetCampaignSuggestionForUpdate loads a suggestion and locks it FOR UPDATE
// inside a transaction.
func (s *Store) GetCampaignSuggestionForUpdate(ctx context.Context, id uuid.UUID) (*domain.CampaignSuggestion, error) {
	return scanCampaignSuggestion(s.db.QueryRow(ctx,
		`SELECT `+campaignSuggestionCols+` FROM campaign_suggestion WHERE id = $1 FOR UPDATE`, id))
}

// ListCampaignSuggestions returns suggestions filtered by status (empty = all),
// newest first.
func (s *Store) ListCampaignSuggestions(ctx context.Context, status domain.CampaignSuggestionStatus, limit int) ([]domain.CampaignSuggestion, error) {
	rows, err := s.db.Query(ctx, `
		SELECT `+campaignSuggestionCols+` FROM campaign_suggestion
		WHERE ($1 = '' OR status = $1)
		ORDER BY created_at DESC, id
		LIMIT $2`, string(status), limitOr(limit, 100))
	if err != nil {
		return nil, err
	}
	return collect(rows, scanCampaignSuggestion)
}

// ResolveCampaignSuggestion transitions a PENDING suggestion to ACCEPTED or
// DISMISSED. It returns ErrNotFound if missing and ErrConflict if already
// resolved.
func (s *Store) ResolveCampaignSuggestion(ctx context.Context, id uuid.UUID, to domain.CampaignSuggestionStatus, campaignID *uuid.UUID, at time.Time) (*domain.CampaignSuggestion, error) {
	if at.IsZero() {
		at = time.Now().UTC()
	}
	x, err := scanCampaignSuggestion(s.db.QueryRow(ctx, `
		UPDATE campaign_suggestion
		SET status = $2, campaign_id = $3, resolved_at = $4
		WHERE id = $1 AND status = 'PENDING'
		RETURNING `+campaignSuggestionCols,
		id, string(to), campaignID, at))
	if err == ErrNotFound {
		return nil, s.conflictOrMissing(ctx, "campaign_suggestion", id)
	}
	return x, err
}
