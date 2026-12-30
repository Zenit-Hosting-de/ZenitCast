package store

import (
	"context"
	"math"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

const postMetricsSelectPrefix = `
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
			COALESCE(
				CASE
					WHEN m.raw->>'saved' ~ '^[0-9]+$' THEN LEAST((m.raw->>'saved')::numeric, 9223372036854775807)::bigint
					WHEN m.raw->>'saves' ~ '^[0-9]+$' THEN LEAST((m.raw->>'saves')::numeric, 9223372036854775807)::bigint
					ELSE 0
				END,
				0
			)::bigint,
			m.fetched_at,
			COALESCE(i.title, ''),
			COALESCE(i.notes, ''),
			COALESCE(ar.summary, '')
		FROM publication p
		JOIN platform_draft d ON d.id = p.draft_id
		LEFT JOIN post po ON po.id = d.post_id
		LEFT JOIN idea i ON i.id = po.idea_id
		LEFT JOIN LATERAL (
			SELECT m.impressions, m.reach, m.likes, m.shares, m.comments, m.clicks, m.raw, m.fetched_at
			FROM metric_snapshot m
			WHERE m.publication_id = p.id
			ORDER BY m.fetched_at DESC, m.id
			LIMIT 1
		) m ON true
		LEFT JOIN LATERAL (
			SELECT ma.kind, ma.source,
				CASE WHEN ma.source = 'mux' THEN COALESCE(NULLIF(ma.provider, ''), src.provider, '') ELSE COALESCE(ma.provider, '') END AS provider,
				CASE WHEN ma.source = 'mux' THEN COALESCE(NULLIF(ma.model, ''), src.model, '') ELSE COALESCE(ma.model, '') END AS model
			FROM media_asset ma
			LEFT JOIN media_asset src ON ma.source = 'mux' AND src.id = ma.source_asset_id
			WHERE ma.draft_id = d.id AND ma.status = 'ready' AND ma.selected = true
			ORDER BY CASE WHEN ma.source = 'mux' THEN 0 ELSE 1 END, ma.sort_order ASC, ma.created_at ASC, ma.id ASC
			LIMIT 1
		) ma ON true
		LEFT JOIN LATERAL (
			SELECT ar.summary
			FROM autopilot_run ar
			WHERE ar.post_id = d.post_id AND ar.status = 'completed'
			ORDER BY ar.started_at DESC, ar.id DESC
			LIMIT 1
		) ar ON true`

func scanPostMetricRow(r pgx.Row) (*domain.PostMetricRow, error) {
	var x domain.PostMetricRow
	err := r.Scan(
		&x.PublicationID, &x.DraftID, &x.Platform, &x.ExternalURL, &x.PublishedAt,
		&x.Text, &x.Hashtags, &x.MediaKind, &x.Provider, &x.Model,
		&x.Impressions, &x.Reach, &x.Likes, &x.Shares, &x.Comments, &x.Clicks, &x.Saves,
		&x.FetchedAt, &x.IdeaTitle, &x.IdeaNotes, &x.AutopilotSummary,
	)
	if err != nil {
		return nil, err
	}
	if x.Hashtags == nil {
		x.Hashtags = []string{}
	}
	return &x, nil
}

// ListPublishedPostMetrics returns PUBLISHED publications at or after since
// joined with their latest metric snapshot, draft text/hashtags, idea context,
// latest completed autopilot summary, and primary selected/ready media asset.
// An empty platform returns all platforms.
//
// Primary media kind maps source = 'mux' to "mux", otherwise the asset kind,
// or "text-only" when no selected ready asset exists.
func (s *Store) ListPublishedPostMetrics(ctx context.Context, since time.Time, platform string, limit int) ([]domain.PostMetricRow, error) {
	rows, err := s.db.Query(ctx, postMetricsSelectPrefix+`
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
	return collect(rows, scanPostMetricRow)
}

// ListPublishedPostMetricsRange returns PUBLISHED publications in the half-open
// time interval [from, to) for period-over-period comparisons. An empty platform
// returns all platforms.
func (s *Store) ListPublishedPostMetricsRange(ctx context.Context, from, to time.Time, platform string, limit int) ([]domain.PostMetricRow, error) {
	rows, err := s.db.Query(ctx, postMetricsSelectPrefix+`
		WHERE p.status = 'PUBLISHED'
			AND p.published_at IS NOT NULL
			AND p.published_at >= $1
			AND p.published_at < $2
			AND ($3 = '' OR p.platform = $3)
		ORDER BY p.published_at DESC, p.id
		LIMIT $4`,
		from, to, platform, limitOr(limit, 500))
	if err != nil {
		return nil, err
	}
	return collect(rows, scanPostMetricRow)
}

// GetPipelineHealthStats aggregates operational health metrics across
// publications, media assets, and LLM calls created at or after since.
// An empty platform aggregates publications and media across all platforms.
func (s *Store) GetPipelineHealthStats(ctx context.Context, since time.Time, platform string) (domain.PipelineHealthStats, error) {
	out := domain.PipelineHealthStats{
		MediaCostHints: []domain.MediaCostSummary{},
	}

	if err := s.db.QueryRow(ctx, `
		SELECT
			count(*)::int,
			count(*) FILTER (WHERE status = 'PUBLISHED')::int,
			count(*) FILTER (WHERE status = 'FAILED')::int,
			count(*) FILTER (WHERE status = 'PENDING')::int
		FROM publication
		WHERE created_at >= $1
			AND ($2 = '' OR platform = $2)`,
		since, platform).Scan(
		&out.TotalPublications,
		&out.PublishedCount,
		&out.FailedCount,
		&out.PendingCount,
	); err != nil {
		return domain.PipelineHealthStats{}, err
	}
	if out.TotalPublications > 0 {
		out.SuccessRate = roundStoreRate(float64(out.PublishedCount) / float64(out.TotalPublications))
		out.ErrorRate = roundStoreRate(float64(out.FailedCount) / float64(out.TotalPublications))
	}

	var avgMediaMs float64
	if err := s.db.QueryRow(ctx, `
		SELECT
			count(*) FILTER (WHERE ma.status = 'ready')::int,
			count(*) FILTER (WHERE ma.status = 'failed')::int,
			COALESCE(AVG(EXTRACT(EPOCH FROM (ma.updated_at - ma.created_at)) * 1000.0) FILTER (
				WHERE ma.status = 'ready'
					AND ma.source <> 'upload'
					AND ma.updated_at > ma.created_at
					AND ma.updated_at - ma.created_at <= interval '30 minutes'
			), 0)::float8
		FROM media_asset ma
		JOIN platform_draft d ON d.id = ma.draft_id
		WHERE ma.created_at >= $1
			AND ($2 = '' OR d.platform = $2)`,
		since, platform).Scan(
		&out.MediaReadyCount,
		&out.MediaFailedCount,
		&avgMediaMs,
	); err != nil {
		return domain.PipelineHealthStats{}, err
	}
	out.AvgMediaDurationMs = roundStore2(avgMediaMs)

	costRows, err := s.db.Query(ctx, `
		SELECT ma.provider, ma.cost_hint, count(*)::int
		FROM media_asset ma
		JOIN platform_draft d ON d.id = ma.draft_id
		WHERE ma.created_at >= $1
			AND ($2 = '' OR d.platform = $2)
			AND ma.cost_hint <> ''
		GROUP BY ma.provider, ma.cost_hint
		ORDER BY count(*) DESC, ma.provider ASC, ma.cost_hint ASC`,
		since, platform)
	if err != nil {
		return domain.PipelineHealthStats{}, err
	}
	costs, err := collect(costRows, func(r pgx.Row) (*domain.MediaCostSummary, error) {
		var x domain.MediaCostSummary
		if err := r.Scan(&x.Provider, &x.CostHint, &x.Count); err != nil {
			return nil, err
		}
		return &x, nil
	})
	if err != nil {
		return domain.PipelineHealthStats{}, err
	}
	if costs != nil {
		out.MediaCostHints = costs
	}

	var llmSuccessCount int
	var llmAvgMs float64
	if err := s.db.QueryRow(ctx, `
		SELECT
			count(*)::int,
			count(*) FILTER (WHERE status = 'SUCCESS')::int,
			COALESCE(AVG(duration_ms), 0)::float8,
			COALESCE(SUM(length(prompt)), 0)::bigint,
			COALESCE(SUM(length(response_raw)), 0)::bigint
		FROM llm_call
		WHERE created_at >= $1`,
		since).Scan(
		&out.LLMTotalCalls,
		&llmSuccessCount,
		&llmAvgMs,
		&out.LLMTotalCharsIn,
		&out.LLMTotalCharsOut,
	); err != nil {
		return domain.PipelineHealthStats{}, err
	}
	if out.LLMTotalCalls > 0 {
		out.LLMSuccessRate = roundStoreRate(float64(llmSuccessCount) / float64(out.LLMTotalCalls))
	}
	out.LLMAvgDurationMs = roundStore2(llmAvgMs)

	return out, nil
}

func roundStore2(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	r := math.Round(v*100) / 100
	if r == 0 {
		return 0
	}
	return r
}

func roundStoreRate(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	r := math.Round(v*10000) / 10000
	if r == 0 {
		return 0
	}
	return r
}
