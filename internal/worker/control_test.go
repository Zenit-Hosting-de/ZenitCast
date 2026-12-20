package worker

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs/jobstest"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/llm"
)

// missingCLI is a command that is never installed, so probes after a
// session report NOT_INSTALLED without running anything.
const missingCLI = "zenitcast-test-missing-cli"

// sessionPreset returns a preset whose install, uninstall and login
// commands are the given argv (nil = none).
func sessionPreset(id string, install, uninstall, login []string) llm.Preset {
	p := llm.Preset{
		ID: id, DisplayName: id,
		Vendor:    llm.Vendor{Name: "Test", TermsURL: "https://example.org/terms"},
		Install:   llm.InstallSpec{Command: install, VersionCommand: []string{missingCLI, "--version"}},
		Uninstall: llm.CommandSpec{Command: uninstall},
		Invoke:    llm.InvokeSpec{Command: missingCLI, PromptVia: llm.PromptViaStdin, Parser: llm.ParserPlainText},
	}
	if login != nil {
		p.Login = llm.LoginSpec{Mode: "pty", Command: login}
	}
	return p
}

// newIdleWorker returns a worker that is not running: tests call its
// control-channel methods directly.
func newIdleWorker(t *testing.T, presets []llm.Preset, adapters map[string]llm.AdapterConfig, mod func(*Options)) (*Worker, *jobs.Queue) {
	t.Helper()
	rdb, prefix := jobstest.Redis(t)
	q := jobs.NewQueue(rdb, prefix)
	reg := llm.NewPresetRegistry()
	for _, p := range presets {
		if err := reg.Add(p); err != nil {
			t.Fatal(err)
		}
	}
	cfg := llm.Config{Adapters: adapters}
	cfg.ApplyDefaults()
	dataDir := t.TempDir()
	if err := os.MkdirAll(llm.CLIHomeDir(dataDir), 0o700); err != nil {
		t.Fatal(err)
	}
	opts := Options{
		Queue: q, Config: func() llm.Config { return cfg }, Presets: reg, DataDir: dataDir,
		SandboxRoot: t.TempDir(), ConsumerName: "test", ProbeTick: -1,
	}
	if mod != nil {
		mod(&opts)
	}
	w, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	return w, q
}

// sessionEvents returns the output text and exit events of a session.
func sessionEvents(t *testing.T, q *jobs.Queue, id string) (string, []int) {
	t.Helper()
	evs, _, err := q.ReadSessionEvents(context.Background(), id, "0", 0)
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	var exits []int
	for _, ev := range evs {
		switch ev.Type {
		case jobs.EventOutput:
			out.WriteString(ev.Text)
		case jobs.EventExit:
			exits = append(exits, ev.Code)
		}
	}
	return out.String(), exits
}

// assertNoRunningSession checks that a finished session left no trace in
// the worker or in the running-session set (which a restarted worker would
// otherwise end with an error).
func assertNoRunningSession(t *testing.T, w *Worker, q *jobs.Queue, id string) {
	t.Helper()
	if w.session(id) != nil {
		t.Fatalf("session %q still registered", id)
	}
	ids, err := q.RunningSessions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range ids {
		if r == id {
			t.Fatalf("session %q still recorded as running", id)
		}
	}
}

func TestRunSessionRejectsUnusableCommands(t *testing.T) {
	w, q := newIdleWorker(t,
		[]llm.Preset{sessionPreset("nologin", []string{"true"}, []string{"true"}, nil)},
		map[string]llm.AdapterConfig{
			"nologin": {Preset: "nologin", Enabled: true},
			"broken":  {Preset: "does-not-exist", Enabled: true},
		}, nil)
	ctx := context.Background()
	tests := []struct {
		name string
		cmd  jobs.Command
		want string
	}{
		{"invalid kind", jobs.Command{SessionID: "s-kind", Kind: "reboot", Adapter: "nologin"}, "Ungültiger Sitzungsbefehl."},
		{"unknown adapter", jobs.Command{SessionID: "s-adapter", Kind: jobs.SessionInstall, Adapter: "nope"}, `Unbekannter Adapter "nope".`},
		{"unresolvable preset", jobs.Command{SessionID: "s-preset", Kind: jobs.SessionInstall, Adapter: "broken"}, "Preset kann nicht geladen werden:"},
		{"no login command", jobs.Command{SessionID: "s-login", Kind: jobs.SessionLogin, Adapter: "nologin"}, `Das Preset "nologin" hat keinen login-Befehl.`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w.runSession(ctx, tc.cmd)
			out, exits := sessionEvents(t, q, tc.cmd.SessionID)
			if !strings.Contains(out, tc.want) || len(exits) != 1 || exits[0] != -1 {
				t.Fatalf("output %q exits %v, want %q and one exit -1", out, exits, tc.want)
			}
			assertNoRunningSession(t, w, q, tc.cmd.SessionID)
		})
	}
	// Without a session id there is no stream to explain the error on.
	w.runSession(ctx, jobs.Command{Kind: jobs.SessionInstall, Adapter: "nologin"})
	if n, _ := q.Redis().Exists(ctx, q.Keys().Session("")).Result(); n != 0 {
		t.Fatal("events written for an empty session id")
	}
}

func TestRunSessionOutcomes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix-only test")
	}
	presets := []llm.Preset{
		sessionPreset("fail", []string{"sh", "-c", `printf '\033[1mbaue\033[0m\n'; echo kaputt >&2; exit 4`}, []string{"sh", "-c", "exit 2"}, nil),
		sessionPreset("ok", []string{"true"}, []string{"sh", "-c", "echo entfernt"}, nil),
		sessionPreset("slow", []string{"sh", "-c", "echo start; sleep 30"}, []string{"true"}, nil),
		sessionPreset("missing", []string{"zenitcast-no-such-installer"}, []string{"true"}, nil),
	}
	adapters := map[string]llm.AdapterConfig{}
	for _, p := range presets {
		adapters[p.ID] = llm.AdapterConfig{Preset: p.ID, Enabled: true}
	}
	w, q := newIdleWorker(t, presets, adapters, func(o *Options) { o.InstallTimeout = 2 * time.Second })
	ctx := context.Background()

	tests := []struct {
		name    string
		adapter string
		kind    jobs.SessionKind
		cancel  bool // cancel the session through the control channel
		code    int
		want    []string
		notWant []string
		health  domain.AdapterHealth // Redis health after the session
	}{
		{name: "install fails", adapter: "fail", kind: jobs.SessionInstall, code: 4,
			want: []string{"baue\n", "kaputt\n", "Status: NOT_INSTALLED"}, notWant: []string{"\033"},
			health: domain.HealthNotInstalled},
		{name: "uninstall fails", adapter: "fail", kind: jobs.SessionUninstall, code: 2,
			want: []string{"Status: NOT_INSTALLED"}, health: domain.HealthNotInstalled},
		{name: "uninstall succeeds", adapter: "ok", kind: jobs.SessionUninstall, code: 0,
			want: []string{"entfernt\n"}, notWant: []string{"Status:"}, health: domain.HealthNotInstalled},
		{name: "missing installer", adapter: "missing", kind: jobs.SessionInstall, code: -1,
			want: []string{"Fehler: zenitcast-no-such-installer:"}},
		{name: "timeout", adapter: "slow", kind: jobs.SessionInstall, code: -1,
			want: []string{"start\n", "Sitzung nach 2s beendet (Zeitlimit)."}},
		{name: "cancel", adapter: "slow", kind: jobs.SessionInstall, cancel: true, code: -1,
			want: []string{"start\n", "Sitzung abgebrochen."}, notWant: []string{"Zeitlimit"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			id := "s-" + strings.ReplaceAll(tc.name, " ", "-")
			cmd := jobs.Command{Type: jobs.CmdSession, SessionID: id, Kind: tc.kind, Adapter: tc.adapter}
			done := make(chan struct{})
			start := time.Now()
			go func() { defer close(done); w.dispatch(ctx, cmd) }()
			if tc.cancel {
				waitOutput(t, q, id, "start\n")
				w.dispatch(ctx, jobs.Command{Type: jobs.CmdCancel, SessionID: id})
			}
			select {
			case <-done:
			case <-time.After(20 * time.Second):
				t.Fatal("session did not end")
			}
			if tc.cancel && time.Since(start) > 10*time.Second {
				t.Fatalf("cancel took %s", time.Since(start))
			}
			out, exits := sessionEvents(t, q, id)
			if len(exits) != 1 || exits[0] != tc.code {
				t.Fatalf("exits %v, want [%d]; output %q", exits, tc.code, out)
			}
			for _, s := range tc.want {
				if !strings.Contains(out, s) {
					t.Errorf("output %q lacks %q", out, s)
				}
			}
			for _, s := range tc.notWant {
				if strings.Contains(out, s) {
					t.Errorf("output %q contains %q", out, s)
				}
			}
			if tc.health != "" {
				if h, _ := w.State().Health(ctx, tc.adapter); h != tc.health {
					t.Errorf("health = %q, want %q", h, tc.health)
				}
			}
			assertNoRunningSession(t, w, q, id)
		})
	}
}

func waitOutput(t *testing.T, q *jobs.Queue, id, want string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if out, _ := sessionEvents(t, q, id); strings.Contains(out, want) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("no %q in session %s", want, id)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A redelivered session command for a session that is still running must
// not start the command a second time.
func TestRunSessionIgnoresDuplicateSessionID(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix-only test")
	}
	w, q := newIdleWorker(t,
		[]llm.Preset{sessionPreset("slow", []string{"sh", "-c", "echo start; sleep 30"}, []string{"true"}, nil)},
		map[string]llm.AdapterConfig{"slow": {Preset: "slow", Enabled: true}}, nil)
	ctx := context.Background()
	cmd := jobs.Command{Type: jobs.CmdSession, SessionID: "dup", Kind: jobs.SessionInstall, Adapter: "slow"}
	done := make(chan struct{})
	go func() { defer close(done); w.runSession(ctx, cmd) }()
	waitOutput(t, q, "dup", "start\n")

	second := make(chan struct{})
	go func() { defer close(second); w.runSession(ctx, cmd) }()
	select {
	case <-second:
	case <-time.After(5 * time.Second):
		t.Fatal("duplicate session command ran the command again")
	}
	if w.session("dup") == nil {
		t.Fatal("duplicate removed the running session")
	}
	w.dispatch(ctx, jobs.Command{Type: jobs.CmdCancel, SessionID: "dup"})
	<-done
	out, exits := sessionEvents(t, q, "dup")
	if strings.Count(out, "start\n") != 1 || len(exits) != 1 {
		t.Fatalf("output %q exits %v", out, exits)
	}
	assertNoRunningSession(t, w, q, "dup")
}

func TestDispatchCommands(t *testing.T) {
	w, q := newIdleWorker(t,
		[]llm.Preset{sessionPreset("p", []string{"sh", "-c", "echo should-not-run"}, []string{"true"}, nil)},
		map[string]llm.AdapterConfig{
			"a":   {Preset: "p", Enabled: true},
			"bad": {Preset: "does-not-exist", Enabled: true},
		},
		func(o *Options) { o.MaxArchiveBytes = 8 })
	ctx := context.Background()
	old := time.Now().Add(-time.Hour)
	archive := tarGz(t)

	tests := []struct {
		name      string
		cmd       jobs.Command
		noReply   bool
		ok        bool
		errSubstr string
		health    domain.AdapterHealth // State.Health of an OK reply
	}{
		{name: "probe", cmd: jobs.Command{Type: jobs.CmdProbe, Adapter: "a"}, ok: true, health: domain.HealthNotInstalled},
		{name: "probe unknown adapter", cmd: jobs.Command{Type: jobs.CmdProbe, Adapter: "nope"}, errSubstr: `unbekannter Adapter "nope"`},
		{name: "stale probe", cmd: jobs.Command{Type: jobs.CmdProbe, Adapter: "a", SentAt: old}, noReply: true},
		{name: "stale import", cmd: jobs.Command{Type: jobs.CmdImport, Adapter: "a", Data: archive, SentAt: old}, noReply: true},
		{name: "import unknown adapter", cmd: jobs.Command{Type: jobs.CmdImport, Adapter: "nope", Data: archive}, errSubstr: `unbekannter Adapter "nope"`},
		{name: "import unresolvable preset", cmd: jobs.Command{Type: jobs.CmdImport, Adapter: "bad", Data: archive}, errSubstr: "does-not-exist"},
		{name: "import empty archive", cmd: jobs.Command{Type: jobs.CmdImport, Adapter: "a"}, errSubstr: "leeres Archiv"},
		{name: "import oversized archive", cmd: jobs.Command{Type: jobs.CmdImport, Adapter: "a", Data: make([]byte, 9)}, errSubstr: "larger than 8 bytes"},
		{name: "input without session", cmd: jobs.Command{Type: jobs.CmdInput, SessionID: "none", Text: "x"}, noReply: true},
		{name: "cancel without session", cmd: jobs.Command{Type: jobs.CmdCancel, SessionID: "none"}, noReply: true},
		{name: "unknown type", cmd: jobs.Command{Type: "reboot"}, noReply: true},
	}
	for i, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tc.cmd.ID = "cmd-" + string(rune('a'+i))
			w.dispatch(ctx, tc.cmd)
			r, err := q.WaitReply(ctx, tc.cmd.ID, 100*time.Millisecond)
			if tc.noReply {
				if !errors.Is(err, jobs.ErrReplyTimeout) {
					t.Fatalf("reply %+v %v, want none", r, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if r.OK != tc.ok || !strings.Contains(r.Error, tc.errSubstr) {
				t.Fatalf("reply %+v, want ok=%v error containing %q", r, tc.ok, tc.errSubstr)
			}
			if tc.ok && (r.State == nil || r.State.Health != tc.health) {
				t.Fatalf("reply state %+v, want health %q", r.State, tc.health)
			}
		})
	}

	// A session command that waited too long is not run; its terminal
	// gets an explanation and an exit event.
	w.dispatch(ctx, jobs.Command{Type: jobs.CmdSession, SessionID: "stale", Kind: jobs.SessionInstall, Adapter: "a", SentAt: old})
	out, exits := sessionEvents(t, q, "stale")
	if strings.Contains(out, "should-not-run") || !strings.Contains(out, "abgelaufen") || len(exits) != 1 || exits[0] != -1 {
		t.Fatalf("stale session: output %q exits %v", out, exits)
	}
}

func TestProbeReportsPauseDisabledAndConcurrentProbe(t *testing.T) {
	w, _ := newIdleWorker(t,
		[]llm.Preset{sessionPreset("p", []string{"true"}, []string{"true"}, nil)},
		map[string]llm.AdapterConfig{
			"paused": {Preset: "p", Enabled: true},
			"off":    {Preset: "p", Enabled: false},
			"busy":   {Preset: "p", Enabled: true},
		}, nil)
	ctx := context.Background()
	until := time.Now().Add(time.Hour).Truncate(time.Millisecond)
	if err := w.State().Pause(ctx, "paused", until, "limit"); err != nil {
		t.Fatal(err)
	}
	if err := w.State().SetHealth(ctx, "paused", domain.HealthUp); err != nil {
		t.Fatal(err)
	}

	u, err := w.Probe(ctx, "paused")
	if err != nil || u.Health != domain.HealthPaused || u.Reason != "limit" || u.PausedUntil == nil ||
		!u.PausedUntil.Equal(until) || u.ProbedAt != nil {
		t.Fatalf("paused probe = %+v %v", u, err)
	}
	// The pause is reported, but the stored health is left alone.
	if h, _ := w.State().Health(ctx, "paused"); h != domain.HealthUp {
		t.Fatalf("health of paused adapter = %q", h)
	}

	u, err = w.Probe(ctx, "off")
	if err != nil || u.Health != domain.HealthDisabled || u.ProbedAt == nil {
		t.Fatalf("disabled probe = %+v %v", u, err)
	}
	if h, _ := w.State().Health(ctx, "off"); h != "" {
		t.Fatalf("health of disabled adapter stored: %q", h)
	}

	// A second probe while one runs is rejected and does not count as a
	// probe for the periodic schedule.
	w.probeMu.Lock()
	w.probing["busy"] = true
	w.probeMu.Unlock()
	if _, err := w.Probe(ctx, "busy"); err == nil || !strings.Contains(err.Error(), "already running") {
		t.Fatalf("concurrent probe: %v", err)
	}
	w.probeMu.Lock()
	_, probed := w.lastProbe["busy"]
	stillProbing := w.probing["busy"]
	w.probeMu.Unlock()
	if probed || !stillProbing {
		t.Fatalf("rejected probe changed the probe state: lastProbe set=%v probing=%v", probed, stillProbing)
	}

	// Unknown adapter fails before probing and must not record lastProbe.
	if _, err := w.Probe(ctx, "does-not-exist"); err == nil {
		t.Fatal("expected error probing unknown adapter")
	}
	w.probeMu.Lock()
	_, unknownRecorded := w.lastProbe["does-not-exist"]
	w.probeMu.Unlock()
	if unknownRecorded {
		t.Fatal("failed unknown-adapter probe recorded lastProbe")
	}
}

func TestReserveSessionVisibleBeforeGoroutineStarts(t *testing.T) {
	w, q := newIdleWorker(t,
		[]llm.Preset{sessionPreset("p", []string{"true"}, []string{"true"}, nil)},
		map[string]llm.AdapterConfig{"a": {Preset: "p", Enabled: true}}, nil)
	ctx := context.Background()
	s := w.reserveSession(ctx, "s-pre", jobs.SessionInstall)
	if s == nil {
		t.Fatal("reserveSession returned nil")
	}
	// Duplicate reservation must be rejected.
	if dup := w.reserveSession(ctx, "s-pre", jobs.SessionInstall); dup != nil {
		t.Fatal("duplicate reserveSession succeeded")
	}
	// Cancel dispatched immediately reaches the reserved placeholder.
	w.dispatch(ctx, jobs.Command{Type: jobs.CmdCancel, SessionID: "s-pre"})
	if s.ctx.Err() == nil {
		t.Fatal("placeholder session context was not canceled")
	}
	w.releaseSession(ctx, "s-pre", s)
	assertNoRunningSession(t, w, q, "s-pre")
}

func TestProbeDueRespectsInterval(t *testing.T) {
	short := sessionPreset("short", []string{"true"}, []string{"true"}, nil)
	short.HealthProbe.IntervalMinutes = 1
	w, _ := newIdleWorker(t,
		[]llm.Preset{sessionPreset("p", []string{"true"}, []string{"true"}, nil), short},
		map[string]llm.AdapterConfig{
			"never":  {Preset: "p", Enabled: true},
			"recent": {Preset: "p", Enabled: true},
			"short":  {Preset: "short", Enabled: true},
			"broken": {Preset: "does-not-exist", Enabled: true},
		}, nil)
	now := time.Now()
	last := map[string]time.Time{
		"recent": now.Add(-30 * time.Minute), // default interval 1h: not due
		"short":  now.Add(-2 * time.Minute),  // preset interval 1m: due
		"broken": now.Add(-30 * time.Minute), // unresolvable preset: default 1h
	}
	w.probeMu.Lock()
	for id, at := range last {
		w.lastProbe[id] = at
	}
	w.probeMu.Unlock()

	w.probeDue(context.Background())

	w.probeMu.Lock()
	defer w.probeMu.Unlock()
	for id, wantProbed := range map[string]bool{"never": true, "recent": false, "short": true, "broken": false} {
		got := w.lastProbe[id]
		probed := got.After(now)
		if probed != wantProbed {
			t.Errorf("%s: probed=%v (lastProbe %s), want %v", id, probed, got, wantProbed)
		}
	}
}

func TestExitCode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix-only test")
	}
	run := func(args ...string) (*os.ProcessState, error) {
		c := exec.Command(args[0], args[1:]...)
		err := c.Run()
		return c.ProcessState, err
	}
	exit3, err3 := run("sh", "-c", "exit 3")
	killed, errKilled := run("sh", "-c", "kill -9 $$")
	tests := []struct {
		name string
		ps   *os.ProcessState
		err  error
		want int
	}{
		{"not started, no error", nil, nil, 0},
		{"not started, error", nil, errors.New("start failed"), -1},
		{"exit code", exit3, err3, 3},
		{"killed by signal", killed, errKilled, -1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := exitCode(tc.ps, tc.err); got != tc.want {
				t.Fatalf("exitCode = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestEnvLookup(t *testing.T) {
	tests := []struct {
		name string
		env  []string
		want string
	}{
		{"missing", []string{"HOME=/h"}, ""},
		{"last wins", []string{"PATH=/a", "HOME=/h", "PATH=/b"}, "/b"},
		{"prefix is not a match", []string{"PATHX=/x"}, ""},
		{"empty value", []string{"PATH=/a", "PATH="}, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := envLookup(tc.env, "PATH"); got != tc.want {
				t.Fatalf("envLookup = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestImportLockPerAdapter(t *testing.T) {
	w, _ := newIdleWorker(t, nil, nil, nil)
	a1 := w.importLock("a")
	a2 := w.importLock("a")
	b := w.importLock("b")
	if a1 != a2 {
		t.Fatal("expected same mutex for the same adapter")
	}
	if a1 == b {
		t.Fatal("expected distinct mutexes for different adapters")
	}
}
