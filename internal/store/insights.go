package store

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

// ListPublishedPostMetrics returns PUBLISHED publications at or after since
// joined with their latest metric snapshot, draft text/hashtags, and primary
// selected/ready media asset. An empty platform returns all platforms.
//
// Primary media kind maps source = 'mux' to "mux", otherwise the asset kind,
// or "text-only" when no selected ready asset exists.
func (s *Store) ListPublishedPostMetrics(ctx context.Context, since time.Time, platform string, limit int) ([]domain.PostMetricRow, error) {
	rows, err := s.db.Query(ctx, `
		SELECT p.id, p.draft_id, p.platform, p.external_url, p.published_at,
			d.text, d.hashtags,
			COALESCE(CASE WHEN ma.source = 'mux' THEN 'mux' ELSE ma.kind END, 'text-only'),
			COALESCE(ma.provider, ''),
			COALESCE(ma.model, ''),
			COALESCE(m.impressions, 0)::bigint,
			COALESCE(m.reach, 0)::bigint,
			COALESCE(m.likes, 0)::bigint,
			COALESCE(m.shares, 0)::bigint,
			COALESCE(m.comments, 0)::bigint,
			COALESCE(m.clicks, 0)::bigint,
			m.fetched_at
		FROM publication p
		JOIN platform_draft d ON d.id = p.draft_id
		LEFT JOIN LATERAL (
			SELECT m.impressions, m.reach, m.likes, m.shares, m.comments, m.clicks, m.fetched_at
			FROM metric_snapshot m
			WHERE m.publication_id = p.id
			ORDER BY m.fetched_at DESC, m.id
			LIMIT 1
		) m ON true
		LEFT JOIN LATERAL (
			SELECT ma.kind, ma.source, ma.provider, ma.model
			FROM media_asset ma
			WHERE ma.draft_id = d.id AND ma.status = 'ready' AND ma.selected = true
			ORDER BY CASE WHEN ma.source = 'mux' THEN 0 ELSE 1 END, ma.sort_order ASC, ma.created_at ASC, ma.id ASC
			LIMIT 1
		) ma ON true
		WHERE p.status = 'PUBLISHED'
			AND p.published_at IS NOT NULL
			AND p.published_at >= $1
			AND ($2 = '' OR p.platform = $2)
		ORDER BY p.published_at DESC, p.id
		LIMIT $3`,
		since, platform, limitOr(limit, 500))
	if err != nil {
		return nil, err
	}
	return collect(rows, func(r pgx.Row) (*domain.PostMetricRow, error) {
		var x domain.PostMetricRow
		err := r.Scan(
			&x.PublicationID, &x.DraftID, &x.Platform, &x.ExternalURL, &x.PublishedAt,
			&x.Text, &x.Hashtags, &x.MediaKind, &x.Provider, &x.Model,
			&x.Impressions, &x.Reach, &x.Likes, &x.Shares, &x.Comments, &x.Clicks,
			&x.FetchedAt,
		)
		if err != nil {
			return nil, err
		}
		if x.Hashtags == nil {
			x.Hashtags = []string{}
		}
		return &x, nil
	})
}
