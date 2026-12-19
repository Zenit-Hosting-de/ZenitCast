package llm

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

func TestPresetValidateRejects(t *testing.T) {
	tests := []struct {
		name   string
		mod    func(p *Preset)
		want   string
		target error // errors.Is target, optional
	}{
		{"empty id", func(p *Preset) { p.ID = "" }, "id is empty", nil},
		{"empty invoke command", func(p *Preset) { p.Invoke.Command = "" }, "invoke.command is empty", nil},
		{"unknown promptVia", func(p *Preset) { p.Invoke.PromptVia = "file" }, `invoke.promptVia "file"`, nil},
		{"unknown parser", func(p *Preset) { p.Invoke.Parser = "xml" }, `unknown parser "xml"`, nil},
		{"login mode", func(p *Preset) { p.Login = LoginSpec{Mode: "web", Command: []string{"x"}} }, `login.mode "web"`, nil},
		{"bad limit pattern", func(p *Preset) { p.LimitDetection.Patterns = []string{"("} }, `pattern "("`, nil},
		{"bad auth pattern", func(p *Preset) { p.AuthErrorPatterns = []string{"[a"} }, `pattern "[a"`, nil},
		{"bad reset pattern", func(p *Preset) { p.LimitDetection.ResetTimePattern = "(" }, "limitDetection.resetTimePattern", nil},
		{"absolute credentials dir", func(p *Preset) { p.Credentials.Dir = "/etc" }, "clean relative path", nil},
		{"credentials dir escapes", func(p *Preset) { p.Credentials.Dir = "a/../../b" }, "clean relative path", nil},
		{"dangerous invoke arg", func(p *Preset) { p.Invoke.Args = []string{"--dangerously-skip-permissions"} }, "", ErrDangerousFlag},
		{"dangerous install", func(p *Preset) {
			p.Install.Command = []string{"sh", "-c", "claude --dangerously-skip-permissions"}
		}, "", ErrDangerousFlag},
		{"dangerous version command", func(p *Preset) {
			p.Install.VersionCommand = []string{"claude", "--permission-mode=bypassPermissions"}
		}, "", ErrDangerousFlag},
		{"dangerous uninstall", func(p *Preset) {
			p.Uninstall.Command = []string{"claude", "--permission-mode", "bypassPermissions"}
		}, "", ErrDangerousFlag},
		{"dangerous login", func(p *Preset) {
			p.Login = LoginSpec{Mode: "pty", Command: []string{"claude", "--dangerously-skip-permissions"}}
		}, "", ErrDangerousFlag},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := fakePreset(ParserPlainText, PromptViaStdin)
			if err := p.Validate(); err != nil {
				t.Fatalf("base preset invalid: %v", err)
			}
			tc.mod(&p)
			err := p.Validate()
			if err == nil {
				t.Fatal("Validate accepted the preset")
			}
			if tc.want != "" && !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			if tc.target != nil && !errors.Is(err, tc.target) {
				t.Fatalf("err = %v, want %v", err, tc.target)
			}
			// A rejected preset can neither be registered nor run.
			if err := NewPresetRegistry().Add(p); err == nil {
				t.Fatal("registry accepted the preset")
			}
			if _, err := NewCLIAdapter(p, CLIOptions{}); err == nil {
				t.Fatal("NewCLIAdapter accepted the preset")
			}
		})
	}
	// Every error is reported, not only the first.
	p := fakePreset(ParserPlainText, PromptViaStdin)
	p.ID, p.Invoke.Command = "", ""
	if err := p.Validate(); err == nil || !strings.Contains(err.Error(), "id is empty") || !strings.Contains(err.Error(), "invoke.command is empty") {
		t.Fatalf("joined errors: %v", err)
	}
}

func TestCheckCommand(t *testing.T) {
	tests := []struct {
		name string
		argv []string
		bad  bool
	}{
		{"plain", []string{"claude", "-p", "--output-format", "json"}, false},
		{"empty", nil, false},
		{"other permission mode", []string{"claude", "--permission-mode", "plan"}, false},
		{"mode value alone", []string{"echo", "bypassPermissions"}, false},
		{"skip flag", []string{"claude", "--dangerously-skip-permissions"}, true},
		{"skip flag with value", []string{"claude", "--dangerously-skip-permissions=true"}, true},
		{"skip flag in shell string", []string{"sh", "-c", "exec claude --dangerously-skip-permissions"}, true},
		{"bypass with =", []string{"claude", "--permission-mode=bypassPermissions"}, true},
		{"bypass as two args", []string{"claude", "--permission-mode", "bypassPermissions"}, true},
		{"bypass with = in shell string", []string{"sh", "-c", "claude --permission-mode=bypassPermissions"}, true},
		{"trailing mode flag", []string{"claude", "--permission-mode"}, false},
		{"bypass with space in shell string", []string{"sh", "-c", "exec claude --permission-mode bypassPermissions -p"}, true},
		{"bypass with tab in shell string", []string{"sh", "-c", "claude --permission-mode\tbypassPermissions"}, true},
		{"quoted bypass in shell string", []string{"sh", "-c", `claude --permission-mode "bypassPermissions"`}, true},
		{"quoted bypass with = in shell string", []string{"sh", "-c", "claude --permission-mode='bypassPermissions'"}, true},
		{"other mode in shell string", []string{"sh", "-c", "claude --permission-mode plan; echo bypassPermissions"}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := CheckCommand(tc.argv)
			if tc.bad != errors.Is(err, ErrDangerousFlag) || (!tc.bad && err != nil) {
				t.Fatalf("CheckCommand(%q) = %v, want rejected=%v", tc.argv, err, tc.bad)
			}
		})
	}
}

// Prompt text passed as data arguments may mention the flags; only the
// command itself is checked.
func TestRunProcessChecksCommandNotData(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires Unix echo executable")
	}
	env := BuildEnv(t.TempDir())
	pr := RunProcess(context.Background(), ProcessSpec{
		Argv: []string{"echo", "--dangerously-skip-permissions"}, DataArgs: []int{1}, Env: env,
	})
	if pr.Err != nil || pr.ExitCode != 0 || strings.TrimSpace(string(pr.Stdout)) != "--dangerously-skip-permissions" {
		t.Fatalf("data argument: %+v", pr)
	}
	pr = RunProcess(context.Background(), ProcessSpec{Argv: []string{"echo", "--dangerously-skip-permissions"}, Env: env})
	if !errors.Is(pr.Err, ErrDangerousFlag) {
		t.Fatalf("command argument: %v", pr.Err)
	}
	if pr = RunProcess(context.Background(), ProcessSpec{Env: env}); pr.Err == nil || pr.ExitCode != -1 {
		t.Fatalf("empty argv: %+v", pr)
	}
}

func TestRunProcessPreCanceledContext(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "ran")
	env := BuildEnv(dir)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	pr := RunProcess(ctx, ProcessSpec{
		Argv: []string{"sh", "-c", "touch " + marker},
		Env:  env,
	})
	if !pr.Canceled || pr.TimedOut || pr.ExitCode != -1 || pr.Err != nil {
		t.Fatalf("pre-canceled: %+v", pr)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("command ran despite pre-canceled context (stat err=%v)", err)
	}

	dctx, dcancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer dcancel()
	pr = RunProcess(dctx, ProcessSpec{
		Argv: []string{"sh", "-c", "touch " + marker},
		Env:  env,
	})
	if !pr.TimedOut || pr.Canceled || pr.ExitCode != -1 || pr.Err != nil {
		t.Fatalf("pre-expired: %+v", pr)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("command ran despite expired deadline (stat err=%v)", err)
	}
}

func TestCLIBuildArgsChecksModelArgPair(t *testing.T) {
	p := fakePreset(ParserPlainText, PromptViaStdin)
	p.Invoke.ModelArg = "--permission-mode"
	a, err := NewCLIAdapter(p, CLIOptions{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.BuildArgs("hello", "bypassPermissions"); !errors.Is(err, ErrDangerousFlag) {
		t.Fatalf("BuildArgs allowed --permission-mode bypassPermissions: %v", err)
	}
}

func TestLookPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires POSIX execute bits and ':' PATH separator")
	}
	dir := t.TempDir()
	write := func(name string, mode os.FileMode) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"), mode); err != nil {
			t.Fatal(err)
		}
		return p
	}
	exe := write("tool", 0o755)
	plain := write("data", 0o644)
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	if err := os.WriteFile(filepath.Join(other, "data"), []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name, file, path, want string
	}{
		{"empty name", "", dir, ""},
		{"found in path", "tool", dir, exe},
		{"empty path entries skipped", "tool", "::" + dir, exe},
		{"first executable wins", "data", dir + ":" + other, filepath.Join(other, "data")},
		{"not executable", "data", dir, ""},
		{"directory", "sub", dir, ""},
		{"missing", "nope", dir, ""},
		{"empty path list", "tool", "", ""},
		{"absolute executable", exe, "", exe},
		{"absolute not executable", plain, dir, ""},
		{"relative with slash is not searched", "./tool", dir, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := LookPath(tc.file, tc.path)
			if tc.want == "" {
				if !errors.Is(err, ErrNotInstalled) || got != "" {
					t.Fatalf("LookPath = %q, %v; want ErrNotInstalled", got, err)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("LookPath = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

// The worker's own environment (database URL, API keys) never reaches a
// CLI process; explicit variables cannot redirect PATH or HOME.
func TestBuildEnvDoesNotLeakWorkerEnvironment(t *testing.T) {
	t.Setenv("ZENITCAST_DATABASE_URL", "postgres://secret")
	t.Setenv("ANTHROPIC_API_KEY", "sk-worker")
	t.Setenv("LANG", "de_DE.UTF-8")
	env := BuildEnv("/d",
		map[string]string{"HOME": "/root", "TOKEN": "a\x00b", "OK": "1"},
		map[string]string{"ANTHROPIC_API_KEY": "sk-adapter"},
	)
	got := map[string]string{}
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		got[k] = v
	}
	want := map[string]string{
		"PATH": SearchPath("/d"), "HOME": CLIHomeDir("/d"), "LANG": "de_DE.UTF-8", "TZ": got["TZ"],
		"OK": "1", "ANTHROPIC_API_KEY": "sk-adapter",
	}
	if len(got) != len(want) {
		t.Fatalf("env %q", env)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
}

func TestVersion(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires Unix sh and fakecli")
	}
	tests := []struct {
		name    string
		argv    []string
		want    string
		errText string
		target  error
	}{
		{"default command", nil, "fakecli 1.2.3", "", nil},
		{"first non-empty line", []string{"sh", "-c", `printf '\n   \n  v2.0 beta \nmore\n'`}, "v2.0 beta", "", nil},
		{"no output", []string{"sh", "-c", "true"}, "", "", nil},
		{"failure shows stderr", []string{"sh", "-c", "echo noise >&2; echo kaputt >&2; exit 2"}, "", "exit 2): kaputt", nil},
		{"missing", []string{"does-not-exist-cli", "--version"}, "", "", ErrNotInstalled},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := fakePreset(ParserPlainText, PromptViaStdin)
			p.Install.VersionCommand = tc.argv
			a, _ := newFakeAdapter(t, p, nil)
			got, err := a.Version(context.Background())
			switch {
			case tc.target != nil:
				if !errors.Is(err, tc.target) {
					t.Fatalf("err = %v, want %v", err, tc.target)
				}
			case tc.errText != "":
				if err == nil || !strings.Contains(err.Error(), tc.errText) {
					t.Fatalf("err = %v, want %q", err, tc.errText)
				}
			default:
				if err != nil || got != tc.want {
					t.Fatalf("Version = %q, %v; want %q", got, err, tc.want)
				}
			}
		})
	}
	// A failing version command is UNREACHABLE, not NOT_INSTALLED.
	p := fakePreset(ParserPlainText, PromptViaStdin)
	p.Install.VersionCommand = []string{"sh", "-c", "exit 1"}
	a, _ := newFakeAdapter(t, p, nil)
	if h := a.Health(context.Background()); h.Status != domain.HealthUnreachable || h.Message == "" {
		t.Fatalf("health %+v", h)
	}
}

func TestCallStatus(t *testing.T) {
	tests := map[Status]domain.LLMCallStatus{
		StatusSuccess:       domain.CallSuccess,
		StatusLimitReached:  domain.CallLimit,
		StatusTimeout:       domain.CallTimeout,
		StatusInvalidOutput: domain.CallInvalidJSON,
		StatusAuthError:     domain.CallAuth,
		StatusFailed:        domain.CallError,
		"SOMETHING_NEW":     domain.CallError,
	}
	for s, want := range tests {
		if got := s.CallStatus(); got != want {
			t.Errorf("%s.CallStatus() = %q, want %q", s, got, want)
		}
	}
}

func TestRawToErrorText(t *testing.T) {
	tests := []struct {
		name, raw, want string
	}{
		{"empty", "", ""},
		{"null", "null", ""},
		{"string", `"rate limit"`, "rate limit"},
		{"object message", `{"type":"x","message":"invalid api key"}`, "invalid api key"},
		{"object without text", `{"code":429}`, `{"code":429}`},
		{"invalid json", `{oops`, `{oops`},
		{"number", `429`, `429`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := rawToErrorText(json.RawMessage(tc.raw)); got != tc.want {
				t.Fatalf("rawToErrorText(%s) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}

func TestMergePatchEdgeCases(t *testing.T) {
	tests := []struct {
		name, target, patch, want string
		bad                       bool
	}{
		{"empty target", "", `{"a":1}`, `{"a":1}`, false},
		{"non-object target replaced", `[1,2]`, `{"a":{"b":null}}`, `{"a":{}}`, false},
		{"non-object patch replaces", `{"a":1}`, `"x"`, `"x"`, false},
		{"null patch", `{"a":1}`, `null`, `null`, false},
		{"nested delete of missing key", `{"a":{"b":1}}`, `{"a":{"c":null}}`, `{"a":{"b":1}}`, false},
		{"invalid target", `{`, `{}`, "", true},
		{"invalid patch", `{}`, `{`, "", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			out, err := MergePatch([]byte(tc.target), []byte(tc.patch))
			if tc.bad {
				if err == nil {
					t.Fatalf("MergePatch = %s, want error", out)
				}
				return
			}
			if err != nil || string(out) != tc.want {
				t.Fatalf("MergePatch = %s, %v; want %s", out, err, tc.want)
			}
		})
	}
}
