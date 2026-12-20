package domain

import (
	"time"

	"github.com/google/uuid"
)

// BrandColorRoles maps extracted brand colors to semantic UI/design roles.
type BrandColorRoles struct {
	Background string `json:"background,omitempty"`
	Surface    string `json:"surface,omitempty"`
	Accent     string `json:"accent,omitempty"`
	Text       string `json:"text,omitempty"`
}

// BrandStyleSample summarizes a single imported social post that informed a
// BrandStyleProfile.
type BrandStyleSample struct {
	ID             string    `json:"id"`
	MediaType      string    `json:"mediaType"`
	Permalink      string    `json:"permalink,omitempty"`
	CaptionPreview string    `json:"captionPreview,omitempty"`
	Likes          int64     `json:"likes,omitempty"`
	Comments       int64     `json:"comments,omitempty"`
	Timestamp      time.Time `json:"timestamp,omitzero"`
	AspectRatio    string    `json:"aspectRatio,omitempty"`
	IsReel         bool      `json:"isReel,omitempty"`
	SlideCount     int       `json:"slideCount,omitempty"`
}

// BrandStyleProfile captures the visual and editorial style extracted from an
// existing social account or manual caption samples.
type BrandStyleProfile struct {
	SourceAccountID      *uuid.UUID         `json:"sourceAccountId,omitempty"`
	SourcePlatform       string             `json:"sourcePlatform,omitempty"`
	SourceHandle         string             `json:"sourceHandle,omitempty"`
	SampleCount          int                `json:"sampleCount"`
	AnalyzedImages       int                `json:"analyzedImages"`
	VisualStyle          string             `json:"visualStyle"`
	ColorPalette         []string           `json:"colorPalette"`
	LightingMood         string             `json:"lightingMood,omitempty"`
	Composition          string             `json:"composition,omitempty"`
	PreferredAspectRatio string             `json:"preferredAspectRatio,omitempty"`
	PreferredMediaKind   string             `json:"preferredMediaKind,omitempty"`
	Tone                 string             `json:"tone,omitempty"`
	WritingStyle         string             `json:"writingStyle,omitempty"`
	EmojiUsage           string             `json:"emojiUsage,omitempty"`
	CTAStyle             string             `json:"ctaStyle,omitempty"`
	SignatureHashtags    []string           `json:"signatureHashtags"`
	DoRules              []string           `json:"doRules"`
	DontRules            []string           `json:"dontRules"`
	TopSamples           []BrandStyleSample `json:"topSamples"`
	ImportedAt           time.Time          `json:"importedAt"`
	LayoutPattern        string             `json:"layoutPattern,omitempty"`
	GraphicStyle         string             `json:"graphicStyle,omitempty"`
	TypographyStyle      string             `json:"typographyStyle,omitempty"`
	TextOverlayStyle     string             `json:"textOverlayStyle,omitempty"`
	BackgroundStyle      string             `json:"backgroundStyle,omitempty"`
	VideoStyle           string             `json:"videoStyle,omitempty"`
	VisualElements       []string           `json:"visualElements,omitempty"`
	ColorRoles           *BrandColorRoles   `json:"colorRoles,omitempty"`
	ImagePromptGuide     string             `json:"imagePromptGuide,omitempty"`
	VideoPromptGuide     string             `json:"videoPromptGuide,omitempty"`
	VisionAnalyzedImages int                `json:"visionAnalyzedImages,omitempty"`
	VisionProvider       string             `json:"visionProvider,omitempty"`
	ImageCount           int                `json:"imageCount,omitempty"`
	VideoCount           int                `json:"videoCount,omitempty"`
	CarouselCount        int                `json:"carouselCount,omitempty"`
}

// StyleImportAccount describes a connected social account eligible for brand
// style import.
type StyleImportAccount struct {
	ID          uuid.UUID `json:"id"`
	Platform    string    `json:"platform"`
	Target      string    `json:"target,omitempty"`
	DisplayName string    `json:"displayName"`
	Handle      string    `json:"handle,omitempty"`
	Status      string    `json:"status"`
	Recommended bool      `json:"recommended,omitempty"`
}

// BrandStyleState is the full style import state returned to the UI.
type BrandStyleState struct {
	Profile          *BrandStyleProfile   `json:"profile,omitempty"`
	BrandVisualStyle string               `json:"brandVisualStyle"`
	Accounts         []StyleImportAccount `json:"accounts"`
	VisionReady      bool                 `json:"visionReady,omitempty"`
	VisionProvider   string               `json:"visionProvider,omitempty"`
}

// SetupGuideStep describes a single guided setup step and its readiness state.
// Status is one of "ready", "action_needed", or "optional".
type SetupGuideStep struct {
	ID             string `json:"id"`
	Title          string `json:"title"`
	Status         string `json:"status"`
	Summary        string `json:"summary"`
	Route          string `json:"route,omitempty"`
	OptimalDefault string `json:"optimalDefault,omitempty"`
}

// BackendDataRequirement documents an external credential, setting, or value
// required or optionally used by the backend.
type BackendDataRequirement struct {
	ID               string   `json:"id"`
	Category         string   `json:"category"`
	Name             string   `json:"name"`
	Required         bool     `json:"required"`
	Configured       bool     `json:"configured"`
	Source           string   `json:"source"`
	KeyName          string   `json:"keyName"`
	WhereToGet       string   `json:"whereToGet"`
	HowBackendUsesIt string   `json:"howBackendUsesIt"`
	OptimalDefault   string   `json:"optimalDefault,omitempty"`
	CallbackURL      string   `json:"callbackUrl,omitempty"`
	Scopes           []string `json:"scopes,omitempty"`
}

// SetupGuideResponse aggregates readiness progress, steps, and backend data
// requirements for the guided setup view.
type SetupGuideResponse struct {
	ReadinessPercent int                      `json:"readinessPercent"`
	CompletedSteps   int                      `json:"completedSteps"`
	TotalSteps       int                      `json:"totalSteps"`
	AutonomousReady  bool                     `json:"autonomousReady"`
	Steps            []SetupGuideStep         `json:"steps"`
	Requirements     []BackendDataRequirement `json:"requirements"`
}
