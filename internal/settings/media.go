package settings

import (
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

// KeyMedia is the document key for the AI media & MCP configuration.
const KeyMedia = "media"

// MCP server transport modes.
const (
	MCPTransportStreamableHTTP = "streamable-http"
	MCPTransportSSE            = "sse"
	MCPTransportStdio          = "stdio"
)

// Media tool mapping kinds.
const (
	MediaToolKindImage = "image"
	MediaToolKindVideo = "video"
	MediaToolKindAudio = "audio"
)

// Media storage backend modes.
const (
	StorageBackendLocal  = "local"
	StorageBackendS3     = "s3"
	StorageBackendHybrid = "hybrid"
)

// Autopilot preferred media kinds.
const (
	AutopilotMediaKindAuto  = "auto"
	AutopilotMediaKindNone  = "none"
	AutopilotMediaKindImage = "image"
	AutopilotMediaKindVideo = "video"
	AutopilotMediaKindAudio = "audio"
)

// Reel audio modes for generated vertical reels.
const (
	ReelAudioModeVoiceover    = "voiceover"
	ReelAudioModeVoiceoverBed = "voiceover_bed"
	ReelAudioModeSilence      = "silence"
	ReelAudioModeAmbient      = "ambient"
)

// Defaults applied by the typed accessor when a field is missing or zero.
const (
	DefaultMediaTimeoutSeconds     = 120
	DefaultMediaMaxImageMB         = 16
	DefaultMediaMaxVideoMB         = 200
	DefaultMediaMaxAudioMB         = 32
	DefaultMediaMaxAssets          = 12
	DefaultMediaRetentionDays      = 60
	DefaultMediaAspectRatio        = "16:9"
	DefaultMediaS3Region           = "eu-central-1"
	DefaultMediaS3TimeoutSeconds   = 60
	DefaultAutopilotDailyTime      = "09:00"
	DefaultAutopilotLookbackDays   = 60
	DefaultAutopilotMaxPostsPerDay = 1
	DefaultAutopilotPreferredKind  = AutopilotMediaKindAuto
	DefaultReelAudioMode           = ReelAudioModeVoiceover
	DefaultPiperVoiceID            = "de_DE-thorsten-high"
)

var (
	mediaIDPattern          = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
	mediaToolPattern        = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)
	mediaPlatformPattern    = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	autopilotTimePattern    = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)
	mediaGCPProjectPattern  = regexp.MustCompile(`^[a-z][a-z0-9-]{4,29}$`)
	mediaGCPLocationPattern = regexp.MustCompile(`^[a-z0-9-]{2,32}$`)
	mediaHexColorPattern    = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)
	mediaAspectRatioPattern = regexp.MustCompile(`^[1-9][0-9]{0,2}:[1-9][0-9]{0,2}$`)
)

// BrandStylePreset stores a named reusable BrandStyleProfile in MediaConfig.
type BrandStylePreset struct {
	ID          string                   `json:"id"`
	Name        string                   `json:"name"`
	Description string                   `json:"description,omitempty"`
	Profile     domain.BrandStyleProfile `json:"profile"`
	CreatedAt   time.Time                `json:"createdAt"`
	UpdatedAt   time.Time                `json:"updatedAt"`
}

// MediaConfig is the "media" configuration document: AI media providers,
// MCP servers, routing chains, generation/retention defaults, object storage,
// daily autopilot settings and an optional imported brand style profile.
type MediaConfig struct {
	Providers         map[string]MediaProviderConfig `json:"providers"`
	MCPServers        []MCPServerConfig              `json:"mcpServers"`
	Routing           MediaRoutingConfig             `json:"routing"`
	Defaults          MediaDefaultsConfig            `json:"defaults"`
	Storage           MediaStorageConfig             `json:"storage,omitempty"`
	Autopilot         MediaAutopilotConfig           `json:"autopilot,omitempty"`
	BrowserCapture    BrowserCaptureConfig           `json:"browserCapture,omitempty"`
	BrandStyle        *domain.BrandStyleProfile      `json:"brandStyle,omitempty"`
	BrandStylePresets []BrandStylePreset             `json:"brandStylePresets,omitempty"`
}

// BrowserCaptureConfig configures headless-Chrome live page captures for
// zenit-browser-reel-v1 Reels. Secrets (synthetic token, login password,
// cookie header) are stored encrypted in the vault.
type BrowserCaptureConfig struct {
	Enabled      bool     `json:"enabled"`
	CDPURL       string   `json:"cdpUrl,omitempty"`
	SiteBaseURL  string   `json:"siteBaseUrl,omitempty"`
	APIBaseURL   string   `json:"apiBaseUrl,omitempty"`
	AuthMode     string   `json:"authMode,omitempty"` // synthetic_session | login_api | login_form | cookie | anonymous
	LoginEmail   string   `json:"loginEmail,omitempty"`
	LoginURL     string   `json:"loginUrl,omitempty"`
	AllowPrivate bool     `json:"allowPrivate,omitempty"`
	AllowedHosts []string `json:"allowedHosts,omitempty"`
	MaskPII      *bool    `json:"maskPii,omitempty"`
}

// ShouldMaskPII reports whether PII masking runs on authenticated captures (defaults to true).
func (c BrowserCaptureConfig) ShouldMaskPII() bool {
	return c.MaskPII == nil || *c.MaskPII
}

// MediaProviderConfig configures one built-in or custom media provider.
// Credentials (API keys) are kept outside this document.
type MediaProviderConfig struct {
	Enabled            bool   `json:"enabled"`
	BaseURL            string `json:"baseUrl,omitempty"`
	DefaultImageModel  string `json:"defaultImageModel,omitempty"`
	DefaultVisionModel string `json:"defaultVisionModel,omitempty"`
	DefaultVideoModel  string `json:"defaultVideoModel,omitempty"`
	DefaultAudioModel  string `json:"defaultAudioModel,omitempty"`
	DefaultVoiceID     string `json:"defaultVoiceId,omitempty"`
	GCPProjectID       string `json:"gcpProjectId,omitempty"`
	GCPLocation        string `json:"gcpLocation,omitempty"`
	TimeoutSeconds     int    `json:"timeoutSeconds,omitempty"`
	AllowPrivate       bool   `json:"allowPrivate,omitempty"`
}

// MCPServerConfig configures an MCP server exposing media generation tools.
type MCPServerConfig struct {
	ID             string                    `json:"id"`
	Name           string                    `json:"name,omitempty"`
	Enabled        bool                      `json:"enabled"`
	Transport      string                    `json:"transport"`
	URL            string                    `json:"url,omitempty"`
	Command        string                    `json:"command,omitempty"`
	Args           []string                  `json:"args,omitempty"`
	AllowedTools   []string                  `json:"allowedTools,omitempty"`
	ToolMappings   map[string]MCPToolMapping `json:"toolMappings,omitempty"`
	TimeoutSeconds int                       `json:"timeoutSeconds,omitempty"`
	AllowPrivate   bool                      `json:"allowPrivate,omitempty"`
}

// MCPToolMapping maps generic media generation parameters to an MCP tool's
// argument names.
type MCPToolMapping struct {
	Kind           string         `json:"kind"`
	PromptArg      string         `json:"promptArg,omitempty"`
	ImageArg       string         `json:"imageArg,omitempty"`
	ModelArg       string         `json:"modelArg,omitempty"`
	AspectRatioArg string         `json:"aspectRatioArg,omitempty"`
	DurationArg    string         `json:"durationArg,omitempty"`
	VoiceArg       string         `json:"voiceArg,omitempty"`
	ExtraArgs      map[string]any `json:"extraArgs,omitempty"`
}

// MediaRoutingConfig defines ordered fallback targets per media task. Each
// entry is either a provider ID or "mcp:<serverId>:<tool>".
type MediaRoutingConfig struct {
	Image        []string `json:"image,omitempty"`
	Video        []string `json:"video,omitempty"`
	ImageToVideo []string `json:"imageToVideo,omitempty"`
	AudioTTS     []string `json:"audioTts,omitempty"`
	AudioSFX     []string `json:"audioSfx,omitempty"`
	AudioMusic   []string `json:"audioMusic,omitempty"`
}

// MediaDefaultsConfig holds default aspect ratios, optional audio behavior,
// file size caps, draft limits and retention.
type MediaDefaultsConfig struct {
	AspectRatios          map[string]string `json:"aspectRatios,omitempty"`
	AudioEnabledByDefault bool              `json:"audioEnabledByDefault"`
	AutoMuxAudioWithVideo bool              `json:"autoMuxAudioWithVideo"`
	ReelAudioMode         string            `json:"reelAudioMode,omitempty"`
	DefaultVoiceID        string            `json:"defaultVoiceId,omitempty"`
	MaxImageMB            int               `json:"maxImageMB,omitempty"`
	MaxVideoMB            int               `json:"maxVideoMB,omitempty"`
	MaxAudioMB            int               `json:"maxAudioMB,omitempty"`
	MaxAssetsPerDraft     int               `json:"maxAssetsPerDraft,omitempty"`
	RetentionDays         int               `json:"retentionDays,omitempty"`
	BrandVisualStyle      string            `json:"brandVisualStyle,omitempty"`
}

// MediaStorageConfig configures where generated media assets are stored and
// how long they are retained.
type MediaStorageConfig struct {
	Backend       string        `json:"backend,omitempty"`
	RetentionDays int           `json:"retentionDays,omitempty"`
	S3            MediaS3Config `json:"s3,omitempty"`
}

// MediaS3Config configures an S3-compatible object storage backend (AWS S3,
// MinIO, Cloudflare R2, etc.). Access credentials are kept outside this
// document.
type MediaS3Config struct {
	Endpoint       string `json:"endpoint,omitempty"`
	Region         string `json:"region,omitempty"`
	Bucket         string `json:"bucket,omitempty"`
	Prefix         string `json:"prefix,omitempty"`
	PathStyle      bool   `json:"pathStyle"`
	AllowPrivate   bool   `json:"allowPrivate,omitempty"`
	TimeoutSeconds int    `json:"timeoutSeconds,omitempty"`
	LocalMirror    bool   `json:"localMirror"`
}

// MediaAutopilotConfig configures the daily autopilot drafting workflow.
type MediaAutopilotConfig struct {
	Enabled            bool     `json:"enabled"`
	DailyTime          string   `json:"dailyTime,omitempty"`
	LookbackDays       int      `json:"lookbackDays,omitempty"`
	MaxPostsPerDay     int      `json:"maxPostsPerDay,omitempty"`
	TargetPlatforms    []string `json:"targetPlatforms,omitempty"`
	PreferredMediaKind string   `json:"preferredMediaKind,omitempty"`
	UseImportedStyle   bool     `json:"useImportedStyle"`
	IncludeAudio       bool     `json:"includeAudio"`
	AutoApprove        bool     `json:"autoApprove"`
	AutoSchedule       bool     `json:"autoSchedule"`
}

// OptimalMediaConfig returns the curated optimal baseline media configuration:
// Google Flow model defaults (disabled until credentials are connected), local
// storage ready to switch to hybrid S3 with 60-day retention, platform-native
// aspect ratios, disabled-by-default optional audio, and conservative daily
// autopilot settings that honor imported brand style once configured.
func OptimalMediaConfig() MediaConfig {
	return MediaConfig{
		Providers: map[string]MediaProviderConfig{
			"openart": {
				Enabled:           false,
				BaseURL:           "https://api.openart.ai/v1",
				DefaultImageModel: "flux-3-pro",
				DefaultVideoModel: "kling-4.5-preview",
				TimeoutSeconds:    300,
			},
			"gemini": {
				Enabled:           false,
				BaseURL:           "https://generativelanguage.googleapis.com/v1beta",
				DefaultImageModel: "gemini-nano-banana-3",
				DefaultVideoModel: "veo-3.1-generate-preview",
				TimeoutSeconds:    300,
			},
			"antigravity": {
				Enabled:           false,
				DefaultImageModel: "auto",
				TimeoutSeconds:    240,
				AllowPrivate:      false,
			},
			"openai": {
				Enabled:           false,
				BaseURL:           "https://api.openai.com/v1",
				DefaultImageModel: "gpt-image-2.6-sunburst",
				DefaultAudioModel: "gpt-realtime-2.1-mini",
				TimeoutSeconds:    180,
			},
			"elevenlabs": {
				Enabled:           false,
				BaseURL:           "https://api.elevenlabs.io/v1",
				DefaultAudioModel: "eleven_v3",
				TimeoutSeconds:    120,
			},
			"custom": {
				Enabled:        false,
				TimeoutSeconds: 120,
			},
			"social-card": {
				Enabled:           true,
				DefaultImageModel: "zenit-card-v1",
				TimeoutSeconds:    30,
			},
			"piper": {
				Enabled:           true,
				DefaultAudioModel: DefaultPiperVoiceID,
				DefaultVoiceID:    DefaultPiperVoiceID,
				TimeoutSeconds:    DefaultMediaTimeoutSeconds,
				AllowPrivate:      false,
			},
		},
		MCPServers: []MCPServerConfig{},
		Routing: MediaRoutingConfig{
			Image:        []string{"gemini", "antigravity", "openai", "openart", "social-card"},
			Video:        []string{"gemini", "openart", "openai"},
			ImageToVideo: []string{"openart", "gemini"},
			AudioTTS:     []string{"elevenlabs", "openai", "piper"},
			AudioSFX:     []string{"elevenlabs"},
			AudioMusic:   []string{"elevenlabs"},
		},
		Defaults: MediaDefaultsConfig{
			AspectRatios: map[string]string{
				"meta":      "4:5",
				"instagram": "4:5",
				"facebook":  "16:9",
				"x":         "16:9",
				"linkedin":  "16:9",
				"mastodon":  "16:9",
				"bluesky":   "16:9",
				"discord":   "16:9",
				"reddit":    "16:9",
			},
			AudioEnabledByDefault: false,
			AutoMuxAudioWithVideo: false,
			ReelAudioMode:         DefaultReelAudioMode,
			DefaultVoiceID:        DefaultPiperVoiceID,
			MaxImageMB:            DefaultMediaMaxImageMB,
			MaxVideoMB:            DefaultMediaMaxVideoMB,
			MaxAudioMB:            DefaultMediaMaxAudioMB,
			MaxAssetsPerDraft:     DefaultMediaMaxAssets,
			RetentionDays:         DefaultMediaRetentionDays,
		},
		Storage: MediaStorageConfig{
			Backend:       StorageBackendLocal,
			RetentionDays: DefaultMediaRetentionDays,
			S3: MediaS3Config{
				Region:         DefaultMediaS3Region,
				Prefix:         "zenitcast/media",
				PathStyle:      true,
				AllowPrivate:   false,
				TimeoutSeconds: DefaultMediaS3TimeoutSeconds,
				LocalMirror:    true,
			},
		},
		Autopilot: MediaAutopilotConfig{
			Enabled:            false,
			DailyTime:          DefaultAutopilotDailyTime,
			LookbackDays:       DefaultAutopilotLookbackDays,
			MaxPostsPerDay:     DefaultAutopilotMaxPostsPerDay,
			TargetPlatforms:    []string{},
			PreferredMediaKind: DefaultAutopilotPreferredKind,
			UseImportedStyle:   true,
			IncludeAudio:       false,
			AutoApprove:        false,
			AutoSchedule:       false,
		},
	}
}

// MediaRouteTarget is a parsed entry from MediaRoutingConfig. Either Provider
// is set or ServerID and Tool are set (IsMCP).
type MediaRouteTarget struct {
	Provider string
	ServerID string
	Tool     string
}

// IsMCP reports whether the target addresses an MCP server tool.
func (t MediaRouteTarget) IsMCP() bool { return t.ServerID != "" }

// String formats the target back to its canonical routing entry string.
func (t MediaRouteTarget) String() string {
	if t.IsMCP() {
		return "mcp:" + t.ServerID + ":" + t.Tool
	}
	return t.Provider
}

// ParseMediaRouteTarget parses either a provider ID (e.g. "gemini") or an
// MCP tool reference (e.g. "mcp:comfy:generate_image").
func ParseMediaRouteTarget(s string) (MediaRouteTarget, error) {
	if strings.HasPrefix(s, "mcp:") {
		rest := strings.TrimPrefix(s, "mcp:")
		serverID, tool, ok := strings.Cut(rest, ":")
		if !ok || !mediaIDPattern.MatchString(serverID) || !mediaToolPattern.MatchString(tool) {
			return MediaRouteTarget{}, fmt.Errorf("invalid MCP route target %q (expected mcp:<serverId>:<tool>)", s)
		}
		return MediaRouteTarget{ServerID: serverID, Tool: tool}, nil
	}
	if !mediaIDPattern.MatchString(s) {
		return MediaRouteTarget{}, fmt.Errorf("invalid media provider target %q", s)
	}
	return MediaRouteTarget{Provider: s}, nil
}

func (c *MediaConfig) applyDefaults() {
	if c.Providers == nil {
		c.Providers = map[string]MediaProviderConfig{}
	}
	if _, ok := c.Providers["piper"]; !ok {
		c.Providers["piper"] = MediaProviderConfig{
			Enabled:           true,
			DefaultAudioModel: DefaultPiperVoiceID,
			DefaultVoiceID:    DefaultPiperVoiceID,
			TimeoutSeconds:    DefaultMediaTimeoutSeconds,
			AllowPrivate:      false,
		}
		if !slices.Contains(c.Routing.AudioTTS, "piper") {
			c.Routing.AudioTTS = append(c.Routing.AudioTTS, "piper")
		}
	} else if p := c.Providers["piper"]; p.Enabled && !slices.Contains(c.Routing.AudioTTS, "piper") {
		c.Routing.AudioTTS = append(c.Routing.AudioTTS, "piper")
	}
	for id, p := range c.Providers {
		if p.TimeoutSeconds <= 0 {
			p.TimeoutSeconds = DefaultMediaTimeoutSeconds
			c.Providers[id] = p
		}
	}
	if c.MCPServers == nil {
		c.MCPServers = []MCPServerConfig{}
	}
	for i := range c.MCPServers {
		if c.MCPServers[i].TimeoutSeconds <= 0 {
			c.MCPServers[i].TimeoutSeconds = DefaultMediaTimeoutSeconds
		}
	}
	if c.Defaults.AspectRatios == nil {
		c.Defaults.AspectRatios = map[string]string{}
	}
	if c.Defaults.ReelAudioMode == "" {
		c.Defaults.ReelAudioMode = DefaultReelAudioMode
	}
	if c.Defaults.DefaultVoiceID == "" {
		c.Defaults.DefaultVoiceID = DefaultPiperVoiceID
	}
	if c.Defaults.MaxImageMB <= 0 {
		c.Defaults.MaxImageMB = DefaultMediaMaxImageMB
	}
	if c.Defaults.MaxVideoMB <= 0 {
		c.Defaults.MaxVideoMB = DefaultMediaMaxVideoMB
	}
	if c.Defaults.MaxAudioMB <= 0 {
		c.Defaults.MaxAudioMB = DefaultMediaMaxAudioMB
	}
	if c.Defaults.MaxAssetsPerDraft <= 0 {
		c.Defaults.MaxAssetsPerDraft = DefaultMediaMaxAssets
	}
	if c.Defaults.RetentionDays <= 0 {
		c.Defaults.RetentionDays = DefaultMediaRetentionDays
	}
	if c.Storage.Backend == "" {
		c.Storage.Backend = StorageBackendLocal
	}
	if c.Storage.RetentionDays <= 0 {
		c.Storage.RetentionDays = DefaultMediaRetentionDays
	}
	if c.Storage.S3.Region == "" {
		c.Storage.S3.Region = DefaultMediaS3Region
	}
	if c.Storage.S3.TimeoutSeconds <= 0 {
		c.Storage.S3.TimeoutSeconds = DefaultMediaS3TimeoutSeconds
	}
	if c.Autopilot.DailyTime == "" {
		c.Autopilot.DailyTime = DefaultAutopilotDailyTime
	}
	if c.Autopilot.LookbackDays <= 0 {
		c.Autopilot.LookbackDays = DefaultAutopilotLookbackDays
	}
	if c.Autopilot.MaxPostsPerDay <= 0 {
		c.Autopilot.MaxPostsPerDay = DefaultAutopilotMaxPostsPerDay
	}
	if c.Autopilot.PreferredMediaKind == "" {
		c.Autopilot.PreferredMediaKind = DefaultAutopilotPreferredKind
	}
	if c.Autopilot.TargetPlatforms == nil {
		c.Autopilot.TargetPlatforms = []string{}
	}
}

// MCPServer returns the configured MCP server with the given ID.
func (c MediaConfig) MCPServer(id string) (MCPServerConfig, bool) {
	for _, s := range c.MCPServers {
		if s.ID == id {
			return s, true
		}
	}
	return MCPServerConfig{}, false
}

// AspectRatio returns the configured aspect ratio for platform, or
// DefaultMediaAspectRatio if none is set.
func (c MediaConfig) AspectRatio(platform string) string {
	if r, ok := c.Defaults.AspectRatios[platform]; ok && r != "" {
		return r
	}
	return DefaultMediaAspectRatio
}

// Retention returns the configured media retention duration.
func (c MediaConfig) Retention() time.Duration {
	days := c.Defaults.RetentionDays
	if days <= 0 {
		days = DefaultMediaRetentionDays
	}
	return time.Duration(days) * 24 * time.Hour
}

func isValidHTTPURL(raw string) bool {
	if strings.ContainsAny(raw, " \t\r\n") {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	if u.User != nil {
		return false
	}
	return u.Hostname() != ""
}
