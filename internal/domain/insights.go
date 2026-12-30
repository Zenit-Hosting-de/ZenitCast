package domain

import (
	"time"

	"github.com/google/uuid"
)

// --- Storage status DTOs ---------------------------------------------------

// StorageStatus describes the active media storage backend configuration and
// health state.
type StorageStatus struct {
	Backend       string `json:"backend"` // "local", "s3", or "hybrid"
	Configured    bool   `json:"configured"`
	Bucket        string `json:"bucket,omitempty"`
	Endpoint      string `json:"endpoint,omitempty"`
	Region        string `json:"region,omitempty"`
	Prefix        string `json:"prefix,omitempty"`
	RetentionDays int    `json:"retentionDays"`
	LocalMirror   bool   `json:"localMirror,omitempty"`
	Healthy       bool   `json:"healthy,omitempty"`
	Message       string `json:"message,omitempty"`
}

// StorageProbeResult is the outcome of a live storage connectivity check.
type StorageProbeResult struct {
	OK        bool   `json:"ok"`
	Backend   string `json:"backend"`
	LatencyMS int64  `json:"latencyMs"`
	Message   string `json:"message"`
}

// --- Post popularity insights DTOs -----------------------------------------

// PostMetricRow combines a published post with its latest metric snapshot and
// primary selected media metadata for analytics aggregation.
type PostMetricRow struct {
	PublicationID    uuid.UUID  `json:"publicationId"`
	DraftID          uuid.UUID  `json:"draftId"`
	Platform         string     `json:"platform"`
	ExternalURL      string     `json:"externalUrl"`
	PublishedAt      time.Time  `json:"publishedAt"`
	Text             string     `json:"text"`
	Hashtags         []string   `json:"hashtags"`
	MediaKind        string     `json:"mediaKind"` // "text-only", "image", "video", "audio", "mux"
	Provider         string     `json:"provider,omitempty"`
	Model            string     `json:"model,omitempty"`
	Impressions      int64      `json:"impressions"`
	Reach            int64      `json:"reach"`
	Likes            int64      `json:"likes"`
	Shares           int64      `json:"shares"`
	Comments         int64      `json:"comments"`
	Clicks           int64      `json:"clicks"`
	Saves            int64      `json:"saves"`
	FetchedAt        *time.Time `json:"fetchedAt,omitempty"`
	IdeaTitle        string     `json:"ideaTitle,omitempty"`
	IdeaNotes        string     `json:"ideaNotes,omitempty"`
	AutopilotSummary string     `json:"autopilotSummary,omitempty"`
	Format           string     `json:"format,omitempty"`
	PillarID         string     `json:"pillarId,omitempty"`
	PillarName       string     `json:"pillarName,omitempty"`
}

// TopPost is a ranked publication inside PostInsightsReport.
type TopPost struct {
	PublicationID  uuid.UUID  `json:"publicationId"`
	DraftID        uuid.UUID  `json:"draftId"`
	Platform       string     `json:"platform"`
	ExternalURL    string     `json:"externalUrl,omitempty"`
	PublishedAt    time.Time  `json:"publishedAt"`
	TextSnippet    string     `json:"textSnippet"`
	MediaKind      string     `json:"mediaKind"`
	Provider       string     `json:"provider,omitempty"`
	Model          string     `json:"model,omitempty"`
	Hashtags       []string   `json:"hashtags"`
	Impressions    int64      `json:"impressions"`
	Reach          int64      `json:"reach"`
	Likes          int64      `json:"likes"`
	Shares         int64      `json:"shares"`
	Comments       int64      `json:"comments"`
	Clicks         int64      `json:"clicks"`
	Saves          int64      `json:"saves,omitempty"`
	Format         string     `json:"format,omitempty"`
	FormatLabel    string     `json:"formatLabel,omitempty"`
	PillarID       string     `json:"pillarId,omitempty"`
	PillarName     string     `json:"pillarName,omitempty"`
	Score          float64    `json:"score"`
	EngagementRate float64    `json:"engagementRate"`
	FetchedAt      *time.Time `json:"fetchedAt,omitempty"`
}

// --- Advanced Insights Dashboard DTOs --------------------------------------

// InsightsKPIs aggregates top-level engagement and reach metrics for a time window.
type InsightsKPIs struct {
	Posts            int     `json:"posts"`
	PostsWithMetrics int     `json:"postsWithMetrics"`
	Reach            int64   `json:"reach"`
	Impressions      int64   `json:"impressions"`
	Likes            int64   `json:"likes"`
	Comments         int64   `json:"comments"`
	Shares           int64   `json:"shares"`
	Saves            int64   `json:"saves"`
	Clicks           int64   `json:"clicks"`
	Engagements      int64   `json:"engagements"`
	EngagementRate   float64 `json:"engagementRate"` // 0..1 ratio
	AvgScore         float64 `json:"avgScore"`
}

// InsightsDeltas holds safe period-over-period percentage deltas (nil when
// the baseline is zero or unavailable) and percentage-point rate deltas.
type InsightsDeltas struct {
	PostsPct         *float64 `json:"postsPct,omitempty"`
	ReachPct         *float64 `json:"reachPct,omitempty"`
	ImpressionsPct   *float64 `json:"impressionsPct,omitempty"`
	EngagementsPct   *float64 `json:"engagementsPct,omitempty"`
	EngagementRatePp *float64 `json:"engagementRatePp,omitempty"`
	LikesPct         *float64 `json:"likesPct,omitempty"`
	CommentsPct      *float64 `json:"commentsPct,omitempty"`
	SharesPct        *float64 `json:"sharesPct,omitempty"`
	SavesPct         *float64 `json:"savesPct,omitempty"`
	ClicksPct        *float64 `json:"clicksPct,omitempty"`
}

// TrendSeriesPoint is a single daily or weekly bucket in the Europe/Berlin trend series.
type TrendSeriesPoint struct {
	Date           string  `json:"date"` // "YYYY-MM-DD"
	Posts          int     `json:"posts"`
	Reach          int64   `json:"reach"`
	Impressions    int64   `json:"impressions"`
	Engagements    int64   `json:"engagements"`
	EngagementRate float64 `json:"engagementRate"` // 0..1 ratio
	AvgScore       float64 `json:"avgScore"`
}

// FormatPerformance summarizes metrics grouped by classified content format.
type FormatPerformance struct {
	Format               string  `json:"format"` // "browser_reel"|"motion_reel"|"feed_post"|"video"|"audio"|"text_only"
	Label                string  `json:"label"`
	Model                string  `json:"model,omitempty"`
	Posts                int     `json:"posts"`
	Reach                int64   `json:"reach"`
	Impressions          int64   `json:"impressions"`
	Engagements          int64   `json:"engagements"`
	AvgScore             float64 `json:"avgScore"`
	MedianScore          float64 `json:"medianScore"`
	AvgEngagementRate    float64 `json:"avgEngagementRate"`    // 0..1 ratio
	MedianEngagementRate float64 `json:"medianEngagementRate"` // 0..1 ratio
	AvgReach             float64 `json:"avgReach"`
	MedianReach          float64 `json:"medianReach"`
}

// PillarPerformance summarizes metrics grouped by content pillar.
type PillarPerformance struct {
	PillarID             string  `json:"pillarId"`
	PillarName           string  `json:"pillarName"`
	Posts                int     `json:"posts"`
	SharePct             float64 `json:"sharePct"` // 0..100
	Reach                int64   `json:"reach"`
	Impressions          int64   `json:"impressions"`
	Engagements          int64   `json:"engagements"`
	AvgScore             float64 `json:"avgScore"`
	MedianScore          float64 `json:"medianScore"`
	AvgEngagementRate    float64 `json:"avgEngagementRate"`    // 0..1 ratio
	MedianEngagementRate float64 `json:"medianEngagementRate"` // 0..1 ratio
}

// HeatmapSlot aggregates performance for a weekday/hour slot in Europe/Berlin.
type HeatmapSlot struct {
	Weekday           int     `json:"weekday"` // 0=Sun..6=Sat
	Hour              int     `json:"hour"`    // 0..23 in Europe/Berlin
	Posts             int     `json:"posts"`
	AvgScore          float64 `json:"avgScore"`
	MedianScore       float64 `json:"medianScore"`
	AvgEngagementRate float64 `json:"avgEngagementRate"` // 0..1 ratio
	AvgReach          float64 `json:"avgReach"`
}

// MediaCostSummary groups media asset cost hints by provider.
type MediaCostSummary struct {
	Provider string `json:"provider"`
	CostHint string `json:"costHint"`
	Count    int    `json:"count"`
}

// PipelineHealthStats aggregates operational health across publications, media, and LLM calls.
type PipelineHealthStats struct {
	TotalPublications  int                `json:"totalPublications"`
	PublishedCount     int                `json:"publishedCount"`
	FailedCount        int                `json:"failedCount"`
	PendingCount       int                `json:"pendingCount"`
	SuccessRate        float64            `json:"successRate"` // 0..1
	ErrorRate          float64            `json:"errorRate"`   // 0..1
	AvgMediaDurationMs float64            `json:"avgMediaDurationMs"`
	MediaReadyCount    int                `json:"mediaReadyCount"`
	MediaFailedCount   int                `json:"mediaFailedCount"`
	MediaCostHints     []MediaCostSummary `json:"mediaCostHints"`
	LLMTotalCalls      int                `json:"llmTotalCalls"`
	LLMSuccessRate     float64            `json:"llmSuccessRate"` // 0..1
	LLMAvgDurationMs   float64            `json:"llmAvgDurationMs"`
	LLMTotalCharsIn    int64              `json:"llmTotalCharsIn"`
	LLMTotalCharsOut   int64              `json:"llmTotalCharsOut"`
}

// InsightsOverview is the response DTO for GET /api/insights/overview.
type InsightsOverview struct {
	WindowDays          int                `json:"windowDays"`
	Platform            string             `json:"platform,omitempty"`
	Timezone            string             `json:"timezone"`    // "Europe/Berlin"
	Granularity         string             `json:"granularity"` // "day"|"week"
	GeneratedAt         time.Time          `json:"generatedAt"`
	SampleSize          int                `json:"sampleSize"`
	PostsWithMetrics    int                `json:"postsWithMetrics"`
	LastMetricFetchedAt *time.Time         `json:"lastMetricFetchedAt,omitempty"`
	LowSampleWarning    bool               `json:"lowSampleWarning"`
	Current             InsightsKPIs       `json:"current"`
	Previous            InsightsKPIs       `json:"previous"`
	Deltas              InsightsDeltas     `json:"deltas"`
	TopFormat           *FormatPerformance `json:"topFormat,omitempty"`
	Series              []TrendSeriesPoint `json:"series"`
}

// InsightsBreakdown is the response DTO for GET /api/insights/breakdown.
type InsightsBreakdown struct {
	WindowDays     int                   `json:"windowDays"`
	Platform       string                `json:"platform,omitempty"`
	Timezone       string                `json:"timezone"` // "Europe/Berlin"
	GeneratedAt    time.Time             `json:"generatedAt"`
	ByFormat       []FormatPerformance   `json:"byFormat"`
	ByPillar       []PillarPerformance   `json:"byPillar"`
	ByPlatform     []PlatformPerformance `json:"byPlatform"`
	ByHashtag      []HashtagPerformance  `json:"byHashtag"`
	Heatmap        []HeatmapSlot         `json:"heatmap"`
	PipelineHealth PipelineHealthStats   `json:"pipelineHealth"`
}

// InsightsSyncResult summarizes the outcome of a manual or on-demand
// analytics metrics synchronization sweep.
type InsightsSyncResult struct {
	Checked         int       `json:"checked"`
	Stored          int       `json:"stored"`
	Skipped         int       `json:"skipped"`
	Errors          int       `json:"errors"`
	CooldownSeconds int       `json:"cooldownSeconds,omitempty"`
	DurationMS      int64     `json:"durationMs"`
	SyncedAt        time.Time `json:"syncedAt"`
}

// RecommendationItem is a single deterministic insight or action recommendation.
type RecommendationItem struct {
	ID         string `json:"id"`
	Category   string `json:"category"`
	Severity   string `json:"severity"` // "info"|"success"|"warning"
	Title      string `json:"title"`
	Detail     string `json:"detail"`
	Metric     string `json:"metric,omitempty"`
	SampleSize int    `json:"sampleSize"`
}

// PostAnomaly highlights a high- or low-performing outlier post relative to the window median.
type PostAnomaly struct {
	PublicationID uuid.UUID `json:"publicationId"`
	DraftID       uuid.UUID `json:"draftId"`
	Platform      string    `json:"platform"`
	Format        string    `json:"format"`
	TextSnippet   string    `json:"textSnippet"`
	Direction     string    `json:"direction"` // "high"|"low"
	Score         float64   `json:"score"`
	MedianScore   float64   `json:"medianScore"`
	Ratio         float64   `json:"ratio"`
	PublishedAt   time.Time `json:"publishedAt"`
}

// InsightsRecommendations is the response DTO for GET /api/insights/recommendations.
type InsightsRecommendations struct {
	WindowDays           int                  `json:"windowDays"`
	Platform             string               `json:"platform,omitempty"`
	GeneratedAt          time.Time            `json:"generatedAt"`
	SampleSize           int                  `json:"sampleSize"`
	MinRecommendedSample int                  `json:"minRecommendedSample"`
	LowSampleWarning     bool                 `json:"lowSampleWarning"`
	Items                []RecommendationItem `json:"items"`
	TopPosts             []TopPost            `json:"topPosts"`
	FlopPosts            []TopPost            `json:"flopPosts"`
	Anomalies            []PostAnomaly        `json:"anomalies"`
}

// InsightsExportBundle is the JSON export payload for GET /api/insights/export?format=json.
type InsightsExportBundle struct {
	Overview        InsightsOverview        `json:"overview"`
	Breakdown       InsightsBreakdown       `json:"breakdown"`
	Recommendations InsightsRecommendations `json:"recommendations"`
	Posts           []TopPost               `json:"posts"`
}

// PlatformPerformance aggregates post popularity by platform.
type PlatformPerformance struct {
	Platform             string  `json:"platform"`
	Posts                int     `json:"posts"`
	PostsWithMetrics     int     `json:"postsWithMetrics"`
	Reach                int64   `json:"reach"`
	Impressions          int64   `json:"impressions"`
	Engagements          int64   `json:"engagements"`
	AvgScore             float64 `json:"avgScore"`
	MedianScore          float64 `json:"medianScore"`
	AvgEngagementRate    float64 `json:"avgEngagementRate"`
	MedianEngagementRate float64 `json:"medianEngagementRate"`
	AvgReach             float64 `json:"avgReach"`
	MedianReach          float64 `json:"medianReach"`
}

// MediaKindPerformance aggregates post popularity by primary media kind.
type MediaKindPerformance struct {
	MediaKind         string  `json:"mediaKind"`
	Posts             int     `json:"posts"`
	Impressions       int64   `json:"impressions"`
	Engagements       int64   `json:"engagements"`
	AvgScore          float64 `json:"avgScore"`
	AvgEngagementRate float64 `json:"avgEngagementRate"`
}

// ProviderPerformance aggregates post popularity by media provider.
type ProviderPerformance struct {
	Provider    string  `json:"provider"`
	Posts       int     `json:"posts"`
	Impressions int64   `json:"impressions"`
	Engagements int64   `json:"engagements"`
	AvgScore    float64 `json:"avgScore"`
}

// HashtagPerformance aggregates post popularity by hashtag.
type HashtagPerformance struct {
	Tag                  string  `json:"tag"`
	Posts                int     `json:"posts"`
	Impressions          int64   `json:"impressions"`
	Reach                int64   `json:"reach"`
	AvgScore             float64 `json:"avgScore"`
	MedianScore          float64 `json:"medianScore"`
	TotalEngagements     int64   `json:"totalEngagements"`
	AvgEngagementRate    float64 `json:"avgEngagementRate"`
	MedianEngagementRate float64 `json:"medianEngagementRate"`
}

// BestTimeSlot summarizes average score for a weekday/hour slot.
type BestTimeSlot struct {
	Weekday  int     `json:"weekday"` // 0=Sun..6=Sat
	Hour     int     `json:"hour"`    // 0..23
	Posts    int     `json:"posts"`
	AvgScore float64 `json:"avgScore"`
}

// DailyTrendPoint summarizes daily publishing volume and performance.
type DailyTrendPoint struct {
	Date        string  `json:"date"` // "YYYY-MM-DD"
	Posts       int     `json:"posts"`
	Impressions int64   `json:"impressions"`
	Engagements int64   `json:"engagements"`
	AvgScore    float64 `json:"avgScore"`
}

// PostInsightsReport is the aggregated popularity report over a time window.
type PostInsightsReport struct {
	WindowDays       int                    `json:"windowDays"`
	Platform         string                 `json:"platform,omitempty"`
	GeneratedAt      time.Time              `json:"generatedAt"`
	TotalPosts       int                    `json:"totalPosts"`
	TotalImpressions int64                  `json:"totalImpressions"`
	TotalEngagements int64                  `json:"totalEngagements"`
	AvgScore         float64                `json:"avgScore"`
	TopPosts         []TopPost              `json:"topPosts"`
	ByPlatform       []PlatformPerformance  `json:"byPlatform"`
	ByMediaKind      []MediaKindPerformance `json:"byMediaKind"`
	ByProvider       []ProviderPerformance  `json:"byProvider"`
	TopHashtags      []HashtagPerformance   `json:"topHashtags"`
	BestTimes        []BestTimeSlot         `json:"bestTimes"`
	DailyTrend       []DailyTrendPoint      `json:"dailyTrend"`
	Recommendations  []string               `json:"recommendations"`
}

// --- Autopilot DTOs --------------------------------------------------------

// AutopilotRunStatus is the lifecycle state of a daily autopilot run.
type AutopilotRunStatus string

const (
	AutopilotRunRunning   AutopilotRunStatus = "running"
	AutopilotRunCompleted AutopilotRunStatus = "completed"
	AutopilotRunSkipped   AutopilotRunStatus = "skipped"
	AutopilotRunFailed    AutopilotRunStatus = "failed"
)

// Valid reports whether s is a known autopilot run status.
func (s AutopilotRunStatus) Valid() bool {
	switch s {
	case AutopilotRunRunning, AutopilotRunCompleted, AutopilotRunSkipped, AutopilotRunFailed:
		return true
	default:
		return false
	}
}

// AutopilotTrigger identifies what initiated an autopilot run.
type AutopilotTrigger string

const (
	AutopilotTriggerSchedule AutopilotTrigger = "schedule"
	AutopilotTriggerManual   AutopilotTrigger = "manual"
)

// Valid reports whether t is a known autopilot trigger.
func (t AutopilotTrigger) Valid() bool {
	switch t {
	case AutopilotTriggerSchedule, AutopilotTriggerManual:
		return true
	default:
		return false
	}
}

// AutopilotRun records a single scheduled or manual autopilot execution.
type AutopilotRun struct {
	ID                uuid.UUID          `json:"id"`
	RunDate           string             `json:"runDate"` // "YYYY-MM-DD"
	Trigger           AutopilotTrigger   `json:"trigger"`
	Status            AutopilotRunStatus `json:"status"`
	IdeaID            *uuid.UUID         `json:"ideaId,omitempty"`
	PostID            *uuid.UUID         `json:"postId,omitempty"`
	DraftIDs          []uuid.UUID        `json:"draftIds"`
	MediaAssetIDs     []uuid.UUID        `json:"mediaAssetIds"`
	SelectedMediaKind string             `json:"selectedMediaKind,omitempty"`
	Summary           string             `json:"summary,omitempty"`
	Error             string             `json:"error,omitempty"`
	TriggeredBy       string             `json:"triggeredBy,omitempty"`
	StartedAt         time.Time          `json:"startedAt"`
	FinishedAt        *time.Time         `json:"finishedAt,omitempty"`
}

// AutopilotStatus combines the active autopilot configuration with execution
// state and recent runs.
type AutopilotStatus struct {
	Enabled            bool           `json:"enabled"`
	DailyTime          string         `json:"dailyTime"`
	Timezone           string         `json:"timezone"`
	LookbackDays       int            `json:"lookbackDays"`
	MaxPostsPerDay     int            `json:"maxPostsPerDay"`
	TargetPlatforms    []string       `json:"targetPlatforms"`
	PreferredMediaKind string         `json:"preferredMediaKind"`
	IncludeAudio       bool           `json:"includeAudio"`
	AutoApprove        bool           `json:"autoApprove"`
	AutoSchedule       bool           `json:"autoSchedule"`
	LastRun            *AutopilotRun  `json:"lastRun,omitempty"`
	NextRunAt          *time.Time     `json:"nextRunAt,omitempty"`
	RecentRuns         []AutopilotRun `json:"recentRuns"`
}
