package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

// DraftWithContext is a draft together with its post and idea, as listed by
// GET /api/drafts. It marshals to the draft's fields plus "post" and "idea".
type DraftWithContext struct {
	domain.PlatformDraft
	Post domain.Post `json:"post"`
	Idea domain.Idea `json:"idea"`
}

// DraftContent is the editable content of a draft.
type DraftContent struct {
	Text      string
	Hashtags  []string
	LinkURL   string
	AccountID *uuid.UUID
	Media     json.RawMessage
	// Options holds optional platform-specific draft options (nullable jsonb).
	Options  json.RawMessage
	Warnings []domain.Warning
}

// DraftStatusUpdate carries the optional side effects of UpdateDraftStatus.
type DraftStatusUpdate struct {
	// By is written to updated_by.
	By string
	// ExpectVersion, when set, additionally requires the draft's current
	// version to equal it (e.g. approving exactly the version the reviewer saw).
	ExpectVersion *int
	// SetApprovedVersion stores approved_version = current version.
	SetApprovedVersion bool
	// ClearApprovedVersion sets approved_version to NULL.
	ClearApprovedVersion bool
}

const draftCols = `d.id, d.post_id, d.platform, d.account_id, d.variant_no, d.adapter, d.llm_job_id, d.text, d.hashtags,
	d.link_url, d.media, d.options, d.status, d.version, d.approved_version, d.selected, d.warnings, d.created_at, d.updated_at, d.updated_by`

func draftDest(x *domain.PlatformDraft, status *string, warnings *[]byte) []any {
	return []any{&x.ID, &x.PostID, &x.Platform, &x.AccountID, &x.VariantNo, &x.Adapter, &x.LLMJobID, &x.Text, &x.Hashtags,
		&x.LinkURL, &x.Media, &x.Options, status, &x.Version, &x.ApprovedVersion, &x.Selected, warnings, &x.CreatedAt, &x.UpdatedAt, &x.UpdatedBy}
}

func finishDraft(x *domain.PlatformDraft, status string, warnings []byte) error {
	x.Status = domain.DraftStatus(status)
	if len(x.Options) == 0 {
		x.Options = nil
	} else {
		x.Options = append(json.RawMessage(nil), x.Options...)
	}
	x.Warnings = []domain.Warning{}
	if len(warnings) > 0 {
		if err := json.Unmarshal(warnings, &x.Warnings); err != nil {
			return fmt.Errorf("store: decode draft warnings: %w", err)
		}
	}
	if x.Hashtags == nil {
		x.Hashtags = []string{}
	}
	return nil
}

func scanDraft(row pgx.Row) (*domain.PlatformDraft, error) {
	var x domain.PlatformDraft
	var status string
	var warnings []byte
	if err := row.Scan(draftDest(&x, &status, &warnings)...); err != nil {
		return nil, notFound(err)
	}
	return &x, finishDraft(&x, status, warnings)
}

func nullableJSONB(raw json.RawMessage) any {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	return trimmed
}

func warningsParam(w []domain.Warning) (string, error) {
	if w == nil {
		return "[]", nil
	}
	b, err := json.Marshal(w)
	return string(b), err
}

// CreateDraft inserts a draft, assigning ID and timestamps when unset.
// Version defaults to 1, Status to DRAFT.
func (s *Store) CreateDraft(ctx context.Context, x *domain.PlatformDraft) error {
	newID(&x.ID)
	if x.Version == 0 {
		x.Version = 1
	}
	if x.VariantNo == 0 {
		x.VariantNo = 1
	}
	if x.Status == "" {
		x.Status = domain.DraftDraft
	}
	w, err := warningsParam(x.Warnings)
	if err != nil {
		return err
	}
	return mapErr(s.db.QueryRow(ctx, `
		INSERT INTO platform_draft (id, post_id, platform, account_id, variant_no, adapter, llm_job_id, text, hashtags,
			link_url, media, options, status, version, approved_version, selected, warnings, created_at, updated_at, updated_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12::jsonb, $13, $14, $15, $16, $17,
			COALESCE($18, now()), COALESCE($18, now()), $19)
		RETURNING created_at, updated_at`,
		x.ID, x.PostID, x.Platform, x.AccountID, x.VariantNo, x.Adapter, x.LLMJobID, x.Text, strSlice(x.Hashtags),
		x.LinkURL, jsonParam(x.Media), nullableJSONB(x.Options), string(x.Status), x.Version, x.ApprovedVersion, x.Selected, w,
		tsOrNil(x.CreatedAt), x.UpdatedBy).Scan(&x.CreatedAt, &x.UpdatedAt))
}

// GetDraft loads a draft.
func (s *Store) GetDraft(ctx context.Context, id uuid.UUID) (*domain.PlatformDraft, error) {
	return scanDraft(s.db.QueryRow(ctx, `SELECT `+draftCols+` FROM platform_draft d WHERE d.id = $1`, id))
}

// GetDraftForUpdate loads a draft and locks its row until the surrounding
// transaction ends. Only useful inside WithTx.
func (s *Store) GetDraftForUpdate(ctx context.Context, id uuid.UUID) (*domain.PlatformDraft, error) {
	if !s.inTx {
		return nil, errors.New("store: GetDraftForUpdate outside a transaction")
	}
	return scanDraft(s.db.QueryRow(ctx, `SELECT `+draftCols+` FROM platform_draft d WHERE d.id = $1 FOR UPDATE`, id))
}

// ListDraftsByPost returns all drafts (all platforms and variants) of a post.
func (s *Store) ListDraftsByPost(ctx context.Context, postID uuid.UUID) ([]domain.PlatformDraft, error) {
	rows, err := s.db.Query(ctx, `SELECT `+draftCols+` FROM platform_draft d WHERE d.post_id = $1
		ORDER BY d.platform, d.variant_no, d.created_at`, postID)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanDraft)
}

// DraftFilter selects drafts; zero values mean "any".
type DraftFilter struct {
	Statuses   []domain.DraftStatus
	Platform   string
	PostID     *uuid.UUID
	CampaignID *uuid.UUID // post.campaign_id
	// Before and BeforeID page the list (keyset): with both set, the list
	// continues after the draft (Before, BeforeID) in list order. Before alone
	// returns drafts updated before it.
	Before   *time.Time
	BeforeID *uuid.UUID
	Limit    int // default 100
}

// ListDrafts returns drafts with their post and idea, most recently updated
// first.
func (s *Store) ListDrafts(ctx context.Context, f DraftFilter) ([]DraftWithContext, error) {
	statuses := make([]string, len(f.Statuses))
	for i, st := range f.Statuses {
		statuses[i] = string(st)
	}
	// One status is compared with "=": the index (status, updated_at DESC,
	// id) then yields the rows in list order, which "= ANY" cannot.
	var statusCond string
	var statusArg any
	switch len(statuses) {
	case 0:
		statusCond, statusArg = `$1::text IS NULL`, nil
	case 1:
		statusCond, statusArg = `d.status = $1`, statuses[0]
	default:
		statusCond, statusArg = `d.status = ANY($1::text[])`, statuses
	}
	rows, err := s.db.Query(ctx, `SELECT `+draftCols+`, `+prefixed("p", postCols)+`, `+prefixed("i", ideaCols)+`
		FROM platform_draft d JOIN post p ON p.id = d.post_id JOIN idea i ON i.id = p.idea_id
		WHERE `+statusCond+` AND ($2 = '' OR d.platform = $2)
			AND ($3::uuid IS NULL OR d.post_id = $3) AND ($4::uuid IS NULL OR p.campaign_id = $4)
			AND ($6::timestamptz IS NULL OR d.updated_at < $6 OR ($7::uuid IS NOT NULL AND d.updated_at = $6 AND d.id > $7))
		ORDER BY d.updated_at DESC, d.id LIMIT $5`,
		statusArg, f.Platform, f.PostID, f.CampaignID, limitOr(f.Limit, 100), f.Before, f.BeforeID)
	if err != nil {
		return nil, err
	}
	return collect(rows, func(r pgx.Row) (*DraftWithContext, error) {
		var x DraftWithContext
		var status, istatus, origin string
		var warnings []byte
		dest := draftDest(&x.PlatformDraft, &status, &warnings)
		dest = append(dest, &x.Post.ID, &x.Post.IdeaID, &x.Post.CampaignID, &x.Post.TargetURL, &x.Post.CreatedAt)
		i := &x.Idea
		dest = append(dest, &i.ID, &i.SourceItemID, &i.CampaignID, &i.Title, &i.Angle, &i.Notes, &istatus, &origin,
			&i.LLMJobID, &i.CreatedBy, &i.CreatedAt)
		if err := r.Scan(dest...); err != nil {
			return nil, err
		}
		i.Status, i.Origin = domain.IdeaStatus(istatus), domain.IdeaOrigin(origin)
		return &x, finishDraft(&x.PlatformDraft, status, warnings)
	})
}

// prefixed turns "a, b" into "p.a, p.b".
func prefixed(alias, cols string) string {
	parts := strings.Split(cols, ",")
	for i, c := range parts {
		parts[i] = alias + "." + strings.TrimSpace(c)
	}
	return strings.Join(parts, ", ")
}

// UpdateDraftContent replaces the content of a draft and increments its
// version. The current version must equal expectedVersion, otherwise
// ErrVersionConflict is returned. The status is not touched; callers (the
// review service) change it separately within the same transaction.
func (s *Store) UpdateDraftContent(ctx context.Context, id uuid.UUID, expectedVersion int, c DraftContent, by string) (*domain.PlatformDraft, error) {
	w, err := warningsParam(c.Warnings)
	if err != nil {
		return nil, err
	}
	x, err := scanDraft(s.db.QueryRow(ctx, `
		UPDATE platform_draft d SET text = $3, hashtags = $4, link_url = $5, account_id = $6, media = $7, options = $8::jsonb, warnings = $9,
			version = version + 1, updated_at = now(), updated_by = $10
		WHERE d.id = $1 AND d.version = $2 RETURNING `+draftCols,
		id, expectedVersion, c.Text, strSlice(c.Hashtags), c.LinkURL, c.AccountID, jsonParam(c.Media), nullableJSONB(c.Options), w, by))
	if err == ErrNotFound {
		if e := s.conflictOrMissing(ctx, "platform_draft", id); e == ErrConflict {
			return nil, ErrVersionConflict
		} else {
			return nil, e
		}
	}
	return x, mapErr(err)
}

// UpdateDraftWarnings replaces the validation warnings without changing the
// version.
func (s *Store) UpdateDraftWarnings(ctx context.Context, id uuid.UUID, warnings []domain.Warning) error {
	w, err := warningsParam(warnings)
	if err != nil {
		return err
	}
	return execOne(ctx, s.db, `UPDATE platform_draft SET warnings = $2 WHERE id = $1`, id, w)
}

// UpdateDraftStatus atomically moves a draft from status from to status to.
// It returns ErrNotFound if the draft does not exist and ErrConflict if its
// current status differs from from (or its version differs from
// u.ExpectVersion). On success the updated draft is returned.
func (s *Store) UpdateDraftStatus(ctx context.Context, id uuid.UUID, from, to domain.DraftStatus, u DraftStatusUpdate) (*domain.PlatformDraft, error) {
	approved := "approved_version"
	switch {
	case u.SetApprovedVersion:
		approved = "version"
	case u.ClearApprovedVersion:
		approved = "NULL"
	}
	x, err := scanDraft(s.db.QueryRow(ctx, `
		UPDATE platform_draft d SET status = $3, approved_version = `+approved+`, updated_at = now(),
			updated_by = CASE WHEN $4 = '' THEN updated_by ELSE $4 END
		WHERE d.id = $1 AND d.status = $2 AND ($5::int IS NULL OR d.version = $5) RETURNING `+draftCols,
		id, string(from), string(to), u.By, u.ExpectVersion))
	if err == ErrNotFound {
		return nil, s.conflictOrMissing(ctx, "platform_draft", id)
	}
	return x, err
}

// LockDraftVariants row-locks all variants of the draft's post and platform
// (the draft included) in id order. Only useful inside WithTx; callers that
// change several variants take it before any other draft lock so concurrent
// transactions on sibling variants cannot deadlock.
func (s *Store) LockDraftVariants(ctx context.Context, id uuid.UUID) error {
	if !s.inTx {
		return errors.New("store: LockDraftVariants outside a transaction")
	}
	rows, err := s.db.Query(ctx, `
		SELECT d.id FROM platform_draft d JOIN platform_draft t ON d.post_id = t.post_id AND d.platform = t.platform
		WHERE t.id = $1 ORDER BY d.id FOR UPDATE OF d`, id)
	if err != nil {
		return err
	}
	rows.Close()
	return rows.Err()
}

// LockDraftsByAccount locks the drafts of an account in id order and
// returns them. Call it inside WithTx.
func (s *Store) LockDraftsByAccount(ctx context.Context, accountID uuid.UUID) ([]domain.PlatformDraft, error) {
	if !s.inTx {
		return nil, errors.New("store: LockDraftsByAccount outside a transaction")
	}
	rows, err := s.db.Query(ctx, `SELECT `+draftCols+` FROM platform_draft d WHERE d.account_id = $1
		ORDER BY d.id FOR UPDATE`, accountID)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanDraft)
}

// SelectDraftVariant marks the draft as selected and clears the flag on the
// other variants of the same post and platform.
func (s *Store) SelectDraftVariant(ctx context.Context, id uuid.UUID) error {
	tag, err := s.db.Exec(ctx, `
		UPDATE platform_draft d SET selected = (d.id = $1)
		FROM platform_draft t WHERE t.id = $1 AND d.post_id = t.post_id AND d.platform = t.platform`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// SetDraftJob records the LLM job (and adapter) that produced a draft.
func (s *Store) SetDraftJob(ctx context.Context, id uuid.UUID, jobID *uuid.UUID, adapter string) error {
	return execOne(ctx, s.db, `UPDATE platform_draft SET llm_job_id = $2, adapter = $3 WHERE id = $1`, id, jobID, adapter)
}

// DeleteDraft removes a draft.
func (s *Store) DeleteDraft(ctx context.Context, id uuid.UUID) error {
	return execOne(ctx, s.db, `DELETE FROM platform_draft WHERE id = $1`, id)
}

// --- review events ---------------------------------------------------------

// InsertReviewEvent appends a review event. created_at defaults to
// clock_timestamp(), not now(): several transitions of a draft can run in
// one transaction, and ListReviewEvents orders by created_at.
func (s *Store) InsertReviewEvent(ctx context.Context, e *domain.ReviewEvent) error {
	newID(&e.ID)
	return mapErr(s.db.QueryRow(ctx, `
		INSERT INTO review_event (id, draft_id, actor, action, from_status, to_status, comment, draft_version, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, COALESCE($9, clock_timestamp())) RETURNING created_at`,
		e.ID, e.DraftID, e.Actor, e.Action, string(e.FromStatus), string(e.ToStatus), e.Comment, e.DraftVersion,
		tsOrNil(e.CreatedAt)).Scan(&e.CreatedAt))
}

// ListReviewEvents returns the events of a draft, oldest first.
func (s *Store) ListReviewEvents(ctx context.Context, draftID uuid.UUID) ([]domain.ReviewEvent, error) {
	rows, err := s.db.Query(ctx, `SELECT id, draft_id, actor, action, from_status, to_status, comment, draft_version, created_at
		FROM review_event WHERE draft_id = $1 ORDER BY created_at, id`, draftID)
	if err != nil {
		return nil, err
	}
	return collect(rows, func(r pgx.Row) (*domain.ReviewEvent, error) {
		var e domain.ReviewEvent
		var from, to string
		if err := r.Scan(&e.ID, &e.DraftID, &e.Actor, &e.Action, &from, &to, &e.Comment, &e.DraftVersion, &e.CreatedAt); err != nil {
			return nil, err
		}
		e.FromStatus, e.ToStatus = domain.DraftStatus(from), domain.DraftStatus(to)
		return &e, nil
	})
}
