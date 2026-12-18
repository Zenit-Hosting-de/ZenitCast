package jobs

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

// MediaJobPayload describes an asynchronous media generation job without
// embedding raw database credentials or persisted provider secrets.
type MediaJobPayload struct {
	AssetID              uuid.UUID        `json:"assetId"`
	DraftID              uuid.UUID        `json:"draftId"`
	Kind                 domain.MediaKind `json:"kind"`
	Provider             string           `json:"provider,omitempty"`
	Model                string           `json:"model,omitempty"`
	MCPServerID          string           `json:"mcpServerId,omitempty"`
	MCPTool              string           `json:"mcpTool,omitempty"`
	Prompt               string           `json:"prompt"`
	NegativePrompt       string           `json:"negativePrompt,omitempty"`
	AspectRatio          string           `json:"aspectRatio,omitempty"`
	DurationSeconds      int              `json:"durationSeconds,omitempty"`
	VoiceID              string           `json:"voiceId,omitempty"`
	AudioMode            domain.AudioMode `json:"audioMode,omitempty"`
	SourceAssetID        *uuid.UUID       `json:"sourceAssetId,omitempty"`
	AttachedAudioAssetID *uuid.UUID       `json:"attachedAudioAssetId,omitempty"`
	MuxWithVideo         bool             `json:"muxWithVideo,omitempty"`
	EnqueuedAt           time.Time        `json:"enqueuedAt"`
}

// MediaJobStatus reports the lifecycle state and non-sensitive outcome of a
// media generation job.
type MediaJobStatus struct {
	JobID      string             `json:"jobId"`
	AssetID    uuid.UUID          `json:"assetId"`
	Status     domain.MediaStatus `json:"status"`
	Provider   string             `json:"provider,omitempty"`
	Model      string             `json:"model,omitempty"`
	MIMEType   string             `json:"mimeType,omitempty"`
	SizeBytes  int64              `json:"sizeBytes,omitempty"`
	Width      int                `json:"width,omitempty"`
	Height     int                `json:"height,omitempty"`
	DurationMS int64              `json:"durationMs,omitempty"`
	SHA256     string             `json:"sha256,omitempty"`
	CostHint   string             `json:"costHint,omitempty"`
	Error      string             `json:"error,omitempty"`
	UpdatedAt  time.Time          `json:"updatedAt"`
}

// MarshalMediaJobPayload encodes a MediaJobPayload as JSON for transport.
func MarshalMediaJobPayload(p MediaJobPayload) (json.RawMessage, error) {
	return json.Marshal(p)
}

// UnmarshalMediaJobPayload decodes a MediaJobPayload from JSON.
func UnmarshalMediaJobPayload(raw json.RawMessage) (MediaJobPayload, error) {
	var p MediaJobPayload
	err := json.Unmarshal(raw, &p)
	return p, err
}
