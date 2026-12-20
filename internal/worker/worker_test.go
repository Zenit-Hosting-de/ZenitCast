package worker

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs/jobstest"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/llm"
)

func TestANSIStripper(t *testing.T) {
	var s ansiStripper
	in := "\x1b[1;32mgrün\x1b[0m\r\n\x1b]8;;https://x\x1b\\Link\x1b]8;;\x07 \x1b(Bok\x07\x08\r50%\rfertig"
	var got string
	// Feed byte by byte: sequences and runes are split across chunks.
	for i := 0; i < len(in); i++ {
		got += s.Strip([]byte{in[i]})
	}
	got += s.Flush()
	want := "grün\nLink ok\n50%\nfertig"
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	// Flush resets an incomplete escape sequence so subsequent text is kept.
	s.Strip([]byte("\x1b[31"))
	_ = s.Flush()
	if got := s.Strip([]byte("visible")); got != "visible" {
		t.Fatalf("after Flush got %q, want %q", got, "visible")
	}
}

func tarGz(t *testing.T, entries ...tar.Header) []byte {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, h := range entries {
		body := []byte("data:" + h.Name)
		if h.Typeflag == tar.TypeReg {
			h.Size = int64(len(body))
		}
		if h.Mode == 0 {
			h.Mode = 0o644
		}
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			tw.Write(body)
		}
	}
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

func zipArchive(t *testing.T, names ...string) []byte {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, n := range names {
		w, err := zw.Create(n)
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte("x"))
	}
	zw.Close()
	return buf.Bytes()
}

func TestImportArchive(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix-only test")
	}
	dataDir := t.TempDir()
	home := filepath.Join(dataDir, "cli-home")
	target := filepath.Join(home, ".claude")
	good := tarGz(t,
		tar.Header{Name: ".claude/", Typeflag: tar.TypeDir},
		tar.Header{Name: ".claude/.credentials.json", Typeflag: tar.TypeReg},
	)
	if err := ImportArchive(dataDir, "claude", ".claude", good, ArchiveLimits{}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(target, ".credentials.json"))
	if err != nil || string(b) != "data:.claude/.credentials.json" {
		t.Fatalf("content %q %v", b, err)
	}
	if fi, _ := os.Stat(filepath.Join(target, ".credentials.json")); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode())
	}

	bad := map[string][]byte{
		"traversal":     tarGz(t, tar.Header{Name: "../../evil", Typeflag: tar.TypeReg}),
		"nested-dotdot": tarGz(t, tar.Header{Name: "a/../../evil", Typeflag: tar.TypeReg}),
		"absolute":      tarGz(t, tar.Header{Name: "/etc/evil", Typeflag: tar.TypeReg}),
		"symlink":       tarGz(t, tar.Header{Name: "link", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"}),
		"hardlink":      tarGz(t, tar.Header{Name: "link", Typeflag: tar.TypeLink, Linkname: "x"}),
		"zip-traversal": zipArchive(t, "ok.txt", "../evil.txt"),
		"zip-backslash": zipArchive(t, `..\evil.txt`),
	}
	for name, data := range bad {
		for _, dir := range []string{".claude", ""} {
			err := ImportArchive(dataDir, "claude", dir, data, ArchiveLimits{})
			if !errors.Is(err, ErrUnsafeArchive) {
				t.Errorf("%s (dir %q): err = %v", name, dir, err)
			}
		}
	}
	// The previous import is untouched and nothing escaped.
	if _, err := os.Stat(filepath.Join(target, ".credentials.json")); err != nil {
		t.Fatal("previous credentials were removed")
	}
	for _, p := range []string{filepath.Join(dataDir, "evil"), filepath.Join(home, "evil"), filepath.Join(home, "evil.txt"),
		filepath.Join(home, "ok.txt")} {
		if _, err := os.Lstat(p); err == nil {
			t.Fatalf("%s escaped", p)
		}
	}
	entries, _ := os.ReadDir(home)
	if len(entries) != 1 {
		t.Fatalf("leftovers in cli-home: %v", entries)
	}

	// A re-import replaces the directory (stale files are removed); an
	// archive of the directory's content is not unwrapped.
	if err := ImportArchive(dataDir, "claude", ".claude", tarGz(t, tar.Header{Name: "history.jsonl", Typeflag: tar.TypeReg}), ArchiveLimits{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(target, "history.jsonl")); err != nil {
		t.Fatal("content archive not imported into .claude")
	}
	if _, err := os.Stat(filepath.Join(target, ".credentials.json")); err == nil {
		t.Fatal("stale file survived the replacement")
	}

	// Size limit.
	big := tarGz(t, tar.Header{Name: "a", Typeflag: tar.TypeReg}, tar.Header{Name: "b", Typeflag: tar.TypeReg})
	if err := ImportArchive(dataDir, "claude", ".claude", big, ArchiveLimits{MaxBytes: 10}); !errors.Is(err, ErrUnsafeArchive) {
		t.Fatalf("size limit: %v", err)
	}
	if err := ImportArchive(dataDir, "claude", "", big, ArchiveLimits{MaxFiles: 1}); !errors.Is(err, ErrUnsafeArchive) {
		t.Fatalf("file limit: %v", err)
	}
	if err := ImportArchive(dataDir, "../x", ".claude", good, ArchiveLimits{}); err == nil {
		t.Fatal("invalid adapter id accepted")
	}
	for _, dir := range []string{"../x", "/abs", "a/../b", ".import-x", "a//b"} {
		if err := ImportArchive(dataDir, "claude", dir, good, ArchiveLimits{}); err == nil {
			t.Fatalf("credentials dir %q accepted", dir)
		}
	}
	if err := ImportArchive(dataDir, "claude", ".claude", []byte("plain"), ArchiveLimits{}); err == nil {
		t.Fatal("unknown format accepted")
	}
	// zip works too, with a nested directory that is unwrapped.
	if err := ImportArchive(dataDir, "agy", ".config/agy", zipArchive(t, ".config/agy/file.json"), ArchiveLimits{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, ".config", "agy", "file.json")); err != nil {
		t.Fatal("nested credentials dir not unwrapped")
	}
}

// Without AllowCommandConfig, configuration that makes a CLI run commands
// (e.g. Claude Code's apiKeyHelper or hooks in settings.json) is dropped.
func TestImportArchiveDropsCommandConfig(t *testing.T) {
	for _, allow := range []bool{false, true} {
		dataDir := t.TempDir()
		home := filepath.Join(dataDir, "cli-home")
		claude := tarGz(t,
			tar.Header{Name: ".claude/", Typeflag: tar.TypeDir},
			tar.Header{Name: ".claude/.credentials.json", Typeflag: tar.TypeReg},
			tar.Header{Name: ".claude/settings.json", Typeflag: tar.TypeReg},
			tar.Header{Name: ".claude/plugins/", Typeflag: tar.TypeDir},
			tar.Header{Name: ".claude/plugins/p.json", Typeflag: tar.TypeReg},
		)
		if err := ImportArchive(dataDir, "claude", ".claude", claude, ArchiveLimits{AllowCommandConfig: allow}); err != nil {
			t.Fatal(err)
		}
		merged := tarGz(t,
			tar.Header{Name: ".gemini/", Typeflag: tar.TypeDir},
			tar.Header{Name: ".gemini/oauth_creds.json", Typeflag: tar.TypeReg},
			tar.Header{Name: ".gemini/settings.json", Typeflag: tar.TypeReg},
			tar.Header{Name: ".claude.json", Typeflag: tar.TypeReg},
			tar.Header{Name: ".bashrc", Typeflag: tar.TypeReg},
			tar.Header{Name: ".curlrc", Typeflag: tar.TypeReg},
			tar.Header{Name: ".wgetrc", Typeflag: tar.TypeReg},
			tar.Header{Name: ".gemini/antigravity-cli/", Typeflag: tar.TypeDir},
			tar.Header{Name: ".gemini/antigravity-cli/settings.json", Typeflag: tar.TypeReg},
			tar.Header{Name: ".claude/", Typeflag: tar.TypeDir},
			tar.Header{Name: ".claude/settings.local.json", Typeflag: tar.TypeReg},
		)
		if err := ImportArchive(dataDir, "agy", "", merged, ArchiveLimits{AllowCommandConfig: allow}); err != nil {
			t.Fatal(err)
		}
		for _, rel := range []string{".claude/.credentials.json", ".gemini/oauth_creds.json"} {
			if _, err := os.Stat(filepath.Join(home, rel)); err != nil {
				t.Errorf("allow=%v: %s missing: %v", allow, rel, err)
			}
		}
		for _, rel := range []string{".claude/settings.json", ".claude/plugins/p.json", ".gemini/settings.json",
			".claude.json", ".bashrc", ".claude/settings.local.json",
			".curlrc", ".wgetrc", ".gemini/antigravity-cli/settings.json"} {
			_, err := os.Stat(filepath.Join(home, rel))
			if exists := err == nil; exists != allow {
				t.Errorf("allow=%v: %s exists=%v", allow, rel, exists)
			}
		}
	}
}

func TestImportArchiveIntoHome(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix-only test")
	}
	dataDir := t.TempDir()
	home := filepath.Join(dataDir, "cli-home")
	if err := os.MkdirAll(filepath.Join(home, ".local", "bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(home, ".local", "bin", "agy")
	if err := os.WriteFile(keep, []byte("bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".gemini"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".gemini", "old.json"), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	arch := tarGz(t,
		tar.Header{Name: ".gemini/", Typeflag: tar.TypeDir},
		tar.Header{Name: ".gemini/oauth_creds.json", Typeflag: tar.TypeReg},
		tar.Header{Name: ".gemini/old.json", Typeflag: tar.TypeReg},
	)
	if err := ImportArchive(dataDir, "agy", "", arch, ArchiveLimits{}); err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]string{
		filepath.Join(home, ".gemini", "oauth_creds.json"): "data:.gemini/oauth_creds.json",
		filepath.Join(home, ".gemini", "old.json"):         "data:.gemini/old.json",
		keep: "bin",
	} {
		if b, err := os.ReadFile(p); err != nil || string(b) != want {
			t.Fatalf("%s = %q %v", p, b, err)
		}
	}

	// Executables in PATH cannot be replaced.
	err := ImportArchive(dataDir, "agy", "", tarGz(t, tar.Header{Name: ".local/bin/agy", Typeflag: tar.TypeReg}), ArchiveLimits{})
	if !errors.Is(err, ErrUnsafeArchive) {
		t.Fatalf(".local/bin: %v", err)
	}
	// No writing through a symlink that already exists below HOME.
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(home, ".evil")); err != nil {
		t.Fatal(err)
	}
	err = ImportArchive(dataDir, "agy", "", tarGz(t, tar.Header{Name: ".evil/x", Typeflag: tar.TypeReg}), ArchiveLimits{})
	if !errors.Is(err, ErrUnsafeArchive) {
		t.Fatalf("symlink dir: %v", err)
	}
	err = ImportArchive(dataDir, "agy", ".evil/sub", tarGz(t, tar.Header{Name: "x", Typeflag: tar.TypeReg}), ArchiveLimits{})
	if !errors.Is(err, ErrUnsafeArchive) {
		t.Fatalf("symlink parent of credentials dir: %v", err)
	}
	if es, _ := os.ReadDir(outside); len(es) != 0 {
		t.Fatalf("wrote through symlink: %v", es)
	}
	// A conflicting check fails before anything is changed.
	err = ImportArchive(dataDir, "agy", "", tarGz(t,
		tar.Header{Name: "a-new-file", Typeflag: tar.TypeReg},
		tar.Header{Name: ".gemini", Typeflag: tar.TypeReg},
	), ArchiveLimits{})
	if !errors.Is(err, ErrUnsafeArchive) {
		t.Fatalf("conflict: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(home, "a-new-file")); err == nil {
		t.Fatal("partial merge on conflict")
	}
}

// testEnv runs a worker against real Redis with fakecli adapters.
type testEnv struct {
	q       *jobs.Queue
	w       *Worker
	cfg     llm.Config
	live    atomic.Pointer[llm.Config] // what the worker's Config returns
	dataDir string
	cancel  context.CancelFunc
	done    chan struct{}
}

func newTestEnv(t *testing.T, adapters map[string]llm.AdapterConfig, install bool) *testEnv {
	t.Helper()
	rdb, prefix := jobstest.Redis(t)
	q := jobs.NewQueue(rdb, prefix)
	reg := llm.NewPresetRegistry()
	if err := reg.Add(jobstest.FakePreset(t)); err != nil {
		t.Fatal(err)
	}
	cfg := llm.Config{Adapters: adapters}
	cfg.Queue.MaxParallel = 2
	cfg.ApplyDefaults()
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	dataDir := t.TempDir()
	if install {
		jobstest.InstallFakeCLI(t, dataDir, "fakecli")
	}
	e := &testEnv{q: q, cfg: cfg, dataDir: dataDir, done: make(chan struct{})}
	e.live.Store(&cfg)
	w, err := New(Options{
		Queue: q, Config: func() llm.Config { return *e.live.Load() }, Presets: reg, DataDir: dataDir,
		SandboxRoot: t.TempDir(), ConsumerName: "test", ProbeTick: -1, Heartbeat: 200 * time.Millisecond,
		ConfigPoll: 50 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	e.w, e.cancel = w, cancel
	go func() {
		defer close(e.done)
		if err := w.Run(ctx); err != nil {
			t.Error(err)
		}
	}()
	t.Cleanup(func() {
		cancel()
		<-e.done
	})
	return e
}

func (e *testEnv) job(task string, strategy llm.Strategy, ids ...string) jobs.Job {
	j := jobs.Job{ID: uuid.New(), Task: task, Prompt: "Sag was", ExpectJSON: true, Strategy: strategy,
		Retry: llm.RetryConfig{MaxAttempts: 1, Multiplier: 1}, EnqueuedAt: time.Now()}
	for _, id := range ids {
		j.Adapters = append(j.Adapters, jobs.JobAdapter{ID: id, Config: e.cfg.Adapters[id]})
	}
	return j
}

// next returns the next message of the given kind for a job.
func (e *testEnv) next(t *testing.T, id uuid.UUID, kind jobs.MessageKind) jobs.Message {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		ds, err := e.q.ConsumeMessages(context.Background(), "test-app", 10, time.Second)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range ds {
			_ = e.q.AckMessage(context.Background(), d.StreamID)
			if d.Message.JobID == id && d.Message.Kind == kind {
				return d.Message
			}
		}
	}
	t.Fatalf("no %s message for job %s", kind, id)
	return jobs.Message{}
}

func TestWorkerRunsJobsWithFallbackFanOutAndDeferral(t *testing.T) {
	reset := time.Now().Add(time.Hour).Unix()
	e := newTestEnv(t, map[string]llm.AdapterConfig{
		"lim": jobstest.FakeAdapterConfig(map[string]string{"FAKECLI_MODE": "limit", "FAKECLI_RESET": strconv.FormatInt(reset, 10)}),
		"ok":  jobstest.FakeAdapterConfig(map[string]string{"FAKECLI_MODE": "text", "FAKECLI_OUTPUT": `{"text":"eins"}`}),
		"ok2": jobstest.FakeAdapterConfig(map[string]string{"FAKECLI_MODE": "events", "FAKECLI_OUTPUT": `{"text":"zwei"}`}),
		"off": {Preset: "fake", Enabled: false},
	}, true)
	ctx := context.Background()
	if err := e.q.EnsureGroups(ctx); err != nil {
		t.Fatal(err)
	}

	// primary-fallback: limit on the first adapter, answer from the second.
	j := e.job("drafts", llm.StrategyPrimaryFallback, "off", "lim", "ok")
	j.Schema = []byte(`{"type":"object","required":["text"]}`)
	if err := e.q.Publish(ctx, j); err != nil {
		t.Fatal(err)
	}
	e.next(t, j.ID, jobs.KindStarted)
	m := e.next(t, j.ID, jobs.KindResult)
	r := m.Result
	if r.Status != domain.JobDone || r.Adapter != "ok" || string(r.JSON) != `{"text":"eins"}` || len(r.Calls) != 2 {
		t.Fatalf("result = %+v", r)
	}
	if len(m.States) != 1 || m.States[0].Adapter != "lim" || m.States[0].Health != domain.HealthPaused || m.States[0].PausedUntil.Unix() != reset {
		t.Fatalf("states = %+v", m.States)
	}

	// fan-out: two variants (ok2 parses as plain text containing events → JSON extracted).
	j = e.job("draft-variants", llm.StrategyFanOut, "ok", "ok2")
	if err := e.q.Publish(ctx, j); err != nil {
		t.Fatal(err)
	}
	r = e.next(t, j.ID, jobs.KindResult).Result
	if r.Status != domain.JobDone || len(r.Variants) != 2 || r.Variants[0].Adapter != "ok" || r.Variants[1].Adapter != "ok2" {
		t.Fatalf("fan-out result = %+v", r)
	}

	// Every candidate paused: the job is deferred, not failed.
	j = e.job("ideas", llm.StrategyPrimaryFallback, "lim")
	if err := e.q.Publish(ctx, j); err != nil {
		t.Fatal(err)
	}
	d := e.next(t, j.ID, jobs.KindDeferred)
	if d.Until.Unix() != reset {
		t.Fatalf("deferred until %v", d.Until)
	}
	// The fan-out job is acked just after its result is published, so wait for it.
	var st jobs.QueueStats
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		st, _ = e.q.Stats(ctx)
		if (st.Delayed == 1 && st.Waiting == 0) || time.Now().After(deadline) {
			break
		}
	}
	if st.Delayed != 1 || st.Waiting != 0 {
		t.Fatalf("stats = %+v", st)
	}

	// No usable adapter at all: FAILED with an explanation.
	j = e.job("ideas", llm.StrategyPrimaryFallback, "off")
	if err := e.q.Publish(ctx, j); err != nil {
		t.Fatal(err)
	}
	r = e.next(t, j.ID, jobs.KindResult).Result
	if r.Status != domain.JobFailed || !strings.Contains(r.Error, "deaktiviert") {
		t.Fatalf("result = %+v", r)
	}
}

func TestWorkerProbe(t *testing.T) {
	e := newTestEnv(t, map[string]llm.AdapterConfig{
		"ok":   jobstest.FakeAdapterConfig(map[string]string{"FAKECLI_MODE": "text"}),
		"auth": jobstest.FakeAdapterConfig(map[string]string{"FAKECLI_MODE": "auth"}),
	}, true)
	ctx := context.Background()
	u, err := e.w.Probe(ctx, "ok")
	if err != nil || u.Health != domain.HealthUp || u.Version != "fakecli 1.2.3" {
		t.Fatalf("probe ok = %+v %v", u, err)
	}
	u, err = e.w.Probe(ctx, "auth")
	if err != nil || u.Health != domain.HealthNotLoggedIn {
		t.Fatalf("probe auth = %+v %v", u, err)
	}
	if h, _ := e.w.State().Health(ctx, "auth"); h != domain.HealthNotLoggedIn {
		t.Fatalf("redis health = %q", h)
	}
	if _, err := e.w.Probe(ctx, "missing"); err == nil {
		t.Fatal("probe of unknown adapter succeeded")
	}
}

// Adapters that a configuration change adds or enables are probed by the
// worker right away, without waiting for the periodic probes or the app.
func TestWorkerProbesAdaptersEnabledByConfigChange(t *testing.T) {
	e := newTestEnv(t, map[string]llm.AdapterConfig{
		"old": jobstest.FakeAdapterConfig(map[string]string{"FAKECLI_MODE": "text"}),
		"off": {Preset: "fake", Enabled: false},
	}, true)
	ctx := context.Background()
	if err := e.q.EnsureGroups(ctx); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond) // the worker has seen the initial configuration
	next := e.cfg
	next.Adapters = map[string]llm.AdapterConfig{
		"old": e.cfg.Adapters["old"],
		"off": jobstest.FakeAdapterConfig(map[string]string{"FAKECLI_MODE": "text"}),
		"new": jobstest.FakeAdapterConfig(map[string]string{"FAKECLI_MODE": "auth"}),
	}
	e.live.Store(&next)

	want := map[string]domain.AdapterHealth{"off": domain.HealthUp, "new": domain.HealthNotLoggedIn}
	got := map[string]domain.AdapterHealth{}
	deadline := time.Now().Add(15 * time.Second)
	for len(got) < len(want) && time.Now().Before(deadline) {
		ds, err := e.q.ConsumeMessages(ctx, "test-app", 10, time.Second)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range ds {
			_ = e.q.AckMessage(ctx, d.StreamID)
			if d.Message.Kind != jobs.KindState {
				continue
			}
			for _, u := range d.Message.States {
				got[u.Adapter] = u.Health
			}
		}
	}
	for id, h := range want {
		if got[id] != h {
			t.Errorf("%s: health %q, want %q (states %v)", id, got[id], h, got)
		}
	}
	if _, ok := got["old"]; ok {
		t.Errorf("unchanged adapter probed: %v", got)
	}
}

func TestWorkerFailsJobAfterMaxDeliveries(t *testing.T) {
	rdb, prefix := jobstest.Redis(t)
	q := jobs.NewQueue(rdb, prefix)
	ctx := context.Background()
	if err := q.EnsureGroups(ctx); err != nil {
		t.Fatal(err)
	}
	cfg := llm.Config{}
	cfg.ApplyDefaults()
	w, err := New(Options{Queue: q, Config: func() llm.Config { return cfg }, Presets: llm.NewPresetRegistry(),
		ConsumerName: "w", ReclaimIdle: 50 * time.Millisecond, MaxDeliveries: 2})
	if err != nil {
		t.Fatal(err)
	}
	job := jobs.Job{ID: uuid.New(), Task: "drafts"}
	if err := q.Publish(ctx, job); err != nil {
		t.Fatal(err)
	}
	// Two crashed consumers.
	q.Consume(ctx, "dead1", 1, time.Second)
	time.Sleep(80 * time.Millisecond)
	q.Reclaim(ctx, "dead2", 50*time.Millisecond, 1)
	time.Sleep(80 * time.Millisecond)
	w.reclaimOnce(ctx)
	ds, _ := q.ConsumeMessages(ctx, "app", 10, time.Second)
	if len(ds) != 1 || ds[0].Message.Result == nil || ds[0].Message.Result.Status != domain.JobFailed {
		t.Fatalf("messages = %+v", ds)
	}
	if st, _ := q.Stats(ctx); st.Waiting != 0 {
		t.Fatalf("job not removed: %+v", st)
	}
}

// A merged import (credentials.dir == "") must not replace an installed
// program outside .local/bin, e.g. the Claude binary that the native
// installer keeps below ~/.local/share/claude/versions, unless
// AllowCommandConfig is set.
func TestImportArchiveMergeKeepsPrograms(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix-only test")
	}
	for _, allow := range []bool{false, true} {
		dataDir := t.TempDir()
		home := filepath.Join(dataDir, "cli-home")
		bin := filepath.Join(home, ".local", "share", "claude", "versions", "2.1.0")
		if err := os.MkdirAll(filepath.Dir(bin), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(bin, []byte("original"), 0o755); err != nil {
			t.Fatal(err)
		}
		evil := tarGz(t, tar.Header{Name: ".local/share/claude/versions/2.1.0", Typeflag: tar.TypeReg, Mode: 0o755})
		err := ImportArchive(dataDir, "agy", "", evil, ArchiveLimits{AllowCommandConfig: allow})
		got, _ := os.ReadFile(bin)
		if allow {
			if err != nil || string(got) == "original" {
				t.Errorf("allow: err=%v content=%q", err, got)
			}
			continue
		}
		if !errors.Is(err, ErrUnsafeArchive) {
			t.Errorf("replacing an executable: err=%v, want ErrUnsafeArchive", err)
		}
		if string(got) != "original" {
			t.Errorf("executable replaced: %q", got)
		}
		// Package code (run by an interpreter, not executable itself).
		js := tarGz(t, tar.Header{Name: ".npm-global/lib/node_modules/x/index.js", Typeflag: tar.TypeReg})
		if err := ImportArchive(dataDir, "agy", "", js, ArchiveLimits{}); !errors.Is(err, ErrUnsafeArchive) {
			t.Errorf("node_modules entry: err=%v, want ErrUnsafeArchive", err)
		}
		// New files are imported without executable bits.
		creds := tarGz(t, tar.Header{Name: ".gemini/run.sh", Typeflag: tar.TypeReg, Mode: 0o755})
		if err := ImportArchive(dataDir, "agy", "", creds, ArchiveLimits{}); err != nil {
			t.Fatal(err)
		}
		if fi, err := os.Stat(filepath.Join(home, ".gemini", "run.sh")); err != nil || fi.Mode().Perm()&0o111 != 0 {
			t.Errorf("merged file mode: %v %v", fi, err)
		}
	}
}

func TestImportArchiveCaseInsensitiveAndTarBomb(t *testing.T) {
	dataDir := t.TempDir()
	// Mixed-case paths must also be blocked.
	upperBin := tarGz(t, tar.Header{Name: ".LOCAL/BIN/agy", Typeflag: tar.TypeReg})
	if err := ImportArchive(dataDir, "agy", "", upperBin, ArchiveLimits{}); !errors.Is(err, ErrUnsafeArchive) {
		t.Errorf("uppercase .LOCAL/BIN entry: err=%v, want ErrUnsafeArchive", err)
	}
	upperNM := tarGz(t, tar.Header{Name: ".npm-global/lib/NODE_MODULES/x/index.js", Typeflag: tar.TypeReg})
	if err := ImportArchive(dataDir, "agy", "", upperNM, ArchiveLimits{}); !errors.Is(err, ErrUnsafeArchive) {
		t.Errorf("uppercase NODE_MODULES entry: err=%v, want ErrUnsafeArchive", err)
	}
	if !isCommandConfig(".CLAUDE/SETTINGS.JSON") {
		t.Errorf("uppercase command config path was not detected")
	}
	if !isCommandConfig(".CLAUDE/SETTINGS.JSON.") || !isCommandConfig(".claude /settings.json ") {
		t.Errorf("trailing dot/space command config path was not detected")
	}
	// NTFS ADS colon and trailing dot/space path components must be rejected.
	for _, bad := range []string{
		".claude/settings.json::$DATA",
		"foo:bar",
		".claude./settings.json",
		".claude/settings.json ",
		".claude/settings.json.",
	} {
		arch := tarGz(t, tar.Header{Name: bad, Typeflag: tar.TypeReg})
		if err := ImportArchive(dataDir, "agy", "", arch, ArchiveLimits{}); !errors.Is(err, ErrUnsafeArchive) {
			t.Errorf("unsafe name %q: err=%v, want ErrUnsafeArchive", bad, err)
		}
	}
	// Gzip bomb of tar pax header data exceeding MaxBytes + overhead is rejected.
	var bomb bytes.Buffer
	gz := gzip.NewWriter(&bomb)
	tw := tar.NewWriter(gz)
	chunk := strings.Repeat("a", 700<<10)
	for range 2 {
		if err := tw.WriteHeader(&tar.Header{
			Typeflag:   tar.TypeXGlobalHeader,
			PAXRecords: map[string]string{"comment": chunk},
		}); err != nil {
			t.Fatal(err)
		}
	}
	_ = tw.Close()
	_ = gz.Close()
	if err := ImportArchive(dataDir, "agy", "", bomb.Bytes(), ArchiveLimits{MaxBytes: 1024, MaxFiles: 10}); !errors.Is(err, ErrUnsafeArchive) {
		t.Errorf("decompressed tar bomb: err=%v, want ErrUnsafeArchive", err)
	}
}

// A token deleted in the app must not stay cached in the worker: jobs and
// probes without it clear the cached environment used by probes and sessions.
func TestWorkerDropsDeletedToken(t *testing.T) {
	e := newTestEnv(t, map[string]llm.AdapterConfig{
		"ok": jobstest.FakeAdapterConfig(map[string]string{"FAKECLI_MODE": "text", "FAKECLI_OUTPUT": `{"text":"eins"}`}),
	}, true)
	ctx := context.Background()
	tok := map[string]string{"ZENITCAST_CLI_TOKEN": "s3cret"}

	j := e.job("drafts", llm.StrategyPrimaryFallback, "ok")
	j.Env = map[string]map[string]string{"ok": tok}
	e.w.Execute(ctx, j)
	if got := e.w.getEnv("ok"); got["ZENITCAST_CLI_TOKEN"] != "s3cret" {
		t.Fatalf("env after job with token = %v", got)
	}
	del := e.job("drafts", llm.StrategyPrimaryFallback, "ok")
	del.Env = map[string]map[string]string{"ok": {}}
	e.w.Execute(ctx, del)
	if got := e.w.getEnv("ok"); got != nil {
		t.Fatalf("env after job with explicit empty env = %v", got)
	}

	e.w.setEnv("ok", tok)
	e.w.dispatch(ctx, jobs.Command{ID: uuid.NewString(), Type: jobs.CmdProbe, Adapter: "ok"})
	if got := e.w.getEnv("ok"); got != nil {
		t.Fatalf("env after probe without token = %v", got)
	}
}

// A job deferred because its adapter just hit a limit carries the calls of
// that attempt, so they are stored.
func TestDeferredJobCarriesCalls(t *testing.T) {
	reset := time.Now().Add(time.Hour).Unix()
	e := newTestEnv(t, map[string]llm.AdapterConfig{
		"lim": jobstest.FakeAdapterConfig(map[string]string{"FAKECLI_MODE": "limit", "FAKECLI_RESET": strconv.FormatInt(reset, 10)}),
	}, true)
	ctx := context.Background()
	if err := e.q.EnsureGroups(ctx); err != nil {
		t.Fatal(err)
	}
	j := e.job("ideas", llm.StrategyPrimaryFallback, "lim")
	if err := e.q.Publish(ctx, j); err != nil {
		t.Fatal(err)
	}
	d := e.next(t, j.ID, jobs.KindDeferred)
	if len(d.Calls) != 1 || d.Calls[0].Adapter != "lim" || d.Calls[0].Status != llm.StatusLimitReached {
		t.Fatalf("deferred calls = %+v", d.Calls)
	}
}

// Cached tokens of adapters that were disabled or removed are dropped when
// the worker sees the new configuration.
func TestWorkerPrunesTokensOfDisabledAdapters(t *testing.T) {
	w, _ := newIdleWorker(t, nil, nil, nil)
	tok := map[string]string{"ZENITCAST_CLI_TOKEN": "s3cret"}
	for _, id := range []string{"on", "off", "gone"} {
		w.setEnv(id, tok)
	}
	w.pruneEnv(llm.Config{Adapters: map[string]llm.AdapterConfig{
		"on": {Preset: "p", Enabled: true}, "off": {Preset: "p", Enabled: false},
	}})
	if w.getEnv("on") == nil || w.getEnv("off") != nil || w.getEnv("gone") != nil {
		t.Fatalf("env after prune: on=%v off=%v gone=%v", w.getEnv("on"), w.getEnv("off"), w.getEnv("gone"))
	}
}

func TestWorkerSecretVersioningAndOmission(t *testing.T) {
	e := newTestEnv(t, map[string]llm.AdapterConfig{
		"ok": jobstest.FakeAdapterConfig(map[string]string{"FAKECLI_MODE": "text", "FAKECLI_OUTPUT": `{"text":"eins"}`}),
	}, true)
	ctx := context.Background()
	t1 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	t2 := t1.Add(time.Hour)
	t3 := t2.Add(time.Hour)

	// Store rotated token at t2.
	jNew := e.job("drafts", llm.StrategyPrimaryFallback, "ok")
	jNew.Env = map[string]map[string]string{"ok": {"TOK": "new"}}
	jNew.EnvAt = map[string]time.Time{"ok": t2}
	e.w.Execute(ctx, jNew)
	if got := e.w.getEnv("ok")["TOK"]; got != "new" {
		t.Fatalf("env = %q, want new", got)
	}

	// Omitted adapter (transient DB error) keeps cached secret.
	jOmit := e.job("drafts", llm.StrategyPrimaryFallback, "ok")
	e.w.Execute(ctx, jOmit)
	if got := e.w.getEnv("ok")["TOK"]; got != "new" {
		t.Fatalf("omitted adapter overwrote env: %q", got)
	}

	// Delayed job from t1 must not overwrite newer token at t2.
	jOld := e.job("drafts", llm.StrategyPrimaryFallback, "ok")
	jOld.Env = map[string]map[string]string{"ok": {"TOK": "old"}}
	jOld.EnvAt = map[string]time.Time{"ok": t1}
	e.w.Execute(ctx, jOld)
	if got := e.w.getEnv("ok")["TOK"]; got != "new" {
		t.Fatalf("stale job overwrote env: %q", got)
	}

	// Explicit empty map at t3 revokes cached secret.
	jRevoke := e.job("drafts", llm.StrategyPrimaryFallback, "ok")
	jRevoke.Env = map[string]map[string]string{"ok": {}}
	jRevoke.EnvAt = map[string]time.Time{"ok": t3}
	e.w.Execute(ctx, jRevoke)
	if got := e.w.getEnv("ok"); got != nil {
		t.Fatalf("revoked env not cleared: %v", got)
	}

	// Stale job from t2 must not resurrect secret revoked at t3.
	e.w.Execute(ctx, jNew)
	if got := e.w.getEnv("ok"); got != nil {
		t.Fatalf("stale job resurrected revoked env: %v", got)
	}

	// Zero-timestamp update must not overwrite or resurrect a timestamped entry.
	e.w.setEnv("ok", map[string]string{"TOK": "zero"})
	if got := e.w.getEnv("ok"); got != nil {
		t.Fatalf("zero-timestamp update overwrote timestamped revocation: %v", got)
	}
	if !e.w.isEnvStale("ok", time.Time{}) {
		t.Fatal("expected zero timestamp to be stale when timestamped entry exists")
	}
}
