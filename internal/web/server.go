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
	"io/fs"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/redis/go-redis/v9"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/analytics"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/audit"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/content"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/crypto"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/llm"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/mcpclient"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media/inbox"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media/subtitles"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/pipeline"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/review"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/schedule"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/sessions"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/settings"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/source"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

// Default limits.
const (
	// DefaultMaxBodyBytes bounds JSON request bodies.
	DefaultMaxBodyBytes = 1 << 20
	// DefaultMaxUploadBytes bounds multipart uploads (credential archives).
	DefaultMaxUploadBytes = 16 << 20
	// DefaultMaxMediaUploadBytes bounds multipart uploads to /api/media/inbox/upload.
	DefaultMaxMediaUploadBytes = inbox.DefaultMaxFileBytes + (1 << 20)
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

	Review     *review.Service   // default review.New(Store, {Validate: Pipeline.Validate})
	Pipeline   *pipeline.Service // ideas, drafts, regenerate
	Schedule   *schedule.Service // planning endpoints
	Poller     *source.Poller    // POST /api/sources/{id}/poll
	Sources    *source.Registry  // default Poller.Registry() or source.DefaultRegistry()
	Jobs       *jobs.Client      // POST /api/llm/jobs/{id}/retry
	Queue      *jobs.Queue       // queue statistics
	Sessions   *sessions.Hub     // CLI sessions, probes, unpause
	Presets    *llm.PresetRegistry
	Registry   *publish.Registry // platform connectors
	Vault      *Vault            // default NewVault(Store, Keyring)
	FlowStudio *content.FlowStudio
	MediaInbox *inbox.Service
	Subtitles  *subtitles.Service          // default subtitles.NewService({AllowedDir: MediaDir})
	MediaDir   string                      // optional base dir confining local subtitle video paths
	Feedback   *analytics.FeedbackAnalyzer // default FeedbackAnalyzer on Store

	// PublicURL is ZENITCAST_PUBLIC_URL without trailing slash (OAuth
	// redirect URIs).
	PublicURL string
	// AllowAnyWebhookHost skips the Discord webhook host check when
	// accounts are created (tests and compatible self-hosted endpoints).
	AllowAnyWebhookHost bool
	// AllowCustomCommands (ZENITCAST_ALLOW_CUSTOM_COMMANDS) permits stdio
	// MCP server configurations and execution.
	AllowCustomCommands bool
	// MediaStorageDir is the base directory for local media asset storage.
	MediaStorageDir string
	// Media holds registered media providers (optional; created when nil).
	Media *media.Registry
	// MediaRouter orchestrates Smart-Fallback-Chain routing across Media (optional; created when nil).
	MediaRouter *media.Router
	// MediaBudget tracks and enforces monthly per-provider cost/asset limits (optional; created when nil).
	MediaBudget *media.BudgetGuard
	// AssetStore overrides local media asset storage (optional; created from
	// MediaStorageDir / settings when nil).
	AssetStore media.AssetStore
	// MediaPresets overrides the built-in MCP media presets.
	MediaPresets *media.PresetRegistry
	// MCPClientFactory overrides mcpclient.Dial (tests).
	MCPClientFactory media.ClientDialer
	// AllowLocalhostMCP permits loopback HTTP MCP/Gemini endpoints (tests).
	AllowLocalhostMCP bool
	// BlockPrivateMedia refuses RFC 1918 / private IP targets for MCP & Gemini
	// HTTP calls and downloads (wired from ZENITCAST_SOURCES_BLOCK_PRIVATE).
	BlockPrivateMedia bool
	// GeminiAPIKey is the optional environment fallback key (GEMINI_API_KEY)
	// used when no encrypted Gemini key is stored in the Vault.
	GeminiAPIKey string
	// GeminiHTTPClient overrides the HTTP client used by GeminiProvider (tests).
	GeminiHTTPClient *http.Client

	// Metrics is the Prometheus registry served at /metrics. nil creates a
	// private registry with the Go and process collectors.
	Metrics *prometheus.Registry
	// SeparateMetrics removes /metrics from this handler (it answers 404)
	// because the registry is served on its own listener
	// (ZENITCAST_METRICS_ADDR, see MetricsHandler).
	SeparateMetrics bool
	// Frontend overrides the embedded Angular build (tests).
	Frontend http.FileSystem

	Logger              *slog.Logger
	MaxBodyBytes        int64
	MaxUploadBytes      int64
	MaxMediaUploadBytes int64
	Now                 func() time.Time
}

// Server serves the API, the frontend and the health endpoints.
type Server struct {
	opts      Options
	st        *store.Store
	log       *slog.Logger
	review    *review.Service
	vault     *Vault
	subtitles *subtitles.Service
	feedback  *analytics.FeedbackAnalyzer
	mux       *http.ServeMux
	handler   http.Handler
	metrics   *httpMetrics

	mcpCfg       mcpConfigStore
	mcpSecrets   mcpSecretStore
	mediaSecrets mediaSecretStore
	mcpPresets   *media.PresetRegistry
	mcpDial      media.ClientDialer
	mediaReg     *media.Registry
	mediaRouter  *media.Router
	budgetGuard  *media.BudgetGuard
	assetStore   media.AssetStore
	mediaGen     pipeline.MediaGenerator
	draftMedia   draftMediaStore

	origin string // scheme://host of PublicURL ("" when unset)
	hsts   bool   // PublicURL uses https
	spaCSP string // Content-Security-Policy of the frontend

	// Probes after configuration changes (see autoprobe.go).
	probe      probeFunc // nil without Sessions
	probeDelay time.Duration
	probeRetry time.Duration
	unsubMedia func() // unsubscribes settings.KeyMedia live sync on Close
	bg         sync.WaitGroup
	bgCtx      context.Context // canceled by Close
	bgCancel   context.CancelFunc
	bgMu       sync.Mutex
	bgClosed   bool

	// wsRecheck is how often an open session socket re-checks the login
	// session and role of its user (see ws.go).
	wsRecheck time.Duration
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
	if opts.MaxMediaUploadBytes <= 0 {
		if opts.MediaInbox != nil {
			opts.MaxMediaUploadBytes = opts.MediaInbox.MaxBytes() + (1 << 20)
		} else {
			opts.MaxMediaUploadBytes = DefaultMaxMediaUploadBytes
		}
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.FlowStudio == nil {
		opts.FlowStudio = content.NewFlowStudio(content.Options{
			Store: opts.Store,
			Brand: opts.Settings.Brand,
			Now:   opts.Now,
		})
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
	if opts.Media == nil {
		opts.Media = media.NewRegistry()
	}
	if opts.MediaPresets == nil {
		opts.MediaPresets = media.DefaultPresetRegistry()
	}
	if opts.MCPClientFactory == nil {
		opts.MCPClientFactory = mcpclient.Dial
	}
	mediaCfg := opts.Settings.Media()
	storageDir := strings.TrimSpace(mediaCfg.AssetStorage.Dir)
	if storageDir == "" {
		storageDir = strings.TrimSpace(opts.MediaStorageDir)
	}
	assetStore := opts.AssetStore
	if assetStore == nil && storageDir != "" {
		if as, err := media.NewLocalAssetStore(media.LocalAssetStoreOptions{
			Dir:           storageDir,
			MaxAssetBytes: mediaCfg.AssetStorage.MaxAssetBytes,
		}); err == nil {
			assetStore = as
		} else {
			opts.Logger.Warn("media asset store unavailable", "dir", storageDir, "err", err)
		}
	}
	budgetGuard := opts.MediaBudget
	if budgetGuard == nil {
		var bs media.BudgetStore
		if storageDir != "" {
			if fbs, err := media.NewFileBudgetStore(filepath.Join(storageDir, "budget-usage.json")); err == nil {
				bs = fbs
			} else {
				opts.Logger.Warn("media file budget store unavailable, falling back to memory", "dir", storageDir, "err", err)
			}
		}
		budgetGuard = media.NewBudgetGuard(media.BudgetGuardOptions{
			Store:    bs,
			Policies: mediaCfg.Budgets,
			Logger:   opts.Logger,
			Now:      opts.Now,
		})
	}
	mediaRouter := opts.MediaRouter
	if mediaRouter == nil {
		mediaRouter = media.NewRouter(media.RouterOptions{
			Registry: opts.Media,
			Budget:   budgetGuard,
			Routing:  mediaCfg.Routing,
			Logger:   opts.Logger,
			Now:      opts.Now,
		})
	}
	var mediaGen pipeline.MediaGenerator
	if opts.Pipeline != nil && opts.Pipeline.Media() != nil {
		mediaGen = opts.Pipeline.Media()
	} else {
		mediaGen = pipeline.NewMediaOrchestrator(pipeline.MediaOrchestratorOptions{
			Registry: opts.Media,
			Router:   mediaRouter,
			Store:    assetStore,
			Logger:   opts.Logger,
			Now:      opts.Now,
		})
	}
	if opts.Subtitles == nil {
		opts.Subtitles = subtitles.NewService(subtitles.ServiceOptions{AllowedDir: opts.MediaDir})
	}
	if opts.Feedback == nil {
		opts.Feedback = analytics.NewFeedbackAnalyzer(analytics.FeedbackConfig{
			Source:   opts.Store,
			Location: func() *time.Location { return opts.Settings.General().Location() },
		})
	}
	s := &Server{
		opts: opts, st: opts.Store, log: opts.Logger.With("component", "web"), vault: opts.Vault,
		subtitles:    opts.Subtitles,
		feedback:     opts.Feedback,
		origin:       publicOrigin(opts.PublicURL),
		mcpCfg:       settingsMCPConfig{svc: opts.Settings},
		mcpSecrets:   opts.Vault,
		mediaSecrets: opts.Vault,
		mcpPresets:   opts.MediaPresets,
		mcpDial:      opts.MCPClientFactory,
		mediaReg:     opts.Media,
		mediaRouter:  mediaRouter,
		budgetGuard:  budgetGuard,
		assetStore:   assetStore,
		mediaGen:     mediaGen,
	}
	s.syncMediaRegistry(mediaCfg)
	s.unsubMedia = opts.Settings.Subscribe(func(c settings.Change) {
		if c.Key == settings.KeyMedia {
			s.syncMediaRegistry(opts.Settings.Media())
		}
	})
	s.hsts = strings.HasPrefix(s.origin, "https://")
	s.probeDelay, s.probeRetry = autoProbeDelay, autoProbeRetry
	s.bgCtx, s.bgCancel = context.WithCancel(context.Background())
	s.wsRecheck = wsRecheckInterval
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
		}
		s.review = review.New(opts.Store, ro)
	}
	s.draftMedia = prodDraftMediaStore{st: opts.Store, rv: s.review}
	m, err := newHTTPMetrics(opts.Metrics, s)
	if err != nil {
		return nil, err
	}
	s.metrics = m
	if opts.Poller != nil {
		opts.Poller.AddSyncObserver(m.observeFeedSync)
	}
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
	h = s.limitBody(h)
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
		if r.Method == http.MethodPost && (r.URL.Path == "/api/auth/login" || r.URL.Path == "/api/setup") {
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
