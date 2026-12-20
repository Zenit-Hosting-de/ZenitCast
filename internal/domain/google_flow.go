package domain

import (
	"time"

	"github.com/google/uuid"
)

// GoogleFlowModels lists the available Nano Banana image and Veo video models.
type GoogleFlowModels struct {
	Image []string `json:"image"`
	Video []string `json:"video"`
}

// GoogleOAuthStatus reports the single-account Google Flow authentication status
// and available model catalog.
type GoogleOAuthStatus struct {
	Connected        bool             `json:"connected"`
	Email            string           `json:"email,omitempty"`
	DisplayName      string           `json:"displayName,omitempty"`
	AuthMode         string           `json:"authMode"`
	ClientConfigured bool             `json:"clientConfigured"`
	RedirectURI      string           `json:"redirectUri"`
	GCPProjectID     string           `json:"gcpProjectId,omitempty"`
	GCPLocation      string           `json:"gcpLocation,omitempty"`
	ExpiresAt        *time.Time       `json:"expiresAt,omitempty"`
	Models           GoogleFlowModels `json:"models"`
}

// GoogleFlowRequest describes a 2-stage keyframe -> image-to-video generation request.
type GoogleFlowRequest struct {
	ImagePrompt      string     `json:"imagePrompt"`
	VideoPrompt      string     `json:"videoPrompt"`
	NegativePrompt   string     `json:"negativePrompt,omitempty"`
	AltText          string     `json:"altText,omitempty"`
	KeyframeProvider string     `json:"keyframeProvider,omitempty"` // "", "gemini", "antigravity", "openai", "openart"
	VideoProvider    string     `json:"videoProvider,omitempty"`    // "", "gemini", "openart", "openai"
	VisualPreset     string     `json:"visualPreset,omitempty"`     // "", "none", "photorealistic", "reel-cinematic", "editorial", "product-studio", "social-graphic"
	ReelMode         bool       `json:"reelMode,omitempty"`
	ImageModel       string     `json:"imageModel,omitempty"`
	VideoModel       string     `json:"videoModel,omitempty"`
	AspectRatio      string     `json:"aspectRatio,omitempty"`
	DurationSeconds  int        `json:"durationSeconds,omitempty"`
	GenerateAudio    bool       `json:"generateAudio,omitempty"`
	ReferenceAssetID *uuid.UUID `json:"referenceAssetId,omitempty"`
}

// GoogleFlowResponse is returned immediately when a 2-stage Google Flow job starts.
type GoogleFlowResponse struct {
	KeyframeAsset MediaAsset `json:"keyframeAsset"`
	VideoAsset    MediaAsset `json:"videoAsset"`
	JobID         string     `json:"jobId"`
}
