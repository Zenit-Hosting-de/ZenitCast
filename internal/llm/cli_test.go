package llm

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/defaults"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

const ideaSchema = `{
  "type": "object",
  "required": ["title"],
  "properties": {"title": {"type": "string", "minLength": 3}},
  "additionalProperties": false
}`

func mustSchema(t *testing.T) Request {
	t.Helper()
	s, err := CompileSchema([]byte(ideaSchema))
	if err != nil {
		t.Fatal(err)
	}
	return Request{Task: domain.TaskIdeas, Prompt: "Gib mir eine Idee.", Schema: s, Attempt: 1}
}

func TestCLIPlainTextSuccess(t *testing.T) {
	a, fe := newFakeAdapter(t, fakePreset(ParserPlainText, PromptViaStdin), map[string]string{
		"FAKECLI_MODE": "text", "FAKECLI_OUTPUT": "  Hallo Welt \n",
	})
	res := a.Generate(context.Background(), Request{Prompt: "x"})
	if res.Status != StatusSuccess || res.Text != "Hallo Welt" {
		t.Fatalf("got %s %q err=%v", res.Status, res.Text, res.Err)
	}
	if res.ExitCode != 0 || res.Duration <= 0 {
		t.Fatalf("exit=%d dur=%v", res.ExitCode, res.Duration)
	}
	assertSandboxEmpty(t, fe)
}

func TestCLIClaudeJSONWithSchema(t *testing.T) {
	a, fe := newFakeAdapter(t, fakePreset(ParserClaudeJSON, PromptViaStdin, "-p", "--output-format", "json"), map[string]string{
		"FAKECLI_MODE":   "claude-json",
		"FAKECLI_OUTPUT": "Klar!\n```json\n{\"title\": \"Backups erklärt\"}\n```\nViel Erfolg.",
	})
	res := a.Generate(context.Background(), mustSchema(t))
	if res.Status != StatusSuccess {
		t.Fatalf("status %s err=%v", res.Status, res.Err)
	}
	if string(res.JSON) != `{"title":"Backups erklärt"}` {
		t.Fatalf("json %s", res.JSON)
	}
	if !strings.Contains(string(res.Raw), `"type":"result"`) {
		t.Fatalf("raw %s", res.Raw)
	}
	assertSandboxEmpty(t, fe)
}

func TestCLIJSONEvents(t *testing.T) {
	p := fakePreset(ParserAutoTextOrEvents, PromptViaArg, "-p", "{prompt}")
	a, _ := newFakeAdapter(t, p, map[string]string{
		"FAKECLI_MODE": "events", "FAKECLI_OUTPUT": `{"title":"Events gehen"}`,
	})
	res := a.Generate(context.Background(), mustSchema(t))
	if res.Status != StatusSuccess || string(res.JSON) != `{"title":"Events gehen"}` {
		t.Fatalf("status %s json %s text %q err=%v", res.Status, res.JSON, res.Text, res.Err)
	}
}

func TestCLISchemaViolationIsInvalidOutput(t *testing.T) {
	a, _ := newFakeAdapter(t, fakePreset(ParserPlainText, PromptViaStdin), map[string]string{
		"FAKECLI_MODE": "text", "FAKECLI_OUTPUT": `{"title":"x","extra":1}`,
	})
	res := a.Generate(context.Background(), mustSchema(t))
	if res.Status != StatusInvalidOutput || !errors.Is(res.Err, ErrSchemaValidation) {
		t.Fatalf("status %s err=%v", res.Status, res.Err)
	}
	if res.Status.CallStatus() != domain.CallInvalidJSON {
		t.Fatal("call status mapping")
	}
}

func TestCLINoJSONIsInvalidOutput(t *testing.T) {
	a, _ := newFakeAdapter(t, fakePreset(ParserPlainText, PromptViaStdin), map[string]string{
		"FAKECLI_MODE": "text", "FAKECLI_OUTPUT": "Ich habe leider keine Idee.",
	})
	res := a.Generate(context.Background(), Request{Prompt: "x", ExpectJSON: true})
	if res.Status != StatusInvalidOutput || !errors.Is(res.Err, ErrNoJSON) {
		t.Fatalf("status %s err=%v", res.Status, res.Err)
	}
}

func TestCLITimeoutKillsGroup(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	a, fe := newFakeAdapter(t, fakePreset(ParserPlainText, PromptViaStdin), map[string]string{
		"FAKECLI_MODE": "child", "FAKECLI_SLEEP": "30s", "FAKECLI_PID_FILE": pidFile, "FAKECLI_IGNORE_TERM": "1",
	})
	start := time.Now()
	res := a.Generate(context.Background(), Request{Prompt: "x", Timeout: 700 * time.Millisecond})
	if res.Status != StatusTimeout {
		t.Fatalf("status %s err=%v", res.Status, res.Err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("took %v", d)
	}
	b, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	assertSandboxEmpty(t, fe)
	waitGone(t, pid)
}

func TestCLIChildKilledAfterNormalExit(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	a, _ := newFakeAdapter(t, fakePreset(ParserPlainText, PromptViaStdin), map[string]string{
		"FAKECLI_MODE": "child", "FAKECLI_SLEEP": "200ms", "FAKECLI_PID_FILE": pidFile,
	})
	res := a.Generate(context.Background(), Request{Prompt: "x"})
	if res.Status != StatusInvalidOutput && res.Status != StatusSuccess {
		t.Fatalf("status %s err=%v", res.Status, res.Err)
	}
	b, _ := os.ReadFile(pidFile)
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	waitGone(t, pid)
}

func TestCLIContextCancel(t *testing.T) {
	a, _ := newFakeAdapter(t, fakePreset(ParserPlainText, PromptViaStdin), map[string]string{
		"FAKECLI_MODE": "sleep", "FAKECLI_SLEEP": "30s",
	})
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(300*time.Millisecond, cancel)
	res := a.Generate(ctx, Request{Prompt: "x"})
	if res.Status != StatusFailed || !errors.Is(res.Err, context.Canceled) {
		t.Fatalf("status %s err=%v", res.Status, res.Err)
	}
}

func TestCLILimitOnStderrWithReset(t *testing.T) {
	reset := time.Now().Add(2 * time.Hour).Truncate(time.Second)
	a, _ := newFakeAdapter(t, fakePreset(ParserClaudeJSON, PromptViaStdin), map[string]string{
		"FAKECLI_MODE": "limit", "FAKECLI_RESET": strconv.FormatInt(reset.Unix(), 10),
	})
	res := a.Generate(context.Background(), Request{Prompt: "x"})
	if res.Status != StatusLimitReached {
		t.Fatalf("status %s err=%v", res.Status, res.Err)
	}
	if !res.PausedUntil.Equal(reset) {
		t.Fatalf("paused until %v, want %v", res.PausedUntil, reset)
	}
}

func TestCLILimitInResultWithoutReset(t *testing.T) {
	a, _ := newFakeAdapter(t, fakePreset(ParserClaudeJSON, PromptViaStdin), map[string]string{
		"FAKECLI_MODE": "limit", "FAKECLI_LIMIT_IN": "result",
	})
	before := time.Now()
	res := a.Generate(context.Background(), Request{Prompt: "x"})
	if res.Status != StatusLimitReached {
		t.Fatalf("status %s err=%v", res.Status, res.Err)
	}
	want := before.Add(30 * time.Minute)
	if res.PausedUntil.Before(want) || res.PausedUntil.After(want.Add(time.Minute)) {
		t.Fatalf("paused until %v, want ~%v", res.PausedUntil, want)
	}
}

func TestCLILimitAsShortAnswerWithExitZero(t *testing.T) {
	a, _ := newFakeAdapter(t, fakePreset(ParserPlainText, PromptViaStdin), map[string]string{
		"FAKECLI_MODE": "limit", "FAKECLI_LIMIT_IN": "stdout",
	})
	res := a.Generate(context.Background(), Request{Prompt: "x", ExpectJSON: true})
	if res.Status != StatusLimitReached {
		t.Fatalf("status %s err=%v", res.Status, res.Err)
	}
}

func TestCLILimitByExitCode(t *testing.T) {
	p := fakePreset(ParserPlainText, PromptViaStdin)
	p.LimitDetection.ExitCodes = []int{75}
	a, _ := newFakeAdapter(t, p, map[string]string{"FAKECLI_MODE": "fail", "FAKECLI_EXIT": "75"})
	if res := a.Generate(context.Background(), Request{Prompt: "x"}); res.Status != StatusLimitReached {
		t.Fatalf("status %s err=%v", res.Status, res.Err)
	}
}

func TestCLIAuthError(t *testing.T) {
	a, _ := newFakeAdapter(t, fakePreset(ParserClaudeJSON, PromptViaStdin), map[string]string{"FAKECLI_MODE": "auth"})
	res := a.Generate(context.Background(), Request{Prompt: "x"})
	if res.Status != StatusAuthError || res.Status.CallStatus() != domain.CallAuth {
		t.Fatalf("status %s err=%v", res.Status, res.Err)
	}
	if !strings.Contains(res.StderrTail, "Invalid API key") {
		t.Fatalf("stderr tail %q", res.StderrTail)
	}
}

func TestCLIFailedIsTransient(t *testing.T) {
	a, _ := newFakeAdapter(t, fakePreset(ParserPlainText, PromptViaStdin), map[string]string{"FAKECLI_MODE": "fail", "FAKECLI_EXIT": "3"})
	res := a.Generate(context.Background(), Request{Prompt: "x"})
	if res.Status != StatusFailed || res.ExitCode != 3 || !res.Status.Transient() {
		t.Fatalf("status %s exit %d err=%v", res.Status, res.ExitCode, res.Err)
	}
	if !strings.Contains(res.Err.Error(), "something broke") {
		t.Fatalf("err %v", res.Err)
	}
}

func TestCLIStderrNoiseIgnoredOnSuccess(t *testing.T) {
	a, _ := newFakeAdapter(t, fakePreset(ParserPlainText, PromptViaStdin), map[string]string{
		"FAKECLI_MODE": "noise", "FAKECLI_OUTPUT": `{"title":"Nur stdout zählt"}`,
	})
	a.opts.MaxStderr = 1024
	res := a.Generate(context.Background(), mustSchema(t))
	if res.Status != StatusSuccess || string(res.JSON) != `{"title":"Nur stdout zählt"}` {
		t.Fatalf("status %s json %s err=%v", res.Status, res.JSON, res.Err)
	}
	if len(res.StderrTail) > 1024 || !strings.Contains(res.StderrTail, "warning 199") {
		t.Fatalf("stderr tail len %d", len(res.StderrTail))
	}
}

func TestCLIHugeOutputTruncated(t *testing.T) {
	a, _ := newFakeAdapter(t, fakePreset(ParserPlainText, PromptViaStdin), map[string]string{
		"FAKECLI_MODE": "huge", "FAKECLI_SIZE": "5000000",
	})
	a.opts.MaxStdout = 100 << 10
	res := a.Generate(context.Background(), Request{Prompt: "x", ExpectJSON: true})
	if !res.Truncated || len(res.Raw) != 100<<10 {
		t.Fatalf("truncated=%v len=%d", res.Truncated, len(res.Raw))
	}
	if res.Status != StatusInvalidOutput || !errors.Is(res.Err, ErrOutputTruncated) {
		t.Fatalf("status %s err=%v", res.Status, res.Err)
	}
}

type echoOut struct {
	Env     []string `json:"env"`
	Cwd     string   `json:"cwd"`
	Args    []string `json:"args"`
	Prompt  string   `json:"prompt"`
	Entries int      `json:"entries"`
	Perm    string   `json:"perm"`
	Pgid    int      `json:"pgid"`
	Pid     int      `json:"pid"`
}

func runEcho(t *testing.T, p Preset, req Request, env map[string]string) (echoOut, fakeEnv) {
	t.Helper()
	if env == nil {
		env = map[string]string{}
	}
	env["FAKECLI_MODE"] = "echo"
	a, fe := newFakeAdapter(t, p, env)
	req.ExpectJSON = true
	res := a.Generate(context.Background(), req)
	if res.Status != StatusSuccess {
		t.Fatalf("status %s err=%v stderr=%s", res.Status, res.Err, res.StderrTail)
	}
	var out echoOut
	if err := json.Unmarshal(res.JSON, &out); err != nil {
		t.Fatal(err)
	}
	return out, fe
}

func TestCLIIsolation(t *testing.T) {
	t.Setenv("ZENITCAST_SECRET_SHOULD_NOT_LEAK", "geheim")
	t.Setenv("TZ", "Europe/Berlin")
	p := fakePreset(ParserPlainText, PromptViaStdin, "--json")
	p.Invoke.Env = map[string]string{"PRESET_VAR": "1", "HOME": "/evil"}
	out, fe := runEcho(t, p, Request{Prompt: "Hallo stdin", Model: "m1", Env: map[string]string{"AUTH_TOKEN": "tok", "PATH": "/evil"}}, nil)

	env := map[string]string{}
	for _, kv := range out.Env {
		k, v, _ := strings.Cut(kv, "=")
		env[k] = v
	}
	if env["HOME"] != CLIHomeDir(fe.dataDir) {
		t.Errorf("HOME=%q", env["HOME"])
	}
	if !strings.HasPrefix(env["PATH"], ToolsBinDir(fe.dataDir)+string(os.PathListSeparator)) {
		t.Errorf("PATH=%q", env["PATH"])
	}
	if env["TZ"] != "Europe/Berlin" || env["LANG"] == "" {
		t.Errorf("TZ=%q LANG=%q", env["TZ"], env["LANG"])
	}
	if env["AUTH_TOKEN"] != "tok" || env["PRESET_VAR"] != "1" {
		t.Errorf("injected vars missing: %v", env)
	}
	if _, ok := env["ZENITCAST_SECRET_SHOULD_NOT_LEAK"]; ok {
		t.Error("worker environment leaked")
	}
	allowed := map[string]bool{"PATH": true, "HOME": true, "LANG": true, "TZ": true, "AUTH_TOKEN": true, "PRESET_VAR": true}
	for k := range env {
		if !allowed[k] && !strings.HasPrefix(k, "FAKECLI_") {
			t.Errorf("unexpected env var %s", k)
		}
	}
	if !strings.HasPrefix(out.Cwd, fe.sandbox) || out.Entries != 0 || (runtime.GOOS != "windows" && out.Perm != "700") {
		t.Errorf("sandbox cwd=%s entries=%d perm=%s", out.Cwd, out.Entries, out.Perm)
	}
	if runtime.GOOS != "windows" && out.Pgid != out.Pid {
		t.Errorf("not in own process group: pgid=%d pid=%d", out.Pgid, out.Pid)
	}
	if out.Prompt != "Hallo stdin" {
		t.Errorf("prompt %q", out.Prompt)
	}
	if strings.Join(out.Args, " ") != "--json --model m1" {
		t.Errorf("args %q", out.Args)
	}
	if _, err := os.Stat(out.Cwd); !errors.Is(err, os.ErrNotExist) {
		t.Error("sandbox not removed")
	}
}

func TestCLIPromptViaArg(t *testing.T) {
	p := fakePreset(ParserPlainText, PromptViaArg, "-p", "{prompt}", "--quiet")
	// The prompt is data: mentioning the forbidden flag inside it is fine.
	prompt := "Erkläre, warum --dangerously-skip-permissions verboten ist."
	out, _ := runEcho(t, p, Request{Prompt: prompt}, nil)
	if strings.Join(out.Args, "|") != "-p|"+prompt+"|--quiet" || out.Prompt != prompt {
		t.Fatalf("args %q prompt %q", out.Args, out.Prompt)
	}
}

func TestCLIPromptArgAppendedWithoutPlaceholder(t *testing.T) {
	p := fakePreset(ParserPlainText, PromptViaArg, "--print")
	out, _ := runEcho(t, p, Request{Prompt: "frage"}, nil)
	if strings.Join(out.Args, "|") != "--print|--|frage" {
		t.Fatalf("args %q", out.Args)
	}
}

func TestBuildArgsPromptInjectionAndSeparator(t *testing.T) {
	// Placeholder argument must reject prompts starting with '-'.
	p := fakePreset(ParserPlainText, PromptViaArg, "-p", PromptPlaceholder)
	a, err := NewCLIAdapter(p, CLIOptions{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"-x", "--dangerously-skip-permissions", "--permission-mode=bypassPermissions"} {
		if _, err := a.BuildArgs(bad, ""); err == nil {
			t.Errorf("BuildArgs accepted flag-like placeholder prompt %q", bad)
		}
	}
	if args, err := a.BuildArgs("normal prompt", "m1"); err != nil || strings.Join(args, "|") != "-p|normal prompt|--model|m1" {
		t.Fatalf("BuildArgs valid placeholder = %v, %v", args, err)
	}

	// Without placeholder, model flags appear before "--", and prompt is placed
	// after "--" so a leading '-' cannot be parsed as a flag.
	p2 := fakePreset(ParserPlainText, PromptViaArg, "--print")
	a2, err := NewCLIAdapter(p2, CLIOptions{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	args, dataIdx, err := a2.buildArgs("--looks-like-flag", "m1")
	if err != nil {
		t.Fatalf("buildArgs without placeholder failed: %v", err)
	}
	if got := strings.Join(args, "|"); got != "--print|--model|m1|--|--looks-like-flag" {
		t.Fatalf("args = %q", got)
	}
	if len(dataIdx) != 1 || dataIdx[0] != 4 || args[dataIdx[0]] != "--looks-like-flag" {
		t.Fatalf("dataIdx = %v for args %v", dataIdx, args)
	}
}

func TestVersionChecksDirCreationErrors(t *testing.T) {
	tmp := t.TempDir()
	blocker := filepath.Join(tmp, "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	p := fakePreset(ParserPlainText, PromptViaStdin)
	a, err := NewCLIAdapter(p, CLIOptions{DataDir: blocker, SandboxRoot: filepath.Join(tmp, "sb")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Version(context.Background()); err == nil {
		t.Fatal("Version succeeded when DataDir/cli-home could not be created")
	}
	a2, err := NewCLIAdapter(p, CLIOptions{DataDir: filepath.Join(tmp, "data"), SandboxRoot: blocker})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a2.Version(context.Background()); err == nil {
		t.Fatal("Version succeeded when SandboxRoot could not be created")
	}
}

func TestVersionCanceled(t *testing.T) {
	a, _ := newFakeAdapter(t, fakePreset(ParserPlainText, PromptViaStdin), map[string]string{"FAKECLI_MODE": "text"})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := a.Version(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Version on canceled ctx = %v, want context.Canceled", err)
	}
}

func TestCLIRejectsDangerousFlag(t *testing.T) {
	p := fakePreset(ParserPlainText, PromptViaStdin)
	p.Invoke.Args = []string{"--dangerously-skip-permissions"}
	if _, err := NewCLIAdapter(p, CLIOptions{}); !errors.Is(err, ErrDangerousFlag) {
		t.Fatalf("NewCLIAdapter err=%v", err)
	}
	a, _ := newFakeAdapter(t, fakePreset(ParserPlainText, PromptViaStdin), map[string]string{"FAKECLI_MODE": "text"})
	// Sneaked in after construction (e.g. via model).
	res := a.Generate(context.Background(), Request{Prompt: "x", Model: "--dangerously-skip-permissions"})
	if res.Status != StatusFailed || !errors.Is(res.Err, ErrDangerousFlag) {
		t.Fatalf("status %s err=%v", res.Status, res.Err)
	}
	pr := RunProcess(context.Background(), ProcessSpec{Argv: []string{"sh", "-c", "claude --dangerously-skip-permissions"}, Env: BuildEnv(t.TempDir())})
	if !errors.Is(pr.Err, ErrDangerousFlag) {
		t.Fatalf("RunProcess err=%v", pr.Err)
	}
	if err := CheckCommand([]string{"claude", "--permission-mode", "bypassPermissions"}); !errors.Is(err, ErrDangerousFlag) {
		t.Fatal("bypassPermissions not rejected")
	}
}

func TestCLINotInstalled(t *testing.T) {
	p := fakePreset(ParserPlainText, PromptViaStdin)
	p.Invoke.Command = "does-not-exist-cli"
	p.Install.VersionCommand = []string{"does-not-exist-cli", "--version"}
	a, _ := newFakeAdapter(t, p, nil)
	res := a.Generate(context.Background(), Request{Prompt: "x"})
	if res.Status != StatusFailed || !errors.Is(res.Err, ErrNotInstalled) {
		t.Fatalf("status %s err=%v", res.Status, res.Err)
	}
	h := a.Health(context.Background())
	if h.Status != domain.HealthNotInstalled {
		t.Fatalf("health %+v", h)
	}
}

func TestCLIHealth(t *testing.T) {
	cases := []struct {
		env  map[string]string
		want domain.AdapterHealth
	}{
		{map[string]string{"FAKECLI_MODE": "text", "FAKECLI_OUTPUT": "OK"}, domain.HealthUp},
		{map[string]string{"FAKECLI_MODE": "auth"}, domain.HealthNotLoggedIn},
		{map[string]string{"FAKECLI_MODE": "limit"}, domain.HealthPaused},
		{map[string]string{"FAKECLI_MODE": "fail"}, domain.HealthUnreachable},
	}
	for _, c := range cases {
		t.Run(string(c.want), func(t *testing.T) {
			a, _ := newFakeAdapter(t, fakePreset(ParserPlainText, PromptViaStdin), c.env)
			h := a.Health(context.Background())
			if h.Status != c.want {
				t.Fatalf("health %+v", h)
			}
			if h.Version != "fakecli 1.2.3" {
				t.Fatalf("version %q", h.Version)
			}
			if c.want == domain.HealthPaused && h.PausedUntil.IsZero() {
				t.Fatal("paused without time")
			}
		})
	}
}

func TestCLIParallelCalls(t *testing.T) {
	a, fe := newFakeAdapter(t, fakePreset(ParserPlainText, PromptViaStdin), map[string]string{
		"FAKECLI_MODE": "text", "FAKECLI_OUTPUT": `{"title":"parallel"}`,
	})
	req := mustSchema(t)
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		go func() {
			res := a.Generate(context.Background(), req)
			if res.Status != StatusSuccess {
				errs <- res.Err
				return
			}
			errs <- nil
		}()
	}
	for i := 0; i < 8; i++ {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	assertSandboxEmpty(t, fe)
}

// A plain-text CLI that answers with the draft JSON keeps every field of
// the answer, hashtags included.
func TestCLIPlainTextDraftKeepsHashtags(t *testing.T) {
	raw, err := defaults.FS.ReadFile("schemas/llm/draft.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	s, err := CompileSchema(raw)
	if err != nil {
		t.Fatal(err)
	}
	for _, out := range []string{
		`{"text":"Hallo {{link}}","hashtags":["#Backup","Hosting"]}`,
		"Gern:\n```json\n{\n  \"text\": \"Hallo {{link}}\",\n  \"hashtags\": [\"#Backup\", \"Hosting\"]\n}\n```",
	} {
		a, _ := newFakeAdapter(t, fakePreset(ParserPlainText, PromptViaStdin), map[string]string{
			"FAKECLI_MODE": "text", "FAKECLI_OUTPUT": out,
		})
		res := a.Generate(context.Background(), Request{Task: domain.TaskDrafts, Prompt: "x", Schema: s})
		if res.Status != StatusSuccess {
			t.Fatalf("status %s err=%v", res.Status, res.Err)
		}
		var ans struct {
			Text     string   `json:"text"`
			Hashtags []string `json:"hashtags"`
		}
		if err := json.Unmarshal(res.JSON, &ans); err != nil || strings.Join(ans.Hashtags, " ") != "#Backup Hosting" {
			t.Fatalf("json %s err=%v", res.JSON, err)
		}
	}
}

// Claude's own answer and the usage numbers of its JSON result are not
// limit or login messages.
func TestCLIClaudeJSONAnswerIsNotLimitOrAuth(t *testing.T) {
	p := fakePreset(ParserClaudeJSON, PromptViaStdin)
	p.AuthErrorPatterns = append(p.AuthErrorPatterns, `\b401\b`, "unauthorized")
	a, _ := newFakeAdapter(t, p, nil)
	for _, tc := range []struct {
		name   string
		exit   int
		stdout string
		want   Status
	}{
		{"prose answer", 0, `{"type":"result","is_error":false,"result":"Soll der Beitrag die Rate Limits der API (HTTP 429) erklären?"}`, StatusInvalidOutput},
		{"prose answer 401", 0, `{"type":"result","is_error":false,"result":"Was bedeutet 401 Unauthorized?"}`, StatusInvalidOutput},
		{"api error with 429 tokens", 1, `{"type":"result","is_error":true,"result":"API Error: 500","usage":{"input_tokens":429}}`, StatusFailed},
		{"api error with 401 tokens", 1, `{"type":"result","is_error":true,"result":"API Error: 500","usage":{"output_tokens":401}}`, StatusFailed},
		{"limit in result", 1, `{"type":"result","is_error":true,"result":"Claude AI usage limit reached|1700000000"}`, StatusLimitReached},
	} {
		var res Result
		a.classify(context.Background(), Request{ExpectJSON: true}, ProcessResult{ExitCode: tc.exit, Stdout: []byte(tc.stdout)}, &res)
		if res.Status != tc.want {
			t.Errorf("%s: status %s, want %s (err=%v)", tc.name, res.Status, tc.want, res.Err)
		}
	}
}

// In a JSON event stream only error events count for limit and login
// detection: the model's own text events (or usage numbers) that mention
// a limit or 401 must not pause the adapter or mark it as logged out.
func TestCLIJSONEventsMatchOnlyErrorEvents(t *testing.T) {
	p := fakePreset(ParserJSONEvents, PromptViaStdin)
	p.AuthErrorPatterns = append(p.AuthErrorPatterns, `\b401\b`, "unauthorized")
	a, _ := newFakeAdapter(t, p, nil)
	for _, tc := range []struct {
		name   string
		exit   int
		stdout string
		want   Status
	}{
		{"text mentions limit", 0, `{"type":"text","text":"Die API hat ein Rate Limit (HTTP 429), usage limit reached ist ein Fehlertext."}`, StatusInvalidOutput},
		{"text mentions limit, exit 1", 1, `{"type":"text","text":"usage limit reached"}` + "\n" + `{"type":"error","message":"API Error: 500"}`, StatusFailed},
		{"text mentions 401, exit 1", 1, `{"type":"text","text":"Was bedeutet 401 Unauthorized?"}` + "\n" + `{"type":"error","message":"boom"}`, StatusFailed},
		{"usage numbers", 1, `{"type":"error","message":"API Error: 500","usage":{"input_tokens":429,"output_tokens":401}}`, StatusFailed},
		{"limit in error event", 1, `{"type":"text","text":"x"}` + "\n" + `{"type":"error","message":"usage limit reached"}`, StatusLimitReached},
		{"auth in error event", 1, `{"type":"error","message":"401 Unauthorized"}`, StatusAuthError},
	} {
		var res Result
		a.classify(context.Background(), Request{ExpectJSON: true}, ProcessResult{ExitCode: tc.exit, Stdout: []byte(tc.stdout)}, &res)
		if res.Status != tc.want {
			t.Errorf("%s: status %s, want %s (err=%v)", tc.name, res.Status, tc.want, res.Err)
		}
	}
}
