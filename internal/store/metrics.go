package store

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

// --- metric_snapshot -------------------------------------------------------

const metricCols = `id, publication_id, fetched_at, impressions, reach, likes, shares, comments, clicks, raw`

func scanMetric(row pgx.Row) (*domain.MetricSnapshot, error) {
	var x domain.MetricSnapshot
	if err := row.Scan(&x.ID, &x.PublicationID, &x.FetchedAt, &x.Impressions, &x.Reach, &x.Likes, &x.Shares,
		&x.Comments, &x.Clicks, &x.Raw); err != nil {
		return nil, notFound(err)
	}
	return &x, nil
}

// InsertMetricSnapshot stores a metric snapshot. ID and FetchedAt are filled
// when zero.
func (s *Store) InsertMetricSnapshot(ctx context.Context, x *domain.MetricSnapshot) error {
	newID(&x.ID)
	return mapErr(s.db.QueryRow(ctx, `
		INSERT INTO metric_snapshot (id, publication_id, fetched_at, impressions, reach, likes, shares, comments, clicks, raw)
		VALUES ($1, $2, COALESCE($3, now()), $4, $5, $6, $7, $8, $9, $10) RETURNING fetched_at`,
		x.ID, x.PublicationID, tsOrNil(x.FetchedAt), x.Impressions, x.Reach, x.Likes, x.Shares, x.Comments, x.Clicks,
		jsonParam(x.Raw)).Scan(&x.FetchedAt))
}

// ListMetricSnapshots returns the snapshots of a publication, newest first.
func (s *Store) ListMetricSnapshots(ctx context.Context, publicationID uuid.UUID) ([]domain.MetricSnapshot, error) {
	rows, err := s.db.Query(ctx, `SELECT `+metricCols+` FROM metric_snapshot WHERE publication_id = $1
		ORDER BY fetched_at DESC, id`, publicationID)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanMetric)
}

// LatestMetricSnapshot returns the newest snapshot of a publication or
// ErrNotFound.
func (s *Store) LatestMetricSnapshot(ctx context.Context, publicationID uuid.UUID) (*domain.MetricSnapshot, error) {
	return scanMetric(s.db.QueryRow(ctx, `SELECT `+metricCols+` FROM metric_snapshot WHERE publication_id = $1
		ORDER BY fetched_at DESC, id LIMIT 1`, publicationID))
}

// MetricsQuery selects the publications ListPublicationsForMetrics returns.
type MetricsQuery struct {
	// Now is the reference time for due checkpoints (required).
	Now time.Time
	// Since bounds published_at from below; older publications are ignored.
	Since time.Time
	// Checkpoints are the offsets after published_at at which a snapshot is
	// due (see analytics.DueCheckpoint). Empty means no publication is due.
	Checkpoints []time.Duration
	// Platforms limits the result to these platforms; nil means all.
	Platforms []string
	// ExcludePublications and ExcludeAccounts are skipped, e.g. because
	// they are backing off after failed fetches.
	ExcludePublications []uuid.UUID
	ExcludeAccounts     []uuid.UUID
	Limit               int // default 100
}

// ListPublicationsForMetrics returns PUBLISHED publications with an external
// post id, published at or after q.Since, for which a metric snapshot is
// due: the latest checkpoint at or before q.Now has passed and no snapshot
// was fetched at or after it (missed checkpoints collapse into one). This
// mirrors analytics.DueCheckpoint, so publications that are not due do not
// take batch slots. Oldest fetch first (publications without snapshots
// first), so the metrics job refreshes them round-robin.
func (s *Store) ListPublicationsForMetrics(ctx context.Context, q MetricsQuery) ([]domain.Publication, error) {
	cps := make([]int64, len(q.Checkpoints))
	for i, c := range q.Checkpoints {
		cps[i] = c.Microseconds()
	}
	rows, err := s.db.Query(ctx, `SELECT `+prefixed("p", publicationCols)+` FROM publication p
		LEFT JOIN LATERAL (SELECT max(fetched_at) AS last FROM metric_snapshot m WHERE m.publication_id = p.id) m ON true
		CROSS JOIN LATERAL (SELECT max(p.published_at + make_interval(secs => c / 1000000.0)) AS due
			FROM unnest($3::bigint[]) AS c
			WHERE p.published_at + make_interval(secs => c / 1000000.0) <= $2) cp
		WHERE p.status = 'PUBLISHED' AND p.external_post_id <> '' AND p.published_at >= $1
			AND cp.due IS NOT NULL AND (m.last IS NULL OR m.last < cp.due)
			AND ($4::text[] IS NULL OR p.platform = ANY($4::text[]))
			AND NOT p.id = ANY(COALESCE($5::uuid[], '{}'))
			AND NOT p.account_id = ANY(COALESCE($6::uuid[], '{}'))
		ORDER BY m.last NULLS FIRST, p.published_at, p.id LIMIT $7`,
		q.Since, q.Now, cps, q.Platforms, q.ExcludePublications, q.ExcludeAccounts, limitOr(q.Limit, 100))
	if err != nil {
		return nil, err
	}
	return collect(rows, scanPublication)
}

// --- analytics_snapshot ----------------------------------------------------

// AnalyticsSnapshot is one row of analytics_snapshot (clicks/sessions per
// campaign and utm_source from an external analytics system).
type AnalyticsSnapshot struct {
	ID          uuid.UUID       `json:"id"`
	CampaignID  uuid.UUID       `json:"campaignId"`
	UTMSource   string          `json:"utmSource"`
	PeriodStart time.Time       `json:"periodStart"`
	PeriodEnd   time.Time       `json:"periodEnd"`
	Clicks      *int64          `json:"clicks,omitempty"`
	Sessions    *int64          `json:"sessions,omitempty"`
	Conversions *int64          `json:"conversions,omitempty"`
	Raw         json.RawMessage `json:"raw,omitempty"`
}

// InsertAnalyticsSnapshot stores an analytics snapshot; ID is filled when
// zero. A row for the same campaign, utm_source and period start is kept:
// then nothing is stored and inserted is false.
func (s *Store) InsertAnalyticsSnapshot(ctx context.Context, x *AnalyticsSnapshot) (inserted bool, err error) {
	newID(&x.ID)
	tag, err := s.db.Exec(ctx, `
		INSERT INTO analytics_snapshot (id, campaign_id, utm_source, period_start, period_end, clicks, sessions, conversions, raw)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		ON CONFLICT (campaign_id, utm_source, period_start) DO NOTHING`,
		x.ID, x.CampaignID, x.UTMSource, x.PeriodStart, x.PeriodEnd, x.Clicks, x.Sessions, x.Conversions, jsonParam(x.Raw))
	if err != nil {
		return false, mapErr(err)
	}
	return tag.RowsAffected() == 1, nil
}

// InsertAnalyticsSnapshots stores the snapshots in one transaction, so
// either all of them or none are stored, and returns the number of new
// rows. Rows that already exist are kept as in InsertAnalyticsSnapshot.
func (s *Store) InsertAnalyticsSnapshots(ctx context.Context, xs []AnalyticsSnapshot) (inserted int, err error) {
	err = s.tx(ctx, func(q *Store) error {
		inserted = 0
		for i := range xs {
			ok, err := q.InsertAnalyticsSnapshot(ctx, &xs[i])
			if err != nil {
				return err
			}
			if ok {
				inserted++
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return inserted, nil
}

// HasAnalyticsPeriod reports whether the campaign has any analytics row for
// the period starting at periodStart.
func (s *Store) HasAnalyticsPeriod(ctx context.Context, campaignID uuid.UUID, periodStart time.Time) (bool, error) {
	var ok bool
	err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM analytics_snapshot
		WHERE campaign_id = $1 AND period_start = $2)`, campaignID, periodStart).Scan(&ok)
	return ok, err
}

// ListAnalyticsSnapshots returns the snapshots of a campaign ordered by
// period start.
func (s *Store) ListAnalyticsSnapshots(ctx context.Context, campaignID uuid.UUID) ([]AnalyticsSnapshot, error) {
	rows, err := s.db.Query(ctx, `SELECT id, campaign_id, utm_source, period_start, period_end, clicks, sessions,
		conversions, raw FROM analytics_snapshot WHERE campaign_id = $1 ORDER BY period_start, utm_source`, campaignID)
	if err != nil {
		return nil, err
	}
	return collect(rows, func(r pgx.Row) (*AnalyticsSnapshot, error) {
		var x AnalyticsSnapshot
		err := r.Scan(&x.ID, &x.CampaignID, &x.UTMSource, &x.PeriodStart, &x.PeriodEnd, &x.Clicks, &x.Sessions,
			&x.Conversions, &x.Raw)
		return &x, err
	})
}

// --- campaign report -------------------------------------------------------

// PlatformReport is one row of CampaignReport.ByPlatform. Metric sums use
// the latest snapshot of every publication (missing values count as 0).
type PlatformReport struct {
	Platform    string `json:"platform"`
	Posts       int64  `json:"posts"` // published publications
	Likes       int64  `json:"likes"`
	Shares      int64  `json:"shares"`
	Comments    int64  `json:"comments"`
	Impressions int64  `json:"impressions"`
	Clicks      int64  `json:"clicks"`
	// ImpressionMetrics lists the kinds of impression numbers summed in
	// Impressions when the connector records them (raw.impressions_metric,
	// Meta: "views" or "impressions"). Two entries mean the sum mixes
	// metrics that are not comparable.
	ImpressionMetrics []string `json:"impressionMetrics"`
}

// ReportPost is one published publication of a campaign with its latest
// metrics (nil when none were fetched yet).
type ReportPost struct {
	Publication domain.Publication     `json:"publication"`
	DraftText   string                 `json:"draftText"`
	IdeaTitle   string                 `json:"ideaTitle"`
	Metrics     *domain.MetricSnapshot `json:"metrics,omitempty"`
}

// impressionMetricExpr is the kind of impression number of the snapshot m
// of publication p: raw.impressions_metric, or for Meta snapshots stored
// before that marker existed, derived from the insight names in raw.
const impressionMetricExpr = `CASE
		WHEN m.raw ? 'impressions_metric' THEN m.raw->>'impressions_metric'
		WHEN p.platform = 'meta' AND (m.raw ? 'post_media_view' OR m.raw ? 'views') THEN 'views'
		WHEN p.platform = 'meta' AND (m.raw ? 'post_impressions' OR m.raw ? 'impressions') THEN 'impressions'
	END`

// CampaignReport is the result of GET /api/campaigns/{id}/report.
// ByPlatform covers all published posts; Posts is one page of them
// (Offset, Limit) out of TotalPosts, newest first.
type CampaignReport struct {
	Campaign   domain.Campaign  `json:"campaign"`
	ByPlatform []PlatformReport `json:"byPlatform"`
	Posts      []ReportPost     `json:"posts"`
	TotalPosts int64            `json:"totalPosts"`
	Offset     int              `json:"offset"`
	Limit      int              `json:"limit"`
}

// Page sizes of CampaignReport.Posts: a campaign with thousands of posts
// would otherwise return a report of several megabytes.
const (
	DefaultReportPosts = 50
	MaxReportPosts     = 200
)

// CampaignReport is CampaignReportPage with the first DefaultReportPosts
// posts.
func (s *Store) CampaignReport(ctx context.Context, campaignID uuid.UUID) (*CampaignReport, error) {
	return s.CampaignReportPage(ctx, campaignID, DefaultReportPosts, 0)
}

// CampaignReportPage aggregates the published publications of a campaign
// (via post.campaign_id) per platform from their latest metric snapshots
// and lists limit of them from offset (limit <= 0 means
// DefaultReportPosts, at most MaxReportPosts). ErrNotFound if the campaign
// does not exist.
func (s *Store) CampaignReportPage(ctx context.Context, campaignID uuid.UUID, limit, offset int) (*CampaignReport, error) {
	if limit <= 0 {
		limit = DefaultReportPosts
	}
	limit = min(limit, MaxReportPosts)
	offset = max(offset, 0)
	c, err := s.GetCampaign(ctx, campaignID)
	if err != nil {
		return nil, err
	}
	out := &CampaignReport{Campaign: *c, ByPlatform: []PlatformReport{}, Posts: []ReportPost{}, Offset: offset, Limit: limit}

	const base = `
		FROM publication p
		JOIN platform_draft d ON d.id = p.draft_id
		JOIN post po ON po.id = d.post_id
		JOIN idea i ON i.id = po.idea_id
		LEFT JOIN LATERAL (SELECT ` + metricCols + ` FROM metric_snapshot m WHERE m.publication_id = p.id
			ORDER BY m.fetched_at DESC, m.id LIMIT 1) m ON true
		WHERE po.campaign_id = $1 AND p.status = 'PUBLISHED'`

	rows, err := s.db.Query(ctx, `SELECT p.platform, count(*),
		COALESCE(sum(m.likes), 0)::bigint, COALESCE(sum(m.shares), 0)::bigint, COALESCE(sum(m.comments), 0)::bigint,
		COALESCE(sum(m.impressions), 0)::bigint, COALESCE(sum(m.clicks), 0)::bigint,
		COALESCE(array_agg(DISTINCT `+impressionMetricExpr+`)
			FILTER (WHERE m.impressions IS NOT NULL AND `+impressionMetricExpr+` IS NOT NULL), '{}')`+base+`
		GROUP BY p.platform ORDER BY p.platform`, campaignID)
	if err != nil {
		return nil, err
	}
	out.ByPlatform, err = collect(rows, func(r pgx.Row) (*PlatformReport, error) {
		var x PlatformReport
		err := r.Scan(&x.Platform, &x.Posts, &x.Likes, &x.Shares, &x.Comments, &x.Impressions, &x.Clicks,
			&x.ImpressionMetrics)
		return &x, err
	})
	if err != nil {
		return nil, err
	}
	for _, p := range out.ByPlatform {
		out.TotalPosts += p.Posts
	}

	rows, err = s.db.Query(ctx, `SELECT `+prefixed("p", publicationCols)+`, d.text, i.title,
		m.id, m.publication_id, m.fetched_at, m.impressions, m.reach, m.likes, m.shares, m.comments, m.clicks, m.raw`+base+`
		ORDER BY p.published_at DESC NULLS LAST, p.id LIMIT $2 OFFSET $3`, campaignID, limit, offset)
	if err != nil {
		return nil, err
	}
	out.Posts, err = collect(rows, func(r pgx.Row) (*ReportPost, error) {
		var x ReportPost
		var status string
		var mID, mPub *uuid.UUID
		var mFetched *time.Time
		var m domain.MetricSnapshot
		dest := publicationDest(&x.Publication, &status)
		dest = append(dest, &x.DraftText, &x.IdeaTitle, &mID, &mPub, &mFetched, &m.Impressions, &m.Reach, &m.Likes,
			&m.Shares, &m.Comments, &m.Clicks, &m.Raw)
		if err := r.Scan(dest...); err != nil {
			return nil, err
		}
		x.Publication.Status = domain.PublicationStatus(status)
		if mID != nil {
			m.ID, m.PublicationID, m.FetchedAt = *mID, *mPub, *mFetched
			x.Metrics = &m
		}
		return &x, nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// --- dashboard -------------------------------------------------------------

// DashboardCounts are the numbers shown on the dashboard.
type DashboardCounts struct {
	PendingReview     int `json:"pendingReview"`     // drafts IN_REVIEW
	NewIdeas          int `json:"newIdeas"`          // ideas NEW
	Scheduled         int `json:"scheduled"`         // schedule entries PLANNED or DUE
	Failed            int `json:"failed"`            // drafts FAILED
	FailedEntries     int `json:"failedEntries"`     // schedule entries FAILED
	PublishedLastWeek int `json:"publishedLastWeek"` // publications published in the 7 days before now
	RunningJobs       int `json:"runningJobs"`       // llm jobs QUEUED or RUNNING
	FailedJobs        int `json:"failedJobs"`        // llm jobs FAILED in the 7 days before now
}

// DashboardCounts computes the dashboard counters in one round trip.
func (s *Store) DashboardCounts(ctx context.Context, now time.Time) (DashboardCounts, error) {
	var c DashboardCounts
	weekAgo := now.Add(-7 * 24 * time.Hour)
	err := s.db.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM platform_draft WHERE status = 'IN_REVIEW'),
		(SELECT count(*) FROM idea WHERE status = 'NEW'),
		(SELECT count(*) FROM schedule_entry WHERE status IN ('PLANNED', 'DUE')),
		(SELECT count(*) FROM platform_draft WHERE status = 'FAILED'),
		(SELECT count(*) FROM schedule_entry WHERE status = 'FAILED'),
		(SELECT count(*) FROM publication WHERE status = 'PUBLISHED' AND published_at >= $1 AND published_at <= $2),
		(SELECT count(*) FROM llm_job WHERE status IN ('QUEUED', 'RUNNING')),
		(SELECT count(*) FROM llm_job WHERE status = 'FAILED' AND created_at >= $1)`, weekAgo, now).Scan(
		&c.PendingReview, &c.NewIdeas, &c.Scheduled, &c.Failed, &c.FailedEntries, &c.PublishedLastWeek,
		&c.RunningJobs, &c.FailedJobs)
	return c, err
}

// RecentPublications returns the latest publications (any status), newest
// first by published_at, or by created_at for publications that were not
// published (failed, pending). This is the time the dashboard shows, so the
// order matches the displayed times.
func (s *Store) RecentPublications(ctx context.Context, limit int) ([]domain.Publication, error) {
	rows, err := s.db.Query(ctx, `SELECT `+prefixed("p", publicationCols)+` FROM publication p
		ORDER BY COALESCE(p.published_at, p.created_at) DESC, p.id LIMIT $1`, limitOr(limit, 10))
	if err != nil {
		return nil, err
	}
	return collect(rows, scanPublication)
}

// --- performance feedback samples ------------------------------------------

// PerformanceSample combines a published publication with its platform draft,
// idea title and newest metric snapshot (nil when none was fetched yet).
type PerformanceSample struct {
	PublicationID uuid.UUID              `json:"publicationId"`
	DraftID       uuid.UUID              `json:"draftId"`
	Platform      string                 `json:"platform"`
	PublishedAt   time.Time              `json:"publishedAt"`
	ExternalURL   string                 `json:"externalUrl,omitempty"`
	DraftText     string                 `json:"draftText"`
	DraftHashtags []string               `json:"draftHashtags"`
	DraftLinkURL  string                 `json:"draftLinkUrl,omitempty"`
	DraftMedia    json.RawMessage        `json:"draftMedia,omitempty"`
	IdeaTitle     string                 `json:"ideaTitle"`
	Metrics       *domain.MetricSnapshot `json:"metrics,omitempty"`
}

// PerformanceQuery scopes ListPerformanceSamples.
type PerformanceQuery struct {
	Since    time.Time
	Platform string // optional; empty = all platforms
	Limit    int    // default 500, max 2000
}

// ListPerformanceSamples returns PUBLISHED publications since q.Since with
// their platform_draft, idea title and latest metric_snapshot, newest first.
func (s *Store) ListPerformanceSamples(ctx context.Context, q PerformanceQuery) ([]PerformanceSample, error) {
	limit := limitOr(q.Limit, 500)
	if limit > 2000 {
		limit = 2000
	}
	platform := strings.ToLower(strings.TrimSpace(q.Platform))
	rows, err := s.db.Query(ctx, `SELECT
		p.id, p.draft_id, p.platform, COALESCE(p.published_at, p.created_at), p.external_url,
		d.text, d.hashtags, d.link_url, d.media, i.title,
		m.id, m.publication_id, m.fetched_at, m.impressions, m.reach, m.likes, m.shares, m.comments, m.clicks, m.raw
		FROM publication p
		JOIN platform_draft d ON d.id = p.draft_id
		JOIN post po ON po.id = d.post_id
		JOIN idea i ON i.id = po.idea_id
		LEFT JOIN LATERAL (
			SELECT `+metricCols+` FROM metric_snapshot m
			WHERE m.publication_id = p.id
			ORDER BY m.fetched_at DESC, m.id LIMIT 1
		) m ON true
		WHERE p.status = 'PUBLISHED'
			AND COALESCE(p.published_at, p.created_at) >= $1
			AND ($2 = '' OR p.platform = $2)
		ORDER BY COALESCE(p.published_at, p.created_at) DESC, p.id
		LIMIT $3`, q.Since, platform, limit)
	if err != nil {
		return nil, err
	}
	return collect(rows, func(r pgx.Row) (*PerformanceSample, error) {
		var x PerformanceSample
		var mID, mPub *uuid.UUID
		var mFetched *time.Time
		var m domain.MetricSnapshot
		if err := r.Scan(
			&x.PublicationID, &x.DraftID, &x.Platform, &x.PublishedAt, &x.ExternalURL,
			&x.DraftText, &x.DraftHashtags, &x.DraftLinkURL, &x.DraftMedia, &x.IdeaTitle,
			&mID, &mPub, &mFetched, &m.Impressions, &m.Reach, &m.Likes, &m.Shares, &m.Comments, &m.Clicks, &m.Raw,
		); err != nil {
			return nil, err
		}
		if x.DraftHashtags == nil {
			x.DraftHashtags = []string{}
		}
		if mID != nil {
			m.ID, m.PublicationID, m.FetchedAt = *mID, *mPub, *mFetched
			x.Metrics = &m
		}
		return &x, nil
	})
}
