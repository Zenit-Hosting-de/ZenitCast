package media

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/mcp"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media/card"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media/provider"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

// Default service limits and values.
const (
	DefaultMaxConcurrency    = 1
	DefaultMaxAssetsPerDraft = 12
	DefaultRetentionDays     = 60
	DefaultAspectRatio       = "16:9"
	DefaultCleanupBatchSize  = 100
)

// Known built-in provider IDs (in display order).
var builtinProviderOrder = []string{"openart", "gemini", "antigravity", "openai", "elevenlabs", "piper", "custom", "social-card"}

// Config mirrors settings.MediaConfig without importing internal/settings so
// internal/media stays decoupled and cross-platform.
type Config struct {
	Providers  map[string]ProviderConfig
	MCPServers []mcp.ServerConfig
	Routing    provider.RoutingConfig
	Defaults   DefaultsConfig
	Storage    StorageConfig
}

// StorageConfig configures the media storage backend and retention window.
type StorageConfig struct {
	Backend       string
	RetentionDays int
	S3            S3StorageSettings
}

// S3StorageSettings configures an S3-compatible object storage backend.
type S3StorageSettings struct {
	Endpoint       string
	Region         string
	Bucket         string
	Prefix         string
	PathStyle      bool
	AllowPrivate   bool
	TimeoutSeconds int
	LocalMirror    bool
}

// ProviderConfig configures one built-in or custom AI media provider.
type ProviderConfig struct {
	Enabled           bool
	BaseURL           string
	DefaultImageModel string
	DefaultVideoModel string
	DefaultAudioModel string
	DefaultVoiceID    string
	GCPProjectID      string
	GCPLocation       string
	TimeoutSeconds    int
	AllowPrivate      bool
}

// DefaultsConfig holds media generation defaults, caps, and retention settings.
type DefaultsConfig struct {
	AspectRatios          map[string]string
	AudioEnabledByDefault bool
	AutoMuxAudioWithVideo bool
	ReelAudioMode         string
	DefaultVoiceID        string
	MaxImageMB            int
	MaxVideoMB            int
	MaxAudioMB            int
	MaxAssetsPerDraft     int
	RetentionDays         int
	BrandVisualStyle      string
}

func (c Config) aspectRatio(platform string) string {
	if r := strings.TrimSpace(c.Defaults.AspectRatios[platform]); r != "" {
		return r
	}
	return DefaultAspectRatio
}

func (c Config) maxAssetsPerDraft() int {
	if c.Defaults.MaxAssetsPerDraft > 0 {
		return c.Defaults.MaxAssetsPerDraft
	}
	return DefaultMaxAssetsPerDraft
}

func (c Config) retentionDays() int {
	if c.Storage.RetentionDays > 0 {
		return c.Storage.RetentionDays
	}
	if c.Defaults.RetentionDays > 0 {
		return c.Defaults.RetentionDays
	}
	return DefaultRetentionDays
}

func (c Config) maxBytesForKind(kind domain.MediaKind) int64 {
	switch kind {
	case domain.MediaKindImage:
		if c.Defaults.MaxImageMB > 0 {
			return int64(c.Defaults.MaxImageMB) << 20
		}
		return DefaultMaxImageBytes
	case domain.MediaKindVideo:
		if c.Defaults.MaxVideoMB > 0 {
			return int64(c.Defaults.MaxVideoMB) << 20
		}
		return DefaultMaxVideoBytes
	case domain.MediaKindAudio:
		if c.Defaults.MaxAudioMB > 0 {
			return int64(c.Defaults.MaxAudioMB) << 20
		}
		return DefaultMaxAudioBytes
	default:
		return DefaultMaxImageBytes
	}
}

// SecretResolver retrieves write-only credentials for media providers and MCP
// servers. Implementations must never leak secrets in errors or logs.
type SecretResolver interface {
	MediaProviderKey(ctx context.Context, providerID string) (string, error)
	HasMediaProviderKey(ctx context.Context, providerID string) (bool, error)
	MCPSecret(ctx context.Context, serverID string) (mcp.ServerSecret, error)
	HasMCPSecret(ctx context.Context, serverID string) (bool, error)
}

// StorageSecretResolver retrieves write-only credentials for S3-compatible
// media object storage. Implementations must never leak secrets in errors or logs.
type StorageSecretResolver interface {
	MediaStorageCredentials(ctx context.Context) (S3Credentials, error)
	HasMediaStorageCredentials(ctx context.Context) (bool, error)
}

// GoogleOAuthResolver retrieves the stored single-account Google OAuth 2.0
// client config and access token for unified Google Flow (Gemini / Vertex AI)
// authentication.
type GoogleOAuthResolver interface {
	GoogleOAuthToken(ctx context.Context) (provider.GoogleOAuthToken, error)
	GoogleOAuthClient(ctx context.Context) (provider.GoogleOAuthClient, error)
	HasGoogleOAuthToken(ctx context.Context) (bool, error)
	HasGoogleOAuthClient(ctx context.Context) (bool, error)
}

// PromptSuggestInput is the HTTP/caller payload for generating a media prompt.
type PromptSuggestInput struct {
	Kind             domain.MediaKind `json:"kind"`
	IncludeVoiceover bool             `json:"includeVoiceover,omitempty"`
	Style            string           `json:"style,omitempty"`
}

// PromptSuggestRequest is passed to a PromptSuggester implementation.
type PromptSuggestRequest struct {
	Draft            domain.PlatformDraft
	Kind             domain.MediaKind
	IncludeVoiceover bool
	Style            string
	AspectRatio      string
	BrandVisualStyle string
}

// PromptSuggester generates media prompt and alt-text proposals for a draft.
type PromptSuggester interface {
	SuggestMediaPrompt(ctx context.Context, req PromptSuggestRequest) (domain.MediaPromptSuggestion, error)
}

// CapabilitiesResponse summarizes configured providers, MCP servers, and
// optional FFmpeg availability.
type CapabilitiesResponse struct {
	Providers       []domain.MediaProviderInfo `json:"providers"`
	MCPServers      []domain.MCPServerStatus   `json:"mcpServers"`
	FFmpegAvailable bool                       `json:"ffmpegAvailable"`
}

// AssetPatch describes partial metadata edits to an existing media asset.
type AssetPatch struct {
	AltText   *string `json:"altText,omitempty"`
	Selected  *bool   `json:"selected,omitempty"`
	SortOrder *int    `json:"sortOrder,omitempty"`
}

// GenerateInput is the HTTP/caller request body for queueing an AI, MCP, or
// mux media generation job.
type GenerateInput struct {
	Kind               domain.MediaKind `json:"kind"`
	Provider           string           `json:"provider,omitempty"`
	Model              string           `json:"model,omitempty"`
	MCPServerID        string           `json:"mcpServerId,omitempty"`
	MCPTool            string           `json:"mcpTool,omitempty"`
	Prompt             string           `json:"prompt"`
	NegativePrompt     string           `json:"negativePrompt,omitempty"`
	AltText            string           `json:"altText,omitempty"`
	AspectRatio        string           `json:"aspectRatio,omitempty"`
	DurationSeconds    int              `json:"durationSeconds,omitempty"`
	SourceAssetID      *uuid.UUID       `json:"sourceAssetId,omitempty"`
	VoiceID            string           `json:"voiceId,omitempty"`
	VoiceProvider      string           `json:"voiceProvider,omitempty"`
	VoiceoverScript    string           `json:"voiceoverScript,omitempty"`
	ReelAudioMode      string           `json:"reelAudioMode,omitempty"`
	AudioMode          domain.AudioMode `json:"audioMode,omitempty"`
	AttachAudioAssetID *uuid.UUID       `json:"attachAudioAssetId,omitempty"`
	MuxWithVideo       bool             `json:"muxWithVideo,omitempty"`
	Params             map[string]any   `json:"params,omitempty"`
}

// GenerateJobResult is returned immediately when an asynchronous media
// generation job is queued.
type GenerateJobResult struct {
	Asset domain.MediaAsset `json:"asset"`
	JobID string            `json:"jobId"`
}

// ServiceOptions configures a media Service.
type ServiceOptions struct {
	Store             *store.Store
	Storage           Storage
	Config            func() Config
	Secrets           SecretResolver
	StorageSecrets    StorageSecretResolver
	GoogleOAuth       GoogleOAuthResolver
	AntigravityRunner provider.AntigravityRunner
	BrowserCapture    provider.BrowserCaptureRunner
	PiperManager      *provider.PiperManager
	DataDir           string
	Prompts           PromptSuggester
	MCP               *mcp.Pool
	Muxer             *Muxer
	Logger            *slog.Logger
	MaxConcurrency    int
	ProviderOptions   []provider.Option
	UseStub           bool
	// TestS3Client overrides the HTTP client used when building S3Storage (tests only).
	TestS3Client *http.Client
}

// PublishAttachment holds metadata and raw bytes for a selected, ready media
// asset loaded immediately before publishing a draft.
type PublishAttachment struct {
	AssetID    uuid.UUID
	Kind       domain.MediaKind
	MIMEType   string
	AltText    string
	Transcript string
	Data       []byte
	Width      int
	Height     int
	DurationMS int64
}

type mediaStore interface {
	GetDraft(ctx context.Context, id uuid.UUID) (*domain.PlatformDraft, error)
	GetMediaAsset(ctx context.Context, id uuid.UUID) (*domain.MediaAsset, error)
	ListMediaAssetsByDraft(ctx context.Context, draftID uuid.UUID) ([]domain.MediaAsset, error)
	CreateMediaAsset(ctx context.Context, x *domain.MediaAsset) error
	UpdateMediaAssetStatus(ctx context.Context, id uuid.UUID, status domain.MediaStatus, errMsg string) (*domain.MediaAsset, error)
	UpdateMediaAssetResult(ctx context.Context, id uuid.UUID, r store.MediaAssetResult) (*domain.MediaAsset, error)
	UpdateMediaAssetMeta(ctx context.Context, id uuid.UUID, m store.MediaAssetMeta) (*domain.MediaAsset, error)
	DeleteMediaAsset(ctx context.Context, id uuid.UUID) error
	CountMediaAssetsByDraft(ctx context.Context, draftID uuid.UUID) (int, error)
	SyncDraftMedia(ctx context.Context, draftID uuid.UUID) error
	ListExpiredMediaAssets(ctx context.Context, before time.Time, limit int) ([]domain.MediaAsset, error)
	FailStuckMediaAssets(ctx context.Context, olderThan time.Time, message string) (int, error)
}

var _ mediaStore = (*store.Store)(nil)

// Service orchestrates media prompt suggestions, asynchronous AI/MCP media
// generation, optional FFmpeg muxing, local uploads, asset CRUD, and retention
// cleanup.
type Service struct {
	opts      ServiceOptions
	st        mediaStore
	log       *slog.Logger
	mcpPool   *mcp.Pool
	ownsMCP   bool
	muxer     *Muxer
	metricsMu sync.RWMutex
	metrics   *mediaMetrics

	progressOnce sync.Once
	progress     *progressTracker

	storageMu    sync.Mutex
	cachedS3Key  string
	cachedS3     *S3Storage
	cachedHybrid *HybridStorage

	piperMu  sync.Mutex
	piperMgr *provider.PiperManager

	autoSelectMu sync.Mutex

	sem     chan struct{}
	baseCtx context.Context
	cancel  context.CancelFunc
	wg      sync.WaitGroup
	closeMu sync.Mutex
	closed  bool
}

// withStore overrides the store interface implementation (used by unit tests).
func (s *Service) withStore(ms mediaStore) *Service {
	s.st = ms
	return s
}

// NewService constructs a media Service with safe defaults.
func NewService(opts ServiceOptions) *Service {
	log := opts.Logger
	if log == nil {
		log = slog.Default()
	}
	log = log.With("component", "media")

	maxConc := opts.MaxConcurrency
	if maxConc <= 0 {
		maxConc = DefaultMaxConcurrency
	}

	muxer := opts.Muxer
	if muxer == nil {
		muxer = NewMuxer()
	}

	pool := opts.MCP
	ownsMCP := false
	if pool == nil {
		var secretFn func(ctx context.Context, serverID string) (mcp.ServerSecret, error)
		if opts.Secrets != nil {
			secretFn = opts.Secrets.MCPSecret
		}
		pool = mcp.NewPool(mcp.PoolOptions{
			SecretFunc: secretFn,
			Logger:     log,
		})
		ownsMCP = true
	}

	var ms mediaStore
	if opts.Store != nil {
		ms = opts.Store
	}

	baseCtx, cancel := context.WithCancel(context.Background())
	svc := &Service{
		opts:     opts,
		st:       ms,
		log:      log,
		mcpPool:  pool,
		ownsMCP:  ownsMCP,
		muxer:    muxer,
		progress: newProgressTracker(),
		sem:      make(chan struct{}, maxConc),
		baseCtx:  baseCtx,
		cancel:   cancel,
	}
	svc.syncMCPConfig()
	return svc
}

func (s *Service) tracker() *progressTracker {
	s.progressOnce.Do(func() {
		if s.progress == nil {
			s.progress = newProgressTracker()
		}
	})
	return s.progress
}

// connectionTester is implemented by providers that support a live,
// non-generating connectivity probe.
type connectionTester interface {
	TestConnection(ctx context.Context) (authMode string, models []string, err error)
}

// redactedError hides the raw error string while preserving errors.Is matching
// (including context.Canceled and context.DeadlineExceeded) without exposing
// the unredacted error through Unwrap.
type redactedError struct {
	msg string
	raw error
}

func (e *redactedError) Error() string { return e.msg }
func (e *redactedError) Is(target error) bool {
	return errors.Is(e.raw, target)
}

// RecentLogs returns recent media generation activity and timestamped progress
// events, newest first.
func (s *Service) RecentLogs(limit int) []domain.MediaActivityEntry {
	return s.tracker().Recent(limit)
}

// RecentLogsFiltered returns recent media generation activity matching the
// supplied filters, newest first.
func (s *Service) RecentLogsFiltered(draftID *uuid.UUID, status domain.MediaStatus, kind domain.MediaKind, limit int) []domain.MediaActivityEntry {
	return s.tracker().RecentFiltered(ActivityFilter{
		DraftID: draftID,
		Status:  status,
		Kind:    kind,
		Limit:   limit,
	})
}

// SubscribeLogs subscribes to live media activity entries until ctx is done or
// the returned cancel function is called. Returns (nil, noop) when the
// tracker subscriber limit is reached.
func (s *Service) SubscribeLogs(ctx context.Context) (<-chan domain.MediaActivityEntry, func()) {
	return s.tracker().Subscribe(ctx)
}

// TestProvider runs a connectivity check against the specified provider without
// leaking credentials or panicking.
func (s *Service) TestProvider(ctx context.Context, providerID string) (res domain.MediaProviderTestResult) {
	start := time.Now()
	providerID = strings.ToLower(strings.TrimSpace(providerID))
	res = domain.MediaProviderTestResult{
		Provider: providerID,
	}
	var secrets []string
	defer func() {
		if r := recover(); r != nil {
			res.OK = false
			res.Message = fmt.Sprintf("Unerwarteter Fehler beim Testen von %q.", providerID)
		}
		res.LatencyMS = time.Since(start).Milliseconds()
		res.Message = redactSecrets(res.Message, secrets...)
	}()

	if providerID == "" {
		res.Message = "Anbieter-ID darf nicht leer sein."
		return res
	}
	if providerID == "stub" && s.opts.UseStub {
		res.OK = true
		res.AuthMode = "stub"
		res.Message = "Stub-Anbieter aktiv."
		return res
	}

	cfg := s.config()
	pc, inCfg := cfg.Providers[providerID]
	if !inCfg {
		known := false
		for _, id := range builtinProviderOrder {
			if id == providerID {
				known = true
				break
			}
		}
		if !known {
			res.Message = fmt.Sprintf("Unbekannter Anbieter %q.", providerID)
			return res
		}
	}

	var (
		p        provider.Provider
		authMode string
		err      error
	)
	switch providerID {
	case "gemini":
		auth := s.resolveGeminiAuth(ctx, pc)
		secrets = append(secrets, auth.secrets...)
		authMode = auth.authMode
		res.AuthMode = authMode
		if !auth.configured() {
			if auth.errMsg != "" {
				res.Message = auth.errMsg
			} else {
				res.Message = "Keine Zugangsdaten (OAuth oder API-Key) für Google Flow (Gemini) konfiguriert."
			}
			return res
		}
		p, err = s.buildProviderWithAuth("gemini", pc, auth.apiKey, auth.accessToken, auth.gcpProjectID, auth.gcpLocation)
	case "antigravity":
		authMode = "cli"
		res.AuthMode = authMode
		p, err = s.buildProvider(providerID, pc, "")
	case "social-card", "piper":
		authMode = "none"
		res.AuthMode = authMode
		p, err = s.buildProvider(providerID, pc, "")
	case "custom":
		var apiKey string
		if s.opts.Secrets != nil {
			k, kerr := s.opts.Secrets.MediaProviderKey(ctx, providerID)
			if kerr != nil {
				res.Message = kerr.Error()
				return res
			}
			apiKey = strings.TrimSpace(k)
			if apiKey != "" {
				secrets = append(secrets, apiKey)
			}
		}
		if strings.TrimSpace(pc.BaseURL) == "" {
			res.AuthMode = "none"
			res.Message = "Keine Base-URL für den benutzerdefinierten Anbieter konfiguriert."
			return res
		}
		authMode = "none"
		if apiKey != "" {
			authMode = "api-key"
		}
		res.AuthMode = authMode
		p, err = s.buildProvider(providerID, pc, apiKey)
	default:
		var apiKey string
		if s.opts.Secrets != nil {
			k, kerr := s.opts.Secrets.MediaProviderKey(ctx, providerID)
			if kerr != nil {
				res.Message = kerr.Error()
				return res
			}
			apiKey = strings.TrimSpace(k)
			if apiKey != "" {
				secrets = append(secrets, apiKey)
			}
		}
		if apiKey == "" {
			res.AuthMode = "none"
			res.Message = fmt.Sprintf("Kein API-Key für %s konfiguriert.", providerID)
			return res
		}
		authMode = "api-key"
		res.AuthMode = authMode
		p, err = s.buildProvider(providerID, pc, apiKey)
	}

	if err != nil {
		res.Message = err.Error()
		return res
	}

	if ct, ok := p.(connectionTester); ok {
		probeAuth, models, probeErr := ct.TestConnection(ctx)
		if probeAuth != "" {
			authMode = probeAuth
		}
		res.AuthMode = authMode
		res.Models = models
		if probeErr != nil {
			res.OK = false
			res.Message = probeErr.Error()
			s.log.Warn("provider connection test failed",
				"component", "media",
				"provider", providerID,
				"authMode", authMode,
				"latencyMs", time.Since(start).Milliseconds(),
				"err", redactSecrets(probeErr.Error(), secrets...),
			)
			return res
		}
		res.OK = true
		if providerID == "antigravity" && res.AuthMode == "" {
			res.AuthMode = "cli"
			authMode = "cli"
		}
		if !pc.Enabled {
			res.Message = fmt.Sprintf("Verbindung erfolgreich (%s), aber Anbieter ist derzeit deaktiviert.", authMode)
		} else if len(models) > 0 {
			res.Message = fmt.Sprintf("Verbindung erfolgreich (%d Modelle verfügbar).", len(models))
		} else {
			res.Message = "Verbindung erfolgreich."
		}
		return res
	}

	if !pc.Enabled {
		res.OK = false
		res.Message = fmt.Sprintf("Anbieter %s ist deaktiviert (Konfiguration vorhanden, kein Live-Test verfügbar).", providerID)
		return res
	}
	res.OK = true
	res.Message = fmt.Sprintf("Anbieter %s ist konfiguriert und aktiviert (kein Live-Test verfügbar).", providerID)
	return res
}

func (s *Service) logStep(asset domain.MediaAsset, stage, level, message string, elapsed time.Duration, secrets ...string) {
	s.logStepProgress(asset, stage, level, message, elapsed, asset.ProgressPct, 0, secrets...)
}

func (s *Service) logStepProgress(asset domain.MediaAsset, stage, level, message string, elapsed time.Duration, progressPct, attempt int, secrets ...string) {
	safeMsg := redactSecrets(message, secrets...)
	asset.ProgressPct = progressPct
	s.tracker().RecordWithProgress(asset, stage, level, safeMsg, elapsed, progressPct, attempt, secrets...)
	args := []any{
		"assetId", asset.ID,
		"draftId", asset.DraftID,
		"kind", asset.Kind,
		"source", asset.Source,
		"stage", stage,
	}
	if asset.Provider != "" {
		args = append(args, "provider", asset.Provider)
	}
	if asset.Model != "" {
		args = append(args, "model", asset.Model)
	}
	if progressPct > 0 {
		args = append(args, "progressPct", progressPct)
	}
	if attempt > 0 {
		args = append(args, "attempt", attempt)
	}
	if elapsed > 0 {
		args = append(args, "durationMs", elapsed.Milliseconds())
	}
	if asset.Error != "" {
		args = append(args, "err", redactSecrets(asset.Error, secrets...))
	}
	switch level {
	case "error":
		s.log.Error(safeMsg, args...)
	case "warn":
		s.log.Warn(safeMsg, args...)
	default:
		s.log.Info(safeMsg, args...)
	}
}

func (s *Service) withAssetProgress(ctx context.Context, asset *domain.MediaAsset, mu *sync.Mutex, started time.Time, secrets []string) context.Context {
	return provider.WithProgressCallback(ctx, func(u provider.ProgressUpdate) {
		pct := u.ProgressPct
		if pct < 0 {
			pct = 0
		} else if pct > 95 {
			pct = 95
		}
		stage := strings.TrimSpace(u.Stage)
		if stage == "" {
			stage = "polling"
		}
		mu.Lock()
		if pct > asset.ProgressPct {
			asset.ProgressPct = pct
		}
		snapshot := *asset
		mu.Unlock()
		elapsed := u.Elapsed
		if elapsed <= 0 {
			elapsed = time.Since(started)
		}
		safeMsg := redactSecrets(u.Message, secrets...)
		s.tracker().RecordWithProgress(snapshot, stage, "info", safeMsg, elapsed, snapshot.ProgressPct, u.Attempt, secrets...)
	})
}

func (s *Service) config() Config {
	if s.opts.Config == nil {
		return Config{}
	}
	return s.opts.Config()
}

func (s *Service) syncMCPConfig() {
	if s.mcpPool == nil {
		return
	}
	cfg := s.config()
	s.mcpPool.Configure(cfg.MCPServers)
}

func normalizeStorageBackend(raw string) string {
	b := strings.ToLower(strings.TrimSpace(raw))
	if b == "" {
		return "local"
	}
	return b
}

func (c Config) sizeLimits() SizeLimits {
	return SizeLimits{
		MaxImageBytes: c.maxBytesForKind(domain.MediaKindImage),
		MaxVideoBytes: c.maxBytesForKind(domain.MediaKindVideo),
		MaxAudioBytes: c.maxBytesForKind(domain.MediaKindAudio),
	}
}

// activeStorage resolves the active Storage backend for the current config and
// Vault credentials, caching constructed S3/Hybrid clients by config+creds
// fingerprint. When backend is "local" (default), s.opts.Storage is returned
// with nil S3/Hybrid pointers.
func (s *Service) activeStorage(ctx context.Context) (Storage, *S3Storage, *HybridStorage, error) {
	cfg := s.config()
	backend := normalizeStorageBackend(cfg.Storage.Backend)
	if backend == "local" {
		return s.opts.Storage, nil, nil, nil
	}
	if backend != "s3" && backend != "hybrid" {
		return nil, nil, nil, fmt.Errorf("%w: unsupported storage backend %q", ErrInvalidMedia, cfg.Storage.Backend)
	}
	if s.opts.StorageSecrets == nil {
		return nil, nil, nil, fmt.Errorf("%w: s3 storage credentials resolver is not configured", ErrInvalidMedia)
	}
	creds, err := s.opts.StorageSecrets.MediaStorageCredentials(ctx)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("media: load s3 storage credentials: %s", redactSecrets(err.Error()))
	}
	if strings.TrimSpace(creds.AccessKeyID) == "" || strings.TrimSpace(creds.SecretAccessKey) == "" {
		return nil, nil, nil, fmt.Errorf("%w: s3 storage credentials are not configured", ErrInvalidMedia)
	}

	s3Cfg := cfg.Storage.S3
	limits := cfg.sizeLimits()
	credHash := sha256Hex([]byte(creds.AccessKeyID + "\x00" + creds.SecretAccessKey + "\x00" + creds.SessionToken))
	cacheKey := fmt.Sprintf("%s|%s|%s|%s|%s|%t|%t|%d|%t|%d|%d|%d|%s",
		backend,
		strings.TrimSpace(s3Cfg.Endpoint),
		strings.TrimSpace(s3Cfg.Region),
		strings.TrimSpace(s3Cfg.Bucket),
		strings.Trim(strings.TrimSpace(s3Cfg.Prefix), "/"),
		s3Cfg.PathStyle,
		s3Cfg.AllowPrivate,
		s3Cfg.TimeoutSeconds,
		s3Cfg.LocalMirror,
		limits.MaxImageBytes,
		limits.MaxVideoBytes,
		limits.MaxAudioBytes,
		credHash,
	)

	s.storageMu.Lock()
	defer s.storageMu.Unlock()
	if s.cachedS3Key == cacheKey && s.cachedS3 != nil {
		if backend == "hybrid" && s.cachedHybrid != nil {
			return s.cachedHybrid, s.cachedS3, s.cachedHybrid, nil
		}
		if backend == "s3" {
			return s.cachedS3, s.cachedS3, nil, nil
		}
	}

	var timeout time.Duration
	if s3Cfg.TimeoutSeconds > 0 {
		timeout = time.Duration(s3Cfg.TimeoutSeconds) * time.Second
	}
	s3St, err := NewS3Storage(S3Config{
		Endpoint:     s3Cfg.Endpoint,
		Region:       s3Cfg.Region,
		Bucket:       s3Cfg.Bucket,
		Prefix:       s3Cfg.Prefix,
		PathStyle:    s3Cfg.PathStyle,
		AllowPrivate: s3Cfg.AllowPrivate,
		Timeout:      timeout,
		Credentials:  creds,
		Limits:       limits,
		HTTPClient:   s.opts.TestS3Client,
	})
	if err != nil {
		return nil, nil, nil, err
	}

	var hybridSt *HybridStorage
	if backend == "hybrid" {
		local, _ := s.opts.Storage.(*LocalStorage)
		hybridSt = NewHybridStorage(s3St, local)
	}
	s.cachedS3Key = cacheKey
	s.cachedS3 = s3St
	s.cachedHybrid = hybridSt
	if backend == "hybrid" {
		return hybridSt, s3St, hybridSt, nil
	}
	return s3St, s3St, nil, nil
}

// StorageStatus returns the current media storage configuration and health
// summary without exposing secrets or performing external network calls.
func (s *Service) StorageStatus(ctx context.Context) domain.StorageStatus {
	cfg := s.config()
	backend := normalizeStorageBackend(cfg.Storage.Backend)
	st := domain.StorageStatus{
		Backend:       backend,
		Bucket:        strings.TrimSpace(cfg.Storage.S3.Bucket),
		Endpoint:      strings.TrimSpace(cfg.Storage.S3.Endpoint),
		Region:        strings.TrimSpace(cfg.Storage.S3.Region),
		Prefix:        strings.Trim(strings.TrimSpace(cfg.Storage.S3.Prefix), "/"),
		RetentionDays: cfg.retentionDays(),
		LocalMirror:   backend == "hybrid" || (backend == "s3" && cfg.Storage.S3.LocalMirror),
	}

	switch backend {
	case "local":
		st.Configured = s.opts.Storage != nil
		st.Healthy = s.opts.Storage != nil
		if st.Configured {
			st.Message = "Lokaler Speicher aktiv."
		} else {
			st.Message = "Kein lokaler Speicher konfiguriert."
		}
		return st
	case "s3", "hybrid":
		if st.Endpoint == "" || st.Bucket == "" || st.Region == "" {
			st.Message = "S3-Konfiguration unvollständig (Endpoint, Region und Bucket erforderlich)."
			return st
		}
		if s.opts.StorageSecrets == nil {
			st.Message = "Kein Zugangsdaten-Speicher für S3 konfiguriert."
			return st
		}
		hasCreds, err := s.opts.StorageSecrets.HasMediaStorageCredentials(ctx)
		if err != nil {
			st.Message = fmt.Sprintf("S3-Zugangsdaten konnten nicht geprüft werden: %s", redactSecrets(err.Error()))
			return st
		}
		if !hasCreds {
			st.Message = "S3-Zugangsdaten fehlen."
			return st
		}
		if _, _, _, err := s.activeStorage(ctx); err != nil {
			st.Message = redactSecrets(err.Error())
			return st
		}
		st.Configured = true
		st.Healthy = true
		if backend == "hybrid" {
			st.Message = "Hybrid-Speicher (S3 + lokaler Cache) konfiguriert."
		} else {
			st.Message = "S3-Speicher konfiguriert."
		}
		return st
	default:
		st.Message = fmt.Sprintf("Unbekanntes Speicher-Backend %q.", backend)
		return st
	}
}

// TestStorage runs a live write/read/delete probe against the active storage
// backend and reports latency and status.
func (s *Service) TestStorage(ctx context.Context) (domain.StorageProbeResult, error) {
	cfg := s.config()
	backend := normalizeStorageBackend(cfg.Storage.Backend)
	start := time.Now()

	if backend == "local" {
		if s.opts.Storage == nil {
			err := fmt.Errorf("%w: local storage is not configured", ErrInvalidMedia)
			return domain.StorageProbeResult{
				OK:        false,
				Backend:   "local",
				LatencyMS: time.Since(start).Milliseconds(),
				Message:   "Kein lokaler Speicher konfiguriert.",
			}, err
		}
		ls, ok := s.opts.Storage.(*LocalStorage)
		if !ok {
			return domain.StorageProbeResult{
				OK:        true,
				Backend:   "local",
				LatencyMS: time.Since(start).Milliseconds(),
				Message:   "Lokaler Speicher konfiguriert.",
			}, nil
		}
		payload := []byte("zenitcast-local-probe:" + uuid.NewString())
		tmp, err := os.CreateTemp(ls.root, ".zenitcast-probe-*")
		if err != nil {
			safeErr := ls.sanitizeErr("local probe create", err)
			return domain.StorageProbeResult{
				OK:        false,
				Backend:   "local",
				LatencyMS: time.Since(start).Milliseconds(),
				Message:   fmt.Sprintf("Lokaler Schreibtest fehlgeschlagen: %s", redactSecrets(safeErr.Error())),
			}, safeErr
		}
		tmpPath := tmp.Name()
		defer func() { _ = os.Remove(tmpPath) }()
		if _, err := tmp.Write(payload); err != nil {
			_ = tmp.Close()
			safeErr := ls.sanitizeErr("local probe write", err)
			return domain.StorageProbeResult{
				OK:        false,
				Backend:   "local",
				LatencyMS: time.Since(start).Milliseconds(),
				Message:   fmt.Sprintf("Lokaler Schreibtest fehlgeschlagen: %s", redactSecrets(safeErr.Error())),
			}, safeErr
		}
		if err := tmp.Close(); err != nil {
			safeErr := ls.sanitizeErr("local probe close", err)
			return domain.StorageProbeResult{
				OK:        false,
				Backend:   "local",
				LatencyMS: time.Since(start).Milliseconds(),
				Message:   fmt.Sprintf("Lokaler Schreibtest fehlgeschlagen: %s", redactSecrets(safeErr.Error())),
			}, safeErr
		}
		got, err := os.ReadFile(tmpPath)
		if err != nil || !bytes.Equal(got, payload) {
			if err == nil {
				err = errors.New("media: local probe payload mismatch")
			} else {
				err = ls.sanitizeErr("local probe read", err)
			}
			return domain.StorageProbeResult{
				OK:        false,
				Backend:   "local",
				LatencyMS: time.Since(start).Milliseconds(),
				Message:   "Lokaler Lesetest fehlgeschlagen.",
			}, err
		}
		if err := os.Remove(tmpPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			safeErr := ls.sanitizeErr("local probe delete", err)
			return domain.StorageProbeResult{
				OK:        false,
				Backend:   "local",
				LatencyMS: time.Since(start).Milliseconds(),
				Message:   fmt.Sprintf("Lokaler Löschtest fehlgeschlagen: %s", redactSecrets(safeErr.Error())),
			}, safeErr
		}
		ms := time.Since(start).Milliseconds()
		return domain.StorageProbeResult{
			OK:        true,
			Backend:   "local",
			LatencyMS: ms,
			Message:   fmt.Sprintf("Lokaler Speicher erreichbar (%d ms)", ms),
		}, nil
	}

	_, s3St, hybridSt, err := s.activeStorage(ctx)
	if err != nil {
		return domain.StorageProbeResult{
			OK:        false,
			Backend:   backend,
			LatencyMS: time.Since(start).Milliseconds(),
			Message:   redactSecrets(err.Error()),
		}, err
	}
	var res StorageProbeResult
	if hybridSt != nil {
		res, err = hybridSt.Probe(ctx)
	} else {
		res, err = s3St.Probe(ctx)
	}
	return domain.StorageProbeResult{
		OK:        res.OK,
		Backend:   res.Backend,
		LatencyMS: res.LatencyMS,
		Message:   redactSecrets(res.Message),
	}, err
}

// FFmpegAvailable reports whether optional host ffmpeg muxing is available.
func (s *Service) FFmpegAvailable() bool {
	return s != nil && s.muxer != nil && s.muxer.Available()
}

// Close cancels in-flight background generation jobs, waits for them to finish,
// and closes the owned MCP pool (if created by NewService).
func (s *Service) Close() error {
	if s == nil {
		return nil
	}
	s.closeMu.Lock()
	if s.closed {
		s.closeMu.Unlock()
		return nil
	}
	s.closed = true
	s.closeMu.Unlock()

	s.cancel()
	s.wg.Wait()

	if s.ownsMCP && s.mcpPool != nil {
		return s.mcpPool.Close()
	}
	return nil
}

// Capabilities returns provider availability, MCP server statuses, and FFmpeg
// availability without exposing secrets or making external network calls.
func (s *Service) Capabilities(ctx context.Context) CapabilitiesResponse {
	cfg := s.config()
	s.syncMCPConfig()

	providers := make([]domain.MediaProviderInfo, 0, len(builtinProviderOrder)+1)
	seen := make(map[string]struct{}, len(builtinProviderOrder)+1)

	for _, id := range builtinProviderOrder {
		seen[id] = struct{}{}
		providers = append(providers, s.providerInfo(ctx, id, cfg.Providers[id]))
	}

	// Include any extra provider IDs present in config deterministically.
	var extras []string
	for id := range cfg.Providers {
		if _, ok := seen[id]; !ok {
			extras = append(extras, id)
		}
	}
	sort.Strings(extras)
	for _, id := range extras {
		providers = append(providers, s.providerInfo(ctx, id, cfg.Providers[id]))
	}

	if s.opts.UseStub {
		stub := provider.NewStub()
		caps := stub.Capabilities()
		info := capabilitiesToDomain(caps, true, true, "")
		info.AuthType = "none"
		providers = append(providers, info)
	}

	return CapabilitiesResponse{
		Providers:       providers,
		MCPServers:      s.ListMCPServers(ctx),
		FFmpegAvailable: s.FFmpegAvailable(),
	}
}

func (s *Service) providerInfo(ctx context.Context, id string, pc ProviderConfig) domain.MediaProviderInfo {
	if id == "social-card" {
		p, err := s.buildProvider(id, pc, "")
		if err != nil {
			return domain.MediaProviderInfo{
				ID:          id,
				DisplayName: id,
				Enabled:     pc.Enabled,
				Configured:  false,
				AuthType:    "none",
				Error:       redactSecrets(err.Error()),
			}
		}
		info := capabilitiesToDomain(p.Capabilities(), pc.Enabled, true, "")
		info.AuthType = "none"
		return info
	}

	if id == "piper" {
		p, err := s.buildProvider(id, pc, "")
		if err != nil {
			return domain.MediaProviderInfo{
				ID:          id,
				DisplayName: id,
				Enabled:     pc.Enabled,
				Configured:  false,
				AuthType:    "none",
				Error:       redactSecrets(err.Error()),
			}
		}
		st := s.piperManager().Status(ctx)
		hasVoice := false
		for _, v := range st.Voices {
			if v.Installed {
				hasVoice = true
				break
			}
		}
		configured := st.Installed && hasVoice
		errMsg := ""
		if !configured && st.Error != "" {
			errMsg = redactSecrets(st.Error)
		}
		info := capabilitiesToDomain(p.Capabilities(), pc.Enabled, configured, errMsg)
		info.AuthType = "none"
		return info
	}

	if id == "antigravity" {
		p, err := s.buildProvider(id, pc, "")
		if err != nil {
			return domain.MediaProviderInfo{
				ID:           id,
				DisplayName:  id,
				Enabled:      pc.Enabled,
				Configured:   false,
				AuthType:     "cli",
				AllowPrivate: pc.AllowPrivate,
				Error:        redactSecrets(err.Error()),
			}
		}
		caps := p.Capabilities()
		configured := false
		errMsg := ""
		if ag, ok := p.(*provider.Antigravity); ok {
			st := ag.Status(ctx)
			configured = st.Installed && st.Authenticated
			if !configured && st.Message != "" {
				errMsg = redactSecrets(st.Message)
			}
		}
		info := capabilitiesToDomain(caps, pc.Enabled, configured, errMsg)
		info.AuthType = "cli"
		return info
	}

	hasKey := false
	hasOAuth := false
	var keyErr string
	if s.opts.Secrets != nil {
		ok, err := s.opts.Secrets.HasMediaProviderKey(ctx, id)
		if err != nil {
			keyErr = redactSecrets(err.Error())
		} else {
			hasKey = ok
		}
	}
	if id == "gemini" && s.opts.GoogleOAuth != nil {
		ok, err := s.opts.GoogleOAuth.HasGoogleOAuthToken(ctx)
		if err != nil {
			if keyErr == "" && !hasKey {
				keyErr = redactSecrets(err.Error())
			}
		} else {
			hasOAuth = ok
		}
	}
	p, err := s.buildProvider(id, pc, "")
	if err != nil {
		authType := "api-key"
		switch id {
		case "custom":
			if !hasKey {
				authType = "none"
			}
		case "stub":
			authType = "none"
		case "gemini":
			if hasOAuth {
				authType = "oauth"
			}
		}
		return domain.MediaProviderInfo{
			ID:           id,
			DisplayName:  id,
			Enabled:      pc.Enabled,
			Configured:   false,
			AuthType:     authType,
			AllowPrivate: pc.AllowPrivate,
			Error:        redactSecrets(err.Error()),
		}
	}
	caps := p.Capabilities()
	configured := hasKey
	authType := "api-key"
	switch id {
	case "gemini":
		configured = hasOAuth || hasKey
		if hasOAuth {
			authType = "oauth"
		}
		if configured {
			keyErr = ""
		}
	case "custom":
		configured = strings.TrimSpace(pc.BaseURL) != ""
		if !hasKey {
			authType = "none"
		}
	case "stub":
		authType = "none"
	}
	info := capabilitiesToDomain(caps, pc.Enabled, configured, keyErr)
	info.AuthType = authType
	return info
}

func capabilitiesToDomain(caps provider.Capabilities, enabled, configured bool, errMsg string) domain.MediaProviderInfo {
	kinds := make([]domain.MediaKind, 0, len(caps.Kinds))
	for _, k := range caps.Kinds {
		mk := domain.MediaKind(k)
		if mk.Valid() {
			kinds = append(kinds, mk)
		}
	}
	return domain.MediaProviderInfo{
		ID:                   caps.ID,
		DisplayName:          caps.DisplayName,
		Enabled:              enabled,
		Configured:           configured,
		Kinds:                kinds,
		Models:               caps.Models,
		AspectRatios:         caps.AspectRatios,
		MaxDurationSeconds:   caps.MaxDurationSeconds,
		SupportsImageToVideo: caps.SupportsImageToVideo,
		SupportsVoices:       caps.SupportsVoices,
		AllowPrivate:         caps.AllowPrivate,
		Error:                errMsg,
	}
}

// SuggestPrompt builds a media prompt suggestion for a draft using the
// configured PromptSuggester.
func (s *Service) SuggestPrompt(ctx context.Context, draftID uuid.UUID, req PromptSuggestInput) (domain.MediaPromptSuggestion, error) {
	if !req.Kind.Valid() {
		return domain.MediaPromptSuggestion{}, fmt.Errorf("%w: invalid media kind %q", ErrInvalidMedia, req.Kind)
	}
	if s.st == nil {
		return domain.MediaPromptSuggestion{}, fmt.Errorf("%w: store is not configured", ErrInvalidMedia)
	}
	if s.opts.Prompts == nil {
		return domain.MediaPromptSuggestion{}, fmt.Errorf("%w: prompt suggester is not configured", provider.ErrNotConfigured)
	}
	draft, err := s.st.GetDraft(ctx, draftID)
	if err != nil {
		return domain.MediaPromptSuggestion{}, err
	}
	cfg := s.config()
	started := time.Now()
	s.log.Info("media prompt suggestion started",
		"draftId", draftID,
		"kind", req.Kind,
		"platform", draft.Platform,
		"includeVoiceover", req.IncludeVoiceover,
	)
	aspectRatio := cfg.aspectRatio(draft.Platform)
	if req.Kind == domain.MediaKindVideo && (draft.Platform == "instagram" || draft.Platform == "meta" || strings.Contains(strings.ToLower(req.Style), "reel")) {
		aspectRatio = "9:16"
	}
	res, err := s.opts.Prompts.SuggestMediaPrompt(ctx, PromptSuggestRequest{
		Draft:            *draft,
		Kind:             req.Kind,
		IncludeVoiceover: req.IncludeVoiceover,
		Style:            strings.TrimSpace(req.Style),
		AspectRatio:      aspectRatio,
		BrandVisualStyle: strings.TrimSpace(cfg.Defaults.BrandVisualStyle),
	})
	if err != nil {
		safeErrMsg := redactSecrets(err.Error())
		s.log.Warn("media prompt suggestion failed",
			"draftId", draftID,
			"kind", req.Kind,
			"durationMs", time.Since(started).Milliseconds(),
			"err", safeErrMsg,
		)
		return domain.MediaPromptSuggestion{}, &redactedError{msg: safeErrMsg, raw: err}
	}
	s.log.Info("media prompt suggestion finished",
		"draftId", draftID,
		"kind", req.Kind,
		"aspectRatio", res.AspectRatio,
		"durationMs", time.Since(started).Milliseconds(),
	)
	return res, nil
}

// Generate validates a media generation request, creates a queued MediaAsset
// row, schedules asynchronous generation within the concurrency pool, and
// returns the queued asset and job ID immediately.
func (s *Service) Generate(ctx context.Context, draftID uuid.UUID, req GenerateInput, createdBy string) (GenerateJobResult, error) {
	if s.st == nil {
		return GenerateJobResult{}, fmt.Errorf("%w: media service store is not configured", ErrInvalidMedia)
	}
	st, _, _, err := s.activeStorage(ctx)
	if err != nil {
		return GenerateJobResult{}, err
	}
	if st == nil {
		return GenerateJobResult{}, fmt.Errorf("%w: media service storage is not configured", ErrInvalidMedia)
	}
	if !req.Kind.Valid() {
		return GenerateJobResult{}, fmt.Errorf("%w: invalid media kind %q", ErrInvalidMedia, req.Kind)
	}
	req.Prompt = strings.TrimSpace(req.Prompt)
	req.Provider = strings.TrimSpace(req.Provider)
	req.Model = strings.TrimSpace(req.Model)
	req.MCPServerID = strings.TrimSpace(req.MCPServerID)
	req.MCPTool = strings.TrimSpace(req.MCPTool)
	req.NegativePrompt = strings.TrimSpace(req.NegativePrompt)
	req.AltText = strings.TrimSpace(req.AltText)
	req.AspectRatio = strings.TrimSpace(req.AspectRatio)
	req.VoiceID = strings.TrimSpace(req.VoiceID)
	req.VoiceProvider = strings.TrimSpace(req.VoiceProvider)
	req.VoiceoverScript = strings.TrimSpace(req.VoiceoverScript)
	req.ReelAudioMode = strings.TrimSpace(req.ReelAudioMode)
	// Never allow untrusted callers to pass an arbitrary server filesystem path to ffmpeg.
	if len(req.Params) > 0 {
		if _, hasVOPath := req.Params["voiceoverPath"]; hasVOPath {
			cleaned := cloneParamsMap(req.Params)
			delete(cleaned, "voiceoverPath")
			delete(cleaned, "bedPath")
			req.Params = cleaned
		} else if _, hasBedPath := req.Params["bedPath"]; hasBedPath {
			cleaned := cloneParamsMap(req.Params)
			delete(cleaned, "bedPath")
			req.Params = cleaned
		}
	}

	muxOnly := req.Kind == domain.MediaKindVideo && req.MuxWithVideo && req.Prompt == "" && req.SourceAssetID != nil && req.AttachAudioAssetID != nil
	if req.Prompt == "" && !muxOnly {
		return GenerateJobResult{}, fmt.Errorf("%w: prompt is required", ErrInvalidMedia)
	}
	if muxOnly && !s.FFmpegAvailable() {
		return GenerateJobResult{}, ErrFFmpegUnavailable
	}

	if req.AudioMode == "" {
		if req.Kind == domain.MediaKindAudio {
			req.AudioMode = domain.AudioModeTTS
		} else {
			req.AudioMode = domain.AudioModeNone
		}
	} else if !req.AudioMode.Valid() {
		return GenerateJobResult{}, fmt.Errorf("%w: invalid audio mode %q", ErrInvalidMedia, req.AudioMode)
	}

	draft, err := s.st.GetDraft(ctx, draftID)
	if err != nil {
		return GenerateJobResult{}, err
	}
	cfg := s.config()
	if err := s.checkAssetLimit(ctx, draftID, cfg); err != nil {
		return GenerateJobResult{}, err
	}
	if req.AspectRatio == "" && req.Kind != domain.MediaKindAudio {
		req.AspectRatio = cfg.aspectRatio(draft.Platform)
	}

	if req.SourceAssetID != nil {
		srcAsset, err := s.st.GetMediaAsset(ctx, *req.SourceAssetID)
		if err != nil {
			return GenerateJobResult{}, fmt.Errorf("media: load source asset: %w", err)
		}
		if srcAsset.Status != domain.MediaStatusReady {
			return GenerateJobResult{}, fmt.Errorf("%w: source asset is not ready", ErrInvalidMedia)
		}
		if muxOnly {
			if srcAsset.DraftID != draftID {
				return GenerateJobResult{}, fmt.Errorf("%w: source video asset must belong to this draft", ErrInvalidMedia)
			}
			if srcAsset.Kind != domain.MediaKindVideo {
				return GenerateJobResult{}, fmt.Errorf("%w: source asset for muxing must be a ready video asset", ErrInvalidMedia)
			}
		}
	}
	if req.AttachAudioAssetID != nil {
		audioAsset, err := s.st.GetMediaAsset(ctx, *req.AttachAudioAssetID)
		if err != nil {
			return GenerateJobResult{}, fmt.Errorf("media: load attached audio asset: %w", err)
		}
		if audioAsset.Kind != domain.MediaKindAudio || audioAsset.Status != domain.MediaStatusReady {
			return GenerateJobResult{}, fmt.Errorf("%w: attached asset must be a ready audio asset", ErrInvalidMedia)
		}
		if muxOnly && audioAsset.DraftID != draftID {
			return GenerateJobResult{}, fmt.Errorf("%w: attached audio asset must belong to this draft", ErrInvalidMedia)
		}
	}

	source, explicitProvider, mcpServerID, mcpTool := resolveGenerateSource(req)
	req.Provider = explicitProvider

	if req.AltText == "" && !muxOnly && (req.Kind == domain.MediaKindImage || req.Kind == domain.MediaKindVideo) {
		req.AltText = defaultAltText(req.Kind, req.Prompt)
	}

	jobID := uuid.NewString()
	asset := &domain.MediaAsset{
		ID:                   uuid.New(),
		DraftID:              draftID,
		Kind:                 req.Kind,
		Status:               domain.MediaStatusQueued,
		Source:               source,
		Provider:             explicitProvider,
		Model:                req.Model,
		MCPServerID:          mcpServerID,
		MCPTool:              mcpTool,
		Prompt:               req.Prompt,
		NegativePrompt:       req.NegativePrompt,
		AltText:              req.AltText,
		AspectRatio:          req.AspectRatio,
		VoiceID:              req.VoiceID,
		AudioMode:            req.AudioMode,
		SourceAssetID:        req.SourceAssetID,
		AttachedAudioAssetID: req.AttachAudioAssetID,
		Selected:             false,
		JobID:                jobID,
		CreatedBy:            createdBy,
	}
	if err := s.st.CreateMediaAsset(ctx, asset); err != nil {
		return GenerateJobResult{}, err
	}
	asset.ProgressPct = 0
	s.logStepProgress(*asset, "queued", "info", "Auftrag in Warteschlange eingereiht", 0, 0, 0)

	s.closeMu.Lock()
	closed := s.closed
	if !closed {
		s.wg.Add(1)
	}
	s.closeMu.Unlock()
	if closed {
		_, _ = s.st.UpdateMediaAssetStatus(context.WithoutCancel(ctx), asset.ID, domain.MediaStatusFailed, "media service shutting down")
		asset.Status = domain.MediaStatusFailed
		asset.Error = "media service shutting down"
		s.logStep(*asset, "failed", "error", "Abgebrochen: Dienst wird beendet", 0)
		return GenerateJobResult{}, context.Canceled
	}

	go func(reqCopy GenerateInput, assetCopy domain.MediaAsset, isMuxOnly bool) {
		defer s.wg.Done()
		s.runGenerate(reqCopy, assetCopy, isMuxOnly)
	}(req, *asset, muxOnly)

	s.tracker().Enrich(asset)
	return GenerateJobResult{
		Asset: *asset,
		JobID: jobID,
	}, nil
}

func resolveGenerateSource(req GenerateInput) (source domain.MediaSource, explicitProvider, mcpServerID, mcpTool string) {
	if req.Kind == domain.MediaKindVideo && req.MuxWithVideo && req.Prompt == "" && req.SourceAssetID != nil && req.AttachAudioAssetID != nil {
		return domain.MediaSourceMux, "", "", ""
	}
	if req.MCPServerID != "" && req.MCPTool != "" {
		return domain.MediaSourceMCP, "mcp:" + req.MCPServerID + ":" + req.MCPTool, req.MCPServerID, req.MCPTool
	}
	if sid, tool, ok := provider.ParseMCPTarget(req.Provider); ok {
		return domain.MediaSourceMCP, req.Provider, sid, tool
	}
	return domain.MediaSourceAI, req.Provider, "", ""
}

// stageContext derives a child context bounded by the parent's remaining
// deadline minus reserve headroom (halving remaining time when already tight)
// and optionally capped at maxDur. This keeps TTS + capture + encode + mux +
// storage within the overall job budget.
func stageContext(parent context.Context, maxDur, reserve time.Duration) (context.Context, context.CancelFunc) {
	deadline, ok := parent.Deadline()
	if !ok {
		if maxDur > 0 {
			return context.WithTimeout(parent, maxDur)
		}
		return context.WithCancel(parent)
	}
	remaining := time.Until(deadline)
	if remaining <= 0 {
		return context.WithDeadline(parent, deadline)
	}
	budget := remaining
	if reserve > 0 {
		if remaining > reserve {
			budget = remaining - reserve
		} else {
			budget = remaining / 2
		}
	}
	if maxDur > 0 && budget > maxDur {
		budget = maxDur
	}
	if budget <= 0 {
		budget = remaining
	}
	return context.WithTimeout(parent, budget)
}

func (s *Service) runGenerate(req GenerateInput, asset domain.MediaAsset, muxOnly bool) {
	select {
	case s.sem <- struct{}{}:
		defer func() { <-s.sem }()
	case <-s.baseCtx.Done():
		_, _ = s.st.UpdateMediaAssetStatus(context.WithoutCancel(s.baseCtx), asset.ID, domain.MediaStatusFailed, "generation canceled during shutdown")
		asset.Status = domain.MediaStatusFailed
		asset.Error = "generation canceled during shutdown"
		s.logStep(asset, "failed", "error", "Abgebrochen: Dienst wird beendet", 0)
		s.recordGeneration(asset.Kind, asset.Source, "error", 0)
		return
	}

	started := time.Now()
	jobTimeout := 2 * time.Minute
	if muxOnly || req.Kind == domain.MediaKindVideo {
		jobTimeout = 5 * time.Minute
	}
	ctx, cancel := context.WithTimeout(s.baseCtx, jobTimeout)
	defer cancel()
	if _, err := s.st.UpdateMediaAssetStatus(ctx, asset.ID, domain.MediaStatusGenerating, ""); err != nil {
		msg := redactSecrets(err.Error())
		s.log.Warn("mark media asset generating failed", "assetId", asset.ID, "err", msg)
		_, _ = s.st.UpdateMediaAssetStatus(context.WithoutCancel(ctx), asset.ID, domain.MediaStatusFailed, msg)
		asset.Status = domain.MediaStatusFailed
		asset.Error = msg
		s.logStep(asset, "failed", "error", fmt.Sprintf("Statuswechsel fehlgeschlagen: %s", msg), time.Since(started))
		s.recordGeneration(asset.Kind, asset.Source, "error", time.Since(started))
		return
	}
	asset.Status = domain.MediaStatusGenerating
	asset.ProgressPct = 5
	s.logStepProgress(asset, "starting", "info", "Verarbeitung gestartet (Worker-Slot erhalten)", time.Since(started), 5, 0)

	cfg := s.config()
	s.syncMCPConfig()

	var (
		out         provider.Output
		secretsUsed []string
		err         error
	)

	if muxOnly {
		asset.ProgressPct = 10
		s.logStepProgress(asset, "muxing", "info", "Video und Audio werden mit ffmpeg zusammengeführt …", time.Since(started), 10, 0)
		muxCtx, muxCancel := stageContext(ctx, DefaultMuxTimeout, 15*time.Second)
		out, err = s.runMuxOnly(muxCtx, asset.DraftID, req, cfg)
		muxCancel()
	} else {
		s.logStepProgress(asset, "auth", "info", "Anbieter und Zugangsdaten werden geladen …", time.Since(started), 5, 0)
		var reg *provider.Registry
		reg, secretsUsed, err = s.buildRegistry(ctx, cfg)
		if err == nil {
			target := req.Provider
			if target == "" {
				target = "auto"
			}
			if req.Model != "" {
				target = target + "/" + req.Model
			}
			asset.ProgressPct = 10
			// Voice-first pipeline for social-card Reels: synthesize TTS BEFORE rendering
			// so Reel duration and lower-third captions match the speaker precisely.
			var preAudio *provider.Output
			effectiveMode := effectiveReelAudioMode(req, cfg)
			wantAttachMux := req.Kind == domain.MediaKindVideo && req.AttachAudioAssetID != nil && (req.MuxWithVideo || cfg.Defaults.AutoMuxAudioWithVideo)
			wantInlineVO := req.Kind == domain.MediaKindVideo && req.AttachAudioAssetID == nil &&
				strings.TrimSpace(req.VoiceoverScript) != "" && shouldSynthesizeInlineVoiceover(effectiveMode) && s.FFmpegAvailable()
			if wantInlineVO && isSocialCardVideoRequest(req, cfg) {
				s.logStepProgress(asset, "voiceover", "info", "Voiceover wird vor dem Rendering erzeugt (Timing & Untertitel-Sync) …", time.Since(started), 12, 0, secretsUsed...)
				ttsCtx, ttsCancel := stageContext(ctx, 45*time.Second, 210*time.Second)
				audioOut, script, aerr := s.synthesizeVoiceoverTrack(ttsCtx, reg, req, cfg)
				ttsCancel()
				if aerr != nil {
					s.logStepProgress(asset, "voiceover", "warn", fmt.Sprintf("Vorab-Voiceover übersprungen: %s", redactSecrets(aerr.Error(), secretsUsed...)), time.Since(started), 15, 0, secretsUsed...)
				} else if audioOut != nil {
					preAudio = audioOut
					probeCtx, probeCancel := stageContext(ctx, DefaultProbeTimeout, 180*time.Second)
					audioDur := s.muxer.ProbeAudioDurationSecs(probeCtx, audioOut.Data, audioOut.MIMEType)
					probeCancel()
					params := cloneParamsMap(req.Params)
					// Inline voiceover mux immediately follows; skip encoding a throwaway silent AAC track.
					params["skipSilentAudio"] = true
					if audioDur > 0.5 {
						targetDur := audioDur + 0.35 + 1.60
						if targetDur < 10.0 {
							targetDur = 10.0
						} else if targetDur > 25.0 {
							targetDur = 25.0
						}
						params["targetDurationSecs"] = targetDur
						params["voiceoverCaptions"] = script
						params["voiceoverLeadInSecs"] = 0.35
						params["voiceoverDurationSecs"] = audioDur
					}
					req.Params = params
				}
			}
			s.logStepProgress(asset, "generating", "info", fmt.Sprintf("Anfrage an %s gesendet – warte auf Antwort …", target), time.Since(started), 15, 0, secretsUsed...)
			var assetMu sync.Mutex
			genReserve := 15 * time.Second
			if wantAttachMux || wantInlineVO {
				genReserve = 75 * time.Second
			}
			genParent, genCancel := stageContext(ctx, 0, genReserve)
			genCtx := s.withAssetProgress(genParent, &asset, &assetMu, started, secretsUsed)
			out, err = s.invokeRegistry(genCtx, reg, req, cfg)
			genCancel()
			if err == nil && wantAttachMux {
				if asset.ProgressPct < 95 {
					asset.ProgressPct = 95
				}
				s.logStepProgress(asset, "muxing", "info", "Optionales Audio-Muxing mit ffmpeg …", time.Since(started), asset.ProgressPct, 0, secretsUsed...)
				muxCtx, muxCancel := stageContext(ctx, DefaultMuxTimeout, 15*time.Second)
				muxed, muxErr := s.tryMuxGeneratedVideo(muxCtx, out, *req.AttachAudioAssetID, cfg)
				muxCancel()
				if muxErr != nil {
					s.logStepProgress(asset, "muxing", "warn", fmt.Sprintf("Optionales Muxing übersprungen: %s", redactSecrets(muxErr.Error(), secretsUsed...)), time.Since(started), asset.ProgressPct, 0, secretsUsed...)
				} else if muxed != nil {
					out = *muxed
				}
			} else if err == nil && wantInlineVO {
				if asset.ProgressPct < 95 {
					asset.ProgressPct = 95
				}
				useBed := strings.EqualFold(effectiveMode, "voiceover_bed")
				if useBed {
					s.logStepProgress(asset, "muxing", "info", "Voiceover + sanftes Musikbett (Sidechain-Ducking, -14 LUFS) …", time.Since(started), asset.ProgressPct, 0, secretsUsed...)
				} else {
					s.logStepProgress(asset, "muxing", "info", "Voiceover wird mit ffmpeg Studio-Polish (-14 LUFS) gemuxt …", time.Since(started), asset.ProgressPct, 0, secretsUsed...)
				}
				muxCtx, muxCancel := stageContext(ctx, DefaultMuxTimeout, 15*time.Second)
				var muxed *provider.Output
				var muxErr error
				if preAudio != nil {
					muxed, muxErr = s.muxSynthesizedVoiceover(muxCtx, out, *preAudio, useBed, cfg)
				} else {
					muxed, muxErr = s.trySynthesizeAndMuxVoiceover(muxCtx, reg, out, req, cfg)
				}
				muxCancel()
				if muxErr != nil {
					s.logStepProgress(asset, "muxing", "warn", fmt.Sprintf("Optionales Voiceover übersprungen: %s", redactSecrets(muxErr.Error(), secretsUsed...)), time.Since(started), asset.ProgressPct, 0, secretsUsed...)
				} else if muxed != nil {
					out = *muxed
				}
			}
		}
	}

	if err != nil {
		msg := redactSecrets(err.Error(), secretsUsed...)
		asset.Status = domain.MediaStatusFailed
		asset.Error = msg
		s.logStep(asset, "failed", "error", fmt.Sprintf("Fehlgeschlagen: %s", msg), time.Since(started), secretsUsed...)
		if _, uerr := s.st.UpdateMediaAssetStatus(context.WithoutCancel(ctx), asset.ID, domain.MediaStatusFailed, msg); uerr != nil {
			s.log.Warn("mark media asset failed error", "assetId", asset.ID, "err", redactSecrets(uerr.Error(), secretsUsed...))
		}
		s.recordGeneration(asset.Kind, asset.Source, "error", time.Since(started))
		return
	}

	if maxBytes := cfg.maxBytesForKind(req.Kind); maxBytes > 0 && int64(len(out.Data)) > maxBytes {
		msg := fmt.Sprintf("%s: %d bytes exceeds %s limit of %d bytes", ErrTooLarge.Error(), len(out.Data), req.Kind, maxBytes)
		asset.Status = domain.MediaStatusFailed
		asset.Error = msg
		s.logStep(asset, "failed", "error", fmt.Sprintf("Dateilimit überschritten: %s", msg), time.Since(started), secretsUsed...)
		_, _ = s.st.UpdateMediaAssetStatus(context.WithoutCancel(ctx), asset.ID, domain.MediaStatusFailed, msg)
		s.recordGeneration(asset.Kind, asset.Source, "error", time.Since(started))
		return
	}

	asset.ProgressPct = 96
	s.logStepProgress(asset, "storing", "info", fmt.Sprintf("Medium wird geprüft und gespeichert (%d Bytes, %s) …", len(out.Data), out.MIMEType), time.Since(started), 96, 0, secretsUsed...)
	meta, inspectErr := InspectMedia(out.Data)
	if inspectErr != nil {
		msg := redactSecrets(inspectErr.Error(), secretsUsed...)
		asset.Status = domain.MediaStatusFailed
		asset.Error = msg
		s.logStep(asset, "failed", "error", fmt.Sprintf("Mediendaten ungültig: %s", msg), time.Since(started), secretsUsed...)
		_, _ = s.st.UpdateMediaAssetStatus(context.WithoutCancel(ctx), asset.ID, domain.MediaStatusFailed, msg)
		s.recordGeneration(asset.Kind, asset.Source, "error", time.Since(started))
		return
	}
	if meta.Kind != req.Kind {
		msg := fmt.Sprintf("%s: detected %s (%s) does not match requested kind %s", ErrUnsupportedMIME.Error(), meta.MIMEType, meta.Kind, req.Kind)
		asset.Status = domain.MediaStatusFailed
		asset.Error = msg
		s.logStep(asset, "failed", "error", fmt.Sprintf("Medientyp stimmt nicht überein: %s", msg), time.Since(started), secretsUsed...)
		_, _ = s.st.UpdateMediaAssetStatus(context.WithoutCancel(ctx), asset.ID, domain.MediaStatusFailed, msg)
		s.recordGeneration(asset.Kind, asset.Source, "error", time.Since(started))
		return
	}
	ext := ExtensionForMIME(meta.MIMEType)
	if ext == "" {
		ext = ".bin"
	}
	key := buildStorageKey(asset.DraftID, asset.ID, ext)
	activeSt, _, _, err := s.activeStorage(ctx)
	if err != nil || activeSt == nil {
		if err == nil {
			err = fmt.Errorf("%w: media storage is not configured", ErrInvalidMedia)
		}
		msg := redactSecrets(err.Error(), secretsUsed...)
		asset.Status = domain.MediaStatusFailed
		asset.Error = msg
		s.logStep(asset, "failed", "error", fmt.Sprintf("Speicher nicht bereit: %s", msg), time.Since(started), secretsUsed...)
		_, _ = s.st.UpdateMediaAssetStatus(context.WithoutCancel(ctx), asset.ID, domain.MediaStatusFailed, msg)
		s.recordGeneration(asset.Kind, asset.Source, "error", time.Since(started))
		return
	}
	stored, err := activeSt.Put(ctx, key, req.Kind, out.Data)
	if err != nil {
		msg := redactSecrets(err.Error(), secretsUsed...)
		asset.Status = domain.MediaStatusFailed
		asset.Error = msg
		s.logStep(asset, "failed", "error", fmt.Sprintf("Speichern fehlgeschlagen: %s", msg), time.Since(started), secretsUsed...)
		_, _ = s.st.UpdateMediaAssetStatus(context.WithoutCancel(ctx), asset.ID, domain.MediaStatusFailed, msg)
		s.recordGeneration(asset.Kind, asset.Source, "error", time.Since(started))
		return
	}

	width := out.Width
	if width <= 0 {
		width = stored.Width
	}
	height := out.Height
	if height <= 0 {
		height = stored.Height
	}
	durationMS := out.DurationMS
	if durationMS <= 0 {
		durationMS = stored.DurationMS
	}
	_, err = s.st.UpdateMediaAssetResult(context.WithoutCancel(ctx), asset.ID, store.MediaAssetResult{
		Status:     domain.MediaStatusReady,
		StorageKey: stored.Key,
		MIMEType:   stored.MIMEType,
		SizeBytes:  stored.SizeBytes,
		Width:      width,
		Height:     height,
		DurationMS: durationMS,
		SHA256:     stored.SHA256,
	})
	if err != nil {
		noCancel := context.WithoutCancel(ctx)
		_ = activeSt.Delete(noCancel, stored.Key)
		msg := redactSecrets(err.Error(), secretsUsed...)
		_, _ = s.st.UpdateMediaAssetStatus(noCancel, asset.ID, domain.MediaStatusFailed, msg)
		s.log.Warn("persist media asset result failed", "assetId", asset.ID, "err", msg)
		asset.Status = domain.MediaStatusFailed
		asset.Error = msg
		s.logStep(asset, "failed", "error", "Ergebnis konnte nicht in der Datenbank gespeichert werden", time.Since(started), secretsUsed...)
		s.recordGeneration(asset.Kind, asset.Source, "error", time.Since(started))
		return
	}
	asset.ProgressPct = 98
	s.logStepProgress(asset, "syncing", "info", "Entwurf wird mit dem Medium aktualisiert …", time.Since(started), 98, 0, secretsUsed...)
	bgCtx := context.WithoutCancel(ctx)
	if !asset.Selected {
		s.autoSelectMu.Lock()
		hasSel, selErr := s.hasSelectedReadyAsset(bgCtx, asset.DraftID, asset.ID)
		if selErr != nil {
			s.log.Warn("check selected media assets failed; skipping auto-select", "assetId", asset.ID, "draftId", asset.DraftID, "err", redactSecrets(selErr.Error(), secretsUsed...))
		} else if !hasSel {
			if _, err := s.st.UpdateMediaAssetMeta(bgCtx, asset.ID, store.MediaAssetMeta{
				AltText:   asset.AltText,
				Selected:  true,
				SortOrder: asset.SortOrder,
			}); err == nil {
				asset.Selected = true
			} else {
				s.log.Warn("auto-select first ready media asset failed", "assetId", asset.ID, "draftId", asset.DraftID, "err", redactSecrets(err.Error(), secretsUsed...))
			}
		}
		s.autoSelectMu.Unlock()
	}
	if err := s.st.SyncDraftMedia(bgCtx, asset.DraftID); err != nil {
		s.log.Warn("sync draft media failed", "draftId", asset.DraftID, "err", redactSecrets(err.Error(), secretsUsed...))
	}
	asset.Status = domain.MediaStatusReady
	asset.Error = ""
	asset.ProgressPct = 100
	elapsed := time.Since(started)
	s.logStepProgress(asset, "ready", "info", fmt.Sprintf("Fertiggestellt in %.1f s (%d Bytes, %s)", elapsed.Seconds(), stored.SizeBytes, stored.MIMEType), elapsed, 100, 0, secretsUsed...)
	s.recordGeneration(asset.Kind, asset.Source, "ok", elapsed)
}

func (s *Service) loadSourceImage(ctx context.Context, cfg Config, id uuid.UUID) ([]byte, string, error) {
	srcAsset, err := s.st.GetMediaAsset(ctx, id)
	if err != nil {
		return nil, "", fmt.Errorf("media: load source asset: %w", err)
	}
	if srcAsset.Kind != domain.MediaKindImage {
		return nil, "", fmt.Errorf("%w: source asset must be an image", ErrInvalidMedia)
	}
	activeSt, _, _, err := s.activeStorage(ctx)
	if err != nil || activeSt == nil {
		if err == nil {
			err = fmt.Errorf("%w: media storage is not configured", ErrInvalidMedia)
		}
		return nil, "", err
	}
	maxBytes := cfg.maxBytesForKind(srcAsset.Kind)
	data, err := activeSt.Read(ctx, srcAsset.StorageKey, maxBytes)
	if err != nil {
		return nil, "", fmt.Errorf("media: read source asset: %w", err)
	}
	return data, srcAsset.MIMEType, nil
}

func (s *Service) invokeRegistry(ctx context.Context, reg *provider.Registry, req GenerateInput, cfg Config) (provider.Output, error) {
	switch req.Kind {
	case domain.MediaKindImage:
		ir := provider.ImageRequest{
			Prompt:         req.Prompt,
			NegativePrompt: req.NegativePrompt,
			Model:          req.Model,
			AspectRatio:    req.AspectRatio,
			Params:         req.Params,
		}
		if req.SourceAssetID != nil {
			data, mime, err := s.loadSourceImage(ctx, cfg, *req.SourceAssetID)
			if err != nil {
				return provider.Output{}, err
			}
			ir.SourceImage = data
			ir.SourceMIME = mime
		}
		return reg.GenerateImageWithFallback(ctx, req.Provider, ir)
	case domain.MediaKindVideo:
		vr := provider.VideoRequest{
			Prompt:          req.Prompt,
			NegativePrompt:  req.NegativePrompt,
			Model:           req.Model,
			AspectRatio:     req.AspectRatio,
			DurationSeconds: req.DurationSeconds,
			Params:          req.Params,
		}
		if isSocialCardVideoRequest(req, cfg) {
			params := cloneParamsMap(vr.Params)
			skipSilent, _ := params["skipSilentAudio"].(bool)
			// Never allow untrusted params to inject a local filesystem path into ffmpeg.
			delete(params, "voiceoverPath")
			delete(params, "bedPath")
			delete(params, "skipSilentAudio")
			rawMode := strings.TrimSpace(req.ReelAudioMode)
			if rawMode == "" {
				if existing, ok := params["reelAudioMode"].(string); ok {
					rawMode = strings.TrimSpace(existing)
				}
			}
			if rawMode == "" {
				rawMode = strings.TrimSpace(cfg.Defaults.ReelAudioMode)
			}
			resolvedMode := normalizeSocialCardReelAudioMode(rawMode, false)
			if skipSilent && resolvedMode == "silent" {
				resolvedMode = string(card.ReelAudioNone)
			}
			params["reelAudioMode"] = resolvedMode
			vr.Params = params
		}
		if req.SourceAssetID != nil {
			data, mime, err := s.loadSourceImage(ctx, cfg, *req.SourceAssetID)
			if err != nil {
				return provider.Output{}, err
			}
			vr.SourceImage = data
			vr.SourceMIME = mime
		}
		return reg.GenerateVideoWithFallback(ctx, req.Provider, vr)
	case domain.MediaKindAudio:
		mode := string(req.AudioMode)
		if mode == "" || mode == string(domain.AudioModeNone) {
			mode = provider.AudioTTS
		}
		voiceID := strings.TrimSpace(req.VoiceID)
		if voiceID == "" && strings.EqualFold(strings.TrimSpace(req.Provider), "piper") {
			voiceID = strings.TrimSpace(cfg.Defaults.DefaultVoiceID)
		}
		return reg.GenerateAudioWithFallback(ctx, req.Provider, provider.AudioRequest{
			Prompt:          req.Prompt,
			Text:            req.Prompt,
			Model:           req.Model,
			Mode:            mode,
			VoiceID:         voiceID,
			DurationSeconds: req.DurationSeconds,
			Params:          req.Params,
		})
	default:
		return provider.Output{}, fmt.Errorf("%w: unsupported kind %q", ErrInvalidMedia, req.Kind)
	}
}

func (s *Service) runMuxOnly(ctx context.Context, draftID uuid.UUID, req GenerateInput, cfg Config) (provider.Output, error) {
	if !s.FFmpegAvailable() {
		s.recordMux("error")
		return provider.Output{}, ErrFFmpegUnavailable
	}
	videoAsset, err := s.st.GetMediaAsset(ctx, *req.SourceAssetID)
	if err != nil {
		s.recordMux("error")
		return provider.Output{}, err
	}
	if videoAsset.DraftID != draftID || videoAsset.Kind != domain.MediaKindVideo || videoAsset.Status != domain.MediaStatusReady {
		s.recordMux("error")
		return provider.Output{}, fmt.Errorf("%w: source asset must be a ready video asset belonging to this draft", ErrInvalidMedia)
	}
	audioAsset, err := s.st.GetMediaAsset(ctx, *req.AttachAudioAssetID)
	if err != nil {
		s.recordMux("error")
		return provider.Output{}, err
	}
	if audioAsset.DraftID != draftID || audioAsset.Kind != domain.MediaKindAudio || audioAsset.Status != domain.MediaStatusReady {
		s.recordMux("error")
		return provider.Output{}, fmt.Errorf("%w: attached asset must be a ready audio asset belonging to this draft", ErrInvalidMedia)
	}
	activeSt, _, _, err := s.activeStorage(ctx)
	if err != nil || activeSt == nil {
		if err == nil {
			err = fmt.Errorf("%w: media storage is not configured", ErrInvalidMedia)
		}
		s.recordMux("error")
		return provider.Output{}, err
	}
	tmpDir, err := os.MkdirTemp("", "zenitcast-mux-*")
	if err != nil {
		s.recordMux("error")
		return provider.Output{}, fmt.Errorf("media: create mux temp dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	videoPath, err := materializeAssetPath(ctx, activeSt, videoAsset, tmpDir, "video", cfg.maxBytesForKind(domain.MediaKindVideo))
	if err != nil {
		s.recordMux("error")
		return provider.Output{}, err
	}
	audioPath, err := materializeAssetPath(ctx, activeSt, audioAsset, tmpDir, "audio", cfg.maxBytesForKind(domain.MediaKindAudio))
	if err != nil {
		s.recordMux("error")
		return provider.Output{}, err
	}

	outPath := filepath.Join(tmpDir, "muxed.mp4")
	if err := s.muxer.MuxVoiceover(ctx, videoPath, audioPath, outPath, defaultVoiceoverMuxOptions()); err != nil {
		s.recordMux("error")
		return provider.Output{}, err
	}
	data, err := readBoundedFile(outPath, cfg.maxBytesForKind(domain.MediaKindVideo))
	if err != nil {
		s.recordMux("error")
		return provider.Output{}, err
	}
	durationMS := videoAsset.DurationMS
	if s.muxer.ProbeAvailable() {
		if d, perr := s.muxer.ProbeDuration(ctx, outPath); perr == nil && d > 0 {
			durationMS = d.Milliseconds()
		}
	}
	s.recordMux("ok")
	return provider.Output{
		Kind:       provider.KindVideo,
		Data:       data,
		MIMEType:   "video/mp4",
		Width:      videoAsset.Width,
		Height:     videoAsset.Height,
		DurationMS: durationMS,
		Provider:   "ffmpeg",
		Extension:  ".mp4",
	}, nil
}

// tryMuxGeneratedVideo combines a freshly generated video payload with an
// existing ready audio asset when ffmpeg is available. Returning (nil, nil)
// means ffmpeg is unavailable and callers should keep the original video.
func (s *Service) tryMuxGeneratedVideo(ctx context.Context, video provider.Output, audioAssetID uuid.UUID, cfg Config) (*provider.Output, error) {
	if !s.FFmpegAvailable() {
		return nil, nil
	}
	audioAsset, err := s.st.GetMediaAsset(ctx, audioAssetID)
	if err != nil {
		s.recordMux("error")
		return nil, err
	}
	if audioAsset.Kind != domain.MediaKindAudio || audioAsset.Status != domain.MediaStatusReady {
		s.recordMux("error")
		return nil, fmt.Errorf("%w: attached audio asset is not ready", ErrInvalidMedia)
	}
	activeSt, _, _, err := s.activeStorage(ctx)
	if err != nil || activeSt == nil {
		if err == nil {
			err = fmt.Errorf("%w: media storage is not configured", ErrInvalidMedia)
		}
		s.recordMux("error")
		return nil, err
	}

	tmpDir, err := os.MkdirTemp("", "zenitcast-mux-*")
	if err != nil {
		s.recordMux("error")
		return nil, fmt.Errorf("media: create mux temp dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	audioPath, err := materializeAssetPath(ctx, activeSt, audioAsset, tmpDir, "audio", cfg.maxBytesForKind(domain.MediaKindAudio))
	if err != nil {
		s.recordMux("error")
		return nil, err
	}

	inExt := ExtensionForMIME(video.MIMEType)
	if inExt == "" {
		inExt = ".mp4"
	}
	videoPath := filepath.Join(tmpDir, "input"+inExt)
	if err := os.WriteFile(videoPath, video.Data, 0o600); err != nil {
		s.recordMux("error")
		return nil, fmt.Errorf("media: write temp video: %w", err)
	}
	outPath := filepath.Join(tmpDir, "muxed.mp4")
	if err := s.muxer.MuxVoiceover(ctx, videoPath, audioPath, outPath, defaultVoiceoverMuxOptions()); err != nil {
		s.recordMux("error")
		return nil, err
	}
	muxedData, err := readBoundedFile(outPath, cfg.maxBytesForKind(domain.MediaKindVideo))
	if err != nil {
		s.recordMux("error")
		return nil, err
	}
	s.recordMux("ok")
	out := video
	out.Data = muxedData
	out.MIMEType = "video/mp4"
	out.Extension = ".mp4"
	if s.muxer.ProbeAvailable() {
		if d, perr := s.muxer.ProbeDuration(ctx, outPath); perr == nil && d > 0 {
			out.DurationMS = d.Milliseconds()
		}
	}
	return &out, nil
}

func effectiveReelAudioMode(req GenerateInput, cfg Config) string {
	rawMode := strings.TrimSpace(req.ReelAudioMode)
	if rawMode == "" && len(req.Params) > 0 {
		if existing, ok := req.Params["reelAudioMode"].(string); ok {
			rawMode = strings.TrimSpace(existing)
		}
	}
	if rawMode == "" {
		rawMode = strings.TrimSpace(cfg.Defaults.ReelAudioMode)
	}
	return strings.ToLower(strings.TrimSpace(rawMode))
}

func (s *Service) synthesizeVoiceoverTrack(ctx context.Context, reg *provider.Registry, req GenerateInput, cfg Config) (*provider.Output, string, error) {
	if !s.FFmpegAvailable() || reg == nil {
		return nil, "", nil
	}
	script := provider.TrimSpeechToWordBudget(provider.NormalizeGermanSpeechText(req.VoiceoverScript), 45)
	if script == "" {
		return nil, "", nil
	}
	voiceID := strings.TrimSpace(req.VoiceID)
	if voiceID == "" && strings.EqualFold(strings.TrimSpace(req.VoiceProvider), "piper") {
		voiceID = strings.TrimSpace(cfg.Defaults.DefaultVoiceID)
	}
	audioParams := map[string]any{"voice_preset": "reel_energetic"}
	if theme := strings.ToLower(strings.TrimSpace(fmt.Sprint(req.Params["seasonalTheme"]))); theme != "" && theme != "<nil>" {
		audioParams["voice_preset"] = "event_festive"
	}
	audioOut, err := reg.GenerateAudioWithFallback(ctx, strings.TrimSpace(req.VoiceProvider), provider.AudioRequest{
		Prompt:  script,
		Text:    script,
		Mode:    provider.AudioTTS,
		VoiceID: voiceID,
		Params:  audioParams,
	})
	if err != nil {
		return nil, "", err
	}
	if len(audioOut.Data) == 0 {
		return nil, "", fmt.Errorf("%w: generated voiceover audio is empty", ErrInvalidMedia)
	}
	return &audioOut, script, nil
}

func (s *Service) muxSynthesizedVoiceover(ctx context.Context, video, audioOut provider.Output, withBed bool, cfg Config) (*provider.Output, error) {
	tmpDir, err := os.MkdirTemp("", "zenitcast-mux-*")
	if err != nil {
		s.recordMux("error")
		return nil, fmt.Errorf("media: create mux temp dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	inExt := ExtensionForMIME(video.MIMEType)
	if inExt == "" {
		inExt = ".mp4"
	}
	videoPath := filepath.Join(tmpDir, "input"+inExt)
	if err := os.WriteFile(videoPath, video.Data, 0o600); err != nil {
		s.recordMux("error")
		return nil, fmt.Errorf("media: write temp video: %w", err)
	}
	audioExt := audioOut.Extension
	if audioExt == "" {
		audioExt = ExtensionForMIME(audioOut.MIMEType)
	}
	if audioExt == "" {
		audioExt = ".wav"
	}
	audioPath := filepath.Join(tmpDir, "voiceover"+audioExt)
	if err := os.WriteFile(audioPath, audioOut.Data, 0o600); err != nil {
		s.recordMux("error")
		return nil, fmt.Errorf("media: write temp voiceover audio: %w", err)
	}
	muxOpts := defaultVoiceoverMuxOptions()
	if withBed {
		bedDur := 25.0
		if s.muxer.ProbeAvailable() {
			if vd, verr := s.muxer.ProbeDuration(ctx, videoPath); verr == nil && vd > 0 {
				bedDur = vd.Seconds() + 0.5
			}
		}
		bedPath := filepath.Join(tmpDir, "ambient-bed.wav")
		if berr := card.WriteCleanAmbientWAV(bedPath, bedDur); berr == nil {
			muxOpts.BedPath = bedPath
			muxOpts.BedGainDB = -25.0
		}
	}
	outPath := filepath.Join(tmpDir, "muxed.mp4")
	if err := s.muxer.MuxVoiceover(ctx, videoPath, audioPath, outPath, muxOpts); err != nil {
		s.recordMux("error")
		return nil, err
	}
	muxedData, err := readBoundedFile(outPath, cfg.maxBytesForKind(domain.MediaKindVideo))
	if err != nil {
		s.recordMux("error")
		return nil, err
	}
	s.recordMux("ok")
	out := video
	out.Data = muxedData
	out.MIMEType = "video/mp4"
	out.Extension = ".mp4"
	if s.muxer.ProbeAvailable() {
		if d, perr := s.muxer.ProbeDuration(ctx, outPath); perr == nil && d > 0 {
			out.DurationMS = d.Milliseconds()
		}
	}
	return &out, nil
}

func (s *Service) trySynthesizeAndMuxVoiceover(ctx context.Context, reg *provider.Registry, video provider.Output, req GenerateInput, cfg Config) (*provider.Output, error) {
	audioOut, _, err := s.synthesizeVoiceoverTrack(ctx, reg, req, cfg)
	if err != nil || audioOut == nil {
		return nil, err
	}
	useBed := strings.EqualFold(effectiveReelAudioMode(req, cfg), "voiceover_bed")
	return s.muxSynthesizedVoiceover(ctx, video, *audioOut, useBed, cfg)
}

func defaultVoiceoverMuxOptions() MuxVoiceoverOptions {
	return MuxVoiceoverOptions{
		Loudnorm:          true,
		StudioPolish:      true,
		LeadInMS:          350,
		MaxTempo:          1.15,
		TargetLUFS:        -14.0,
		KeepVideoDuration: true,
	}
}

func materializeAssetPath(ctx context.Context, activeSt Storage, asset *domain.MediaAsset, tmpDir, name string, maxBytes int64) (string, error) {
	if activeSt == nil {
		return "", fmt.Errorf("%w: media storage is not configured", ErrInvalidMedia)
	}
	if asset == nil || strings.TrimSpace(asset.StorageKey) == "" {
		return "", fmt.Errorf("%w: asset has no storage key", ErrInvalidMedia)
	}
	if p, err := activeSt.Path(asset.StorageKey); err == nil && strings.TrimSpace(p) != "" {
		if info, statErr := os.Stat(p); statErr == nil && !info.IsDir() {
			return p, nil
		}
	}
	data, err := activeSt.Read(ctx, asset.StorageKey, maxBytes)
	if err != nil {
		return "", fmt.Errorf("media: read asset %s for mux: %w", asset.ID, err)
	}
	ext := ExtensionForMIME(asset.MIMEType)
	if ext == "" {
		ext = filepath.Ext(asset.StorageKey)
	}
	if ext == "" {
		ext = ".bin"
	}
	dest := filepath.Join(tmpDir, name+ext)
	if err := os.WriteFile(dest, data, 0o600); err != nil {
		return "", fmt.Errorf("media: materialize temp asset %s: %w", name, err)
	}
	return dest, nil
}

func isSocialCardVideoRequest(req GenerateInput, cfg Config) bool {
	if strings.EqualFold(strings.TrimSpace(req.Provider), "social-card") {
		return true
	}
	model := strings.TrimSpace(req.Model)
	if strings.EqualFold(model, "zenit-reel-v1") || strings.EqualFold(model, "zenit-browser-reel-v1") {
		return true
	}
	if strings.TrimSpace(req.Provider) == "" && len(cfg.Routing.Video) > 0 && strings.EqualFold(strings.TrimSpace(cfg.Routing.Video[0]), "social-card") {
		return true
	}
	return false
}

func normalizeSocialCardReelAudioMode(rawMode string, hasVoiceoverPath bool) string {
	switch strings.ToLower(strings.TrimSpace(rawMode)) {
	case "ambient":
		return "ambient"
	case "voiceover", "voiceover_bed":
		if hasVoiceoverPath {
			return "voiceover"
		}
		return "silent"
	case "", "silent", "silence":
		return "silent"
	default:
		return "silent"
	}
}

func shouldSynthesizeInlineVoiceover(reelAudioMode string) bool {
	switch strings.ToLower(strings.TrimSpace(reelAudioMode)) {
	case "", "voiceover", "voiceover_bed":
		return true
	default:
		return false
	}
}

func cloneParamsMap(in map[string]any) map[string]any {
	out := make(map[string]any, len(in)+1)
	for k, v := range in {
		out[k] = v
	}
	return out
}

func readBoundedFile(path string, maxBytes int64) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if maxBytes > 0 && info.Size() > maxBytes {
		return nil, fmt.Errorf("%w: muxed output %d bytes exceeds limit %d", ErrTooLarge, info.Size(), maxBytes)
	}
	return os.ReadFile(path)
}

func (s *Service) buildRegistry(ctx context.Context, cfg Config) (*provider.Registry, []string, error) {
	reg := provider.NewRegistry()
	var secrets []string

	for _, id := range builtinProviderOrder {
		pc, ok := cfg.Providers[id]
		if !ok || !pc.Enabled {
			continue
		}
		switch id {
		case "gemini":
			auth := s.resolveGeminiAuth(ctx, pc)
			secrets = append(secrets, auth.secrets...)
			p, err := s.buildProviderWithAuth(id, pc, auth.apiKey, auth.accessToken, auth.gcpProjectID, auth.gcpLocation)
			if err != nil {
				s.log.Warn("build media provider failed", "provider", id, "err", redactSecrets(err.Error(), auth.secrets...))
				continue
			}
			reg.Register(p)
			continue
		case "antigravity", "social-card", "piper":
			p, err := s.buildProvider(id, pc, "")
			if err != nil {
				s.log.Warn("build media provider failed", "provider", id, "err", redactSecrets(err.Error()))
				continue
			}
			reg.Register(p)
			continue
		}
		var apiKey string
		if s.opts.Secrets != nil {
			k, err := s.opts.Secrets.MediaProviderKey(ctx, id)
			if err != nil {
				s.log.Warn("load media provider key failed", "provider", id, "err", redactSecrets(err.Error()))
				continue
			}
			apiKey = k
			if apiKey != "" {
				secrets = append(secrets, apiKey)
			}
		}
		p, err := s.buildProvider(id, pc, apiKey)
		if err != nil {
			s.log.Warn("build media provider failed", "provider", id, "err", redactSecrets(err.Error(), apiKey))
			continue
		}
		reg.Register(p)
	}

	routing := cfg.Routing
	if s.opts.UseStub {
		stub := provider.NewStub()
		reg.Register(stub)
		routing = withStubFallback(routing)
	}
	reg.SetRouting(routing)

	if s.mcpPool != nil {
		servers := make(map[string]mcp.ServerConfig, len(cfg.MCPServers))
		for _, srv := range cfg.MCPServers {
			servers[srv.ID] = srv
		}
		caller := &mcpPoolCaller{pool: s.mcpPool, onCall: s.recordMCPToolCall}
		reg.SetMCPResolver(func(serverID, toolName string) (provider.Provider, error) {
			srv, ok := servers[serverID]
			if !ok {
				return nil, fmt.Errorf("%w: %s", mcp.ErrServerNotFound, serverID)
			}
			if !srv.Enabled {
				return nil, mcp.ErrServerDisabled
			}
			if !isMCPToolAllowed(srv, toolName) {
				return nil, fmt.Errorf("%w: %s/%s", mcp.ErrToolNotAllowed, serverID, toolName)
			}
			tm := srv.ToolMappings[toolName]
			return provider.NewMCPBridge(caller, provider.MCPBridgeConfig{
				ServerID:     srv.ID,
				ToolName:     toolName,
				DisplayName:  srv.Name,
				AllowPrivate: srv.AllowPrivate,
				Mapping: provider.MCPToolMapping{
					Kind:           tm.Kind,
					PromptArg:      tm.PromptArg,
					ImageArg:       tm.ImageArg,
					ModelArg:       tm.ModelArg,
					AspectRatioArg: tm.AspectRatioArg,
					DurationArg:    tm.DurationArg,
					VoiceArg:       tm.VoiceArg,
					ExtraArgs:      tm.ExtraArgs,
				},
			}), nil
		})
	}

	return reg, secrets, nil
}

func (s *Service) buildProvider(id string, pc ProviderConfig, apiKey string) (provider.Provider, error) {
	return s.buildProviderWithAuth(id, pc, apiKey, "", pc.GCPProjectID, pc.GCPLocation)
}

func (s *Service) buildProviderWithAuth(id string, pc ProviderConfig, apiKey, accessToken, gcpProjectID, gcpLocation string) (provider.Provider, error) {
	pCfg := provider.ProviderConfig{
		ID:                id,
		Enabled:           pc.Enabled,
		BaseURL:           strings.TrimSpace(pc.BaseURL),
		APIKey:            apiKey,
		AccessToken:       accessToken,
		GCPProjectID:      strings.TrimSpace(gcpProjectID),
		GCPLocation:       strings.TrimSpace(gcpLocation),
		DefaultImageModel: strings.TrimSpace(pc.DefaultImageModel),
		DefaultVideoModel: strings.TrimSpace(pc.DefaultVideoModel),
		DefaultAudioModel: strings.TrimSpace(pc.DefaultAudioModel),
		DefaultVoiceID:    strings.TrimSpace(pc.DefaultVoiceID),
		AllowPrivate:      pc.AllowPrivate,
	}
	if pc.TimeoutSeconds > 0 {
		pCfg.Timeout = time.Duration(pc.TimeoutSeconds) * time.Second
	}
	opts := s.opts.ProviderOptions
	switch id {
	case "openart":
		return provider.NewOpenArt(pCfg, opts...), nil
	case "gemini":
		return provider.NewGemini(pCfg, opts...), nil
	case "antigravity":
		agOpts := make([]provider.Option, 0, len(opts)+2)
		agOpts = append(agOpts, opts...)
		agOpts = append(agOpts, provider.WithAntigravityDataDir(s.opts.DataDir))
		if s.opts.AntigravityRunner != nil {
			agOpts = append(agOpts, provider.WithAntigravityRunner(s.opts.AntigravityRunner))
		}
		return provider.NewAntigravity(pCfg, agOpts...), nil
	case "openai":
		return provider.NewOpenAI(pCfg, opts...), nil
	case "elevenlabs":
		el := provider.NewElevenLabs(pCfg, opts...)
		el.SetTextNormalizer(provider.NormalizeGermanSpeechText)
		return el, nil
	case "piper":
		if pCfg.DefaultVoiceID == "" {
			if defVoice := strings.TrimSpace(s.config().Defaults.DefaultVoiceID); defVoice != "" {
				if _, ok := s.piperManager().ResolveVoice(defVoice); ok {
					pCfg.DefaultVoiceID = defVoice
				}
			}
		}
		p := provider.NewPiper(pCfg, s.piperManager(), false)
		p.SetTextNormalizer(provider.NormalizeGermanSpeechText)
		return p, nil
	case "custom":
		return provider.NewCustom(pCfg, opts...), nil
	case "social-card":
		scOpts := opts
		if s.opts.BrowserCapture != nil {
			scOpts = append(append([]provider.Option(nil), opts...), provider.WithSocialCardBrowserCapture(s.opts.BrowserCapture))
		}
		return provider.NewSocialCard(pCfg, scOpts...), nil
	default:
		return nil, fmt.Errorf("%w: unknown provider %q", provider.ErrNotConfigured, id)
	}
}

func withStubFallback(r provider.RoutingConfig) provider.RoutingConfig {
	cp := provider.RoutingConfig{
		Image:        append([]string(nil), r.Image...),
		Video:        append([]string(nil), r.Video...),
		ImageToVideo: append([]string(nil), r.ImageToVideo...),
		AudioTTS:     append([]string(nil), r.AudioTTS...),
		AudioSFX:     append([]string(nil), r.AudioSFX...),
		AudioMusic:   append([]string(nil), r.AudioMusic...),
	}
	if len(cp.Image) == 0 {
		cp.Image = []string{"stub"}
	}
	if len(cp.Video) == 0 {
		cp.Video = []string{"stub"}
	}
	if len(cp.ImageToVideo) == 0 {
		cp.ImageToVideo = []string{"stub"}
	}
	if len(cp.AudioTTS) == 0 {
		cp.AudioTTS = []string{"stub"}
	}
	if len(cp.AudioSFX) == 0 {
		cp.AudioSFX = []string{"stub"}
	}
	if len(cp.AudioMusic) == 0 {
		cp.AudioMusic = []string{"stub"}
	}
	return cp
}

func isMCPToolAllowed(srv mcp.ServerConfig, toolName string) bool {
	for _, allowed := range srv.AllowedTools {
		if allowed == toolName {
			return true
		}
	}
	return false
}

// Upload validates and persists a user-uploaded media asset for a draft.
func (s *Service) Upload(ctx context.Context, draftID uuid.UUID, data []byte, kind domain.MediaKind, altText, createdBy string) (asset *domain.MediaAsset, err error) {
	defer func() {
		status := "ok"
		if err != nil {
			status = "error"
		}
		s.recordUpload(kind, status)
	}()
	if s.st == nil {
		return nil, fmt.Errorf("%w: media service store is not configured", ErrInvalidMedia)
	}
	activeSt, _, _, err := s.activeStorage(ctx)
	if err != nil {
		return nil, err
	}
	if activeSt == nil {
		return nil, fmt.Errorf("%w: media service storage is not configured", ErrInvalidMedia)
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("%w: empty upload payload", ErrInvalidMedia)
	}
	if kind != "" && !kind.Valid() {
		return nil, fmt.Errorf("%w: invalid media kind %q", ErrInvalidMedia, kind)
	}
	if _, err := s.st.GetDraft(ctx, draftID); err != nil {
		return nil, err
	}
	cfg := s.config()
	if err := s.checkAssetLimit(ctx, draftID, cfg); err != nil {
		return nil, err
	}
	if kind != "" {
		if maxBytes := cfg.maxBytesForKind(kind); int64(len(data)) > maxBytes {
			return nil, fmt.Errorf("%w: %d bytes exceeds %s limit of %d bytes", ErrTooLarge, len(data), kind, maxBytes)
		}
	}

	meta, err := InspectMedia(data)
	if err != nil {
		return nil, err
	}
	if kind == "" {
		kind = meta.Kind
		if maxBytes := cfg.maxBytesForKind(kind); int64(len(data)) > maxBytes {
			return nil, fmt.Errorf("%w: %d bytes exceeds %s limit of %d bytes", ErrTooLarge, len(data), kind, maxBytes)
		}
	} else if meta.Kind != kind {
		return nil, fmt.Errorf("%w: detected %s (%s) does not match requested kind %s", ErrUnsupportedMIME, meta.MIMEType, meta.Kind, kind)
	}
	ext := ExtensionForMIME(meta.MIMEType)
	if ext == "" {
		return nil, fmt.Errorf("%w: unrecognized media format", ErrUnsupportedMIME)
	}
	id := uuid.New()
	key := buildStorageKey(draftID, id, ext)
	stored, err := activeSt.Put(ctx, key, kind, data)
	if err != nil {
		return nil, err
	}

	s.autoSelectMu.Lock()
	hasSel, selErr := s.hasSelectedReadyAsset(ctx, draftID, uuid.Nil)
	selected := false
	if selErr != nil {
		s.log.Warn("check selected media assets failed; skipping auto-select", "draftId", draftID, "err", redactSecrets(selErr.Error()))
	} else {
		selected = !hasSel
	}
	width := stored.Width
	if width <= 0 {
		width = meta.Width
	}
	height := stored.Height
	if height <= 0 {
		height = meta.Height
	}
	durationMS := stored.DurationMS
	if durationMS <= 0 {
		durationMS = meta.DurationMS
	}
	asset = &domain.MediaAsset{
		ID:         id,
		DraftID:    draftID,
		Kind:       kind,
		Status:     domain.MediaStatusReady,
		Source:     domain.MediaSourceUpload,
		AltText:    strings.TrimSpace(altText),
		AudioMode:  domain.AudioModeNone,
		MIMEType:   stored.MIMEType,
		SizeBytes:  stored.SizeBytes,
		Width:      width,
		Height:     height,
		DurationMS: durationMS,
		StorageKey: stored.Key,
		SHA256:     stored.SHA256,
		Selected:   selected,
		CreatedBy:  createdBy,
	}
	createErr := s.st.CreateMediaAsset(ctx, asset)
	s.autoSelectMu.Unlock()
	if createErr != nil {
		_ = activeSt.Delete(context.WithoutCancel(ctx), stored.Key)
		return nil, createErr
	}
	if err := s.st.SyncDraftMedia(ctx, draftID); err != nil {
		s.log.Warn("sync draft media after upload failed", "draftId", draftID, "err", redactSecrets(err.Error()))
	}
	return asset, nil
}

// hasSelectedReadyAsset reports whether draftID already has at least one ready
// media asset marked Selected (excluding excludeID when non-nil).
func (s *Service) hasSelectedReadyAsset(ctx context.Context, draftID, excludeID uuid.UUID) (bool, error) {
	assets, err := s.st.ListMediaAssetsByDraft(ctx, draftID)
	if err != nil {
		return false, err
	}
	for _, a := range assets {
		if a.ID != excludeID && a.Selected && a.Status == domain.MediaStatusReady {
			return true, nil
		}
	}
	return false, nil
}

func (s *Service) checkAssetLimit(ctx context.Context, draftID uuid.UUID, cfg Config) error {
	count, err := s.st.CountMediaAssetsByDraft(ctx, draftID)
	if err != nil {
		return err
	}
	limit := cfg.maxAssetsPerDraft()
	if count >= limit {
		return fmt.Errorf("%w: draft already has %d assets (limit %d)", ErrInvalidMedia, count, limit)
	}
	return nil
}

// LoadPublishMedia loads all selected, ready media assets of draftID in
// (sort_order, created_at) order together with their raw bytes from storage.
func (s *Service) LoadPublishMedia(ctx context.Context, draftID uuid.UUID) ([]PublishAttachment, error) {
	if s.st == nil {
		return nil, fmt.Errorf("%w: media service store is not configured", ErrInvalidMedia)
	}
	activeSt, _, _, err := s.activeStorage(ctx)
	if err != nil {
		return nil, err
	}
	if activeSt == nil {
		return nil, fmt.Errorf("%w: media service storage is not configured", ErrInvalidMedia)
	}
	assets, err := s.st.ListMediaAssetsByDraft(ctx, draftID)
	if err != nil {
		return nil, err
	}
	selected := make([]domain.MediaAsset, 0, len(assets))
	for _, a := range assets {
		if a.Selected && a.Status == domain.MediaStatusReady {
			selected = append(selected, a)
		}
	}
	if len(selected) == 0 {
		return nil, nil
	}
	sort.SliceStable(selected, func(i, j int) bool {
		if selected[i].SortOrder != selected[j].SortOrder {
			return selected[i].SortOrder < selected[j].SortOrder
		}
		if !selected[i].CreatedAt.Equal(selected[j].CreatedAt) {
			return selected[i].CreatedAt.Before(selected[j].CreatedAt)
		}
		return selected[i].ID.String() < selected[j].ID.String()
	})
	cfg := s.config()
	out := make([]PublishAttachment, 0, len(selected))
	for _, a := range selected {
		if a.StorageKey == "" {
			return nil, fmt.Errorf("media: selected asset %s has no storage key: %w", a.ID, os.ErrNotExist)
		}
		data, err := activeSt.Read(ctx, a.StorageKey, cfg.maxBytesForKind(a.Kind))
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil, fmt.Errorf("media: read selected asset %s: %w", a.ID, os.ErrNotExist)
			}
			return nil, fmt.Errorf("media: read selected asset %s: %w", a.ID, err)
		}
		out = append(out, PublishAttachment{
			AssetID:    a.ID,
			Kind:       a.Kind,
			MIMEType:   a.MIMEType,
			AltText:    a.AltText,
			Transcript: a.Transcript,
			Data:       data,
			Width:      a.Width,
			Height:     a.Height,
			DurationMS: a.DurationMS,
		})
	}
	return out, nil
}

// RecoverStuckJobs transitions queued or generating media assets last updated
// more than olderThan ago to failed.
func (s *Service) RecoverStuckJobs(ctx context.Context, olderThan time.Duration) (int, error) {
	if s.st == nil {
		return 0, nil
	}
	return s.st.FailStuckMediaAssets(ctx, time.Now().Add(-olderThan), "Erzeugung nach Neustart oder Timeout unterbrochen.")
}

// ListByDraft returns all media assets belonging to draftID, enriched with
// live progress stages and recent timestamped events.
func (s *Service) ListByDraft(ctx context.Context, draftID uuid.UUID) ([]domain.MediaAsset, error) {
	items, err := s.st.ListMediaAssetsByDraft(ctx, draftID)
	if err != nil {
		return nil, err
	}
	tr := s.tracker()
	for i := range items {
		tr.Enrich(&items[i])
	}
	return items, nil
}

// GetAsset loads a single media asset by ID.
func (s *Service) GetAsset(ctx context.Context, id uuid.UUID) (*domain.MediaAsset, error) {
	return s.st.GetMediaAsset(ctx, id)
}

// OpenAsset returns the asset record along with a seekable reader and FileInfo
// for HTTP Range streaming.
func (s *Service) OpenAsset(ctx context.Context, id uuid.UUID) (*domain.MediaAsset, io.ReadSeekCloser, os.FileInfo, error) {
	asset, err := s.st.GetMediaAsset(ctx, id)
	if err != nil {
		return nil, nil, nil, err
	}
	if asset.Status != domain.MediaStatusReady || asset.StorageKey == "" {
		return nil, nil, nil, fmt.Errorf("%w: asset is not ready", ErrInvalidMedia)
	}
	activeSt, _, _, err := s.activeStorage(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	if activeSt == nil {
		return nil, nil, nil, fmt.Errorf("%w: media storage is not configured", ErrInvalidMedia)
	}
	rc, info, err := activeSt.Open(ctx, asset.StorageKey)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil, nil, fmt.Errorf("media: open asset %s: %w", id, os.ErrNotExist)
		}
		return nil, nil, nil, err
	}
	return asset, rc, info, nil
}

// PatchAsset updates editable metadata on an asset and re-syncs draft media.
func (s *Service) PatchAsset(ctx context.Context, id uuid.UUID, patch AssetPatch) (*domain.MediaAsset, error) {
	cur, err := s.st.GetMediaAsset(ctx, id)
	if err != nil {
		return nil, err
	}
	meta := store.MediaAssetMeta{
		AltText:   cur.AltText,
		Selected:  cur.Selected,
		SortOrder: cur.SortOrder,
	}
	if patch.AltText != nil {
		meta.AltText = strings.TrimSpace(*patch.AltText)
	}
	if patch.Selected != nil {
		meta.Selected = *patch.Selected
	}
	if patch.SortOrder != nil {
		meta.SortOrder = *patch.SortOrder
	}
	updated, err := s.st.UpdateMediaAssetMeta(ctx, id, meta)
	if err != nil {
		return nil, err
	}
	if err := s.st.SyncDraftMedia(ctx, updated.DraftID); err != nil {
		s.log.Warn("sync draft media after patch failed", "draftId", updated.DraftID, "err", err)
	}
	return updated, nil
}

// DeleteAsset removes the database row and backing file, then re-syncs draft
// media.
func (s *Service) DeleteAsset(ctx context.Context, id uuid.UUID) error {
	asset, err := s.st.GetMediaAsset(ctx, id)
	if err != nil {
		return err
	}
	if err := s.st.DeleteMediaAsset(ctx, id); err != nil {
		return err
	}
	if asset.StorageKey != "" {
		activeSt, _, _, aerr := s.activeStorage(ctx)
		if aerr != nil {
			s.log.Warn("resolve active storage for delete failed", "assetId", id, "err", redactSecrets(aerr.Error()))
			activeSt = s.opts.Storage
		}
		if activeSt != nil {
			if derr := activeSt.Delete(ctx, asset.StorageKey); derr != nil && !errors.Is(derr, os.ErrNotExist) {
				s.log.Warn("delete media file failed", "assetId", id, "err", redactSecrets(derr.Error()))
			}
		}
	}
	if err := s.st.SyncDraftMedia(ctx, asset.DraftID); err != nil {
		s.log.Warn("sync draft media after delete failed", "draftId", asset.DraftID, "err", err)
	}
	return nil
}

// ListVoices queries available TTS voices from the specified provider.
func (s *Service) ListVoices(ctx context.Context, providerID string) ([]domain.MediaVoice, error) {
	providerID = strings.ToLower(strings.TrimSpace(providerID))
	if providerID == "stub" && s.opts.UseStub {
		return voicesToDomain(provider.NewStub(), ctx)
	}
	cfg := s.config()
	pc, ok := cfg.Providers[providerID]
	if !ok && providerID != "piper" {
		return nil, fmt.Errorf("%w: unknown provider %q", provider.ErrNotConfigured, providerID)
	}
	var apiKey string
	if providerID != "piper" && s.opts.Secrets != nil {
		k, err := s.opts.Secrets.MediaProviderKey(ctx, providerID)
		if err != nil {
			return nil, fmt.Errorf("media: load provider key: %w", err)
		}
		apiKey = k
	}
	p, err := s.buildProvider(providerID, pc, apiKey)
	if err != nil {
		return nil, err
	}
	vl, ok := p.(provider.VoiceLister)
	if !ok {
		return nil, fmt.Errorf("%w: provider %q does not support listing voices", provider.ErrNotSupported, providerID)
	}
	voices, err := vl.ListVoices(ctx)
	if err != nil {
		return nil, errors.New(redactSecrets(err.Error(), apiKey))
	}
	out := make([]domain.MediaVoice, len(voices))
	for i, v := range voices {
		out[i] = domain.MediaVoice{
			ID:         v.ID,
			Name:       v.Name,
			Language:   v.Language,
			PreviewURL: v.PreviewURL,
			Labels:     v.Labels,
		}
	}
	return out, nil
}

// ProviderAccountInfo returns non-secret account and quota metadata for providers that support it.
// If no API key is stored yet, it returns Connected=false without an error.
func (s *Service) ProviderAccountInfo(ctx context.Context, providerID string) (domain.MediaProviderAccountInfo, error) {
	providerID = strings.ToLower(strings.TrimSpace(providerID))
	res := domain.MediaProviderAccountInfo{Provider: providerID}
	if providerID != "elevenlabs" {
		return res, fmt.Errorf("%w: provider %q does not expose account info", provider.ErrNotSupported, providerID)
	}
	cfg := s.config()
	pc, ok := cfg.Providers[providerID]
	if !ok {
		return res, fmt.Errorf("%w: unknown provider %q", provider.ErrNotConfigured, providerID)
	}
	var apiKey string
	if s.opts.Secrets != nil {
		k, err := s.opts.Secrets.MediaProviderKey(ctx, providerID)
		if err != nil {
			return res, fmt.Errorf("media: load provider key: %w", err)
		}
		apiKey = strings.TrimSpace(k)
	}
	if apiKey == "" {
		return res, nil
	}
	p, err := s.buildProvider(providerID, pc, apiKey)
	if err != nil {
		return res, err
	}
	af, ok := p.(provider.AccountInfoFetcher)
	if !ok {
		return res, fmt.Errorf("%w: provider %q does not expose account info", provider.ErrNotSupported, providerID)
	}
	info, err := af.FetchAccountInfo(ctx)
	if err != nil {
		return res, &redactedError{msg: redactSecrets(err.Error(), apiKey), raw: err}
	}
	return domain.MediaProviderAccountInfo{
		Provider:       providerID,
		Connected:      info.Connected,
		ScopedKey:      info.ScopedKey,
		Tier:           info.Tier,
		Status:         info.Status,
		CharacterCount: info.CharacterCount,
		CharacterLimit: info.CharacterLimit,
		RemainingChars: info.RemainingChars,
		NextResetAt:    info.NextResetAt,
		VoiceLimit:     info.VoiceLimit,
	}, nil
}

func (s *Service) piperManager() *provider.PiperManager {
	s.piperMu.Lock()
	defer s.piperMu.Unlock()
	if s.piperMgr != nil {
		return s.piperMgr
	}
	if s.opts.PiperManager != nil {
		s.piperMgr = s.opts.PiperManager
		return s.piperMgr
	}
	s.piperMgr = provider.NewPiperManager(provider.PiperManagerConfig{
		DataDir: s.opts.DataDir,
		Logger:  s.log,
	})
	return s.piperMgr
}

func piperStatusToDomain(st provider.PiperStatus) domain.PiperStatus {
	voices := make([]domain.PiperVoiceStatus, len(st.Voices))
	for i, v := range st.Voices {
		voices[i] = domain.PiperVoiceStatus{
			ID:          v.ID,
			Name:        v.Name,
			Language:    v.Language,
			Gender:      v.Gender,
			Quality:     v.Quality,
			Description: v.Description,
			Installed:   v.Installed,
			SizeBytes:   v.SizeBytes,
		}
	}
	return domain.PiperStatus{
		Installed:      st.Installed,
		BinaryPath:     st.BinaryPath,
		Arch:           st.Arch,
		DefaultVoiceID: st.DefaultVoiceID,
		Voices:         voices,
		Installing:     st.Installing,
		Error:          redactSecrets(st.Error),
	}
}

// PiperStatus returns the installation status of the local Piper TTS binary
// and German neural voice models without blocking on downloads.
func (s *Service) PiperStatus(ctx context.Context) domain.PiperStatus {
	mgr := s.piperManager()
	out := piperStatusToDomain(mgr.Status(ctx))
	if defVoice := strings.TrimSpace(s.config().Defaults.DefaultVoiceID); defVoice != "" {
		if _, ok := mgr.ResolveVoice(defVoice); ok {
			out.DefaultVoiceID = defVoice
		}
	}
	return out
}

// InstallPiper downloads and verifies the local Piper TTS binary and requested
// voice model (defaulting to provider.DefaultPiperVoiceID when voiceID is empty).
func (s *Service) InstallPiper(ctx context.Context, voiceID string) (domain.PiperStatus, error) {
	mgr := s.piperManager()
	st, err := mgr.Install(ctx, strings.TrimSpace(voiceID))
	out := piperStatusToDomain(st)
	if defVoice := strings.TrimSpace(s.config().Defaults.DefaultVoiceID); defVoice != "" {
		if _, ok := mgr.ResolveVoice(defVoice); ok {
			out.DefaultVoiceID = defVoice
		}
	}
	return out, err
}

// PreviewPiperVoice synthesizes a short German voice sample locally using Piper
// (normalized via NormalizeGermanSpeechText, capped to 400 runes) and returns
// the raw WAV bytes along with "audio/wav".
func (s *Service) PreviewPiperVoice(ctx context.Context, text, voiceID string) ([]byte, string, error) {
	clean := provider.NormalizeGermanSpeechText(text)
	if clean == "" {
		return nil, "", fmt.Errorf("%w: preview text is required", ErrInvalidMedia)
	}
	if runes := []rune(clean); len(runes) > 400 {
		clean = strings.TrimSpace(string(runes[:400]))
	}

	mgr := s.piperManager()
	cfg := s.config()
	pc := cfg.Providers["piper"]

	resolvedVoice := strings.TrimSpace(voiceID)
	if resolvedVoice == "" {
		if pcVoice := strings.TrimSpace(pc.DefaultVoiceID); pcVoice != "" {
			resolvedVoice = pcVoice
		} else if defVoice := strings.TrimSpace(cfg.Defaults.DefaultVoiceID); defVoice != "" {
			if _, ok := mgr.ResolveVoice(defVoice); ok {
				resolvedVoice = defVoice
			}
		}
	}
	if resolvedVoice == "" {
		resolvedVoice = provider.DefaultPiperVoiceID
	}

	pCfg := provider.ProviderConfig{
		ID:             "piper",
		Enabled:        true,
		DefaultVoiceID: resolvedVoice,
	}
	if pc.TimeoutSeconds > 0 {
		pCfg.Timeout = time.Duration(pc.TimeoutSeconds) * time.Second
	}
	p := provider.NewPiper(pCfg, mgr, false)
	p.SetTextNormalizer(provider.NormalizeGermanSpeechText)

	out, err := p.GenerateAudio(ctx, provider.AudioRequest{
		Prompt:  clean,
		Text:    clean,
		Mode:    provider.AudioTTS,
		VoiceID: resolvedVoice,
	})
	if err != nil {
		return nil, "", err
	}
	return out.Data, "audio/wav", nil
}

// AddVoiceoverToAsset generates a German TTS voiceover for an existing ready
// video asset, masters and muxes it at -14 LUFS preserving the full video
// duration, stores the resulting video as a new selected ready asset, and
// syncs the draft's selected media.
func (s *Service) AddVoiceoverToAsset(ctx context.Context, assetID uuid.UUID, req VoiceoverRequest, actor string) (domain.MediaAsset, error) {
	started := time.Now()
	if s.st == nil {
		return domain.MediaAsset{}, fmt.Errorf("%w: media service store is not configured", ErrInvalidMedia)
	}
	videoAsset, err := s.st.GetMediaAsset(ctx, assetID)
	if err != nil {
		return domain.MediaAsset{}, err
	}
	if videoAsset.Kind != domain.MediaKindVideo || videoAsset.Status != domain.MediaStatusReady || strings.TrimSpace(videoAsset.StorageKey) == "" {
		return domain.MediaAsset{}, fmt.Errorf("%w: target asset must be a ready video asset", ErrInvalidMedia)
	}
	if !s.FFmpegAvailable() {
		return domain.MediaAsset{}, ErrFFmpegUnavailable
	}

	activeSt, _, _, err := s.activeStorage(ctx)
	if err != nil {
		return domain.MediaAsset{}, err
	}
	if activeSt == nil {
		return domain.MediaAsset{}, fmt.Errorf("%w: media service storage is not configured", ErrInvalidMedia)
	}

	draft, err := s.st.GetDraft(ctx, videoAsset.DraftID)
	if err != nil {
		return domain.MediaAsset{}, err
	}
	cfg := s.config()
	if err := s.checkAssetLimit(ctx, videoAsset.DraftID, cfg); err != nil {
		return domain.MediaAsset{}, err
	}

	rawScript := strings.TrimSpace(req.Script)
	if rawScript == "" {
		rawScript = strings.TrimSpace(draft.Text)
	}
	script := provider.TrimSpeechToWordBudget(provider.NormalizeGermanSpeechText(rawScript), 45)
	if script == "" {
		return domain.MediaAsset{}, fmt.Errorf("%w: voiceover script is empty", ErrInvalidMedia)
	}

	reg, secretsUsed, err := s.buildRegistry(ctx, cfg)
	if err != nil {
		return domain.MediaAsset{}, &redactedError{msg: redactSecrets(err.Error(), secretsUsed...), raw: err}
	}

	explicitProvider := strings.TrimSpace(req.Provider)
	voiceID := strings.TrimSpace(req.VoiceID)
	if voiceID == "" && strings.EqualFold(explicitProvider, "piper") {
		voiceID = strings.TrimSpace(cfg.Defaults.DefaultVoiceID)
	}

	audioOut, err := reg.GenerateAudioWithFallback(ctx, explicitProvider, provider.AudioRequest{
		Prompt:  script,
		Text:    script,
		Mode:    provider.AudioTTS,
		VoiceID: voiceID,
	})
	if err != nil {
		s.recordGeneration(domain.MediaKindVideo, domain.MediaSourceMux, "error", time.Since(started))
		return domain.MediaAsset{}, &redactedError{msg: redactSecrets(err.Error(), secretsUsed...), raw: err}
	}
	if len(audioOut.Data) == 0 {
		s.recordGeneration(domain.MediaKindVideo, domain.MediaSourceMux, "error", time.Since(started))
		return domain.MediaAsset{}, fmt.Errorf("%w: generated voiceover audio is empty", ErrInvalidMedia)
	}

	tmpDir, err := os.MkdirTemp("", "zenitcast-vo-*")
	if err != nil {
		s.recordMux("error")
		s.recordGeneration(domain.MediaKindVideo, domain.MediaSourceMux, "error", time.Since(started))
		return domain.MediaAsset{}, fmt.Errorf("media: create voiceover temp dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	videoPath, err := materializeAssetPath(ctx, activeSt, videoAsset, tmpDir, "video", cfg.maxBytesForKind(domain.MediaKindVideo))
	if err != nil {
		s.recordMux("error")
		s.recordGeneration(domain.MediaKindVideo, domain.MediaSourceMux, "error", time.Since(started))
		return domain.MediaAsset{}, err
	}

	audioExt := audioOut.Extension
	if audioExt == "" {
		audioExt = ExtensionForMIME(audioOut.MIMEType)
	}
	if audioExt == "" {
		audioExt = ".wav"
	}
	audioPath := filepath.Join(tmpDir, "voiceover"+audioExt)
	if err := os.WriteFile(audioPath, audioOut.Data, 0o600); err != nil {
		s.recordMux("error")
		s.recordGeneration(domain.MediaKindVideo, domain.MediaSourceMux, "error", time.Since(started))
		return domain.MediaAsset{}, fmt.Errorf("media: write temp voiceover audio: %w", err)
	}

	muxOpts := defaultVoiceoverMuxOptions()
	if strings.EqualFold(strings.TrimSpace(req.AudioMode), "voiceover_bed") {
		bedDur := 25.0
		if s.muxer.ProbeAvailable() {
			if vd, verr := s.muxer.ProbeDuration(ctx, videoPath); verr == nil && vd > 0 {
				bedDur = vd.Seconds() + 0.5
			}
		}
		bedPath := filepath.Join(tmpDir, "ambient-bed.wav")
		if berr := card.WriteCleanAmbientWAV(bedPath, bedDur); berr == nil {
			muxOpts.BedPath = bedPath
			muxOpts.BedGainDB = -25.0
		}
	}
	outPath := filepath.Join(tmpDir, "muxed.mp4")
	if err := s.muxer.MuxVoiceover(ctx, videoPath, audioPath, outPath, muxOpts); err != nil {
		s.recordMux("error")
		s.recordGeneration(domain.MediaKindVideo, domain.MediaSourceMux, "error", time.Since(started))
		return domain.MediaAsset{}, err
	}
	muxedData, err := readBoundedFile(outPath, cfg.maxBytesForKind(domain.MediaKindVideo))
	if err != nil {
		s.recordMux("error")
		s.recordGeneration(domain.MediaKindVideo, domain.MediaSourceMux, "error", time.Since(started))
		return domain.MediaAsset{}, err
	}
	s.recordMux("ok")

	var probedDurationMS int64
	if s.muxer.ProbeAvailable() {
		if d, perr := s.muxer.ProbeDuration(ctx, outPath); perr == nil && d > 0 {
			probedDurationMS = d.Milliseconds()
		}
	}

	meta, err := InspectMedia(muxedData)
	if err != nil {
		s.recordGeneration(domain.MediaKindVideo, domain.MediaSourceMux, "error", time.Since(started))
		return domain.MediaAsset{}, err
	}
	if meta.Kind != domain.MediaKindVideo {
		s.recordGeneration(domain.MediaKindVideo, domain.MediaSourceMux, "error", time.Since(started))
		return domain.MediaAsset{}, fmt.Errorf("%w: muxed output detected as %s (%s), expected video", ErrUnsupportedMIME, meta.MIMEType, meta.Kind)
	}

	ext := ExtensionForMIME(meta.MIMEType)
	if ext == "" {
		ext = ".mp4"
	}
	newID := uuid.New()
	key := buildStorageKey(videoAsset.DraftID, newID, ext)
	stored, err := activeSt.Put(ctx, key, domain.MediaKindVideo, muxedData)
	if err != nil {
		s.recordGeneration(domain.MediaKindVideo, domain.MediaSourceMux, "error", time.Since(started))
		return domain.MediaAsset{}, err
	}

	width := videoAsset.Width
	if width <= 0 {
		width = stored.Width
	}
	if width <= 0 {
		width = meta.Width
	}
	height := videoAsset.Height
	if height <= 0 {
		height = stored.Height
	}
	if height <= 0 {
		height = meta.Height
	}
	durationMS := probedDurationMS
	if durationMS <= 0 {
		durationMS = videoAsset.DurationMS
	}
	if durationMS <= 0 {
		durationMS = stored.DurationMS
	}
	if durationMS <= 0 {
		durationMS = meta.DurationMS
	}

	usedVoiceID := voiceID
	if usedVoiceID == "" && strings.TrimSpace(audioOut.Model) != "" {
		usedVoiceID = strings.TrimSpace(audioOut.Model)
	}
	srcID := assetID
	newAsset := &domain.MediaAsset{
		ID:            newID,
		DraftID:       videoAsset.DraftID,
		Kind:          domain.MediaKindVideo,
		Status:        domain.MediaStatusReady,
		Source:        domain.MediaSourceMux,
		Provider:      videoAsset.Provider,
		Model:         videoAsset.Model,
		Prompt:        videoAsset.Prompt,
		AltText:       videoAsset.AltText,
		Transcript:    script,
		AspectRatio:   videoAsset.AspectRatio,
		VoiceID:       usedVoiceID,
		AudioMode:     domain.AudioModeTTS,
		SourceAssetID: &srcID,
		MIMEType:      stored.MIMEType,
		SizeBytes:     stored.SizeBytes,
		Width:         width,
		Height:        height,
		DurationMS:    durationMS,
		StorageKey:    stored.Key,
		SHA256:        stored.SHA256,
		Selected:      true,
		SortOrder:     videoAsset.SortOrder,
		CreatedBy:     strings.TrimSpace(actor),
	}

	s.autoSelectMu.Lock()
	createErr := s.st.CreateMediaAsset(ctx, newAsset)
	if createErr != nil {
		s.autoSelectMu.Unlock()
		_ = activeSt.Delete(context.WithoutCancel(ctx), stored.Key)
		s.recordGeneration(domain.MediaKindVideo, domain.MediaSourceMux, "error", time.Since(started))
		return domain.MediaAsset{}, createErr
	}
	if existing, lerr := s.st.ListMediaAssetsByDraft(ctx, videoAsset.DraftID); lerr == nil {
		for _, a := range existing {
			if a.ID == newAsset.ID || a.Kind != domain.MediaKindVideo || !a.Selected {
				continue
			}
			if _, uerr := s.st.UpdateMediaAssetMeta(ctx, a.ID, store.MediaAssetMeta{
				AltText:   a.AltText,
				Selected:  false,
				SortOrder: a.SortOrder,
			}); uerr != nil {
				s.log.Warn("deselect prior selected video asset failed", "assetId", a.ID, "draftId", videoAsset.DraftID, "err", redactSecrets(uerr.Error()))
			}
		}
	} else {
		s.log.Warn("list draft assets for voiceover deselection failed", "draftId", videoAsset.DraftID, "err", redactSecrets(lerr.Error()))
	}
	s.autoSelectMu.Unlock()

	if err := s.st.SyncDraftMedia(context.WithoutCancel(ctx), videoAsset.DraftID); err != nil {
		s.log.Warn("sync draft media after voiceover failed", "draftId", videoAsset.DraftID, "err", redactSecrets(err.Error()))
	}
	s.recordGeneration(domain.MediaKindVideo, domain.MediaSourceMux, "ok", time.Since(started))
	return *newAsset, nil
}

func voicesToDomain(vl provider.VoiceLister, ctx context.Context) ([]domain.MediaVoice, error) {
	voices, err := vl.ListVoices(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]domain.MediaVoice, len(voices))
	for i, v := range voices {
		out[i] = domain.MediaVoice{
			ID:         v.ID,
			Name:       v.Name,
			Language:   v.Language,
			PreviewURL: v.PreviewURL,
			Labels:     v.Labels,
		}
	}
	return out, nil
}

// ListMCPServers returns a sorted snapshot of configured MCP servers without
// performing network or subprocess I/O.
func (s *Service) ListMCPServers(ctx context.Context) []domain.MCPServerStatus {
	if s.mcpPool == nil {
		return []domain.MCPServerStatus{}
	}
	s.syncMCPConfig()
	raw := s.mcpPool.ListServers(ctx)
	out := make([]domain.MCPServerStatus, len(raw))
	for i, st := range raw {
		out[i] = mcpStatusToDomain(st)
	}
	return out
}

// ProbeMCPServer forces a fresh handshake and tool discovery for serverID.
func (s *Service) ProbeMCPServer(ctx context.Context, serverID string) (domain.MCPServerStatus, error) {
	if s.mcpPool == nil {
		return domain.MCPServerStatus{}, mcp.ErrServerNotFound
	}
	s.syncMCPConfig()
	st, err := s.mcpPool.Probe(ctx, strings.TrimSpace(serverID))
	return mcpStatusToDomain(st), err
}

func mcpStatusToDomain(st mcp.ServerStatus) domain.MCPServerStatus {
	tools := make([]domain.MCPToolInfo, 0, len(st.Tools))
	for _, t := range st.Tools {
		kind := domain.MediaKind(strings.ToLower(strings.TrimSpace(t.Kind)))
		if !kind.Valid() {
			kind = domain.MediaKindImage
		}
		tools = append(tools, domain.MCPToolInfo{
			Name:        t.Name,
			Description: t.Description,
			Kind:        kind,
			Allowed:     t.Allowed,
			InputSchema: t.InputSchema,
		})
	}
	return domain.MCPServerStatus{
		ID:           st.ID,
		Name:         st.Name,
		Enabled:      st.Enabled,
		Transport:    string(st.Transport),
		Configured:   st.Configured,
		Healthy:      st.Healthy,
		Message:      redactSecrets(st.Message),
		ProbedAt:     st.ProbedAt,
		Tools:        tools,
		AllowedTools: append([]string(nil), st.AllowedTools...),
		AllowPrivate: st.AllowPrivate,
	}
}

// CleanupExpired deletes expired media assets and their backing objects based
// on Storage.RetentionDays (fallback Defaults.RetentionDays, fallback 60),
// re-syncing affected drafts and removing orphaned objects older than cutoff
// from S3/Hybrid storage.
func (s *Service) CleanupExpired(ctx context.Context, now time.Time) (int, error) {
	if s.st == nil {
		return 0, nil
	}
	cfg := s.config()
	backend := normalizeStorageBackend(cfg.Storage.Backend)
	cutoff := now.Add(-time.Duration(cfg.retentionDays()) * 24 * time.Hour)
	activeSt, s3St, hybridSt, activeErr := s.activeStorage(ctx)
	if activeErr != nil {
		if backend != "local" {
			return 0, activeErr
		}
		s.log.Warn("resolve active storage for cleanup failed; falling back to local storage", "err", redactSecrets(activeErr.Error()))
		activeSt = s.opts.Storage
	}
	deleted := 0
	affectedDrafts := make(map[uuid.UUID]struct{})
	defer func() {
		if len(affectedDrafts) == 0 {
			return
		}
		syncCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		for draftID := range affectedDrafts {
			if err := s.st.SyncDraftMedia(syncCtx, draftID); err != nil {
				s.log.Warn("sync draft media after cleanup failed", "draftId", draftID, "err", redactSecrets(err.Error()))
			}
		}
	}()
	failedIDs := make(map[uuid.UUID]struct{})

	for {
		if err := ctx.Err(); err != nil {
			return deleted, err
		}
		batch, err := s.st.ListExpiredMediaAssets(ctx, cutoff, DefaultCleanupBatchSize)
		if err != nil {
			return deleted, err
		}
		if len(batch) == 0 {
			break
		}
		progress := false
		for _, a := range batch {
			if err := ctx.Err(); err != nil {
				return deleted, err
			}
			if _, failed := failedIDs[a.ID]; failed {
				continue
			}
			if a.StorageKey != "" && activeSt != nil {
				if derr := activeSt.Delete(ctx, a.StorageKey); derr != nil && !errors.Is(derr, os.ErrNotExist) {
					s.log.Warn("cleanup expired media file failed", "assetId", a.ID, "err", redactSecrets(derr.Error()))
					failedIDs[a.ID] = struct{}{}
					continue
				}
			}
			if derr := s.st.DeleteMediaAsset(ctx, a.ID); derr != nil {
				if errors.Is(derr, store.ErrNotFound) {
					progress = true
					continue
				}
				return deleted, derr
			}
			affectedDrafts[a.DraftID] = struct{}{}
			deleted++
			progress = true
		}
		if !progress || len(batch) < DefaultCleanupBatchSize {
			break
		}
	}

	if hybridSt != nil {
		orphans, err := hybridSt.DeleteOlderThan(ctx, cutoff)
		deleted += orphans
		if err != nil {
			return deleted, err
		}
	} else if s3St != nil {
		orphans, err := s3St.DeleteOlderThan(ctx, cutoff)
		deleted += orphans
		if err != nil {
			return deleted, err
		}
	}
	return deleted, nil
}

// mcpPoolCaller adapts *mcp.Pool to provider.MCPCaller without importing mcp in provider.
type mcpPoolCaller struct {
	pool   *mcp.Pool
	onCall func(server, status string)
}

func (c *mcpPoolCaller) CallTool(ctx context.Context, serverID, toolName string, args map[string]any) (provider.MCPCallResult, error) {
	res, err := c.pool.CallTool(ctx, serverID, toolName, args)
	if err != nil {
		if c.onCall != nil {
			c.onCall(serverID, "error")
		}
		return provider.MCPCallResult{}, err
	}
	if c.onCall != nil {
		status := "ok"
		if res.IsError {
			status = "error"
		}
		c.onCall(serverID, status)
	}
	items := make([]provider.MCPMediaItem, len(res.Media))
	for i, m := range res.Media {
		items[i] = provider.MCPMediaItem{
			Kind:     m.Kind,
			MIMEType: m.MIMEType,
			Data:     m.Data,
			Filename: m.Filename,
		}
	}
	return provider.MCPCallResult{
		Text:    res.Text,
		Media:   items,
		IsError: res.IsError,
	}, nil
}

func buildStorageKey(draftID, assetID uuid.UUID, ext string) string {
	ext = strings.ToLower(strings.TrimSpace(ext))
	if ext != "" && !strings.HasPrefix(ext, ".") {
		ext = "." + ext
	}
	return fmt.Sprintf("drafts/%s/%s%s", draftID.String(), assetID.String(), ext)
}

const maxDefaultAltTextRunes = 200

func defaultAltText(kind domain.MediaKind, prompt string) string {
	if kind != domain.MediaKindImage && kind != domain.MediaKindVideo {
		return ""
	}
	r := []rune(strings.Join(strings.Fields(prompt), " "))
	if len(r) == 0 {
		return fmt.Sprintf("Generated %s", kind)
	}
	if len(r) > maxDefaultAltTextRunes {
		return strings.TrimSpace(string(r[:maxDefaultAltTextRunes-1])) + "…"
	}
	return string(r)
}

var (
	reMediaBearer       = regexp.MustCompile(`(?i)(bearer\s+)[^\s"',;}]+`)
	reMediaHeaderSecret = regexp.MustCompile(`(?i)((?:xi-api-key|x-goog-api-key|authorization)\s*[:=]\s*)[^\s"',;}]+`)
	reMediaQuerySecret  = regexp.MustCompile(`(?i)([?&](?:api_?key|key|token|access_token)=)[^&\s"',;}]+`)
	reMediaSKToken      = regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{12,}\b`)
	reMediaAIzaToken    = regexp.MustCompile(`\bAIza[A-Za-z0-9_-]{12,}\b`)
)

func redactSecrets(msg string, secrets ...string) string {
	if msg == "" {
		return ""
	}
	out := mcp.Redact(msg, secrets...)
	out = reMediaBearer.ReplaceAllString(out, "${1}[REDACTED]")
	out = reMediaHeaderSecret.ReplaceAllString(out, "${1}[REDACTED]")
	out = reMediaQuerySecret.ReplaceAllString(out, "${1}[REDACTED]")
	out = reMediaSKToken.ReplaceAllString(out, "[REDACTED]")
	out = reMediaAIzaToken.ReplaceAllString(out, "[REDACTED]")
	return out
}

// Compile-time check that *Service exposes the expected prompt suggester type.
var _ = (*PromptSuggestRequest)(nil)
