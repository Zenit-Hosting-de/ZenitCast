package sessions_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs/jobstest"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/llm"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/sessions"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/worker"
)

type env struct {
	hub     *sessions.Hub
	q       *jobs.Queue
	dataDir string
}

func setup(t *testing.T, loginTimeout time.Duration) *env {
	t.Helper()
	rdb, prefix := jobstest.Redis(t)
	q := jobs.NewQueue(rdb, prefix)
	hub := sessions.New(sessions.Options{Queue: q, ReplyTimeout: 30 * time.Second})

	ctx := context.Background()
	if _, err := hub.Start(ctx, "fake", sessions.KindLogin, "admin"); !errors.Is(err, sessions.ErrWorkerUnavailable) {
		t.Fatalf("start without worker: %v", err)
	}

	reg := llm.NewPresetRegistry()
	if err := reg.Add(jobstest.FakePreset(t)); err != nil {
		t.Fatal(err)
	}
	cfg := llm.Config{Adapters: map[string]llm.AdapterConfig{
		"fake": jobstest.FakeAdapterConfig(map[string]string{"FAKECLI_MODE": "text"}),
	}}
	cfg.ApplyDefaults()
	dataDir := t.TempDir()
	w, err := worker.New(worker.Options{
		Queue: q, Config: func() llm.Config { return cfg }, Presets: reg, DataDir: dataDir,
		SandboxRoot: t.TempDir(), ConsumerName: "w", ProbeTick: -1, Heartbeat: 200 * time.Millisecond,
		LoginTimeout: loginTimeout,
	})
	if err != nil {
		t.Fatal(err)
	}
	wctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = w.Run(wctx) }()
	t.Cleanup(func() { cancel(); <-done })
	deadline := time.Now().Add(5 * time.Second)
	for {
		if ok, _ := hub.WorkerAlive(ctx); ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("worker heartbeat missing")
		}
		time.Sleep(20 * time.Millisecond)
	}
	return &env{hub: hub, q: q, dataDir: dataDir}
}

// collect reads events until exit or until stop returns true.
func collect(t *testing.T, ch <-chan sessions.Event, stop func(string) bool) (string, *sessions.Event) {
	t.Helper()
	var out strings.Builder
	timeout := time.After(30 * time.Second)
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				return out.String(), nil
			}
			if ev.Type == jobs.EventExit {
				return out.String(), &ev
			}
			out.WriteString(ev.Text)
			if stop != nil && stop(out.String()) {
				return out.String(), nil
			}
		case <-timeout:
			t.Fatalf("timeout; output so far: %q", out.String())
		}
	}
}

func TestLoginSessionPTYEcho(t *testing.T) {
	e := setup(t, time.Minute)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	id, err := e.hub.Start(ctx, "fake", sessions.KindLogin, "admin")
	if err != nil {
		t.Fatal(err)
	}
	ch, err := e.hub.Subscribe(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	out, _ := collect(t, ch, func(s string) bool { return strings.Contains(s, "Code: ") })
	if strings.ContainsRune(out, 0x1b) {
		t.Fatalf("escape sequences not stripped: %q", out)
	}
	if err := e.hub.SendInput(ctx, id, "abc123"); err != nil {
		t.Fatal(err)
	}
	rest, exit := collect(t, ch, nil)
	if exit == nil || exit.Code != 3 || !strings.Contains(rest, "Danke abc123") {
		t.Fatalf("exit %+v output %q", exit, rest)
	}
	// A late subscriber replays the whole session.
	ch2, err := e.hub.Subscribe(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	all, exit := collect(t, ch2, nil)
	if exit == nil || !strings.Contains(all, "Code: ") || !strings.Contains(all, "Danke abc123") {
		t.Fatalf("replay = %q", all)
	}
}

func TestLoginSessionTimeout(t *testing.T) {
	e := setup(t, 700*time.Millisecond)
	ctx := context.Background()
	id, err := e.hub.Start(ctx, "fake", sessions.KindLogin, "admin")
	if err != nil {
		t.Fatal(err)
	}
	ch, _ := e.hub.Subscribe(ctx, id)
	out, exit := collect(t, ch, nil)
	if exit == nil || exit.Code == 0 || !strings.Contains(out, "Zeitlimit") {
		t.Fatalf("exit %+v output %q", exit, out)
	}
}

func TestInstallUninstallAndInputRules(t *testing.T) {
	e := setup(t, time.Minute)
	ctx := context.Background()
	id, err := e.hub.Start(ctx, "fake", sessions.KindInstall, "admin")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.hub.SendInput(ctx, id, "x"); !errors.Is(err, sessions.ErrNotInteractive) {
		t.Fatalf("input to install session: %v", err)
	}
	ch, _ := e.hub.Subscribe(ctx, id)
	out, exit := collect(t, ch, nil)
	if exit == nil || exit.Code != 0 || !strings.Contains(out, "installiere fakecli\n") || !strings.Contains(out, "Status: UP, Version fakecli 1.2.3") {
		t.Fatalf("install: exit %+v output %q", exit, out)
	}
	if _, err := os.Lstat(filepath.Join(e.dataDir, "tools", "bin", "fakecli")); err != nil {
		t.Fatal("fakecli not installed")
	}
	if _, h, _ := e.hub.Health(ctx, "fake"); h != domain.HealthUp {
		t.Fatalf("health after install = %q", h)
	}

	id, _ = e.hub.Start(ctx, "fake", sessions.KindUninstall, "admin")
	ch, _ = e.hub.Subscribe(ctx, id)
	out, exit = collect(t, ch, nil)
	if exit == nil || exit.Code != 0 || !strings.Contains(out, "entfernt") {
		t.Fatalf("uninstall: exit %+v output %q", exit, out)
	}
	if _, h, _ := e.hub.Health(ctx, "fake"); h != domain.HealthNotInstalled {
		t.Fatalf("health after uninstall = %q", h)
	}

	// Unknown adapter: the session ends with an explanation.
	id, _ = e.hub.Start(ctx, "nope", sessions.KindInstall, "admin")
	ch, _ = e.hub.Subscribe(ctx, id)
	out, exit = collect(t, ch, nil)
	if exit == nil || exit.Code != -1 || !strings.Contains(out, "Unbekannter Adapter") {
		t.Fatalf("unknown adapter: %+v %q", exit, out)
	}
	if _, err := e.hub.Subscribe(ctx, "does-not-exist"); !errors.Is(err, sessions.ErrUnknownSession) {
		t.Fatalf("subscribe unknown: %v", err)
	}
}

func TestProbeImportAndUnpause(t *testing.T) {
	e := setup(t, time.Minute)
	ctx := context.Background()
	u, err := e.hub.Probe(ctx, "fake", nil)
	if err != nil || u.Health != domain.HealthNotInstalled {
		t.Fatalf("probe = %+v %v", u, err)
	}

	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	tw.WriteHeader(&tar.Header{Name: "../escape", Typeflag: tar.TypeReg, Size: 1, Mode: 0o600})
	tw.Write([]byte("x"))
	tw.Close()
	gz.Close()
	if _, err := e.hub.ImportCredentials(ctx, "fake", buf.Bytes(), "admin"); err == nil || !strings.Contains(err.Error(), "unsafe") {
		t.Fatalf("unsafe import: %v", err)
	}
	buf.Reset()
	gz = gzip.NewWriter(&buf)
	tw = tar.NewWriter(gz)
	tw.WriteHeader(&tar.Header{Name: "token.json", Typeflag: tar.TypeReg, Size: 2, Mode: 0o600})
	tw.Write([]byte("{}"))
	tw.Close()
	gz.Close()
	if _, err := e.hub.ImportCredentials(ctx, "fake", buf.Bytes(), "admin"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(e.dataDir, "cli-home", "fake", "token.json")); err != nil {
		t.Fatal(err)
	}

	until := time.Now().Add(time.Hour)
	// Pause through the router state and clear it through the hub.
	if err := e.q.Redis().Set(ctx, e.q.Keys().Paused("fake"), `{"until":"`+until.UTC().Format(time.RFC3339Nano)+`"}`, time.Hour).Err(); err != nil {
		t.Fatal(err)
	}
	if p, _, _ := e.hub.Health(ctx, "fake"); p.IsZero() {
		t.Fatal("pause not visible")
	}
	if err := e.hub.Unpause(ctx, "fake"); err != nil {
		t.Fatal(err)
	}
	if p, _, _ := e.hub.Health(ctx, "fake"); !p.IsZero() {
		t.Fatal("still paused")
	}
}
