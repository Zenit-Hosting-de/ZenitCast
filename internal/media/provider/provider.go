// Package provider defines modular AI media provider adapters (image, video,
// image-to-video, audio/TTS/SFX/music), a guarded HTTP/polling layer, a
// fallback-capable registry, a narrow MCP bridge, a custom webhook/ComfyUI
// adapter, and an offline stub.
package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"
)

// Media kind constants.
const (
	KindImage = "image"
	KindVideo = "video"
	KindAudio = "audio"
)

// Audio mode constants.
const (
	AudioNone  = "none"
	AudioTTS   = "tts"
	AudioSFX   = "sfx"
	AudioMusic = "music"
)

// Default timeouts and size caps.
const (
	DefaultTimeout          = 120 * time.Second
	DefaultVideoTimeout     = 300 * time.Second
	DefaultMaxImageBytes    = int64(16 << 20)
	DefaultMaxVideoBytes    = int64(200 << 20)
	DefaultMaxAudioBytes    = int64(32 << 20)
	DefaultMaxResponseBytes = int64(64 << 20)
)

// Sentinel errors returned by providers and the registry.
var (
	ErrNotSupported    = errors.New("operation not supported by provider")
	ErrNotConfigured   = errors.New("provider not configured")
	ErrRateLimited     = errors.New("provider rate limited")
	ErrInvalidResponse = errors.New("invalid provider response")
	ErrMediaTooLarge   = errors.New("media payload exceeds size limit")
)

// ProviderConfig configures a concrete provider adapter.
type ProviderConfig struct {
	ID                string
	Enabled           bool
	BaseURL           string
	APIKey            string
	AccessToken       string
	GCPProjectID      string
	GCPLocation       string
	DefaultImageModel string
	DefaultVideoModel string
	DefaultAudioModel string
	DefaultVoiceID    string
	Timeout           time.Duration
	AllowPrivate      bool
	Extra             map[string]any
}

// String redacts secrets so configs can be formatted safely.
func (c ProviderConfig) String() string {
	key := ""
	if c.APIKey != "" {
		key = "[REDACTED]"
	}
	accessToken := ""
	if c.AccessToken != "" {
		accessToken = "[REDACTED]"
	}
	return fmt.Sprintf("ProviderConfig{ID:%q Enabled:%t BaseURL:%q APIKey:%q AccessToken:%q GCPProjectID:%q GCPLocation:%q Timeout:%s AllowPrivate:%t}",
		c.ID, c.Enabled, c.BaseURL, key, accessToken, c.GCPProjectID, c.GCPLocation, c.Timeout, c.AllowPrivate)
}

// GoString redacts secrets for %#v formatting.
func (c ProviderConfig) GoString() string {
	return c.String()
}

func (c ProviderConfig) secrets() []string {
	var out []string
	if c.APIKey != "" {
		out = append(out, c.APIKey)
	}
	if c.AccessToken != "" {
		out = append(out, c.AccessToken)
	}
	keys := make([]string, 0, len(c.Extra))
	for k := range c.Extra {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		lk := strings.ToLower(k)
		if strings.Contains(lk, "key") || strings.Contains(lk, "token") ||
			strings.Contains(lk, "secret") || strings.Contains(lk, "auth") ||
			strings.Contains(lk, "password") {
			if s, ok := c.Extra[k].(string); ok && s != "" {
				out = append(out, s)
			}
		}
	}
	return out
}

func (c ProviderConfig) extraString(key string) string {
	if c.Extra == nil {
		return ""
	}
	s, _ := c.Extra[key].(string)
	return strings.TrimSpace(s)
}

func (c ProviderConfig) extraBool(key string) bool {
	if c.Extra == nil {
		return false
	}
	b, _ := c.Extra[key].(bool)
	return b
}

// Capabilities describes what a provider supports.
type Capabilities struct {
	ID                   string
	DisplayName          string
	Kinds                []string
	Models               map[string][]string
	AspectRatios         []string
	MaxDurationSeconds   int
	SupportsImageToVideo bool
	SupportsVoices       bool
	AllowPrivate         bool
}

// ImageRequest describes a text-to-image or reference/edit image generation request.
type ImageRequest struct {
	Prompt         string
	NegativePrompt string
	Model          string
	AspectRatio    string
	Width          int
	Height         int
	SourceImage    []byte
	SourceMIME     string
	Params         map[string]any
}

// VideoRequest describes a text-to-video or image-to-video generation request.
type VideoRequest struct {
	Prompt          string
	NegativePrompt  string
	Model           string
	AspectRatio     string
	DurationSeconds int
	SourceImage     []byte
	SourceMIME      string
	Params          map[string]any
}

// AudioRequest describes a TTS, SFX, or music audio generation request.
type AudioRequest struct {
	Prompt          string
	Text            string
	Model           string
	Mode            string
	VoiceID         string
	DurationSeconds int
	Params          map[string]any
}

// Voice describes a selectable voice for text-to-speech.
type Voice struct {
	ID         string
	Name       string
	Language   string
	PreviewURL string
	Labels     map[string]string
}

// Output holds a generated, magic-byte-verified media payload.
type Output struct {
	Kind       string
	Data       []byte
	MIMEType   string
	Width      int
	Height     int
	DurationMS int64
	Provider   string
	Model      string
	CostHint   string
	Transcript string
	Extension  string
}

// Provider is implemented by every AI media adapter.
type Provider interface {
	ID() string
	DisplayName() string
	Capabilities() Capabilities
}

// ImageGenerator generates images.
type ImageGenerator interface {
	GenerateImage(ctx context.Context, req ImageRequest) (Output, error)
}

// VideoGenerator generates videos (and optionally image-to-video).
type VideoGenerator interface {
	GenerateVideo(ctx context.Context, req VideoRequest) (Output, error)
}

// AudioGenerator generates audio (TTS, SFX, and/or music).
type AudioGenerator interface {
	GenerateAudio(ctx context.Context, req AudioRequest) (Output, error)
}

// VoiceLister lists available voices for TTS providers.
type VoiceLister interface {
	ListVoices(ctx context.Context) ([]Voice, error)
}

// AccountInfo reports non-secret subscription and quota details for a connected provider account.
type AccountInfo struct {
	Connected      bool
	ScopedKey      bool
	Tier           string
	Status         string
	CharacterCount int
	CharacterLimit int
	RemainingChars int
	NextResetAt    *time.Time
	VoiceLimit     int
}

// AccountInfoFetcher is implemented by providers that expose account/quota status.
type AccountInfoFetcher interface {
	FetchAccountInfo(ctx context.Context) (AccountInfo, error)
}

// ProviderError wraps an error from a provider with its ID and HTTP status code.
// Message is always redacted before storage so secrets cannot leak.
type ProviderError struct {
	Provider   string
	StatusCode int
	Message    string
	Err        error
}

func (e *ProviderError) Error() string {
	var b strings.Builder
	b.WriteString("provider ")
	b.WriteString(e.Provider)
	if e.StatusCode > 0 {
		fmt.Fprintf(&b, " (status %d)", e.StatusCode)
	}
	if e.Message != "" {
		b.WriteString(": ")
		b.WriteString(e.Message)
	} else if e.Err != nil {
		b.WriteString(": ")
		b.WriteString(e.Err.Error())
	}
	return b.String()
}

func (e *ProviderError) Unwrap() error {
	return e.Err
}

func newProviderError(providerID string, status int, msg string, base error, secrets ...string) *ProviderError {
	clean := redact(msg, secrets...)
	if len(clean) > 400 {
		clean = clean[:400] + "..."
	}
	if base == nil && status == http.StatusTooManyRequests {
		base = ErrRateLimited
	}
	return &ProviderError{
		Provider:   providerID,
		StatusCode: status,
		Message:    clean,
		Err:        base,
	}
}

type providerOptions struct {
	httpClient           *http.Client
	pollConfig           *PollConfig
	googleOAuthEndpoints *GoogleOAuthEndpoints
	antigravityRunner    AntigravityRunner
	antigravityDataDir   string
	browserCapture       BrowserCaptureRunner
}

// Option configures optional behavior on concrete provider constructors.
type Option func(*providerOptions)

// WithHTTPClient overrides the HTTP client used by a provider.
// Intended ONLY for unit tests (e.g. httptest.Server); leave unset in
// production so netguard always enforces outgoing socket checks.
func WithHTTPClient(c *http.Client) Option {
	return func(o *providerOptions) {
		o.httpClient = c
	}
}

// WithPollConfig overrides async polling backoff parameters (useful for fast
// deterministic tests).
func WithPollConfig(cfg PollConfig) Option {
	return func(o *providerOptions) {
		cp := cfg
		o.pollConfig = &cp
	}
}

// WithGoogleOAuthEndpoints overrides the Google OAuth 2.0 endpoints used by
// ExchangeGoogleCode, RefreshGoogleToken, and FetchGoogleUserInfo. Intended
// for unit tests (e.g. httptest.Server).
func WithGoogleOAuthEndpoints(ep GoogleOAuthEndpoints) Option {
	return func(o *providerOptions) {
		cp := ep
		o.googleOAuthEndpoints = &cp
	}
}

// WithAntigravityRunner overrides the runner used by the Antigravity CLI
// image provider (e.g. Redis worker bridge in app role, or mocks in tests).
func WithAntigravityRunner(r AntigravityRunner) Option {
	return func(o *providerOptions) {
		o.antigravityRunner = r
	}
}

// WithAntigravityDataDir sets the data directory used by the default local
// Antigravity CLI runner when no custom runner is injected.
func WithAntigravityDataDir(dir string) Option {
	return func(o *providerOptions) {
		o.antigravityDataDir = dir
	}
}

func applyOptions(opts []Option) providerOptions {
	var o providerOptions
	for _, opt := range opts {
		if opt != nil {
			opt(&o)
		}
	}
	return o
}

func (o providerOptions) pollOrDefault() PollConfig {
	if o.pollConfig != nil {
		return *o.pollConfig
	}
	return defaultPollConfig()
}

// ExtensionForMIME returns the preferred file extension (with leading dot) for
// a supported media MIME type.
func ExtensionForMIME(mime string) string {
	base := strings.ToLower(strings.TrimSpace(strings.Split(mime, ";")[0]))
	switch base {
	case "image/png":
		return ".png"
	case "image/jpeg":
		return ".jpg"
	case "image/webp":
		return ".webp"
	case "image/gif":
		return ".gif"
	case "video/mp4":
		return ".mp4"
	case "video/webm":
		return ".webm"
	case "audio/mpeg":
		return ".mp3"
	case "audio/wav", "audio/x-wav", "audio/wave":
		return ".wav"
	case "audio/ogg":
		return ".ogg"
	case "audio/aac":
		return ".aac"
	case "audio/mp4":
		return ".m4a"
	default:
		return ""
	}
}

// KindForMIME returns the media kind (image, video, audio) for a detected MIME.
func KindForMIME(mime string) string {
	base := strings.ToLower(strings.TrimSpace(strings.Split(mime, ";")[0]))
	switch {
	case strings.HasPrefix(base, "image/"):
		return KindImage
	case strings.HasPrefix(base, "video/"):
		return KindVideo
	case strings.HasPrefix(base, "audio/"):
		return KindAudio
	default:
		return ""
	}
}

// MaxBytesForKind returns the default size cap for the given media kind.
func MaxBytesForKind(kind string) int64 {
	switch kind {
	case KindImage:
		return DefaultMaxImageBytes
	case KindVideo:
		return DefaultMaxVideoBytes
	case KindAudio:
		return DefaultMaxAudioBytes
	default:
		return DefaultMaxResponseBytes
	}
}

func aspectRatioToDimensions(aspect string, w, h int) (int, int) {
	if w > 0 && h > 0 {
		return w, h
	}
	switch strings.TrimSpace(aspect) {
	case "1:1":
		return 1024, 1024
	case "4:5":
		return 1024, 1280
	case "5:4":
		return 1280, 1024
	case "16:9":
		return 1792, 1024
	case "9:16":
		return 1024, 1792
	case "4:3":
		return 1024, 768
	case "3:4":
		return 768, 1024
	case "3:2":
		return 1536, 1024
	case "2:3":
		return 1024, 1536
	default:
		return 1024, 1024
	}
}

func hasKind(kinds []string, target string) bool {
	for _, k := range kinds {
		if k == target {
			return true
		}
	}
	return false
}
