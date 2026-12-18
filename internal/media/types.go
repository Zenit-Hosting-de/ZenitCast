// Package media defines shared media generation types, validation errors,
// MIME detection, and safe local file storage for ZenitCast.
package media

import (
	"encoding/json"
	"errors"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

// Sentinel errors returned by media storage and validation helpers.
var (
	ErrInvalidMedia    = errors.New("media: invalid media")
	ErrTooLarge        = errors.New("media: file exceeds size limit")
	ErrUnsupportedMIME = errors.New("media: unsupported or mismatched media type")
	ErrPathTraversal   = errors.New("media: invalid storage key")
	ErrUnsafeMedia     = errors.New("media: unsafe or malformed media payload")
)

// Default per-kind size and image safety limits.
const (
	DefaultMaxImageBytes int64 = 16 << 20  // 16 MiB
	DefaultMaxVideoBytes int64 = 200 << 20 // 200 MiB
	DefaultMaxAudioBytes int64 = 32 << 20  // 32 MiB

	MaxImageDimension = 16384
	MaxImagePixels    = 100_000_000
)

// MediaLimits defines maximum allowed byte sizes per media kind.
type MediaLimits struct {
	MaxImageBytes int64
	MaxVideoBytes int64
	MaxAudioBytes int64
}

// SizeLimits is an alias for MediaLimits.
type SizeLimits = MediaLimits

// DefaultMediaLimits returns the default per-kind size caps.
func DefaultMediaLimits() MediaLimits {
	return MediaLimits{
		MaxImageBytes: DefaultMaxImageBytes,
		MaxVideoBytes: DefaultMaxVideoBytes,
		MaxAudioBytes: DefaultMaxAudioBytes,
	}
}

// ForKind returns the configured size limit for kind, falling back to defaults
// when a field is zero or negative.
func (l MediaLimits) ForKind(kind domain.MediaKind) int64 {
	switch kind {
	case domain.MediaKindImage:
		if l.MaxImageBytes > 0 {
			return l.MaxImageBytes
		}
		return DefaultMaxImageBytes
	case domain.MediaKindVideo:
		if l.MaxVideoBytes > 0 {
			return l.MaxVideoBytes
		}
		return DefaultMaxVideoBytes
	case domain.MediaKindAudio:
		if l.MaxAudioBytes > 0 {
			return l.MaxAudioBytes
		}
		return DefaultMaxAudioBytes
	default:
		return 0
	}
}

// MediaMeta describes inspected media format, dimensions, and duration.
type MediaMeta struct {
	Kind       domain.MediaKind `json:"kind"`
	MIMEType   string           `json:"mimeType"`
	Width      int              `json:"width,omitempty"`
	Height     int              `json:"height,omitempty"`
	DurationMS int64            `json:"durationMs,omitempty"`
}

// StoredFile describes a media file persisted by a Storage implementation.
type StoredFile struct {
	Key        string           `json:"key"`
	Kind       domain.MediaKind `json:"kind"`
	MIMEType   string           `json:"mimeType"`
	Ext        string           `json:"ext"`
	SizeBytes  int64            `json:"sizeBytes"`
	SHA256     string           `json:"sha256"`
	Width      int              `json:"width,omitempty"`
	Height     int              `json:"height,omitempty"`
	DurationMS int64            `json:"durationMs,omitempty"`
}

// GenerateRequest carries the parameters for generating one media asset.
type GenerateRequest struct {
	DraftID              uuid.UUID        `json:"draftId"`
	Kind                 domain.MediaKind `json:"kind"`
	Provider             string           `json:"provider,omitempty"`
	Model                string           `json:"model,omitempty"`
	Prompt               string           `json:"prompt"`
	NegativePrompt       string           `json:"negativePrompt,omitempty"`
	AltText              string           `json:"altText,omitempty"`
	AspectRatio          string           `json:"aspectRatio,omitempty"`
	DurationSeconds      int              `json:"durationSeconds,omitempty"`
	VoiceID              string           `json:"voiceId,omitempty"`
	AudioMode            domain.AudioMode `json:"audioMode,omitempty"`
	SourceAssetID        *uuid.UUID       `json:"sourceAssetId,omitempty"`
	SourceImage          []byte           `json:"-"`
	SourceImageMIME      string           `json:"-"`
	AttachedAudioAssetID *uuid.UUID       `json:"attachedAudioAssetId,omitempty"`
	Seed                 *int64           `json:"seed,omitempty"`
}

// GenerateResponse carries the output bytes and metadata from a provider.
type GenerateResponse struct {
	Data       []byte           `json:"-"`
	MIMEType   string           `json:"mimeType,omitempty"`
	Kind       domain.MediaKind `json:"kind"`
	Provider   string           `json:"provider,omitempty"`
	Model      string           `json:"model,omitempty"`
	Width      int              `json:"width,omitempty"`
	Height     int              `json:"height,omitempty"`
	DurationMS int64            `json:"durationMs,omitempty"`
	CostHint   string           `json:"costHint,omitempty"`
	Transcript string           `json:"transcript,omitempty"`
	ExternalID string           `json:"externalId,omitempty"`
	Raw        json.RawMessage  `json:"raw,omitempty"`
}
