package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/env"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/llm"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/mcp"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/settings"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/source"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/web"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/worker"
)

// ShutdownGrace bounds the graceful HTTP shutdown.
const ShutdownGrace = 20 * time.Second

// Options configure Run. Only Config is required; the other fields exist
// for tests and embedding.
type Options struct {
	Config  *env.Config
	Logger  *slog.Logger
	Version string

	// Listener replaces listening on Config.ListenAddr.
	Listener net.Listener
	// Ready is called once the HTTP server accepts connections, with its
	// address.
	Ready func(addr string)
	// MetricsListener replaces listening on Config.MetricsAddr (only used
	// when Config.MetricsAddr is set).
	MetricsListener net.Listener
	// MetricsReady is called once the metrics listener accepts
	// connections, with its address.
	MetricsReady func(addr string)

	// Registry builds the platform connectors from the vault (default:
	// every built-in connector, OAuth clients read from the vault).
	Registry func(v *web.Vault, cfg *env.Config) *publish.Registry
	// AllowAnyWebhookHost skips the Discord webhook host check.
	AllowAnyWebhookHost bool

	// Loop intervals (0 = package defaults).
	SchedulerTick   time.Duration
	PollerTick      time.Duration
	HousekeepingInt time.Duration
	WorkerProbeTick time.Duration
	WorkerName      string
	// TokenProbeTick is how often the app checks whether the worker needs
	// the stored adapter tokens (default 15s, < 0 disables).
	TokenProbeTick time.Duration
	// JobRecoveryInterval is how often lost LLM jobs (QUEUED/RUNNING in the
	// database, missing in Redis) are looked for (default 5m, < 0 disables).
	JobRecoveryInterval time.Duration
}

// Run starts the configured role(s) and blocks until ctx is cancelled or a
// component fails. It shuts everything down gracefully before returning.
func Run(ctx context.Context, o Options) error {
	if o.Config == nil {
		return errors.New("config is required")
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	cfg, log := o.Config, o.Logger
	if !cfg.Role.Valid() {
		return fmt.Errorf("invalid role %q", cfg.Role)
	}
	if o.Version != "" {
		source.Version = o.Version
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	g := &group{cancel: cancel, log: log}

	rdb, err := openRedis(ctx, cfg.RedisURL)
	if err != nil {
		return err
	}
	defer rdb.Close()

	var app *appParts
	defer func() {
		// Cancel and drain background goroutines before closing server,
		// media services, MCP pool, store, and Redis (registered after
		// rdb.Close so LIFO runs this first).
		cancel()
		g.wait()
		closeAppParts(app)
	}()

	presets, err := llm.LoadPresets(filepath.Join(cfg.DataDir, "presets"))
	if err != nil {
		return fmt.Errorf("load presets: %w", err)
	}
	reg := web.NewMetricsRegistry()
	queue := jobs.NewQueue(rdb, cfg.RedisPrefix)
	if err := queue.EnsureGroups(ctx); err != nil {
		return fmt.Errorf("redis groups: %w", err)
	}

	var handler http.Handler
	var llmConfig func() llm.Config

	if cfg.Role.RunsApp() {
		app, err = startApp(ctx, g, o, rdb, queue, presets, reg)
		if err != nil {
			return err
		}
		handler = app.server.Handler()
		llmConfig = app.settings.LLM
	}

	if cfg.Role.RunsWorker() {
		if llmConfig == nil {
			ro, err := settings.New(settings.Options{Redis: rdb, RedisPrefix: cfg.RedisPrefix, Logger: log,
				AllowCustomCommands: cfg.AllowCustomCommands, Presets: presets})
			if err != nil {
				return err
			}
			if err := loadWithRetry(ctx, ro, log); err != nil {
				return err
			}
			g.go_("settings", func() error { return ignoreCanceled(ro.Run(ctx)) })
			llmConfig = ro.LLM
		}
		wm, err := worker.NewMetrics(reg)
		if err != nil {
			return err
		}
		w, err := worker.New(worker.Options{
			Queue: queue, Config: llmConfig, Presets: presets, AllowCustomCommands: cfg.AllowCustomCommands,
			DataDir: cfg.DataDir, Logger: log, Metrics: wm, ProbeTick: o.WorkerProbeTick, ConsumerName: o.WorkerName,
		})
		if err != nil {
			return err
		}
		g.go_("worker", func() error { return ignoreCanceled(w.Run(ctx)) })
		if handler == nil {
			workerReg := reg
			if cfg.MetricsAddr != "" {
				workerReg = nil
			}
			handler = web.WorkerHandler(rdb, workerReg)
		}
	}

	if cfg.MetricsAddr != "" {
		mh := web.MetricsHandler(reg)
		g.go_("metrics-http", func() error {
			return serveHTTP(ctx, o.MetricsListener, cfg.MetricsAddr, mh, o.MetricsReady, "metrics", log)
		})
	}
	g.go_("http", func() error { return serveHTTP(ctx, o.Listener, cfg.ListenAddr, handler, o.Ready, "http", log) })
	<-ctx.Done()
	g.wait()
	return g.firstErr()
}

type appParts struct {
	st       *store.Store
	settings *settings.Service
	mediaSvc *media.Service
	mcpPool  *mcp.Pool
	server   *web.Server
}

// closeAppParts tears down initialized app dependencies in reverse dependency
// order after HTTP handlers and background goroutines have drained.
func closeAppParts(app *appParts) {
	if app == nil {
		return
	}
	if app.server != nil {
		app.server.Close()
	}
	if app.mediaSvc != nil {
		_ = app.mediaSvc.Close()
	}
	if app.mcpPool != nil {
		_ = app.mcpPool.Close()
	}
	if app.st != nil {
		app.st.Close()
	}
}

// --- helpers ------------------------------------------------------------------

func openRedis(ctx context.Context, url string) (*redis.Client, error) {
	opt, err := redis.ParseURL(url)
	if err != nil {
		return nil, fmt.Errorf("%s: invalid URL", env.VarRedisURL)
	}
	rdb := redis.NewClient(opt)
	var last error
	for i := 0; i < 30; i++ {
		pctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		last = rdb.Ping(pctx).Err()
		cancel()
		if last == nil {
			return rdb, nil
		}
		select {
		case <-ctx.Done():
			rdb.Close()
			return nil, ctx.Err()
		case <-time.After(time.Second):
		}
	}
	rdb.Close()
	return nil, fmt.Errorf("redis unreachable: %w", last)
}

func openStore(ctx context.Context, url string, log *slog.Logger) (*store.Store, error) {
	var last error
	for i := 0; i < 30; i++ {
		st, err := store.Open(ctx, url)
		if err == nil {
			return st, nil
		}
		last = err
		log.Warn("database not reachable yet", "err", err)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
	return nil, fmt.Errorf("database unreachable: %w", last)
}

func loadWithRetry(ctx context.Context, s *settings.Service, log *slog.Logger) error {
	for {
		err := s.Load(ctx)
		if err == nil {
			return nil
		}
		log.Warn("loading configuration failed, retrying", "err", err)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(3 * time.Second):
		}
	}
}

func ignoreCanceled(err error) error {
	if errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}

// serveHTTP serves h on ln (or a new listener on addr) until ctx ends.
func serveHTTP(ctx context.Context, ln net.Listener, addr string, h http.Handler, ready func(string), name string,
	log *slog.Logger) error {
	if ln == nil {
		var err error
		if ln, err = net.Listen("tcp", addr); err != nil {
			return err
		}
	}
	srv := &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       2 * time.Minute,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
		BaseContext:       func(net.Listener) context.Context { return context.WithoutCancel(ctx) },
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	log.Info(name+" server listening", "addr", ln.Addr().String())
	if ready != nil {
		ready(ln.Addr().String())
	}
	select {
	case err := <-errc:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
	}
	sctx, cancel := context.WithTimeout(context.Background(), ShutdownGrace)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil {
		_ = srv.Close()
	}
	return nil
}

// group runs goroutines; the first error cancels the context.
type group struct {
	wg     sync.WaitGroup
	cancel context.CancelFunc
	log    *slog.Logger
	mu     sync.Mutex
	err    error
}

func (g *group) go_(name string, fn func() error) {
	g.wg.Add(1)
	go func() {
		defer g.wg.Done()
		defer func() {
			if v := recover(); v != nil {
				g.fail(name, fmt.Errorf("panic: %v", v))
			}
		}()
		if err := fn(); err != nil {
			g.fail(name, err)
		}
	}()
}

func (g *group) fail(name string, err error) {
	g.log.Error("component failed", "component", name, "err", err)
	g.mu.Lock()
	if g.err == nil {
		g.err = fmt.Errorf("%s: %w", name, err)
	}
	g.mu.Unlock()
	g.cancel()
}

func (g *group) wait() { g.wg.Wait() }

func (g *group) firstErr() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.err
}
