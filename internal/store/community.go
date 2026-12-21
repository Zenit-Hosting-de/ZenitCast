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

// Voucher claim sentinel errors.
var (
	ErrVoucherInactive  = errors.New("voucher inactive or outside validity window")
	ErrVoucherExhausted = errors.New("voucher exhausted")
	ErrVoucherUserLimit = errors.New("voucher per-user limit reached")
	ErrVoucherCooldown  = errors.New("voucher cooldown active")
)

// ClaimVoucherInput carries the parameters for atomically claiming a voucher.
type ClaimVoucherInput struct {
	Slug           string
	Platform       string
	ExternalUserID string
	Username       string
	Now            time.Time
}

const (
	voucherCols = `id, slug, title, description, code_mode, shared_code, code_pool, discount_label, redeem_url,
		max_claims, claimed_count, per_user_limit, cooldown_seconds, starts_at, ends_at, active,
		external_source, product_focus, key_points, utm_campaign, created_at, updated_at`
	voucherClaimCols = `id, voucher_id, voucher_slug, platform, external_user_id, username, code_issued, dm_sent, dm_fallback, created_at`
	faqCols          = `id, slug, topic, question, answer, keywords, action_label, action_url, priority, active, hit_count, created_at, updated_at`
	interactionCols  = `id, platform, kind, action, external_user_id, username, channel_id, ref_id, outcome, detail, latency_ms, created_at`
)

func marshalStringSliceJSON(v []string) (string, error) {
	if len(v) == 0 {
		return "[]", nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func unmarshalStringSliceJSON(raw []byte) ([]string, error) {
	if len(raw) == 0 {
		return []string{}, nil
	}
	var out []string
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	if out == nil {
		return []string{}, nil
	}
	return out, nil
}

func scanVoucher(row pgx.Row) (*domain.CommunityVoucher, error) {
	var v domain.CommunityVoucher
	var codePool, keyPoints []byte
	err := row.Scan(
		&v.ID, &v.Slug, &v.Title, &v.Description, &v.CodeMode, &v.SharedCode, &codePool,
		&v.DiscountLabel, &v.RedeemURL, &v.MaxClaims, &v.ClaimedCount, &v.PerUserLimit,
		&v.CooldownSeconds, &v.StartsAt, &v.EndsAt, &v.Active,
		&v.ExternalSource, &v.ProductFocus, &keyPoints, &v.UTMCampaign,
		&v.CreatedAt, &v.UpdatedAt,
	)
	if err != nil {
		return nil, mapErr(err)
	}
	pool, err := unmarshalStringSliceJSON(codePool)
	if err != nil {
		return nil, fmt.Errorf("store: decode voucher code_pool: %w", err)
	}
	v.CodePool = pool
	kp, err := unmarshalStringSliceJSON(keyPoints)
	if err != nil {
		return nil, fmt.Errorf("store: decode voucher key_points: %w", err)
	}
	v.KeyPoints = kp
	return &v, nil
}

func scanVoucherClaim(row pgx.Row) (*domain.CommunityVoucherClaim, error) {
	var c domain.CommunityVoucherClaim
	err := row.Scan(
		&c.ID, &c.VoucherID, &c.VoucherSlug, &c.Platform, &c.ExternalUserID,
		&c.Username, &c.CodeIssued, &c.DMSent, &c.DMFallback, &c.CreatedAt,
	)
	if err != nil {
		return nil, mapErr(err)
	}
	return &c, nil
}

func scanFAQ(row pgx.Row) (*domain.CommunityFAQ, error) {
	var f domain.CommunityFAQ
	var keywords []byte
	err := row.Scan(
		&f.ID, &f.Slug, &f.Topic, &f.Question, &f.Answer, &keywords,
		&f.ActionLabel, &f.ActionURL, &f.Priority, &f.Active, &f.HitCount,
		&f.CreatedAt, &f.UpdatedAt,
	)
	if err != nil {
		return nil, mapErr(err)
	}
	kws, err := unmarshalStringSliceJSON(keywords)
	if err != nil {
		return nil, fmt.Errorf("store: decode faq keywords: %w", err)
	}
	f.Keywords = kws
	return &f, nil
}

func scanInteractionLog(row pgx.Row) (*domain.CommunityInteractionLog, error) {
	var e domain.CommunityInteractionLog
	err := row.Scan(
		&e.ID, &e.Platform, &e.Kind, &e.Action, &e.ExternalUserID, &e.Username,
		&e.ChannelID, &e.RefID, &e.Outcome, &e.Detail, &e.LatencyMs, &e.CreatedAt,
	)
	if err != nil {
		return nil, mapErr(err)
	}
	return &e, nil
}

// --- vouchers --------------------------------------------------------------

// CreateVoucher inserts a new community voucher. Duplicate slugs return ErrConflict.
func (s *Store) CreateVoucher(ctx context.Context, v domain.CommunityVoucher) (domain.CommunityVoucher, error) {
	newID(&v.ID)
	if v.CodeMode == "" {
		v.CodeMode = domain.VoucherModeShared
	}
	poolJSON, err := marshalStringSliceJSON(v.CodePool)
	if err != nil {
		return domain.CommunityVoucher{}, fmt.Errorf("store: encode voucher code_pool: %w", err)
	}
	kpJSON, err := marshalStringSliceJSON(v.KeyPoints)
	if err != nil {
		return domain.CommunityVoucher{}, fmt.Errorf("store: encode voucher key_points: %w", err)
	}
	out, err := scanVoucher(s.db.QueryRow(ctx, `
		INSERT INTO community_voucher (
			id, slug, title, description, code_mode, shared_code, code_pool,
			discount_label, redeem_url, max_claims, claimed_count, per_user_limit,
			cooldown_seconds, starts_at, ends_at, active,
			external_source, product_focus, key_points, utm_campaign,
			created_at, updated_at
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7::jsonb,
			$8, $9, $10, $11, $12,
			$13, $14, $15, $16,
			$17, $18, $19::jsonb, $20,
			COALESCE($21, now()), COALESCE($22, $21, now())
		) RETURNING `+voucherCols,
		v.ID, v.Slug, v.Title, v.Description, v.CodeMode, v.SharedCode, poolJSON,
		v.DiscountLabel, v.RedeemURL, v.MaxClaims, v.ClaimedCount, v.PerUserLimit,
		v.CooldownSeconds, v.StartsAt, v.EndsAt, v.Active,
		v.ExternalSource, v.ProductFocus, kpJSON, v.UTMCampaign,
		tsOrNil(v.CreatedAt), tsOrNil(v.UpdatedAt),
	))
	if err != nil {
		return domain.CommunityVoucher{}, err
	}
	return *out, nil
}

// GetVoucher loads a community voucher by ID.
func (s *Store) GetVoucher(ctx context.Context, id uuid.UUID) (domain.CommunityVoucher, error) {
	out, err := scanVoucher(s.db.QueryRow(ctx, `SELECT `+voucherCols+` FROM community_voucher WHERE id = $1`, id))
	if err != nil {
		return domain.CommunityVoucher{}, err
	}
	return *out, nil
}

// GetVoucherBySlug loads a community voucher by slug.
func (s *Store) GetVoucherBySlug(ctx context.Context, slug string) (domain.CommunityVoucher, error) {
	out, err := scanVoucher(s.db.QueryRow(ctx, `SELECT `+voucherCols+` FROM community_voucher WHERE slug = $1`, slug))
	if err != nil {
		return domain.CommunityVoucher{}, err
	}
	return *out, nil
}

// ListVouchers returns community vouchers, optionally filtered to active ones.
func (s *Store) ListVouchers(ctx context.Context, activeOnly bool) ([]domain.CommunityVoucher, error) {
	rows, err := s.db.Query(ctx, `
		SELECT `+voucherCols+` FROM community_voucher
		WHERE (NOT $1 OR active)
		ORDER BY active DESC, created_at DESC, id DESC`, activeOnly)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanVoucher)
}

// UpdateVoucher updates the configuration fields of a voucher without
// modifying claimed_count. Duplicate slugs return ErrConflict.
func (s *Store) UpdateVoucher(ctx context.Context, v domain.CommunityVoucher) (domain.CommunityVoucher, error) {
	if v.CodeMode == "" {
		v.CodeMode = domain.VoucherModeShared
	}
	poolJSON, err := marshalStringSliceJSON(v.CodePool)
	if err != nil {
		return domain.CommunityVoucher{}, fmt.Errorf("store: encode voucher code_pool: %w", err)
	}
	kpJSON, err := marshalStringSliceJSON(v.KeyPoints)
	if err != nil {
		return domain.CommunityVoucher{}, fmt.Errorf("store: encode voucher key_points: %w", err)
	}
	out, err := scanVoucher(s.db.QueryRow(ctx, `
		UPDATE community_voucher SET
			slug = $2, title = $3, description = $4, code_mode = $5, shared_code = $6, code_pool = $7::jsonb,
			discount_label = $8, redeem_url = $9, max_claims = $10, per_user_limit = $11,
			cooldown_seconds = $12, starts_at = $13, ends_at = $14, active = $15,
			external_source = $16, product_focus = $17, key_points = $18::jsonb, utm_campaign = $19,
			updated_at = now()
		WHERE id = $1
		RETURNING `+voucherCols,
		v.ID, v.Slug, v.Title, v.Description, v.CodeMode, v.SharedCode, poolJSON,
		v.DiscountLabel, v.RedeemURL, v.MaxClaims, v.PerUserLimit,
		v.CooldownSeconds, v.StartsAt, v.EndsAt, v.Active,
		v.ExternalSource, v.ProductFocus, kpJSON, v.UTMCampaign,
	))
	if err != nil {
		return domain.CommunityVoucher{}, err
	}
	return *out, nil
}

// DeleteVoucher deletes a voucher and cascades its claim records.
func (s *Store) DeleteVoucher(ctx context.Context, id uuid.UUID) error {
	return execOne(ctx, s.db, `DELETE FROM community_voucher WHERE id = $1`, id)
}

// UpsertExternalVoucher inserts or updates a backend-managed campaign metadata
// record without storing any discount code locally. Existing claimed_count and
// created_at values are preserved.
func (s *Store) UpsertExternalVoucher(ctx context.Context, v domain.CommunityVoucher) (domain.CommunityVoucher, error) {
	newID(&v.ID)
	kpJSON, err := marshalStringSliceJSON(v.KeyPoints)
	if err != nil {
		return domain.CommunityVoucher{}, fmt.Errorf("store: encode voucher key_points: %w", err)
	}
	out, err := scanVoucher(s.db.QueryRow(ctx, `
		INSERT INTO community_voucher (
			id, slug, title, description, code_mode, shared_code, code_pool,
			discount_label, redeem_url, max_claims, claimed_count, per_user_limit,
			cooldown_seconds, starts_at, ends_at, active,
			external_source, product_focus, key_points, utm_campaign,
			created_at, updated_at
		) VALUES (
			$1, $2, $3, $4, 'external', '', '[]'::jsonb,
			$5, $6, 0, 0, 0,
			0, $7, $8, $9,
			'backend', $10, $11::jsonb, $12,
			now(), now()
		)
		ON CONFLICT (slug) DO UPDATE SET
			title = EXCLUDED.title,
			description = EXCLUDED.description,
			code_mode = 'external',
			shared_code = '',
			code_pool = '[]'::jsonb,
			discount_label = EXCLUDED.discount_label,
			redeem_url = EXCLUDED.redeem_url,
			starts_at = EXCLUDED.starts_at,
			ends_at = EXCLUDED.ends_at,
			active = EXCLUDED.active,
			external_source = 'backend',
			product_focus = EXCLUDED.product_focus,
			key_points = EXCLUDED.key_points,
			utm_campaign = EXCLUDED.utm_campaign,
			updated_at = now()
		RETURNING `+voucherCols,
		v.ID, v.Slug, v.Title, v.Description,
		v.DiscountLabel, v.RedeemURL,
		v.StartsAt, v.EndsAt, v.Active,
		v.ProductFocus, kpJSON, v.UTMCampaign,
	))
	if err != nil {
		return domain.CommunityVoucher{}, err
	}
	return *out, nil
}

// DeactivateMissingExternalVouchers deactivates backend-sourced vouchers whose
// slugs are not present in keepSlugs.
func (s *Store) DeactivateMissingExternalVouchers(ctx context.Context, keepSlugs []string) error {
	if len(keepSlugs) == 0 {
		_, err := s.db.Exec(ctx, `
			UPDATE community_voucher SET active = false, updated_at = now()
			WHERE external_source = 'backend' AND active = true`)
		return err
	}
	_, err := s.db.Exec(ctx, `
		UPDATE community_voucher SET active = false, updated_at = now()
		WHERE external_source = 'backend' AND active = true AND NOT (slug = ANY($1))`, keepSlugs)
	return err
}

// RecordExternalVoucherClaim logs a backend-issued claim without storing the
// plaintext code and increments the voucher's claimed_count.
func (s *Store) RecordExternalVoucherClaim(ctx context.Context, voucherID uuid.UUID, slug, platform, externalUserID, username string, dmSent, dmFallback bool) (domain.CommunityVoucherClaim, error) {
	var claim domain.CommunityVoucherClaim
	err := s.WithTx(ctx, func(q *Store) error {
		id := uuid.New()
		scanned, err := scanVoucherClaim(q.db.QueryRow(ctx, `
			INSERT INTO community_voucher_claim (
				id, voucher_id, voucher_slug, platform, external_user_id, username,
				code_issued, dm_sent, dm_fallback, created_at
			) VALUES ($1, $2, $3, $4, $5, $6, '[EXTERNAL]', $7, $8, now())
			RETURNING `+voucherClaimCols,
			id, voucherID, slug, platform, externalUserID, username, dmSent, dmFallback,
		))
		if err != nil {
			return err
		}
		claim = *scanned
		_, err = q.db.Exec(ctx, `
			UPDATE community_voucher SET claimed_count = claimed_count + 1, updated_at = now()
			WHERE id = $1`, voucherID)
		return err
	})
	if err != nil {
		return domain.CommunityVoucherClaim{}, err
	}
	return claim, nil
}

// ClaimVoucher atomically locks the voucher row, validates activity window,
// per-user limits, cooldown, and capacity, allocates a code, updates the
// voucher, and inserts a claim row.
func (s *Store) ClaimVoucher(ctx context.Context, in ClaimVoucherInput) (domain.CommunityVoucher, domain.CommunityVoucherClaim, error) {
	now := in.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}

	var updatedVoucher domain.CommunityVoucher
	var createdClaim domain.CommunityVoucherClaim

	err := s.WithTx(ctx, func(q *Store) error {
		v, err := scanVoucher(q.db.QueryRow(ctx, `SELECT `+voucherCols+` FROM community_voucher WHERE slug = $1 FOR UPDATE`, in.Slug))
		if err != nil {
			return err
		}

		if !v.Active ||
			(v.StartsAt != nil && now.Before(*v.StartsAt)) ||
			(v.EndsAt != nil && !now.Before(*v.EndsAt)) {
			return ErrVoucherInactive
		}

		if v.PerUserLimit > 0 {
			var count int
			if err := q.db.QueryRow(ctx, `
				SELECT COUNT(*) FROM community_voucher_claim
				WHERE voucher_id = $1 AND external_user_id = $2`,
				v.ID, in.ExternalUserID,
			).Scan(&count); err != nil {
				return err
			}
			if count >= v.PerUserLimit {
				return ErrVoucherUserLimit
			}
		}

		if v.CooldownSeconds > 0 {
			var lastClaimAt time.Time
			err := q.db.QueryRow(ctx, `
				SELECT created_at FROM community_voucher_claim
				WHERE voucher_id = $1 AND external_user_id = $2
				ORDER BY created_at DESC LIMIT 1`,
				v.ID, in.ExternalUserID,
			).Scan(&lastClaimAt)
			if err == nil {
				if now.Before(lastClaimAt.Add(time.Duration(v.CooldownSeconds) * time.Second)) {
					return ErrVoucherCooldown
				}
			} else if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
		}

		var codeIssued string
		var upd *domain.CommunityVoucher
		switch v.CodeMode {
		case domain.VoucherModeUniquePool:
			if len(v.CodePool) == 0 {
				return ErrVoucherExhausted
			}
			codeIssued = v.CodePool[0]
			if strings.TrimSpace(codeIssued) == "" {
				return ErrVoucherExhausted
			}
			nextPool := v.CodePool[1:]
			poolJSON, err := marshalStringSliceJSON(nextPool)
			if err != nil {
				return fmt.Errorf("store: encode voucher code_pool: %w", err)
			}
			upd, err = scanVoucher(q.db.QueryRow(ctx, `
				UPDATE community_voucher
				SET code_pool = $2::jsonb, claimed_count = claimed_count + 1, updated_at = $3
				WHERE id = $1
				RETURNING `+voucherCols,
				v.ID, poolJSON, now,
			))
			if err != nil {
				return err
			}

		case domain.VoucherModeShared:
			if v.MaxClaims > 0 && v.ClaimedCount >= v.MaxClaims {
				return ErrVoucherExhausted
			}
			if strings.TrimSpace(v.SharedCode) == "" {
				return ErrVoucherExhausted
			}
			codeIssued = v.SharedCode
			upd, err = scanVoucher(q.db.QueryRow(ctx, `
				UPDATE community_voucher
				SET claimed_count = claimed_count + 1, updated_at = $2
				WHERE id = $1
				RETURNING `+voucherCols,
				v.ID, now,
			))
			if err != nil {
				return err
			}

		default:
			return fmt.Errorf("store: unsupported voucher code mode %q", v.CodeMode)
		}

		claimID := uuid.New()
		cl, err := scanVoucherClaim(q.db.QueryRow(ctx, `
			INSERT INTO community_voucher_claim (
				id, voucher_id, voucher_slug, platform, external_user_id, username, code_issued, dm_sent, dm_fallback, created_at
			) VALUES ($1, $2, $3, $4, $5, $6, $7, false, false, $8)
			RETURNING `+voucherClaimCols,
			claimID, upd.ID, upd.Slug, in.Platform, in.ExternalUserID, in.Username, codeIssued, now,
		))
		if err != nil {
			return err
		}

		updatedVoucher = *upd
		createdClaim = *cl
		return nil
	})
	if err != nil {
		return domain.CommunityVoucher{}, domain.CommunityVoucherClaim{}, err
	}
	return updatedVoucher, createdClaim, nil
}

// UpdateVoucherClaimDM records DM delivery outcome flags on a claim.
func (s *Store) UpdateVoucherClaimDM(ctx context.Context, claimID uuid.UUID, dmSent, dmFallback bool) error {
	return execOne(ctx, s.db, `
		UPDATE community_voucher_claim SET dm_sent = $2, dm_fallback = $3 WHERE id = $1`,
		claimID, dmSent, dmFallback)
}

// ListVoucherClaims returns voucher claims, newest first. When voucherID is
// uuid.Nil, recent claims across all vouchers are returned.
func (s *Store) ListVoucherClaims(ctx context.Context, voucherID uuid.UUID, limit int) ([]domain.CommunityVoucherClaim, error) {
	var (
		rows pgx.Rows
		err  error
	)
	lim := limitOr(limit, 100)
	if voucherID == uuid.Nil {
		rows, err = s.db.Query(ctx, `
			SELECT `+voucherClaimCols+` FROM community_voucher_claim
			ORDER BY created_at DESC, id DESC LIMIT $1`, lim)
	} else {
		rows, err = s.db.Query(ctx, `
			SELECT `+voucherClaimCols+` FROM community_voucher_claim
			WHERE voucher_id = $1
			ORDER BY created_at DESC, id DESC LIMIT $2`, voucherID, lim)
	}
	if err != nil {
		return nil, err
	}
	return collect(rows, scanVoucherClaim)
}

// --- FAQs ------------------------------------------------------------------

// CreateFAQ inserts a new community FAQ entry. Duplicate slugs return ErrConflict.
func (s *Store) CreateFAQ(ctx context.Context, f domain.CommunityFAQ) (domain.CommunityFAQ, error) {
	newID(&f.ID)
	if f.Topic == "" {
		f.Topic = "general"
	}
	kwJSON, err := marshalStringSliceJSON(f.Keywords)
	if err != nil {
		return domain.CommunityFAQ{}, fmt.Errorf("store: encode faq keywords: %w", err)
	}
	out, err := scanFAQ(s.db.QueryRow(ctx, `
		INSERT INTO community_faq (
			id, slug, topic, question, answer, keywords, action_label, action_url,
			priority, active, hit_count, created_at, updated_at
		) VALUES (
			$1, $2, $3, $4, $5, $6::jsonb, $7, $8,
			$9, $10, $11, COALESCE($12, now()), COALESCE($13, $12, now())
		) RETURNING `+faqCols,
		f.ID, f.Slug, f.Topic, f.Question, f.Answer, kwJSON, f.ActionLabel, f.ActionURL,
		f.Priority, f.Active, f.HitCount, tsOrNil(f.CreatedAt), tsOrNil(f.UpdatedAt),
	))
	if err != nil {
		return domain.CommunityFAQ{}, err
	}
	return *out, nil
}

// GetFAQ loads a community FAQ entry by ID.
func (s *Store) GetFAQ(ctx context.Context, id uuid.UUID) (domain.CommunityFAQ, error) {
	out, err := scanFAQ(s.db.QueryRow(ctx, `SELECT `+faqCols+` FROM community_faq WHERE id = $1`, id))
	if err != nil {
		return domain.CommunityFAQ{}, err
	}
	return *out, nil
}

// GetFAQBySlug loads a community FAQ entry by slug.
func (s *Store) GetFAQBySlug(ctx context.Context, slug string) (domain.CommunityFAQ, error) {
	out, err := scanFAQ(s.db.QueryRow(ctx, `SELECT `+faqCols+` FROM community_faq WHERE slug = $1`, slug))
	if err != nil {
		return domain.CommunityFAQ{}, err
	}
	return *out, nil
}

// ListFAQs returns FAQ entries ordered by priority descending, topic, and slug.
func (s *Store) ListFAQs(ctx context.Context, activeOnly bool) ([]domain.CommunityFAQ, error) {
	rows, err := s.db.Query(ctx, `
		SELECT `+faqCols+` FROM community_faq
		WHERE (NOT $1 OR active)
		ORDER BY priority DESC, topic ASC, slug ASC`, activeOnly)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanFAQ)
}

// UpdateFAQ updates the editable fields of an FAQ without overwriting hit_count.
// Duplicate slugs return ErrConflict.
func (s *Store) UpdateFAQ(ctx context.Context, f domain.CommunityFAQ) (domain.CommunityFAQ, error) {
	if f.Topic == "" {
		f.Topic = "general"
	}
	kwJSON, err := marshalStringSliceJSON(f.Keywords)
	if err != nil {
		return domain.CommunityFAQ{}, fmt.Errorf("store: encode faq keywords: %w", err)
	}
	out, err := scanFAQ(s.db.QueryRow(ctx, `
		UPDATE community_faq SET
			slug = $2, topic = $3, question = $4, answer = $5, keywords = $6::jsonb,
			action_label = $7, action_url = $8, priority = $9, active = $10, updated_at = now()
		WHERE id = $1
		RETURNING `+faqCols,
		f.ID, f.Slug, f.Topic, f.Question, f.Answer, kwJSON,
		f.ActionLabel, f.ActionURL, f.Priority, f.Active,
	))
	if err != nil {
		return domain.CommunityFAQ{}, err
	}
	return *out, nil
}

// DeleteFAQ removes an FAQ entry by ID.
func (s *Store) DeleteFAQ(ctx context.Context, id uuid.UUID) error {
	return execOne(ctx, s.db, `DELETE FROM community_faq WHERE id = $1`, id)
}

// IncrementFAQHit atomically increments the hit counter of an FAQ entry.
func (s *Store) IncrementFAQHit(ctx context.Context, id uuid.UUID) error {
	return execOne(ctx, s.db, `UPDATE community_faq SET hit_count = hit_count + 1 WHERE id = $1`, id)
}

// --- interaction logs & overview -------------------------------------------

// CreateInteractionLog inserts a community interaction log entry.
func (s *Store) CreateInteractionLog(ctx context.Context, entry domain.CommunityInteractionLog) (domain.CommunityInteractionLog, error) {
	newID(&entry.ID)
	out, err := scanInteractionLog(s.db.QueryRow(ctx, `
		INSERT INTO community_interaction_log (
			id, platform, kind, action, external_user_id, username, channel_id, ref_id, outcome, detail, latency_ms, created_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, COALESCE($12, now()))
		RETURNING `+interactionCols,
		entry.ID, entry.Platform, entry.Kind, entry.Action, entry.ExternalUserID, entry.Username,
		entry.ChannelID, entry.RefID, entry.Outcome, entry.Detail, entry.LatencyMs, tsOrNil(entry.CreatedAt),
	))
	if err != nil {
		return domain.CommunityInteractionLog{}, err
	}
	return *out, nil
}

// ListInteractionLogs returns community interaction logs filtered by optional
// platform and kind, newest first.
func (s *Store) ListInteractionLogs(ctx context.Context, platform, kind string, limit int) ([]domain.CommunityInteractionLog, error) {
	rows, err := s.db.Query(ctx, `
		SELECT `+interactionCols+` FROM community_interaction_log
		WHERE ($1 = '' OR platform = $1) AND ($2 = '' OR kind = $2)
		ORDER BY created_at DESC, id DESC LIMIT $3`,
		platform, kind, limitOr(limit, 100))
	if err != nil {
		return nil, err
	}
	return collect(rows, scanInteractionLog)
}

// CommunityStats aggregates metrics and recent activity for the community hub.
func (s *Store) CommunityStats(ctx context.Context, now time.Time) (domain.CommunityOverview, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	since := now.Add(-24 * time.Hour)

	var ov domain.CommunityOverview
	var dmSentCount, dmAttemptedCount int
	err := s.db.QueryRow(ctx, `
		SELECT
			(SELECT COUNT(*) FROM community_voucher),
			(SELECT COUNT(*) FROM community_voucher
				WHERE active AND (starts_at IS NULL OR starts_at <= $1) AND (ends_at IS NULL OR ends_at > $1)),
			(SELECT COUNT(*) FROM community_voucher_claim),
			(SELECT COUNT(*) FROM community_voucher_claim WHERE created_at >= $2),
			(SELECT COUNT(*) FROM community_faq WHERE active),
			(SELECT COUNT(*) FROM community_interaction_log WHERE created_at >= $2),
			(SELECT COUNT(*) FILTER (WHERE dm_sent) FROM community_voucher_claim),
			(SELECT COUNT(*) FILTER (WHERE dm_sent OR dm_fallback) FROM community_voucher_claim)
	`, now, since).Scan(
		&ov.VouchersTotal,
		&ov.VouchersActive,
		&ov.TotalClaims,
		&ov.Claims24h,
		&ov.FAQsActive,
		&ov.Interactions24h,
		&dmSentCount,
		&dmAttemptedCount,
	)
	if err != nil {
		return domain.CommunityOverview{}, err
	}
	if dmAttemptedCount > 0 {
		ov.DMSuccessRate = float64(dmSentCount) / float64(dmAttemptedCount)
	}

	recent, err := s.ListInteractionLogs(ctx, "", "", 10)
	if err != nil {
		return domain.CommunityOverview{}, err
	}
	ov.RecentActivity = recent
	return ov, nil
}
