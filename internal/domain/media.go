package domain

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

// MediaKind identifies the type of a media asset.
type MediaKind string

const (
	MediaKindImage MediaKind = "image"
	MediaKindVideo MediaKind = "video"
	MediaKindAudio MediaKind = "audio"
)

// Valid reports whether k is a known media kind.
func (k MediaKind) Valid() bool {
	switch k {
	case MediaKindImage, MediaKindVideo, MediaKindAudio:
		return true
	default:
		return false
	}
}

// MediaStatus is the lifecycle state of a media asset.
type MediaStatus string

const (
	MediaStatusQueued     MediaStatus = "queued"
	MediaStatusGenerating MediaStatus = "generating"
	MediaStatusReady      MediaStatus = "ready"
	MediaStatusFailed     MediaStatus = "failed"
)

// Valid reports whether s is a known media status.
func (s MediaStatus) Valid() bool {
	switch s {
	case MediaStatusQueued, MediaStatusGenerating, MediaStatusReady, MediaStatusFailed:
		return true
	default:
		return false
	}
}

// MediaSource identifies how a media asset was created.
type MediaSource string

const (
	MediaSourceAI     MediaSource = "ai"
	MediaSourceMCP    MediaSource = "mcp"
	MediaSourceUpload MediaSource = "upload"
	MediaSourceMux    MediaSource = "mux"
)

// Valid reports whether s is a known media source.
func (s MediaSource) Valid() bool {
	switch s {
	case MediaSourceAI, MediaSourceMCP, MediaSourceUpload, MediaSourceMux:
		return true
	default:
		return false
	}
}

// AudioMode describes the role/type of generated audio.
type AudioMode string

const (
	AudioModeNone  AudioMode = "none"
	AudioModeTTS   AudioMode = "tts"
	AudioModeSFX   AudioMode = "sfx"
	AudioModeMusic AudioMode = "music"
)

// Valid reports whether m is a known audio mode.
func (m AudioMode) Valid() bool {
	switch m {
	case AudioModeNone, AudioModeTTS, AudioModeSFX, AudioModeMusic:
		return true
	default:
		return false
	}
}

// MediaAsset represents an image, video, or audio asset attached to a draft.
type MediaAsset struct {
	ID                   uuid.UUID            `json:"id"`
	DraftID              uuid.UUID            `json:"draftId"`
	Kind                 MediaKind            `json:"kind"`
	Status               MediaStatus          `json:"status"`
	Source               MediaSource          `json:"source"`
	Provider             string               `json:"provider,omitempty"`
	Model                string               `json:"model,omitempty"`
	MCPServerID          string               `json:"mcpServerId,omitempty"`
	MCPTool              string               `json:"mcpTool,omitempty"`
	Prompt               string               `json:"prompt,omitempty"`
	NegativePrompt       string               `json:"negativePrompt,omitempty"`
	AltText              string               `json:"altText"`
	Transcript           string               `json:"transcript,omitempty"`
	AspectRatio          string               `json:"aspectRatio,omitempty"`
	VoiceID              string               `json:"voiceId,omitempty"`
	AudioMode            AudioMode            `json:"audioMode,omitempty"`
	SourceAssetID        *uuid.UUID           `json:"sourceAssetId,omitempty"`
	AttachedAudioAssetID *uuid.UUID           `json:"attachedAudioAssetId,omitempty"`
	MIMEType             string               `json:"mimeType,omitempty"`
	SizeBytes            int64                `json:"sizeBytes"`
	Width                int                  `json:"width,omitempty"`
	Height               int                  `json:"height,omitempty"`
	DurationMS           int64                `json:"durationMs,omitempty"`
	StorageKey           string               `json:"-"`
	SHA256               string               `json:"sha256,omitempty"`
	Selected             bool                 `json:"selected"`
	SortOrder            int                  `json:"sortOrder"`
	Error                string               `json:"error,omitempty"`
	CostHint             string               `json:"costHint,omitempty"`
	JobID                string               `json:"jobId,omitempty"`
	CreatedBy            string               `json:"createdBy,omitempty"`
	CreatedAt            time.Time            `json:"createdAt"`
	UpdatedAt            time.Time            `json:"updatedAt"`
	Stage                string               `json:"stage,omitempty"`
	ProgressPct          int                  `json:"progressPct,omitempty"`
	Events               []MediaProgressEvent `json:"events,omitempty"`
}

// MediaProgressEvent records one timestamped lifecycle step of a media
// generation or prompt-suggestion operation for live UI status and logs.
type MediaProgressEvent struct {
	Timestamp   time.Time `json:"timestamp"`
	Stage       string    `json:"stage"`
	Level       string    `json:"level"`
	Message     string    `json:"message"`
	DurationMS  int64     `json:"durationMs,omitempty"`
	ProgressPct int       `json:"progressPct,omitempty"`
	Attempt     int       `json:"attempt,omitempty"`
}

// MediaActivityEntry summarizes one tracked media generation job together with
// its step-by-step progress events for GET /api/media/logs.
type MediaActivityEntry struct {
	AssetID     uuid.UUID            `json:"assetId"`
	DraftID     uuid.UUID            `json:"draftId"`
	Kind        MediaKind            `json:"kind"`
	Status      MediaStatus          `json:"status"`
	Source      MediaSource          `json:"source"`
	Stage       string               `json:"stage,omitempty"`
	ProgressPct int                  `json:"progressPct,omitempty"`
	Provider    string               `json:"provider,omitempty"`
	Model       string               `json:"model,omitempty"`
	Error       string               `json:"error,omitempty"`
	DurationMS  int64                `json:"durationMs,omitempty"`
	CreatedBy   string               `json:"createdBy,omitempty"`
	CreatedAt   time.Time            `json:"createdAt"`
	UpdatedAt   time.Time            `json:"updatedAt"`
	Events      []MediaProgressEvent `json:"events,omitempty"`
}

// MediaAttachment is the JSON-serialised item stored inside PlatformDraft.Media.
type MediaAttachment struct {
	AssetID    uuid.UUID `json:"assetId"`
	Kind       MediaKind `json:"kind"`
	MIMEType   string    `json:"mimeType,omitempty"`
	AltText    string    `json:"altText"`
	Transcript string    `json:"transcript,omitempty"`
	Width      int       `json:"width,omitempty"`
	Height     int       `json:"height,omitempty"`
	DurationMS int64     `json:"durationMs,omitempty"`
	SortOrder  int       `json:"sortOrder"`
}

// MediaPromptSuggestion holds an LLM-generated prompt proposal for creating media.
type MediaPromptSuggestion struct {
	Prompt          string `json:"prompt"`
	NegativePrompt  string `json:"negativePrompt,omitempty"`
	AltText         string `json:"altText"`
	AspectRatio     string `json:"aspectRatio,omitempty"`
	VoiceoverScript string `json:"voiceoverScript,omitempty"`
	DurationSeconds int    `json:"durationSeconds,omitempty"`
}

// MediaVoice describes an available TTS/audio voice from a provider.
type MediaVoice struct {
	ID         string            `json:"id"`
	Name       string            `json:"name"`
	Language   string            `json:"language,omitempty"`
	PreviewURL string            `json:"previewUrl,omitempty"`
	Labels     map[string]string `json:"labels,omitempty"`
}

// PiperVoiceStatus describes one local Piper TTS voice model and its installation state.
type PiperVoiceStatus struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Language    string `json:"language"`
	Gender      string `json:"gender"`
	Quality     string `json:"quality"`
	Description string `json:"description,omitempty"`
	Installed   bool   `json:"installed"`
	SizeBytes   int64  `json:"sizeBytes"`
}

// PiperStatus reports the installation state of the local Piper TTS binary and voice models.
type PiperStatus struct {
	Installed      bool               `json:"installed"`
	BinaryPath     string             `json:"binaryPath,omitempty"`
	Arch           string             `json:"arch,omitempty"`
	DefaultVoiceID string             `json:"defaultVoiceId,omitempty"`
	Voices         []PiperVoiceStatus `json:"voices"`
	Installing     bool               `json:"installing"`
	Error          string             `json:"error,omitempty"`
}

// MediaProviderInfo exposes the capabilities and status of a media provider.
type MediaProviderInfo struct {
	ID                   string              `json:"id"`
	DisplayName          string              `json:"displayName"`
	Enabled              bool                `json:"enabled"`
	Configured           bool                `json:"configured"`
	AuthType             string              `json:"authType,omitempty"` // "api-key", "oauth", "cli", "none"
	Kinds                []MediaKind         `json:"kinds"`
	Models               map[string][]string `json:"models,omitempty"`
	AspectRatios         []string            `json:"aspectRatios,omitempty"`
	MaxDurationSeconds   int                 `json:"maxDurationSeconds,omitempty"`
	SupportsImageToVideo bool                `json:"supportsImageToVideo"`
	SupportsVoices       bool                `json:"supportsVoices"`
	AllowPrivate         bool                `json:"allowPrivate"`
	Error                string              `json:"error,omitempty"`
}

// MediaProviderTestResult captures the outcome of an admin-triggered provider connectivity check.
type MediaProviderTestResult struct {
	Provider  string   `json:"provider"`
	OK        bool     `json:"ok"`
	AuthMode  string   `json:"authMode,omitempty"`
	LatencyMS int64    `json:"latencyMs"`
	Message   string   `json:"message"`
	Models    []string `json:"models,omitempty"`
}

// MediaProviderAccountInfo reports non-secret account and quota metadata for a connected provider.
type MediaProviderAccountInfo struct {
	Provider       string     `json:"provider"`
	Connected      bool       `json:"connected"`
	ScopedKey      bool       `json:"scopedKey,omitempty"`
	Tier           string     `json:"tier,omitempty"`
	Status         string     `json:"status,omitempty"`
	CharacterCount int        `json:"characterCount,omitempty"`
	CharacterLimit int        `json:"characterLimit,omitempty"`
	RemainingChars int        `json:"remainingChars,omitempty"`
	NextResetAt    *time.Time `json:"nextResetAt,omitempty"`
	VoiceLimit     int        `json:"voiceLimit,omitempty"`
}

// MCPToolInfo describes one tool exposed by an MCP server.
type MCPToolInfo struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Kind        MediaKind       `json:"kind"`
	Allowed     bool            `json:"allowed"`
	InputSchema json.RawMessage `json:"inputSchema,omitempty"`
}

// MCPServerStatus reports the configuration and probe status of an MCP server.
type MCPServerStatus struct {
	ID           string        `json:"id"`
	Name         string        `json:"name"`
	Enabled      bool          `json:"enabled"`
	Transport    string        `json:"transport"`
	Configured   bool          `json:"configured"`
	Healthy      bool          `json:"healthy"`
	Message      string        `json:"message,omitempty"`
	ProbedAt     *time.Time    `json:"probedAt,omitempty"`
	Tools        []MCPToolInfo `json:"tools,omitempty"`
	AllowedTools []string      `json:"allowedTools,omitempty"`
	AllowPrivate bool          `json:"allowPrivate"`
}
