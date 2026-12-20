package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/crypto"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/env"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs/jobstest"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/discord"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/web"
)

// roleRun is a Run started by startRole.
type roleRun struct {
	base  string
	queue *jobs.Queue
	stop  func() error
}

// startRole runs role with a fresh Redis prefix. Only Redis and a data
// directory are configured; setup adds whatever the role needs. The
// returned stop cancels Run and returns its error.
func startRole(t *testing.T, role env.Role, setup func(cfg *env.Config, o *Options)) *roleRun {
	t.Helper()
	rdb, prefix := jobstest.Redis(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	cfg := &env.Config{Role: role, RedisURL: os.Getenv(jobstest.EnvRedisURL), RedisPrefix: prefix,
		ListenAddr: ln.Addr().String(), DataDir: t.TempDir(), LogLevel: "info", LogFormat: "text"}
	ready := make(chan string, 1)
	o := Options{Config: cfg, Logger: slog.New(slog.NewTextHandler(testWriter{t}, &slog.HandlerOptions{Level: slog.LevelWarn})),
		Listener: ln, Ready: func(a string) { ready <- a }, WorkerProbeTick: -1, WorkerName: "role-worker",
		PollerTick: time.Hour, SchedulerTick: time.Hour, TokenProbeTick: -1, JobRecoveryInterval: -1,
		Registry: func(*web.Vault, *env.Config) *publish.Registry {
			return publish.NewRegistry(discord.New(discord.Options{AllowAnyHost: true}))
		}}
	if setup != nil {
		setup(cfg, &o)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, o) }()
	var stopped atomic.Bool
	var runErr error
	stop := func() error {
		if stopped.Swap(true) {
			return runErr
		}
		cancel()
		select {
		case runErr = <-done:
		case <-time.After(30 * time.Second):
			t.Error("Run did not stop within 30s")
		}
		return runErr
	}
	t.Cleanup(func() { _ = stop() })
	select {
	case <-ready:
	case err := <-done:
		stopped.Store(true)
		t.Fatalf("Run stopped early: %v", err)
	case <-time.After(60 * time.Second):
		t.Fatal("role did not become ready")
	}
	return &roleRun{base: "http://" + ln.Addr().String(), queue: jobs.NewQueue(rdb, prefix), stop: stop}
}

func workerAlive(t *testing.T, q *jobs.Queue) bool {
	t.Helper()
	ok, err := q.WorkerAlive(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

// The worker role must start without a database and without an encryption
// key: it only talks to Redis and serves the worker endpoints.
func TestRunWorkerRoleWithoutDatabaseOrKey(t *testing.T) {
	r := startRole(t, env.RoleWorker, func(cfg *env.Config, o *Options) {
		// Never contacted: a worker that tried to open it would hang
		// in openStore and never become ready.
		cfg.DatabaseURL = "postgres://zenitcast@127.0.0.1:1/none?connect_timeout=1"
	})
	waitFor(t, "worker heartbeat", 10*time.Second, func() bool { return workerAlive(t, r.queue) })

	if code, _ := get(t, r.base+"/healthz"); code != 200 {
		t.Errorf("healthz: %d", code)
	}
	if code, body := get(t, r.base+"/readyz"); code != 200 || !strings.Contains(body, `"redis":"ok"`) {
		t.Errorf("readyz: %d %s", code, body)
	}
	// Without a separate metrics address the worker serves /metrics itself.
	if code, body := get(t, r.base+"/metrics"); code != 200 || !strings.Contains(body, "go_goroutines") {
		t.Errorf("metrics: %d %.200s", code, body)
	}
	// No app API in the worker role.
	if code, body := get(t, r.base+"/api/platforms"); code != 404 || !strings.Contains(body, "Worker") {
		t.Errorf("api on worker: %d %s", code, body)
	}
	if err := r.stop(); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

func TestRunWorkerRoleSeparateMetrics(t *testing.T) {
	mln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	metricsReady := make(chan string, 1)
	r := startRole(t, env.RoleWorker, func(cfg *env.Config, o *Options) {
		cfg.MetricsAddr = mln.Addr().String()
		o.MetricsListener = mln
		o.MetricsReady = func(a string) { metricsReady <- a }
	})
	select {
	case <-metricsReady:
	case <-time.After(10 * time.Second):
		t.Fatal("metrics listener not ready")
	}
	if code, body := get(t, r.base+"/metrics"); code != 404 || strings.Contains(body, "go_goroutines") {
		t.Errorf("/metrics on the worker listener: %d", code)
	}
	if code, body := get(t, "http://"+mln.Addr().String()+"/metrics"); code != 200 || !strings.Contains(body, "go_goroutines") {
		t.Errorf("metrics listener: %d %.200s", code, body)
	}
}

// The app role serves the API and runs no worker.
func TestRunAppRoleStartsNoWorker(t *testing.T) {
	_ = storetest.URL(t)
	_, dbURL := storetest.NewUnmigrated(t)
	key, _ := crypto.RandomBytes(32)
	r := startRole(t, env.RoleApp, func(cfg *env.Config, o *Options) {
		cfg.DatabaseURL, cfg.EncryptionKey, cfg.SetupKey = dbURL, key, testSetupKey
		cfg.PublicURL = "http://127.0.0.1"
	})
	if code, _ := get(t, r.base+"/healthz"); code != 200 {
		t.Errorf("healthz: %d", code)
	}
	if code, body := get(t, r.base+"/api/platforms"); code == 404 || strings.Contains(body, "Worker bietet") {
		t.Errorf("app API not served: %d %s", code, body)
	}
	// The worker would set its heartbeat right after start; give it
	// time to show up if it (wrongly) ran.
	time.Sleep(500 * time.Millisecond)
	if workerAlive(t, r.queue) {
		t.Error("app role started a worker")
	}
	if err := r.stop(); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

func TestRunAllRoleStartsWorker(t *testing.T) {
	_ = storetest.URL(t)
	_, dbURL := storetest.NewUnmigrated(t)
	key, _ := crypto.RandomBytes(32)
	r := startRole(t, env.RoleAll, func(cfg *env.Config, o *Options) {
		cfg.DatabaseURL, cfg.EncryptionKey, cfg.SetupKey = dbURL, key, testSetupKey
		cfg.PublicURL = "http://127.0.0.1"
	})
	waitFor(t, "worker heartbeat", 10*time.Second, func() bool { return workerAlive(t, r.queue) })
	if code, _ := get(t, r.base+"/api/platforms"); code == 404 {
		t.Errorf("app API not served in role all: %d", code)
	}
}

func TestRunStartupErrors(t *testing.T) {
	if err := Run(context.Background(), Options{}); err == nil || !strings.Contains(err.Error(), "config is required") {
		t.Errorf("nil config: %v", err)
	}
	if err := Run(context.Background(), Options{Config: &env.Config{Role: "bogus"}}); err == nil ||
		!strings.Contains(err.Error(), `invalid role "bogus"`) {
		t.Errorf("invalid role: %v", err)
	}
	if err := Run(context.Background(), Options{Config: &env.Config{Role: env.RoleWorker, RedisURL: "http://nope"}}); err == nil ||
		!strings.Contains(err.Error(), env.VarRedisURL) {
		t.Errorf("invalid redis URL: %v", err)
	}
	// An unreachable Redis is retried until the context ends.
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := Run(ctx, Options{Config: &env.Config{Role: env.RoleWorker, RedisURL: "redis://127.0.0.1:1"}})
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 10*time.Second {
		t.Errorf("unreachable redis: %v after %v", err, time.Since(start))
	}
}

func TestRunInvalidPresets(t *testing.T) {
	_, prefix := jobstest.Redis(t)
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "presets"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "presets", "broken.json"), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := Run(context.Background(), Options{Config: &env.Config{Role: env.RoleWorker,
		RedisURL: os.Getenv(jobstest.EnvRedisURL), RedisPrefix: prefix, DataDir: dir}})
	if err == nil || !strings.Contains(err.Error(), "load presets") {
		t.Fatalf("broken preset: %v", err)
	}
}

// A failing app start (here: no encryption key) returns the error after
// the store was opened and migrated, without serving.
func TestRunAppStartFailure(t *testing.T) {
	_, prefix := jobstest.Redis(t)
	_ = storetest.URL(t)
	_, dbURL := storetest.NewUnmigrated(t)
	var ready atomic.Bool
	err := Run(context.Background(), Options{
		Config: &env.Config{Role: env.RoleAll, RedisURL: os.Getenv(jobstest.EnvRedisURL), RedisPrefix: prefix,
			DatabaseURL: dbURL, DataDir: t.TempDir(), ListenAddr: "127.0.0.1:0"},
		Logger: slog.New(slog.NewTextHandler(testWriter{t}, nil)),
		Ready:  func(string) { ready.Store(true) },
	})
	if err == nil || !strings.Contains(err.Error(), "encryption key") {
		t.Fatalf("app without key: %v", err)
	}
	if ready.Load() {
		t.Error("server became ready although the app failed to start")
	}
}

// An unreachable database is retried until the context ends.
func TestRunAppUnreachableDatabase(t *testing.T) {
	_, prefix := jobstest.Redis(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	key, _ := crypto.RandomBytes(32)
	err := Run(ctx, Options{
		Config: &env.Config{Role: env.RoleApp, RedisURL: os.Getenv(jobstest.EnvRedisURL), RedisPrefix: prefix,
			DatabaseURL: "postgres://zenitcast@127.0.0.1:1/none?connect_timeout=1", EncryptionKey: key,
			DataDir: t.TempDir(), ListenAddr: "127.0.0.1:0"},
		Logger: slog.New(slog.NewTextHandler(testWriter{t}, nil)),
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("unreachable database: %v", err)
	}
}

// A component that fails after the start (here: the HTTP listener) stops
// every other component and is returned by Run.
func TestRunComponentFailureStopsAll(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		setup      func(busy string, cfg *env.Config, o *Options)
	}{
		{"http", "http: ", func(busy string, cfg *env.Config, o *Options) {
			cfg.ListenAddr = busy
		}},
		{"metrics", "metrics-http: ", func(busy string, cfg *env.Config, o *Options) {
			cfg.ListenAddr = "127.0.0.1:0"
			cfg.MetricsAddr = busy
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, prefix := jobstest.Redis(t)
			busy, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer busy.Close()
			cfg := &env.Config{Role: env.RoleWorker, RedisURL: os.Getenv(jobstest.EnvRedisURL), RedisPrefix: prefix,
				DataDir: t.TempDir()}
			o := Options{Config: cfg, Logger: slog.New(slog.NewTextHandler(testWriter{t}, nil)), WorkerProbeTick: -1}
			tc.setup(busy.Addr().String(), cfg, &o)
			done := make(chan error, 1)
			go func() { done <- Run(context.Background(), o) }()
			select {
			case err := <-done:
				isAddrInUse := err != nil && (errors.Is(err, syscall.EADDRINUSE) || errors.Is(err, syscall.Errno(10048)) ||
					strings.Contains(err.Error(), "address already in use"))
				if err == nil || !strings.HasPrefix(err.Error(), tc.want) || !isAddrInUse {
					t.Fatalf("Run: %v", err)
				}
			case <-time.After(30 * time.Second):
				t.Fatal("Run did not stop after the listener failed")
			}
		})
	}
}

func TestGroup(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	g := &group{cancel: cancel, log: slog.New(slog.NewTextHandler(testWriter{t}, nil))}
	g.go_("waits", func() error { <-ctx.Done(); return nil })
	g.go_("panics", func() error { panic("boom") })
	g.wait()
	if ctx.Err() == nil {
		t.Fatal("a panicking component did not cancel the group")
	}
	if err := g.firstErr(); err == nil || err.Error() != "panics: panic: boom" {
		t.Fatalf("firstErr = %v", err)
	}
	// Only the first error is kept.
	g.go_("later", func() error { return errors.New("second") })
	g.wait()
	if err := g.firstErr(); err.Error() != "panics: panic: boom" {
		t.Fatalf("firstErr after second failure = %v", err)
	}
	if ignoreCanceled(context.Canceled) != nil || ignoreCanceled(errors.New("x")) == nil {
		t.Fatal("ignoreCanceled")
	}
}
