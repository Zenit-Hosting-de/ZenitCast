// Package media defines shared media generation types, validation errors,
// MIME detection, and safe local file storage for ZenitCast.
package media

import (
	"encoding/json"
	"errors"
	"math"
	"strconv"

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

// VoiceoverRequest carries the parameters for synthesizing a voiceover audio track.
type VoiceoverRequest struct {
	Script    string `json:"script"`
	VoiceID   string `json:"voiceId,omitempty"`
	Provider  string `json:"provider,omitempty"`
	AudioMode string `json:"audioMode,omitempty"` // "" | "voiceover" | "voiceover_bed"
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

type canonicalAspectRatio struct {
	label string
	value float64
}

var canonicalAspectRatios = []canonicalAspectRatio{
	{label: "1:1", value: 1.0},
	{label: "4:5", value: 4.0 / 5.0},
	{label: "5:4", value: 5.0 / 4.0},
	{label: "4:3", value: 4.0 / 3.0},
	{label: "3:4", value: 3.0 / 4.0},
	{label: "3:2", value: 3.0 / 2.0},
	{label: "2:3", value: 2.0 / 3.0},
	{label: "16:9", value: 16.0 / 9.0},
	{label: "9:16", value: 9.0 / 16.0},
}

// FormatAspectRatio returns a compact display aspect ratio for positive pixel
// dimensions (e.g. "16:9", "9:16", "1:1", "4:5", "4:3", "3:2"). Dimensions
// within 2% of a common social/media ratio snap to that canonical label; all
// other positive pairs return their GCD-simplified "W:H" form. Non-positive
// dimensions return "".
func FormatAspectRatio(width, height int) string {
	if width <= 0 || height <= 0 {
		return ""
	}
	g := gcdInt(width, height)
	rw, rh := width/g, height/g
	exact := strconv.Itoa(rw) + ":" + strconv.Itoa(rh)
	for _, c := range canonicalAspectRatios {
		if c.label == exact {
			return c.label
		}
	}
	ratio := float64(width) / float64(height)
	bestLabel := ""
	bestDiff := 0.02
	for _, c := range canonicalAspectRatios {
		diff := math.Abs(ratio-c.value) / c.value
		if diff <= 0.02 && (bestLabel == "" || diff < bestDiff) {
			bestDiff = diff
			bestLabel = c.label
		}
	}
	if bestLabel != "" {
		return bestLabel
	}
	return exact
}

func gcdInt(a, b int) int {
	for b != 0 {
		a, b = b, a%b
	}
	return a
}
