package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

func durationParam(d time.Duration) pgtype.Interval {
	return pgtype.Interval{Microseconds: d.Microseconds(), Valid: true}
}

func intervalDuration(iv pgtype.Interval) time.Duration {
	if !iv.Valid {
		return 0
	}
	// Months and days are approximated (30 days / 24 hours); poll intervals
	// written by this package only use microseconds.
	return time.Duration(iv.Microseconds)*time.Microsecond +
		time.Duration(iv.Days)*24*time.Hour +
		time.Duration(iv.Months)*30*24*time.Hour
}

// --- sources ---------------------------------------------------------------

const sourceCols = `id, type, name, config, enabled, poll_interval, auto_generate_ideas, auto_approve,
	default_campaign_id, target_platforms, cursor, last_polled_at, last_error`

func scanSource(row pgx.Row) (*domain.Source, error) {
	var x domain.Source
	var iv pgtype.Interval
	if err := row.Scan(&x.ID, &x.Type, &x.Name, &x.Config, &x.Enabled, &iv, &x.AutoGenerateIdeas, &x.AutoApprove,
		&x.DefaultCampaignID, &x.TargetPlatforms, &x.Cursor, &x.LastPolledAt, &x.LastError); err != nil {
		return nil, notFound(err)
	}
	x.PollInterval = intervalDuration(iv)
	return &x, nil
}

// CreateSource inserts a source, assigning ID when unset. A zero
// PollInterval stores the column default (1 hour) and is written back.
func (s *Store) CreateSource(ctx context.Context, x *domain.Source) error {
	newID(&x.ID)
	var iv any
	if x.PollInterval > 0 {
		iv = durationParam(x.PollInterval)
	}
	var out pgtype.Interval
	err := s.db.QueryRow(ctx, `
		INSERT INTO source (id, type, name, config, enabled, poll_interval, auto_generate_ideas, auto_approve,
			default_campaign_id, target_platforms, cursor, last_polled_at, last_error)
		VALUES ($1, $2, $3, $4, $5, COALESCE($6, '1 hour'::interval), $7, $8, $9, $10, $11, $12, $13)
		RETURNING poll_interval`,
		x.ID, x.Type, x.Name, jsonParamDef(x.Config, "{}"), x.Enabled, iv, x.AutoGenerateIdeas, x.AutoApprove,
		x.DefaultCampaignID, strSlice(x.TargetPlatforms), jsonParam(x.Cursor), x.LastPolledAt, x.LastError).Scan(&out)
	if err != nil {
		return mapErr(err)
	}
	x.PollInterval = intervalDuration(out)
	return nil
}

// GetSource loads a source.
func (s *Store) GetSource(ctx context.Context, id uuid.UUID) (*domain.Source, error) {
	return scanSource(s.db.QueryRow(ctx, `SELECT `+sourceCols+` FROM source WHERE id = $1`, id))
}

// GetSourceForUpdate loads a source and locks its row until the transaction
// ends (FOR UPDATE). It must be called inside a transaction.
func (s *Store) GetSourceForUpdate(ctx context.Context, id uuid.UUID) (*domain.Source, error) {
	if !s.inTx {
		return nil, errors.New("store: GetSourceForUpdate outside a transaction")
	}
	return scanSource(s.db.QueryRow(ctx, `SELECT `+sourceCols+` FROM source WHERE id = $1 FOR UPDATE`, id))
}

// ListSources returns all sources ordered by name.
func (s *Store) ListSources(ctx context.Context) ([]domain.Source, error) {
	rows, err := s.db.Query(ctx, `SELECT `+sourceCols+` FROM source ORDER BY name, id`)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanSource)
}

// ListDueSources returns enabled sources that were never polled or whose
// last poll is at least poll_interval before now.
func (s *Store) ListDueSources(ctx context.Context, now time.Time) ([]domain.Source, error) {
	rows, err := s.db.Query(ctx, `SELECT `+sourceCols+` FROM source
		WHERE enabled AND (last_polled_at IS NULL OR last_polled_at + poll_interval <= $1)
		ORDER BY last_polled_at NULLS FIRST, id`, now)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanSource)
}

// UpdateSource writes all user-editable fields (everything except cursor,
// last_polled_at and last_error). A zero or negative PollInterval keeps the
// stored poll_interval.
func (s *Store) UpdateSource(ctx context.Context, x *domain.Source) error {
	var iv any
	if x.PollInterval > 0 {
		iv = durationParam(x.PollInterval)
	}
	return execOne(ctx, s.db, `
		UPDATE source SET type = $2, name = $3, config = $4, enabled = $5, poll_interval = COALESCE($6, poll_interval),
			auto_generate_ideas = $7, auto_approve = $8, default_campaign_id = $9, target_platforms = $10
		WHERE id = $1`,
		x.ID, x.Type, x.Name, jsonParamDef(x.Config, "{}"), x.Enabled, iv,
		x.AutoGenerateIdeas, x.AutoApprove, x.DefaultCampaignID, strSlice(x.TargetPlatforms))
}

// UpdateSourcePollResult records a poll: new cursor (nil keeps the old
// one), poll time and error text ("" clears the error).
func (s *Store) UpdateSourcePollResult(ctx context.Context, id uuid.UUID, cursor json.RawMessage, polledAt time.Time, lastError string) error {
	return execOne(ctx, s.db, `
		UPDATE source SET cursor = COALESCE($2::jsonb, cursor), last_polled_at = $3, last_error = $4 WHERE id = $1`,
		id, jsonParam(cursor), polledAt, lastError)
}

// DeleteSource removes a source and its items.
func (s *Store) DeleteSource(ctx context.Context, id uuid.UUID) error {
	return execOne(ctx, s.db, `DELETE FROM source WHERE id = $1`, id)
}

// --- source context ----------------------------------------------------------

// ReplaceSourceContext replaces the stored background knowledge of a source
// with entries (the snapshot of one successful poll).
func (s *Store) ReplaceSourceContext(ctx context.Context, sourceID uuid.UUID, entries []domain.ContextEntry, at time.Time) error {
	if entries == nil {
		entries = []domain.ContextEntry{}
	}
	raw, err := json.Marshal(entries)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(ctx, `
		INSERT INTO source_context (source_id, entries, updated_at) VALUES ($1, $2, $3)
		ON CONFLICT (source_id) DO UPDATE SET entries = EXCLUDED.entries, updated_at = EXCLUDED.updated_at`,
		sourceID, string(raw), at)
	return mapErr(err)
}

// ListSourceContexts returns the stored background knowledge of every
// source (enabledOnly: only of enabled sources), ordered by source name.
// Expired entries are included; callers filter with ContextEntry.Active.
func (s *Store) ListSourceContexts(ctx context.Context, enabledOnly bool) ([]domain.SourceContext, error) {
	rows, err := s.db.Query(ctx, `
		SELECT c.source_id, s.name, c.entries, c.updated_at FROM source_context c JOIN source s ON s.id = c.source_id
		WHERE NOT $1 OR s.enabled ORDER BY s.name, s.id`, enabledOnly)
	if err != nil {
		return nil, err
	}
	return collect(rows, func(row pgx.Row) (*domain.SourceContext, error) {
		var x domain.SourceContext
		var raw []byte
		if err := row.Scan(&x.SourceID, &x.SourceName, &raw, &x.UpdatedAt); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &x.Entries); err != nil {
			return nil, err
		}
		return &x, nil
	})
}

// GetSourceContext returns the stored background knowledge of a source or
// ErrNotFound when it has none yet.
func (s *Store) GetSourceContext(ctx context.Context, sourceID uuid.UUID) (*domain.SourceContext, error) {
	var x domain.SourceContext
	var raw []byte
	err := s.db.QueryRow(ctx, `
		SELECT c.source_id, s.name, c.entries, c.updated_at FROM source_context c JOIN source s ON s.id = c.source_id
		WHERE c.source_id = $1`, sourceID).Scan(&x.SourceID, &x.SourceName, &raw, &x.UpdatedAt)
	if err != nil {
		return nil, notFound(err)
	}
	if err := json.Unmarshal(raw, &x.Entries); err != nil {
		return nil, err
	}
	return &x, nil
}

// --- source items ----------------------------------------------------------

const sourceItemCols = `id, source_id, external_id, title, url, summary, content, published_at, fingerprint, raw, created_at`

func scanSourceItem(row pgx.Row) (*domain.SourceItem, error) {
	var x domain.SourceItem
	if err := row.Scan(&x.ID, &x.SourceID, &x.ExternalID, &x.Title, &x.URL, &x.Summary, &x.Content, &x.PublishedAt,
		&x.Fingerprint, &x.Raw, &x.CreatedAt); err != nil {
		return nil, notFound(err)
	}
	return &x, nil
}

// InsertSourceItem inserts an item unless one with the same
// (SourceID, ExternalID) exists. It reports whether a row was inserted.
// When the item already existed, x is overwritten with the stored row.
func (s *Store) InsertSourceItem(ctx context.Context, x *domain.SourceItem) (bool, error) {
	newID(&x.ID)
	err := s.db.QueryRow(ctx, `
		INSERT INTO source_item (id, source_id, external_id, title, url, summary, content, published_at, fingerprint, raw, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, COALESCE($11, now()))
		ON CONFLICT (source_id, external_id) DO NOTHING RETURNING created_at`,
		x.ID, x.SourceID, x.ExternalID, x.Title, x.URL, x.Summary, x.Content, x.PublishedAt, x.Fingerprint,
		jsonParam(x.Raw), tsOrNil(x.CreatedAt)).Scan(&x.CreatedAt)
	if err == nil {
		return true, nil
	}
	if err != pgx.ErrNoRows {
		return false, mapErr(err)
	}
	existing, err := scanSourceItem(s.db.QueryRow(ctx, `SELECT `+sourceItemCols+` FROM source_item
		WHERE source_id = $1 AND external_id = $2`, x.SourceID, x.ExternalID))
	if err != nil {
		return false, err
	}
	*x = *existing
	return false, nil
}

// GetSourceItem loads a source item.
func (s *Store) GetSourceItem(ctx context.Context, id uuid.UUID) (*domain.SourceItem, error) {
	return scanSourceItem(s.db.QueryRow(ctx, `SELECT `+sourceItemCols+` FROM source_item WHERE id = $1`, id))
}

// ListSourceItems returns the newest items of a source.
func (s *Store) ListSourceItems(ctx context.Context, sourceID uuid.UUID, limit int) ([]domain.SourceItem, error) {
	rows, err := s.db.Query(ctx, `SELECT `+sourceItemCols+` FROM source_item WHERE source_id = $1
		ORDER BY COALESCE(published_at, created_at) DESC, id LIMIT $2`, sourceID, limitOr(limit, 50))
	if err != nil {
		return nil, err
	}
	return collect(rows, scanSourceItem)
}

// SourceItemFingerprintExists reports whether an item of another source than
// exceptSource has the given fingerprint, for cross-source duplicate
// detection.
func (s *Store) SourceItemFingerprintExists(ctx context.Context, fingerprint string, exceptSource uuid.UUID) (bool, error) {
	var ok bool
	err := s.db.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM source_item WHERE fingerprint = $1 AND source_id <> $2)`,
		fingerprint, exceptSource).Scan(&ok)
	return ok, err
}

// SourceItemFingerprintExistsAny reports whether an item of any source,
// including the item's own, has one of the given fingerprints.
func (s *Store) SourceItemFingerprintExistsAny(ctx context.Context, fingerprints ...string) (bool, error) {
	if len(fingerprints) == 0 {
		return false, nil
	}
	var ok bool
	err := s.db.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM source_item WHERE fingerprint = ANY($1))`,
		fingerprints).Scan(&ok)
	return ok, err
}

// --- campaigns -------------------------------------------------------------

const campaignCols = `id, slug, name, description, starts_at, ends_at, active`

func scanCampaign(row pgx.Row) (*domain.Campaign, error) {
	var x domain.Campaign
	if err := row.Scan(&x.ID, &x.Slug, &x.Name, &x.Description, &x.StartsAt, &x.EndsAt, &x.Active); err != nil {
		return nil, notFound(err)
	}
	return &x, nil
}

// CreateCampaign inserts a campaign; a duplicate slug yields ErrConflict.
func (s *Store) CreateCampaign(ctx context.Context, x *domain.Campaign) error {
	newID(&x.ID)
	_, err := s.db.Exec(ctx, `INSERT INTO campaign (`+campaignCols+`) VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		x.ID, x.Slug, x.Name, x.Description, x.StartsAt, x.EndsAt, x.Active)
	return mapErr(err)
}

// GetCampaign loads a campaign.
func (s *Store) GetCampaign(ctx context.Context, id uuid.UUID) (*domain.Campaign, error) {
	return scanCampaign(s.db.QueryRow(ctx, `SELECT `+campaignCols+` FROM campaign WHERE id = $1`, id))
}

// GetCampaignForUpdate loads a campaign and locks its row FOR UPDATE until
// the surrounding transaction ends. It blocks LockCampaignKey (draft
// generation) meanwhile, so a slug check and update in the same transaction
// cannot race with new drafts. Only useful inside WithTx.
func (s *Store) GetCampaignForUpdate(ctx context.Context, id uuid.UUID) (*domain.Campaign, error) {
	if !s.inTx {
		return nil, errors.New("store: GetCampaignForUpdate outside a transaction")
	}
	return scanCampaign(s.db.QueryRow(ctx, `SELECT `+campaignCols+` FROM campaign WHERE id = $1 FOR UPDATE`, id))
}

// LockCampaignKey takes a FOR KEY SHARE lock on a campaign until the
// surrounding transaction ends, so it cannot be deleted meanwhile. Only
// useful inside WithTx; returns ErrNotFound when the campaign is gone.
func (s *Store) LockCampaignKey(ctx context.Context, id uuid.UUID) error {
	if !s.inTx {
		return errors.New("store: LockCampaignKey outside a transaction")
	}
	var got uuid.UUID
	return mapErr(s.db.QueryRow(ctx, `SELECT id FROM campaign WHERE id = $1 FOR KEY SHARE`, id).Scan(&got))
}

// GetCampaignBySlug loads a campaign by slug.
func (s *Store) GetCampaignBySlug(ctx context.Context, slug string) (*domain.Campaign, error) {
	return scanCampaign(s.db.QueryRow(ctx, `SELECT `+campaignCols+` FROM campaign WHERE slug = $1`, slug))
}

// ListCampaigns returns campaigns ordered by name; activeOnly filters.
func (s *Store) ListCampaigns(ctx context.Context, activeOnly bool) ([]domain.Campaign, error) {
	rows, err := s.db.Query(ctx, `SELECT `+campaignCols+` FROM campaign WHERE NOT $1 OR active ORDER BY name, id`, activeOnly)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanCampaign)
}

// UpdateCampaign writes all fields of a campaign.
func (s *Store) UpdateCampaign(ctx context.Context, x *domain.Campaign) error {
	return execOne(ctx, s.db, `UPDATE campaign SET slug = $2, name = $3, description = $4, starts_at = $5,
		ends_at = $6, active = $7 WHERE id = $1`,
		x.ID, x.Slug, x.Name, x.Description, x.StartsAt, x.EndsAt, x.Active)
}

// DeleteCampaign removes a campaign (references are set to NULL).
func (s *Store) DeleteCampaign(ctx context.Context, id uuid.UUID) error {
	return execOne(ctx, s.db, `DELETE FROM campaign WHERE id = $1`, id)
}

// UpsertCampaignBySlug creates or updates a campaign matched by slug,
// preserving the existing ID so draft/post references stay intact.
func (s *Store) UpsertCampaignBySlug(ctx context.Context, x *domain.Campaign) error {
	existing, err := s.GetCampaignBySlug(ctx, x.Slug)
	if errors.Is(err, ErrNotFound) {
		return s.CreateCampaign(ctx, x)
	}
	if err != nil {
		return err
	}
	x.ID = existing.ID
	return s.UpdateCampaign(ctx, x)
}

// --- ideas -----------------------------------------------------------------

const ideaCols = `id, source_item_id, campaign_id, title, angle, notes, status, origin, llm_job_id, created_by, created_at`

func scanIdea(row pgx.Row) (*domain.Idea, error) {
	var x domain.Idea
	var status, origin string
	if err := row.Scan(&x.ID, &x.SourceItemID, &x.CampaignID, &x.Title, &x.Angle, &x.Notes, &status, &origin,
		&x.LLMJobID, &x.CreatedBy, &x.CreatedAt); err != nil {
		return nil, notFound(err)
	}
	x.Status, x.Origin = domain.IdeaStatus(status), domain.IdeaOrigin(origin)
	return &x, nil
}

// CreateIdea inserts an idea, assigning ID and CreatedAt when unset.
func (s *Store) CreateIdea(ctx context.Context, x *domain.Idea) error {
	newID(&x.ID)
	return mapErr(s.db.QueryRow(ctx, `
		INSERT INTO idea (id, source_item_id, campaign_id, title, angle, notes, status, origin, llm_job_id, created_by, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, COALESCE($11, now())) RETURNING created_at`,
		x.ID, x.SourceItemID, x.CampaignID, x.Title, x.Angle, x.Notes, string(x.Status), string(x.Origin), x.LLMJobID,
		x.CreatedBy, tsOrNil(x.CreatedAt)).Scan(&x.CreatedAt))
}

// GetIdea loads an idea.
func (s *Store) GetIdea(ctx context.Context, id uuid.UUID) (*domain.Idea, error) {
	return scanIdea(s.db.QueryRow(ctx, `SELECT `+ideaCols+` FROM idea WHERE id = $1`, id))
}

// IdeaFilter selects ideas; zero values mean "any".
type IdeaFilter struct {
	Status       domain.IdeaStatus
	SourceItemID *uuid.UUID
	CampaignID   *uuid.UUID
	// Before and BeforeID page the list (keyset): with both set, the list
	// continues after the idea (Before, BeforeID) in list order. Before alone
	// returns ideas created before it.
	Before   *time.Time
	BeforeID *uuid.UUID
	Limit    int // default 100
}

// ListIdeas returns ideas newest first (ties by id ascending).
func (s *Store) ListIdeas(ctx context.Context, f IdeaFilter) ([]domain.Idea, error) {
	rows, err := s.db.Query(ctx, `SELECT `+ideaCols+` FROM idea
		WHERE ($1 = '' OR status = $1) AND ($2::uuid IS NULL OR source_item_id = $2) AND ($3::uuid IS NULL OR campaign_id = $3)
			AND ($5::timestamptz IS NULL OR created_at < $5 OR ($6::uuid IS NOT NULL AND created_at = $5 AND id > $6))
		ORDER BY created_at DESC, id LIMIT $4`, string(f.Status), f.SourceItemID, f.CampaignID, limitOr(f.Limit, 100),
		f.Before, f.BeforeID)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanIdea)
}

// UpdateIdea writes title, angle, notes, campaign and LLM job of an idea
// (not its status; use UpdateIdeaStatus).
func (s *Store) UpdateIdea(ctx context.Context, x *domain.Idea) error {
	return execOne(ctx, s.db, `UPDATE idea SET title = $2, angle = $3, notes = $4, campaign_id = $5, llm_job_id = $6 WHERE id = $1`,
		x.ID, x.Title, x.Angle, x.Notes, x.CampaignID, x.LLMJobID)
}

// DeleteIdea removes an idea with its posts and drafts.
func (s *Store) DeleteIdea(ctx context.Context, id uuid.UUID) error {
	return execOne(ctx, s.db, `DELETE FROM idea WHERE id = $1`, id)
}

// UpdateIdeaStatus changes the status from -> to. It returns ErrNotFound if
// the idea does not exist and ErrConflict if its status is not from.
func (s *Store) UpdateIdeaStatus(ctx context.Context, id uuid.UUID, from, to domain.IdeaStatus) (*domain.Idea, error) {
	x, err := scanIdea(s.db.QueryRow(ctx, `UPDATE idea SET status = $3 WHERE id = $1 AND status = $2 RETURNING `+ideaCols,
		id, string(from), string(to)))
	if err == ErrNotFound {
		return nil, s.conflictOrMissing(ctx, "idea", id)
	}
	return x, err
}

// conflictOrMissing distinguishes a missing row from a failed condition.
func (s *Store) conflictOrMissing(ctx context.Context, table string, id uuid.UUID) error {
	var ok bool
	if err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM `+table+` WHERE id = $1)`, id).Scan(&ok); err != nil {
		return err
	}
	if ok {
		return ErrConflict
	}
	return ErrNotFound
}

// --- posts -----------------------------------------------------------------

const postCols = `id, idea_id, campaign_id, target_url, created_at`

func scanPost(row pgx.Row) (*domain.Post, error) {
	var x domain.Post
	if err := row.Scan(&x.ID, &x.IdeaID, &x.CampaignID, &x.TargetURL, &x.CreatedAt); err != nil {
		return nil, notFound(err)
	}
	return &x, nil
}

// CreatePost inserts a post, assigning ID and CreatedAt when unset.
func (s *Store) CreatePost(ctx context.Context, x *domain.Post) error {
	newID(&x.ID)
	return mapErr(s.db.QueryRow(ctx, `INSERT INTO post (id, idea_id, campaign_id, target_url, created_at)
		VALUES ($1, $2, $3, $4, COALESCE($5, now())) RETURNING created_at`,
		x.ID, x.IdeaID, x.CampaignID, x.TargetURL, tsOrNil(x.CreatedAt)).Scan(&x.CreatedAt))
}

// GetPost loads a post.
func (s *Store) GetPost(ctx context.Context, id uuid.UUID) (*domain.Post, error) {
	return scanPost(s.db.QueryRow(ctx, `SELECT `+postCols+` FROM post WHERE id = $1`, id))
}

// ListPostsByIdea returns the posts of an idea, oldest first.
func (s *Store) ListPostsByIdea(ctx context.Context, ideaID uuid.UUID) ([]domain.Post, error) {
	rows, err := s.db.Query(ctx, `SELECT `+postCols+` FROM post WHERE idea_id = $1 ORDER BY created_at, id`, ideaID)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanPost)
}

// DeletePost removes a post with its drafts.
func (s *Store) DeletePost(ctx context.Context, id uuid.UUID) error {
	return execOne(ctx, s.db, `DELETE FROM post WHERE id = $1`, id)
}

// UpdatePost writes campaign and target URL of a post.
func (s *Store) UpdatePost(ctx context.Context, x *domain.Post) error {
	return execOne(ctx, s.db, `UPDATE post SET campaign_id = $2, target_url = $3 WHERE id = $1`, x.ID, x.CampaignID, x.TargetURL)
}
