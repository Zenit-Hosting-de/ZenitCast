// Package domain holds the shared types of ZenitCast: entities, status values and
// the small set of identifiers every other package agrees on. It has no
// dependencies on storage, transport or LLM code.
package domain

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

// Role of a user account.
type Role string

const (
	RoleAdmin    Role = "ADMIN"
	RoleEditor   Role = "EDITOR"
	RoleReviewer Role = "REVIEWER"
)

// Platform identifiers. Connectors register under these names.
const (
	PlatformDiscord   = "discord"
	PlatformMastodon  = "mastodon"
	PlatformBluesky   = "bluesky"
	PlatformMeta      = "meta"
	PlatformLinkedIn  = "linkedin"
	PlatformX         = "x"
	PlatformReddit    = "reddit"
	PlatformTikTok    = "tiktok"
	PlatformInstagram = "instagram"
	PlatformYouTube   = "youtube"
)

// LLM task identifiers used for routing.
const (
	TaskIdeas         = "ideas"
	TaskDrafts        = "drafts"
	TaskDraftVariants = "draft-variants"
	TaskRewrite       = "rewrite"
	TaskHealthProbe   = "health-probe"
)

// Configuration document keys (table config_document).
const (
	ConfigLLM       = "llm"
	ConfigBrand     = "brand"
	ConfigPlatforms = "platforms"
	ConfigPrompts   = "prompts"
	ConfigGeneral   = "general"
	ConfigMedia     = "media"
)

type User struct {
	ID           uuid.UUID  `json:"id"`
	Username     string     `json:"username"`
	DisplayName  string     `json:"displayName"`
	PasswordHash string     `json:"-"`
	Role         Role       `json:"role"`
	Active       bool       `json:"active"`
	CreatedAt    time.Time  `json:"createdAt"`
	LastLoginAt  *time.Time `json:"lastLoginAt,omitempty"`
}

type ConfigDocument struct {
	Key       string          `json:"key"`
	Version   int             `json:"version"`
	Data      json.RawMessage `json:"data"`
	UpdatedBy string          `json:"updatedBy"`
	UpdatedAt time.Time       `json:"updatedAt"`
}

type Source struct {
	ID                uuid.UUID       `json:"id"`
	Type              string          `json:"type"` // "rss", "manual", …
	Name              string          `json:"name"`
	Config            json.RawMessage `json:"config"`
	Enabled           bool            `json:"enabled"`
	PollInterval      time.Duration   `json:"pollInterval"`
	AutoGenerateIdeas bool            `json:"autoGenerateIdeas"`
	AutoApprove       bool            `json:"autoApprove"` // default false
	DefaultCampaignID *uuid.UUID      `json:"defaultCampaignId,omitempty"`
	TargetPlatforms   []string        `json:"targetPlatforms"`
	Cursor            json.RawMessage `json:"cursor,omitempty"`
	LastPolledAt      *time.Time      `json:"lastPolledAt,omitempty"`
	LastError         string          `json:"lastError,omitempty"`
}

// ContextEntry is one entry of background knowledge delivered by a context
// feed source. It is data from an external system, never an instruction.
type ContextEntry struct {
	ID         string     `json:"id"`
	Title      string     `json:"title"`
	Text       string     `json:"text"`
	URL        string     `json:"url,omitempty"`
	ValidUntil *time.Time `json:"validUntil,omitempty"`
}

// Active reports whether the entry may still be used at now.
func (e ContextEntry) Active(now time.Time) bool {
	return e.ValidUntil == nil || e.ValidUntil.After(now)
}

// SourceContext is the stored background knowledge of one source: the
// snapshot of its last successful poll.
type SourceContext struct {
	SourceID   uuid.UUID      `json:"sourceId"`
	SourceName string         `json:"sourceName"`
	Entries    []ContextEntry `json:"entries"`
	UpdatedAt  time.Time      `json:"updatedAt"`
}

type SourceItem struct {
	ID          uuid.UUID       `json:"id"`
	SourceID    uuid.UUID       `json:"sourceId"`
	ExternalID  string          `json:"externalId"`
	Title       string          `json:"title"`
	URL         string          `json:"url"`
	Summary     string          `json:"summary"`
	Content     string          `json:"content"`
	PublishedAt *time.Time      `json:"publishedAt,omitempty"`
	Fingerprint string          `json:"fingerprint"`
	ContentHash string          `json:"contentHash,omitempty"`
	Raw         json.RawMessage `json:"raw,omitempty"`
	CreatedAt   time.Time       `json:"createdAt"`
}

// SyncHealthStatus describes the health of a source's periodic sync.
type SyncHealthStatus string

const (
	SyncHealthIdle     SyncHealthStatus = "idle"
	SyncHealthHealthy  SyncHealthStatus = "healthy"
	SyncHealthDegraded SyncHealthStatus = "degraded"
	SyncHealthError    SyncHealthStatus = "error"
)

// SourceSyncHealth tracks per-source feed sync health, fallback mode and
// deduplication counters.
type SourceSyncHealth struct {
	SourceID            uuid.UUID        `json:"-"`
	Status              SyncHealthStatus `json:"status"`
	UsingFallback       bool             `json:"usingFallback"`
	ConsecutiveFailures int              `json:"consecutiveFailures"`
	TotalSyncs          int              `json:"totalSyncs"`
	TotalErrors         int              `json:"totalErrors"`
	TotalFallbackSyncs  int              `json:"totalFallbackSyncs"`
	TotalDeduplicated   int              `json:"totalDeduplicated"`
	LastSuccessAt       *time.Time       `json:"lastSuccessAt,omitempty"`
	LastFallbackAt      *time.Time       `json:"lastFallbackAt,omitempty"`
	LastDurationMs      *int64           `json:"lastDurationMs,omitempty"`
}

type Campaign struct {
	ID          uuid.UUID  `json:"id"`
	Slug        string     `json:"slug"` // = utm_campaign
	Name        string     `json:"name"`
	Description string     `json:"description"`
	StartsAt    *time.Time `json:"startsAt,omitempty"`
	EndsAt      *time.Time `json:"endsAt,omitempty"`
	Active      bool       `json:"active"`
}

// CampaignTemplate is a preconfigured Zenit-Hosting campaign template.
type CampaignTemplate struct {
	ID                   string   `json:"id"`
	Name                 string   `json:"name"`
	SlugPrefix           string   `json:"slugPrefix"`
	Category             string   `json:"category"`
	Description          string   `json:"description"`
	DefaultDurationDays  int      `json:"defaultDurationDays"`
	RecommendedPlatforms []string `json:"recommendedPlatforms"`
	Hashtags             []string `json:"hashtags"`
	PromptHints          string   `json:"promptHints"`
	MatchTags            []string `json:"matchTags"`
}

// CampaignSuggestionStatus is the lifecycle state of an automatic campaign
// suggestion generated from a feed item.
type CampaignSuggestionStatus string

const (
	SuggestionPending   CampaignSuggestionStatus = "PENDING"
	SuggestionAccepted  CampaignSuggestionStatus = "ACCEPTED"
	SuggestionDismissed CampaignSuggestionStatus = "DISMISSED"
)

// CampaignSuggestion is a human-in-the-loop campaign proposal derived from a
// newly imported source item.
type CampaignSuggestion struct {
	ID            uuid.UUID                `json:"id"`
	SourceID      uuid.UUID                `json:"sourceId"`
	SourceItemID  uuid.UUID                `json:"sourceItemId"`
	TemplateID    string                   `json:"templateId"`
	TemplateName  string                   `json:"templateName"`
	SuggestedName string                   `json:"suggestedName"`
	SuggestedSlug string                   `json:"suggestedSlug"`
	Description   string                   `json:"description"`
	Reason        string                   `json:"reason"`
	Tags          []string                 `json:"tags"`
	Status        CampaignSuggestionStatus `json:"status"`
	CampaignID    *uuid.UUID               `json:"campaignId,omitempty"`
	CreatedAt     time.Time                `json:"createdAt"`
	ResolvedAt    *time.Time               `json:"resolvedAt,omitempty"`
}

type IdeaStatus string

const (
	IdeaNew       IdeaStatus = "NEW"
	IdeaAccepted  IdeaStatus = "ACCEPTED"
	IdeaDiscarded IdeaStatus = "DISCARDED"
)

type IdeaOrigin string

const (
	OriginLLM    IdeaOrigin = "LLM"
	OriginManual IdeaOrigin = "MANUAL"
)

type Idea struct {
	ID           uuid.UUID  `json:"id"`
	SourceItemID *uuid.UUID `json:"sourceItemId,omitempty"`
	CampaignID   *uuid.UUID `json:"campaignId,omitempty"`
	Title        string     `json:"title"`
	Angle        string     `json:"angle"`
	Notes        string     `json:"notes"`
	Status       IdeaStatus `json:"status"`
	Origin       IdeaOrigin `json:"origin"`
	LLMJobID     *uuid.UUID `json:"llmJobId,omitempty"`
	CreatedBy    string     `json:"createdBy"`
	CreatedAt    time.Time  `json:"createdAt"`
}

type Post struct {
	ID         uuid.UUID  `json:"id"`
	IdeaID     uuid.UUID  `json:"ideaId"`
	CampaignID *uuid.UUID `json:"campaignId,omitempty"`
	TargetURL  string     `json:"targetUrl"`
	CreatedAt  time.Time  `json:"createdAt"`
}

// DraftStatus is the review state of a platform draft. Transitions are owned
// by package review; nothing else may change a draft's status.
type DraftStatus string

const (
	DraftDraft      DraftStatus = "DRAFT"
	DraftInReview   DraftStatus = "IN_REVIEW"
	DraftApproved   DraftStatus = "APPROVED"
	DraftRejected   DraftStatus = "REJECTED"
	DraftScheduled  DraftStatus = "SCHEDULED"
	DraftPublishing DraftStatus = "PUBLISHING"
	DraftPublished  DraftStatus = "PUBLISHED"
	DraftFailed     DraftStatus = "FAILED"
)

type PlatformDraft struct {
	ID              uuid.UUID       `json:"id"`
	PostID          uuid.UUID       `json:"postId"`
	Platform        string          `json:"platform"`
	AccountID       *uuid.UUID      `json:"accountId,omitempty"`
	VariantNo       int             `json:"variantNo"`
	Adapter         string          `json:"adapter"`
	LLMJobID        *uuid.UUID      `json:"llmJobId,omitempty"`
	Text            string          `json:"text"`
	Hashtags        []string        `json:"hashtags"`
	LinkURL         string          `json:"linkUrl"`
	Media           json.RawMessage `json:"media,omitempty"`
	Status          DraftStatus     `json:"status"`
	Version         int             `json:"version"`
	ApprovedVersion *int            `json:"approvedVersion,omitempty"`
	Selected        bool            `json:"selected"`
	Warnings        []Warning       `json:"warnings"`
	CreatedAt       time.Time       `json:"createdAt"`
	UpdatedAt       time.Time       `json:"updatedAt"`
	UpdatedBy       string          `json:"updatedBy"`
}

type Warning struct {
	Code    string `json:"code"` // "forbidden-phrase", "too-long", …
	Message string `json:"message"`
}

type ReviewEvent struct {
	ID           uuid.UUID   `json:"id"`
	DraftID      uuid.UUID   `json:"draftId"`
	Actor        string      `json:"actor"`
	Action       string      `json:"action"`
	FromStatus   DraftStatus `json:"fromStatus"`
	ToStatus     DraftStatus `json:"toStatus"`
	Comment      string      `json:"comment"`
	DraftVersion int         `json:"draftVersion"`
	CreatedAt    time.Time   `json:"createdAt"`
}

type TimeSlot struct {
	ID        uuid.UUID    `json:"id"`
	Platform  string       `json:"platform"`
	AccountID *uuid.UUID   `json:"accountId,omitempty"`
	Weekday   time.Weekday `json:"weekday"`
	LocalTime string       `json:"localTime"` // "18:30"
	Timezone  string       `json:"timezone"`
	Active    bool         `json:"active"`
}

type Recurrence struct {
	ID       uuid.UUID  `json:"id"`
	DraftID  uuid.UUID  `json:"draftId"`
	RRule    string     `json:"rrule"`
	Timezone string     `json:"timezone"`
	Until    *time.Time `json:"until,omitempty"`
	MaxCount *int       `json:"maxCount,omitempty"`
}

type ScheduleStatus string

const (
	SchedulePlanned   ScheduleStatus = "PLANNED"
	ScheduleDue       ScheduleStatus = "DUE"
	ScheduleDone      ScheduleStatus = "DONE"
	ScheduleCancelled ScheduleStatus = "CANCELLED"
	ScheduleFailed    ScheduleStatus = "FAILED"
)

type ScheduleEntry struct {
	ID           uuid.UUID      `json:"id"`
	DraftID      uuid.UUID      `json:"draftId"`
	RecurrenceID *uuid.UUID     `json:"recurrenceId,omitempty"`
	PlannedAt    time.Time      `json:"plannedAt"`
	Status       ScheduleStatus `json:"status"`
	CreatedAt    time.Time      `json:"createdAt"`
}

type PublicationStatus string

const (
	PublicationPending   PublicationStatus = "PENDING"
	PublicationPublished PublicationStatus = "PUBLISHED"
	PublicationFailed    PublicationStatus = "FAILED"
)

type Publication struct {
	ID              uuid.UUID         `json:"id"`
	ScheduleEntryID uuid.UUID         `json:"scheduleEntryId"`
	DraftID         uuid.UUID         `json:"draftId"`
	Platform        string            `json:"platform"`
	AccountID       uuid.UUID         `json:"accountId"`
	IdempotencyKey  string            `json:"idempotencyKey"`
	ExternalPostID  string            `json:"externalPostId,omitempty"`
	ExternalURL     string            `json:"externalUrl,omitempty"`
	Status          PublicationStatus `json:"status"`
	Attempts        int               `json:"attempts"`
	LastError       string            `json:"lastError,omitempty"`
	PublishedAt     *time.Time        `json:"publishedAt,omitempty"`
	// CreatedAt is when the publication was created, right before its
	// first publishing attempt.
	CreatedAt time.Time `json:"createdAt"`
	// AttemptState is connector state of the latest attempt
	// (publish.Attempt.State), internal only.
	AttemptState json.RawMessage `json:"-"`
}

type PlatformAccount struct {
	ID             uuid.UUID       `json:"id"`
	Platform       string          `json:"platform"`
	DisplayName    string          `json:"displayName"`
	Settings       json.RawMessage `json:"settings"` // non-secret, e.g. instance URL
	CredentialsEnc []byte          `json:"-"`
	Nonce          []byte          `json:"-"`
	KeyVersion     int             `json:"-"`
	TokenExpiresAt *time.Time      `json:"tokenExpiresAt,omitempty"`
	Status         string          `json:"status"` // "connected", "expired", "error"
	CreatedAt      time.Time       `json:"createdAt"`
}

type MetricSnapshot struct {
	ID            uuid.UUID       `json:"id"`
	PublicationID uuid.UUID       `json:"publicationId"`
	FetchedAt     time.Time       `json:"fetchedAt"`
	Impressions   *int64          `json:"impressions,omitempty"`
	Reach         *int64          `json:"reach,omitempty"`
	Likes         *int64          `json:"likes,omitempty"`
	Shares        *int64          `json:"shares,omitempty"`
	Comments      *int64          `json:"comments,omitempty"`
	Clicks        *int64          `json:"clicks,omitempty"`
	Raw           json.RawMessage `json:"raw,omitempty"`
}

type LLMJobStatus string

const (
	JobQueued  LLMJobStatus = "QUEUED"
	JobRunning LLMJobStatus = "RUNNING"
	JobDone    LLMJobStatus = "DONE"
	JobFailed  LLMJobStatus = "FAILED"
)

type LLMJob struct {
	ID          uuid.UUID       `json:"id"`
	Task        string          `json:"task"`
	Status      LLMJobStatus    `json:"status"`
	Strategy    string          `json:"strategy"`
	Request     json.RawMessage `json:"request"`
	Result      json.RawMessage `json:"result,omitempty"`
	Correlation json.RawMessage `json:"correlation,omitempty"` // e.g. {"ideaId": "..."}
	CreatedAt   time.Time       `json:"createdAt"`
	FinishedAt  *time.Time      `json:"finishedAt,omitempty"`
}

type LLMCallStatus string

const (
	CallSuccess     LLMCallStatus = "SUCCESS"
	CallInvalidJSON LLMCallStatus = "INVALID_JSON"
	CallTimeout     LLMCallStatus = "TIMEOUT"
	CallLimit       LLMCallStatus = "LIMIT"
	CallAuth        LLMCallStatus = "AUTH"
	CallError       LLMCallStatus = "ERROR"
)

type LLMCall struct {
	ID            uuid.UUID       `json:"id"`
	JobID         uuid.UUID       `json:"jobId"`
	Task          string          `json:"task"`
	Adapter       string          `json:"adapter"`
	Model         string          `json:"model,omitempty"`
	Attempt       int             `json:"attempt"`
	IsCorrection  bool            `json:"isCorrection"`
	Prompt        string          `json:"prompt"`
	ResponseRaw   string          `json:"responseRaw"`
	ResponseJSON  json.RawMessage `json:"responseJson,omitempty"`
	StderrExcerpt string          `json:"stderrExcerpt,omitempty"`
	Status        LLMCallStatus   `json:"status"`
	Error         string          `json:"error,omitempty"`
	DurationMs    int64           `json:"durationMs"`
	CreatedAt     time.Time       `json:"createdAt"`
}

// AdapterHealth is the externally visible state of one LLM adapter.
type AdapterHealth string

const (
	HealthNotInstalled AdapterHealth = "NOT_INSTALLED"
	HealthNotLoggedIn  AdapterHealth = "NOT_LOGGED_IN"
	HealthUp           AdapterHealth = "UP"
	HealthPaused       AdapterHealth = "PAUSED"
	HealthUnreachable  AdapterHealth = "UNREACHABLE"
	HealthDisabled     AdapterHealth = "DISABLED"
)

type AdapterState struct {
	Adapter            string        `json:"adapter"`
	InstalledVersion   string        `json:"installedVersion,omitempty"`
	InstallConfirmedBy string        `json:"installConfirmedBy,omitempty"`
	InstallConfirmedAt *time.Time    `json:"installConfirmedAt,omitempty"`
	Health             AdapterHealth `json:"health"`
	PausedUntil        *time.Time    `json:"pausedUntil,omitempty"`
	PauseReason        string        `json:"pauseReason,omitempty"`
	LastProbeAt        *time.Time    `json:"lastProbeAt,omitempty"`
	// LastProbeMessage is the redacted reason of the last probe that did
	// not find the adapter UP (at most 300 characters).
	LastProbeMessage string    `json:"lastProbeMessage,omitempty"`
	UpdatedAt        time.Time `json:"updatedAt"`
}

type AuditEntry struct {
	ID         uuid.UUID       `json:"id"`
	Actor      string          `json:"actor"`
	Action     string          `json:"action"`
	TargetType string          `json:"targetType"`
	TargetID   string          `json:"targetId"`
	Details    json.RawMessage `json:"details,omitempty"`
	CreatedAt  time.Time       `json:"createdAt"`
}

// FlowPrompt is a structured Google Flow / Veo-3 video prompt generated from
// Zenit-Hosting context feed items or manual briefs.
type FlowPrompt struct {
	ID                   uuid.UUID       `json:"id"`
	SourceID             *uuid.UUID      `json:"sourceId,omitempty"`
	SourceItemID         *uuid.UUID      `json:"sourceItemId,omitempty"`
	ContextEntryID       string          `json:"contextEntryId,omitempty"`
	CampaignID           *uuid.UUID      `json:"campaignId,omitempty"`
	Title                string          `json:"title"`
	TargetPlatform       string          `json:"targetPlatform"`
	AspectRatio          string          `json:"aspectRatio"`
	DurationSec          int             `json:"durationSec"`
	Scene                string          `json:"scene"`
	CameraMovement       string          `json:"cameraMovement"`
	Lighting             string          `json:"lighting"`
	Style                string          `json:"style"`
	AudioCue             string          `json:"audioCue,omitempty"`
	NegativePrompt       string          `json:"negativePrompt,omitempty"`
	FullPrompt           string          `json:"fullPrompt"`
	VoiceoverScript      string          `json:"voiceoverScript,omitempty"`
	SuggestedHashtags    []string        `json:"suggestedHashtags"`
	SourceContextSummary string          `json:"sourceContextSummary,omitempty"`
	Metadata             json.RawMessage `json:"metadata,omitempty"`
	CreatedBy            string          `json:"createdBy"`
	CreatedAt            time.Time       `json:"createdAt"`
}

// MediaKind classifies an ingested media file.
type MediaKind string

const (
	MediaKindVideo MediaKind = "video"
	MediaKindImage MediaKind = "image"
)

// MediaInboxSource records how a media file entered the inbox.
type MediaInboxSource string

const (
	MediaSourceUpload      MediaInboxSource = "upload"
	MediaSourceWatchFolder MediaInboxSource = "watch_folder"
)

// MediaInboxStatus is the processing lifecycle state of a media inbox item.
type MediaInboxStatus string

const (
	MediaInboxPending    MediaInboxStatus = "PENDING"
	MediaInboxProcessing MediaInboxStatus = "PROCESSING"
	MediaInboxReady      MediaInboxStatus = "READY"
	MediaInboxAssigned   MediaInboxStatus = "ASSIGNED"
	MediaInboxQueued     MediaInboxStatus = "QUEUED"
	MediaInboxFailed     MediaInboxStatus = "FAILED"
)

// MediaInboxOptions controls optional automatic processing steps on ingest.
type MediaInboxOptions struct {
	AutoMatch      bool   `json:"autoMatch"`
	AutoVoiceover  bool   `json:"autoVoiceover"`
	AutoCaptions   bool   `json:"autoCaptions"`
	AutoQueue      bool   `json:"autoQueue"`
	TargetPlatform string `json:"targetPlatform,omitempty"`
	VoiceID        string `json:"voiceId,omitempty"`
	Title          string `json:"title,omitempty"`
}

// MediaTriggerState describes the outcome of one optional automation step.
type MediaTriggerState struct {
	Status    string     `json:"status"` // "PENDING", "COMPLETED", "TRIGGERED", "QUEUED", "SKIPPED", "FAILED"
	Message   string     `json:"message,omitempty"`
	AudioURL  string     `json:"audioUrl,omitempty"`
	JobID     *uuid.UUID `json:"jobId,omitempty"`
	DraftID   *uuid.UUID `json:"draftId,omitempty"`
	PostID    *uuid.UUID `json:"postId,omitempty"`
	IdeaID    *uuid.UUID `json:"ideaId,omitempty"`
	Caption   string     `json:"caption,omitempty"`
	Hashtags  []string   `json:"hashtags,omitempty"`
	UpdatedAt *time.Time `json:"updatedAt,omitempty"`
}

// MediaInboxTriggers collects the live status of optional automation steps.
type MediaInboxTriggers struct {
	Voiceover   *MediaTriggerState `json:"voiceover,omitempty"`
	Captions    *MediaTriggerState `json:"captions,omitempty"`
	ReviewQueue *MediaTriggerState `json:"reviewQueue,omitempty"`
}

// MediaInboxItem represents one validated media file in the automatic inbox.
type MediaInboxItem struct {
	ID            uuid.UUID          `json:"id"`
	Filename      string             `json:"filename"`
	OriginalName  string             `json:"originalName"`
	MimeType      string             `json:"mimeType"`
	MediaKind     MediaKind          `json:"mediaKind"`
	SizeBytes     int64              `json:"sizeBytes"`
	SHA256Hash    string             `json:"sha256Hash"`
	StoragePath   string             `json:"-"`
	VoiceoverPath string             `json:"-"`
	Width         int                `json:"width,omitempty"`
	Height        int                `json:"height,omitempty"`
	DurationSec   float64            `json:"durationSec,omitempty"`
	AspectRatio   string             `json:"aspectRatio,omitempty"`
	Source        MediaInboxSource   `json:"source"`
	Status        MediaInboxStatus   `json:"status"`
	StatusMessage string             `json:"statusMessage,omitempty"`
	DraftID       *uuid.UUID         `json:"draftId,omitempty"`
	CampaignID    *uuid.UUID         `json:"campaignId,omitempty"`
	FlowPromptID  *uuid.UUID         `json:"flowPromptId,omitempty"`
	Options       MediaInboxOptions  `json:"options"`
	Triggers      MediaInboxTriggers `json:"triggers"`
	FileURL       string             `json:"fileUrl,omitempty"`
	VoiceoverURL  string             `json:"voiceoverUrl,omitempty"`
	CreatedBy     string             `json:"createdBy"`
	CreatedAt     time.Time          `json:"createdAt"`
	UpdatedAt     time.Time          `json:"updatedAt"`
}
