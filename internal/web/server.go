// Package web is the HTTP layer of ZenitCast: the REST API of docs/API.md,
// the WebSocket bridge to CLI sessions, OAuth callbacks, health and metrics
// endpoints and the embedded Angular frontend.
//
// The package holds no business logic. Every endpoint delegates to the
// service packages (auth, settings, pipeline, review, schedule, ...); the
// web layer only authenticates, authorises, decodes, maps errors and
// encodes.
package web

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/redis/go-redis/v9"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/audit"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/autopilot"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/brandstyle"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/crypto"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/discordbot"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/events"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/llm"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media/provider"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/pipeline"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/review"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/schedule"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/sessions"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/settings"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/source"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

// MediaService is the subset of *media.Service used by the HTTP handlers.
type MediaService interface {
	Capabilities(ctx context.Context) media.CapabilitiesResponse
	SuggestPrompt(ctx context.Context, draftID uuid.UUID, req media.PromptSuggestInput) (domain.MediaPromptSuggestion, error)
	Generate(ctx context.Context, draftID uuid.UUID, req media.GenerateInput, createdBy string) (media.GenerateJobResult, error)
	Upload(ctx context.Context, draftID uuid.UUID, data []byte, kind domain.MediaKind, altText, createdBy string) (*domain.MediaAsset, error)
	ListByDraft(ctx context.Context, draftID uuid.UUID) ([]domain.MediaAsset, error)
	OpenAsset(ctx context.Context, id uuid.UUID) (*domain.MediaAsset, io.ReadSeekCloser, os.FileInfo, error)
	PatchAsset(ctx context.Context, id uuid.UUID, patch media.AssetPatch) (*domain.MediaAsset, error)
	DeleteAsset(ctx context.Context, id uuid.UUID) error
	ListVoices(ctx context.Context, providerID string) ([]domain.MediaVoice, error)
	ProviderAccountInfo(ctx context.Context, providerID string) (domain.MediaProviderAccountInfo, error)
	ListMCPServers(ctx context.Context) []domain.MCPServerStatus
	ProbeMCPServer(ctx context.Context, serverID string) (domain.MCPServerStatus, error)
	RecentLogs(limit int) []domain.MediaActivityEntry
	RecentLogsFiltered(draftID *uuid.UUID, status domain.MediaStatus, kind domain.MediaKind, limit int) []domain.MediaActivityEntry
	SubscribeLogs(ctx context.Context) (<-chan domain.MediaActivityEntry, func())
	TestProvider(ctx context.Context, providerID string) domain.MediaProviderTestResult
}

// MediaStorageService is the subset of *media.Service used by the storage HTTP handlers.
type MediaStorageService interface {
	StorageStatus(ctx context.Context) domain.StorageStatus
	TestStorage(ctx context.Context) (domain.StorageProbeResult, error)
}

// GoogleFlowService is the subset of *media.Service used by the Google Flow HTTP handlers.
type GoogleFlowService interface {
	StartGoogleFlow(ctx context.Context, draftID uuid.UUID, req domain.GoogleFlowRequest, createdBy string) (domain.GoogleFlowResponse, error)
	GoogleOAuthStatus(ctx context.Context, redirectURI string) domain.GoogleOAuthStatus
}

// PiperTTSService is the subset of *media.Service used by the local Piper TTS
// and on-demand reel voiceover HTTP handlers.
type PiperTTSService interface {
	PiperStatus(ctx context.Context) domain.PiperStatus
	InstallPiper(ctx context.Context, voiceID string) (domain.PiperStatus, error)
	PreviewPiperVoice(ctx context.Context, text, voiceID string) ([]byte, string, error)
	AddVoiceoverToAsset(ctx context.Context, assetID uuid.UUID, req media.VoiceoverRequest, actor string) (domain.MediaAsset, error)
}

// InsightsService is the subset of *analytics.InsightsService used by the HTTP handlers.
type InsightsService interface {
	Report(ctx context.Context, windowDays int, platform string, topLimit int) (domain.PostInsightsReport, error)
	Overview(ctx context.Context, windowDays int, platform string) (domain.InsightsOverview, error)
	Breakdown(ctx context.Context, windowDays int, platform string) (domain.InsightsBreakdown, error)
	Recommendations(ctx context.Context, windowDays int, platform string) (domain.InsightsRecommendations, error)
	Export(ctx context.Context, format string, windowDays int, platform string) (data []byte, contentType string, filename string, err error)
}

// InsightsSyncer triggers an on-demand analytics metrics synchronization sweep.
type InsightsSyncer interface {
	SyncNow(ctx context.Context) (domain.InsightsSyncResult, error)
}

// AutopilotService is the subset of *autopilot.Service used by the HTTP handlers.
type AutopilotService interface {
	Status(ctx context.Context) (domain.AutopilotStatus, error)
	RunNow(ctx context.Context, req autopilot.RunRequest, actor string) (domain.AutopilotRun, error)
	ListRuns(ctx context.Context, limit int) ([]domain.AutopilotRun, error)
}

// BrandStyleService is the subset of *brandstyle.Service used by the HTTP handlers.
type BrandStyleService interface {
	ListEligibleAccounts(ctx context.Context) ([]domain.StyleImportAccount, error)
	ImportFromAccount(ctx context.Context, req brandstyle.ImportRequest) (domain.BrandStyleProfile, error)
}

// CommunityService is the subset of *community.Service used by the HTTP handlers.
type CommunityService interface {
	Overview(ctx context.Context) (domain.CommunityOverview, error)
	ListVouchers(ctx context.Context, activeOnly bool) ([]domain.CommunityVoucher, error)
	CreateVoucher(ctx context.Context, v domain.CommunityVoucher) (domain.CommunityVoucher, error)
	UpdateVoucher(ctx context.Context, v domain.CommunityVoucher) (domain.CommunityVoucher, error)
	DeleteVoucher(ctx context.Context, id uuid.UUID) error
	ListVoucherClaims(ctx context.Context, voucherID uuid.UUID, limit int) ([]domain.CommunityVoucherClaim, error)
	ListFAQs(ctx context.Context, activeOnly bool) ([]domain.CommunityFAQ, error)
	CreateFAQ(ctx context.Context, f domain.CommunityFAQ) (domain.CommunityFAQ, error)
	UpdateFAQ(ctx context.Context, f domain.CommunityFAQ) (domain.CommunityFAQ, error)
	DeleteFAQ(ctx context.Context, id uuid.UUID) error
	ListActivity(ctx context.Context, platform, kind string, limit int) ([]domain.CommunityInteractionLog, error)
	SendTestDM(ctx context.Context, userID, message string) error
	SendTestReactions(ctx context.Context, channelID, messageID string, emojis []string) ([]string, error)
	BackendStatus(ctx context.Context) (domain.CommunityBackendStatus, error)
	TestBackendConnection(ctx context.Context) (domain.CommunityBackendTestResult, error)
	SyncBackendCampaigns(ctx context.Context) (domain.CommunityBackendSyncResult, error)
}

// Default limits.
const (
	// DefaultMaxBodyBytes bounds JSON request bodies.
	DefaultMaxBodyBytes = 1 << 20
	// DefaultMaxUploadBytes bounds multipart uploads (credential archives).
	DefaultMaxUploadBytes = 16 << 20
	// OAuthStateTTL is how long an OAuth state stays valid.
	OAuthStateTTL = 15 * time.Minute
)

// Options are the dependencies of the API server. Fields marked required
// must be set; the others disable the endpoints that need them (those
// answer 503) or fall back to defaults.
type Options struct {
	Store    *store.Store          // required
	Redis    redis.UniversalClient // required (readiness, OAuth state)
	Prefix   string                // Redis key prefix, e.g. "zc:"
	Auth     *auth.Service         // required
	Settings *settings.Service     // required
	Keyring  *crypto.Keyring       // required (account credentials, tokens)
	Audit    *audit.Logger         // optional
	// KeyVersions lists the key versions the configured keys can open
	// (current and, during a rotation, old; see crypto.KeyVersion). /readyz
	// reports encryption_key=mismatch when stored values use any other
	// version. Empty means the current key of Keyring only.
	KeyVersions []int

	Review         *review.Service   // default review.New(Store, {Validate: Pipeline.Validate})
	Pipeline       *pipeline.Service // ideas, drafts, regenerate
	Schedule       *schedule.Service // planning endpoints
	Poller         *source.Poller    // POST /api/sources/{id}/poll
	Sources        *source.Registry  // default Poller.Registry() or source.DefaultRegistry()
	Jobs           *jobs.Client      // POST /api/llm/jobs/{id}/retry
	Queue          *jobs.Queue       // queue statistics
	Sessions       *sessions.Hub     // CLI sessions, probes, unpause
	Presets        *llm.PresetRegistry
	Registry       *publish.Registry     // platform connectors
	Media          MediaService          // AI media & MCP endpoints (optional; 503 when nil)
	MediaStorage   MediaStorageService   // S3/storage status & probe endpoints (optional; 503 when nil)
	BrowserCapture BrowserCaptureService // live Chrome capture status & probe endpoints (optional; 503 when nil)
	GoogleFlow     GoogleFlowService     // Google Flow & Google OAuth endpoints (optional; 503 when nil)
	PiperTTS       PiperTTSService       // local Piper TTS & reel voiceover endpoints (optional; 503 when nil)
	// GoogleOAuthOptions configures Google OAuth token/userinfo calls (tests only; nil in prod).
	GoogleOAuthOptions []provider.Option
	Insights           InsightsService   // post popularity insights endpoints (optional; 503 when nil)
	InsightsSyncer     InsightsSyncer    // on-demand analytics metrics sync endpoint (optional; 503 when nil)
	Autopilot          AutopilotService  // daily autopilot endpoints (optional; 503 when nil)
	Events             *events.Service   // seasonal & Zenit-Hosting events calendar (optional; defaults to seasonal-only)
	BrandStyle         BrandStyleService // account brand style importer (optional; import returns 503 when nil)
	Community          CommunityService  // community hub endpoints (optional; 503 when nil)
	DataDir            string            // optional data directory path shown in setup guide
	Vault              *Vault            // default NewVault(Store, Keyring)

	// PublicURL is ZENITCAST_PUBLIC_URL without trailing slash (OAuth
	// redirect URIs).
	PublicURL string
	// AllowAnyWebhookHost skips the Discord webhook host check when
	// accounts are created (tests and compatible self-hosted endpoints).
	AllowAnyWebhookHost bool
	// DiscordBot handles the public Discord HTTP Interactions endpoint
	// (optional; returns 503 when nil).
	DiscordBot *discordbot.Service
	// DiscordAPIBaseURL overrides the Discord REST v10 API base URL (tests).
	DiscordAPIBaseURL string
	// AllowAnyDiscordHost disables Discord REST API host/TLS checks (tests only).
	AllowAnyDiscordHost bool

	// Metrics is the Prometheus registry served at /metrics. nil creates a
	// private registry with the Go and process collectors.
	Metrics *prometheus.Registry
	// SeparateMetrics removes /metrics from this handler (it answers 404)
	// because the registry is served on its own listener
	// (ZENITCAST_METRICS_ADDR, see MetricsHandler).
	SeparateMetrics bool
	// Frontend overrides the embedded Angular build (tests).
	Frontend http.FileSystem

	Logger                *slog.Logger
	MaxBodyBytes          int64
	MaxUploadBytes        int64
	MaxMediaUploadBytes   int64
	DisableMediaRateLimit bool
	Now                   func() time.Time
}

// Server serves the API, the frontend and the health endpoints.
type Server struct {
	opts      Options
	st        *store.Store
	log       *slog.Logger
	review    *review.Service
	vault     *Vault
	community CommunityService
	mux       *http.ServeMux
	handler   http.Handler
	metrics   *httpMetrics

	origin     string // scheme://host of PublicURL ("" when unset)
	originHost string // host of PublicURL ("" when unset)
	hsts       bool   // PublicURL uses https
	spaCSP     string // Content-Security-Policy of the frontend

	// Probes after configuration changes (see autoprobe.go).
	probe       probeFunc // nil without Sessions
	probeDelay  time.Duration
	probeRetry  time.Duration
	bg          sync.WaitGroup
	bgCtx       context.Context // canceled by Close
	bgCancel    context.CancelFunc
	bgMu        sync.Mutex
	bgClosed    bool
	probeActive map[string]activeProbe // active per-adapter probes, guarded by bgMu
	probeGen    uint64                 // monotonic probe generation, guarded by bgMu
	wsOpen      int                    // open session WebSockets, guarded by bgMu

	// wsRecheck is how often an open session socket re-checks the login
	// session and role of its user (see ws.go).
	wsRecheck time.Duration

	// Per-actor token-bucket limiters for media generation/prompt, MCP/storage probes, and autopilot runs.
	mediaLimitOnce           sync.Once
	mediaGenLimiter          *mediaLimiter
	mediaProbeLimiter        *mediaLimiter
	mediaProviderTestLimiter *mediaLimiter
	storageProbeLimiter      *mediaLimiter
	autopilotLimiter         *mediaLimiter
	mediaUploadSem           chan struct{}
	styleImportLimitOnce     sync.Once
	styleImportLimiter       *mediaLimiter
	googleFlowLimitOnce      sync.Once
	googleFlowLimiter        *mediaLimiter
	discordBotLimitOnce      sync.Once
	discordBotLimiter        *mediaLimiter
	communityTestLimitOnce   sync.Once
	communityTestLimiter     *mediaLimiter
	publicMediaLimitOnce     sync.Once
	publicMediaLimiter       *mediaLimiter
	webhookLimitOnce         sync.Once
	webhookLimiter           *mediaLimiter
	insightsSyncLimitOnce    sync.Once
	insightsSyncLimiter      *mediaLimiter
	insightsExportLimitOnce  sync.Once
	insightsExportLimiter    *mediaLimiter
	piperInstallLimitOnce    sync.Once
	piperInstallLimiter      *mediaLimiter
	piperPreviewLimitOnce    sync.Once
	piperPreviewLimiter      *mediaLimiter
	discordCacheMu           sync.Mutex
	discordCache             discordStatusCache
	discordCacheGen          uint64
}

// New validates the options and builds the handler.
func New(opts Options) (*Server, error) {
	if opts.Store == nil || opts.Redis == nil || opts.Auth == nil || opts.Settings == nil || opts.Keyring == nil {
		return nil, errors.New("web: Store, Redis, Auth, Settings and Keyring are required")
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.MaxBodyBytes <= 0 {
		opts.MaxBodyBytes = DefaultMaxBodyBytes
	}
	if opts.MaxUploadBytes <= 0 {
		opts.MaxUploadBytes = DefaultMaxUploadBytes
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Sources == nil {
		if opts.Poller != nil {
			opts.Sources = opts.Poller.Registry()
		} else {
			opts.Sources = source.DefaultRegistry()
		}
	}
	if opts.Registry == nil {
		opts.Registry = publish.NewRegistry()
	}
	if opts.Vault == nil {
		opts.Vault = NewVault(opts.Store, opts.Keyring)
	}
	if opts.Metrics == nil {
		opts.Metrics = NewMetricsRegistry()
	}
	if opts.PiperTTS == nil && opts.Media != nil {
		if p, ok := opts.Media.(PiperTTSService); ok {
			opts.PiperTTS = p
		}
	}
	s := &Server{opts: opts, st: opts.Store, log: opts.Logger.With("component", "web"), vault: opts.Vault,
		community: opts.Community,
		origin:    publicOrigin(opts.PublicURL), originHost: publicOriginHost(opts.PublicURL)}
	s.hsts = strings.HasPrefix(s.origin, "https://")
	s.probeDelay, s.probeRetry = autoProbeDelay, autoProbeRetry
	s.bgCtx, s.bgCancel = context.WithCancel(context.Background())
	s.wsRecheck = wsRecheckInterval
	s.initMediaLimiters()
	if opts.Sessions != nil {
		s.probe = opts.Sessions.Probe
	}
	index, _ := fs.ReadFile(s.frontendFS(), "index.html")
	s.spaCSP = spaCSP(index, opts.PublicURL)
	s.review = opts.Review
	if s.review == nil {
		ro := review.Options{}
		if opts.Pipeline != nil {
			ro.Validate = opts.Pipeline.Validate
			ro.ValidateLocal = opts.Pipeline.ValidateLocal
		}
		s.review = review.New(opts.Store, ro)
	}
	m, err := newHTTPMetrics(opts.Metrics, s)
	if err != nil {
		return nil, err
	}
	s.metrics = m
	s.mux = http.NewServeMux()
	s.routes()
	s.handler = s.chain(captureRoute(s.mux))
	return s, nil
}

// Handler returns the root handler with all middleware applied.
func (s *Server) Handler() http.Handler { return s.handler }

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.handler.ServeHTTP(w, r) }

// chain wraps the router: recovery and logging outermost, then security
// headers, the origin check and body limit, auth (puts the principal into
// the context) and CSRF.
func (s *Server) chain(h http.Handler) http.Handler {
	h = csrfExempt(auth.RequireCSRF(h), h)
	h = s.opts.Auth.Middleware(h)
	h = s.limitBodyWithMedia(h)
	h = s.checkOrigin(h)
	h = s.securityHeaders(h)
	h = s.metrics.middleware(h)
	h = s.recoverer(h)
	h = s.logRequests(h)
	return h
}

// csrfExempt sends login and setup past the CSRF token check: they
// authenticate with credentials instead of the session (a stale session
// cookie must not block a new login). Cross-site requests to them are
// rejected by checkOrigin (login CSRF).
func csrfExempt(checked, plain http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && (r.URL.Path == "/api/auth/login" || r.URL.Path == "/api/setup" || r.URL.Path == "/api/discord/interactions" || r.URL.Path == "/api/webhooks/source-sync") {
			plain.ServeHTTP(w, r)
			return
		}
		checked.ServeHTTP(w, r)
	})
}

func (s *Server) now() time.Time { return s.opts.Now().UTC() }

// Server timeouts and limits. There is no WriteTimeout: LLM probes and
// exports may take long, and WebSockets clear all deadlines on hijack.
const (
	readHeaderTimeout = 10 * time.Second
	readTimeout       = 2 * time.Minute // whole request incl. a 16 MiB upload
	idleTimeout       = 120 * time.Second
	maxHeaderBytes    = 64 << 10
)

// newHTTPServer returns the http.Server used by ListenAndServe.
func newHTTPServer(addr string, h http.Handler, log *slog.Logger) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           h,
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readTimeout,
		IdleTimeout:       idleTimeout,
		MaxHeaderBytes:    maxHeaderBytes,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
}

// ListenAndServe serves h on addr until ctx is cancelled, then shuts down
// gracefully within grace.
func ListenAndServe(ctx context.Context, addr string, h http.Handler, grace time.Duration, log *slog.Logger) error {
	srv := newHTTPServer(addr, h, log)
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	select {
	case err := <-errc:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
	}
	sctx, cancel := context.WithTimeout(context.Background(), grace)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil {
		_ = srv.Close()
		return err
	}
	return nil
}
