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
	"strconv"
	"strings"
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
	dataDir := t.TempDir()
	target := filepath.Join(dataDir, "cli-home", "claude")
	good := tarGz(t,
		tar.Header{Name: ".claude/", Typeflag: tar.TypeDir},
		tar.Header{Name: ".claude/.credentials.json", Typeflag: tar.TypeReg},
	)
	if err := ImportArchive(dataDir, "claude", good, ArchiveLimits{}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(target, ".claude", ".credentials.json"))
	if err != nil || string(b) != "data:.claude/.credentials.json" {
		t.Fatalf("content %q %v", b, err)
	}
	if fi, _ := os.Stat(filepath.Join(target, ".claude", ".credentials.json")); fi.Mode().Perm() != 0o600 {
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
		err := ImportArchive(dataDir, "claude", data, ArchiveLimits{})
		if !errors.Is(err, ErrUnsafeArchive) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	// The previous import is untouched and nothing escaped.
	if _, err := os.Stat(filepath.Join(target, ".claude", ".credentials.json")); err != nil {
		t.Fatal("previous credentials were removed")
	}
	for _, p := range []string{filepath.Join(dataDir, "evil"), filepath.Join(dataDir, "cli-home", "evil"), filepath.Join(dataDir, "cli-home", "evil.txt")} {
		if _, err := os.Lstat(p); err == nil {
			t.Fatalf("%s escaped", p)
		}
	}
	entries, _ := os.ReadDir(filepath.Join(dataDir, "cli-home"))
	if len(entries) != 1 {
		t.Fatalf("leftovers in cli-home: %v", entries)
	}

	// Size limit.
	big := tarGz(t, tar.Header{Name: "a", Typeflag: tar.TypeReg}, tar.Header{Name: "b", Typeflag: tar.TypeReg})
	if err := ImportArchive(dataDir, "claude", big, ArchiveLimits{MaxBytes: 10}); !errors.Is(err, ErrUnsafeArchive) {
		t.Fatalf("size limit: %v", err)
	}
	if err := ImportArchive(dataDir, "claude", big, ArchiveLimits{MaxFiles: 1}); !errors.Is(err, ErrUnsafeArchive) {
		t.Fatalf("file limit: %v", err)
	}
	if err := ImportArchive(dataDir, "../x", good, ArchiveLimits{}); err == nil {
		t.Fatal("invalid adapter id accepted")
	}
	if err := ImportArchive(dataDir, "claude", []byte("plain"), ArchiveLimits{}); err == nil {
		t.Fatal("unknown format accepted")
	}
	// zip works too.
	if err := ImportArchive(dataDir, "agy", zipArchive(t, "dir/file.json"), ArchiveLimits{}); err != nil {
		t.Fatal(err)
	}
}

// testEnv runs a worker against real Redis with fakecli adapters.
type testEnv struct {
	q       *jobs.Queue
	w       *Worker
	cfg     llm.Config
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
	w, err := New(Options{
		Queue: q, Config: func() llm.Config { return cfg }, Presets: reg, DataDir: dataDir,
		SandboxRoot: t.TempDir(), ConsumerName: "test", ProbeTick: -1, Heartbeat: 200 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	e := &testEnv{q: q, w: w, cfg: cfg, dataDir: dataDir, cancel: cancel, done: make(chan struct{})}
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
	if st, _ := e.q.Stats(ctx); st.Delayed != 1 || st.Waiting != 0 {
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
