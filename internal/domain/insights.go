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
	PublicationID uuid.UUID  `json:"publicationId"`
	DraftID       uuid.UUID  `json:"draftId"`
	Platform      string     `json:"platform"`
	ExternalURL   string     `json:"externalUrl"`
	PublishedAt   time.Time  `json:"publishedAt"`
	Text          string     `json:"text"`
	Hashtags      []string   `json:"hashtags"`
	MediaKind     string     `json:"mediaKind"` // "text-only", "image", "video", "audio", "mux"
	Provider      string     `json:"provider,omitempty"`
	Model         string     `json:"model,omitempty"`
	Impressions   int64      `json:"impressions"`
	Reach         int64      `json:"reach"`
	Likes         int64      `json:"likes"`
	Shares        int64      `json:"shares"`
	Comments      int64      `json:"comments"`
	Clicks        int64      `json:"clicks"`
	FetchedAt     *time.Time `json:"fetchedAt,omitempty"`
}

// TopPost is a ranked publication inside PostInsightsReport.
type TopPost struct {
	PublicationID  uuid.UUID `json:"publicationId"`
	DraftID        uuid.UUID `json:"draftId"`
	Platform       string    `json:"platform"`
	ExternalURL    string    `json:"externalUrl,omitempty"`
	PublishedAt    time.Time `json:"publishedAt"`
	TextSnippet    string    `json:"textSnippet"`
	MediaKind      string    `json:"mediaKind"`
	Provider       string    `json:"provider,omitempty"`
	Model          string    `json:"model,omitempty"`
	Hashtags       []string  `json:"hashtags"`
	Impressions    int64     `json:"impressions"`
	Reach          int64     `json:"reach"`
	Likes          int64     `json:"likes"`
	Shares         int64     `json:"shares"`
	Comments       int64     `json:"comments"`
	Clicks         int64     `json:"clicks"`
	Score          float64   `json:"score"`
	EngagementRate float64   `json:"engagementRate"`
}

// PlatformPerformance aggregates post popularity by platform.
type PlatformPerformance struct {
	Platform          string  `json:"platform"`
	Posts             int     `json:"posts"`
	Impressions       int64   `json:"impressions"`
	Engagements       int64   `json:"engagements"`
	AvgScore          float64 `json:"avgScore"`
	AvgEngagementRate float64 `json:"avgEngagementRate"`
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
	Tag              string  `json:"tag"`
	Posts            int     `json:"posts"`
	AvgScore         float64 `json:"avgScore"`
	TotalEngagements int64   `json:"totalEngagements"`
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
