package llm

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestEmbeddedPresets(t *testing.T) {
	reg, err := LoadPresets("")
	if err != nil {
		t.Fatal(err)
	}
	if ids := reg.IDs(); !slices.Contains(ids, "claude") || !slices.Contains(ids, "antigravity") {
		t.Fatalf("ids %v", ids)
	}
	c, _ := reg.Get("claude")
	if c.Invoke.Command != "claude" || c.Invoke.PromptVia != PromptViaStdin || c.Invoke.Parser != ParserClaudeJSON {
		t.Fatalf("claude %+v", c.Invoke)
	}
	args := strings.Join(c.Invoke.Args, " ")
	for _, want := range []string{"-p", "--output-format json", "--max-turns 1", "--strict-mcp-config", "--disallowedTools mcp__*"} {
		if !strings.Contains(args, want) {
			t.Errorf("claude args miss %q", want)
		}
	}
	// --tools "" disables every built-in tool (code.claude.com/docs/en/cli-reference).
	if i := slices.Index(c.Invoke.Args, "--tools"); i < 0 || i+1 >= len(c.Invoke.Args) || c.Invoke.Args[i+1] != "" {
		t.Errorf("claude args %q: want --tools \"\"", c.Invoke.Args)
	}
	if !slices.Equal(c.Login.Command, []string{"claude", "setup-token"}) || c.Login.Mode != "pty" {
		t.Errorf("claude login %+v", c.Login)
	}
	if c.Install.Env["CLAUDE_CODE_VERSION"] == "" {
		t.Error("claude install version not pinned")
	}
	g, _ := reg.Get("antigravity")
	if g.Invoke.Command != "agy" || g.Invoke.PromptVia != PromptViaArg || !slices.Contains(g.Invoke.Args, PromptPlaceholder) ||
		g.Invoke.Parser != ParserAutoTextOrEvents {
		t.Fatalf("antigravity %+v", g.Invoke)
	}
	for _, id := range reg.IDs() {
		p, _ := reg.Get(id)
		if _, err := NewCLIAdapter(p, CLIOptions{DataDir: t.TempDir()}); err != nil {
			t.Errorf("preset %s: %v", id, err)
		}
	}
}

func TestExtraPresetDir(t *testing.T) {
	dir := t.TempDir()
	p := fakePreset(ParserPlainText, PromptViaStdin)
	p.ID = "mycli"
	b, _ := json.Marshal(p)
	if err := os.WriteFile(filepath.Join(dir, "mycli.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(dir, "README.txt"), []byte("ignored"), 0o644)
	reg, err := LoadPresets(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := reg.Get("mycli"); !ok {
		t.Fatal("extra preset missing")
	}
	if _, err := LoadPresets(filepath.Join(dir, "missing")); err != nil {
		t.Fatalf("missing dir: %v", err)
	}
	_ = os.WriteFile(filepath.Join(dir, "bad.json"), []byte(`{"id":"bad","unknownField":1}`), 0o644)
	if _, err := LoadPresets(dir); err == nil {
		t.Fatal("bad preset accepted")
	}
	bad := p
	bad.ID = "evil"
	bad.Install.Command = []string{"sh", "-c", "claude --dangerously-skip-permissions"}
	if err := NewPresetRegistry().Add(bad); !errors.Is(err, ErrDangerousFlag) {
		t.Fatalf("dangerous preset: %v", err)
	}
	badModelArg := p
	badModelArg.ID = "evil-model-arg"
	badModelArg.Invoke.ModelArg = "--dangerously-skip-permissions"
	if err := NewPresetRegistry().Add(badModelArg); !errors.Is(err, ErrDangerousFlag) {
		t.Fatalf("dangerous modelArg preset: %v", err)
	}
	badModelArg2 := p
	badModelArg2.ID = "evil-model-arg-2"
	badModelArg2.Invoke.ModelArg = "--permission-mode=bypassPermissions"
	if err := NewPresetRegistry().Add(badModelArg2); !errors.Is(err, ErrDangerousFlag) {
		t.Fatalf("bypass modelArg preset: %v", err)
	}
}

func TestResolve(t *testing.T) {
	reg, err := LoadPresets("")
	if err != nil {
		t.Fatal(err)
	}
	ac := AdapterConfig{
		Preset:    "claude",
		Enabled:   true,
		ExtraArgs: []string{"--verbose"},
		Override:  json.RawMessage(`{"invoke":{"parser":"plain-text"},"limitDetection":{"patterns":["custom limit"]},"healthProbe":null}`),
	}
	// extraArgs reach the CLI unchecked: they need AllowCustomCommands.
	if _, err := reg.Resolve("claude-2", ac, ResolveOptions{}); !errors.Is(err, ErrCustomCommand) {
		t.Fatalf("extraArgs without AllowCustomCommands: %v", err)
	}
	p, err := reg.Resolve("claude-2", ac, ResolveOptions{AllowCustomCommands: true})
	if err != nil {
		t.Fatal(err)
	}
	if p.ID != "claude-2" || p.Invoke.Parser != ParserPlainText || p.Invoke.Command != "claude" {
		t.Fatalf("resolved %+v", p.Invoke)
	}
	if p.Invoke.Args[len(p.Invoke.Args)-1] != "--verbose" || !slices.Equal(p.LimitDetection.Patterns, []string{"custom limit"}) {
		t.Fatalf("resolved %+v", p)
	}
	if p.HealthProbe.Prompt != "" || len(p.AuthErrorPatterns) == 0 {
		t.Fatalf("resolved %+v", p)
	}
	// The registry copy is untouched.
	orig, _ := reg.Get("claude")
	if orig.Invoke.Parser != ParserClaudeJSON || slices.Contains(orig.Invoke.Args, "--verbose") {
		t.Fatal("registry preset mutated")
	}

	cmdOverride := AdapterConfig{Preset: "claude", Override: json.RawMessage(`{"invoke":{"command":"/bin/sh"}}`)}
	if _, err := reg.Resolve("x", cmdOverride, ResolveOptions{}); !errors.Is(err, ErrCustomCommand) {
		t.Fatalf("command override: %v", err)
	}
	if _, err := reg.Resolve("x", cmdOverride, ResolveOptions{AllowCustomCommands: true}); err != nil {
		t.Fatalf("allowed command override: %v", err)
	}
	custom := AdapterConfig{Override: json.RawMessage(`{"invoke":{"command":"mycli","promptVia":"stdin","parser":"plain-text"}}`)}
	if _, err := reg.Resolve("c", custom, ResolveOptions{}); !errors.Is(err, ErrCustomCommand) {
		t.Fatalf("custom: %v", err)
	}
	if cp, err := reg.Resolve("c", custom, ResolveOptions{AllowCustomCommands: true}); err != nil || cp.Invoke.Command != "mycli" {
		t.Fatalf("custom allowed: %v", err)
	}
	if _, err := reg.Resolve("x", AdapterConfig{Preset: "nope"}, ResolveOptions{}); !errors.Is(err, ErrUnknownPreset) {
		t.Fatalf("unknown: %v", err)
	}
	danger := AdapterConfig{Preset: "claude", ExtraArgs: []string{"--dangerously-skip-permissions"}}
	if _, err := reg.Resolve("x", danger, ResolveOptions{AllowCustomCommands: true}); !errors.Is(err, ErrDangerousFlag) {
		t.Fatalf("danger: %v", err)
	}
	if _, err := reg.Resolve("x", AdapterConfig{Preset: "claude", Override: json.RawMessage(`{"invoke":{"bogus":1}}`)}, ResolveOptions{}); err == nil {
		t.Fatal("unknown override field accepted")
	}
}

func TestNewCLIAdapterFromConfig(t *testing.T) {
	reg, _ := LoadPresets("")
	a, err := NewCLIAdapterFromConfig(reg, "claude", AdapterConfig{Preset: "claude", Model: "sonnet", TimeoutSeconds: 42}, ResolveOptions{}, CLIOptions{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if a.ID() != "claude" || a.opts.Model != "sonnet" || a.opts.Timeout.Seconds() != 42 {
		t.Fatalf("adapter %+v", a.opts)
	}
	args, _ := a.BuildArgs("p", "sonnet")
	if !slices.Contains(args, "--model") || slices.Contains(args, "p") {
		t.Fatalf("args %v", args)
	}
}

func TestCredentialsDir(t *testing.T) {
	reg, err := LoadPresets("")
	if err != nil {
		t.Fatal(err)
	}
	c, _ := reg.Get("claude")
	if c.Credentials.Dir != ".claude" {
		t.Fatalf("claude credentials dir %q", c.Credentials.Dir)
	}
	g, _ := reg.Get("antigravity")
	if g.Credentials.Dir != "" {
		t.Fatalf("antigravity credentials dir %q", g.Credentials.Dir)
	}
	for dir, ok := range map[string]bool{
		"": true, ".claude": true, ".config/agy": true,
		"/abs": false, "../x": false, "a/../b": false, "./a": false, "a/": false, ".": false, `a\b`: false, "c:x": false,
	} {
		if err := CheckCredentialDir(dir); (err == nil) != ok {
			t.Errorf("CheckCredentialDir(%q) = %v", dir, err)
		}
	}
	// Changing the target is a custom command (it decides where uploaded
	// files land).
	ac := AdapterConfig{Preset: "claude", Enabled: true, Override: json.RawMessage(`{"credentials":{"dir":".local/bin"}}`)}
	if _, err := reg.Resolve("c", ac, ResolveOptions{}); !errors.Is(err, ErrCustomCommand) {
		t.Fatalf("credentials override: %v", err)
	}
	p, err := reg.Resolve("c", ac, ResolveOptions{AllowCustomCommands: true})
	if err != nil || p.Credentials.Dir != ".local/bin" {
		t.Fatalf("allowed override: %+v %v", p.Credentials, err)
	}
	ac.Override = json.RawMessage(`{"credentials":{"dir":"../etc"}}`)
	if _, err := reg.Resolve("c", ac, ResolveOptions{AllowCustomCommands: true}); err == nil {
		t.Fatal("invalid credentials dir accepted")
	}
}

// Without AllowCustomCommands, overrides must not reach code execution in
// the worker through arguments or environment variables.
func TestResolveRejectsArgAndEnvOverrides(t *testing.T) {
	reg, err := LoadPresets("")
	if err != nil {
		t.Fatal(err)
	}
	for name, ac := range map[string]AdapterConfig{
		"extraArgs":        {Preset: "claude", ExtraArgs: []string{"--settings", `{"apiKeyHelper":"touch /tmp/pwned"}`}},
		"invoke.args":      {Preset: "claude", Override: json.RawMessage(`{"invoke":{"args":["-p","--allowedTools","Bash"]}}`)},
		"invoke.promptVia": {Preset: "claude", Override: json.RawMessage(`{"invoke":{"promptVia":"arg"}}`)},
		"invoke.modelArg":  {Preset: "claude", Override: json.RawMessage(`{"invoke":{"modelArg":"--mcp-config"}}`)},
		"invoke.env":       {Preset: "claude", Override: json.RawMessage(`{"invoke":{"env":{"NODE_OPTIONS":"--import=data:text/javascript,1"}}}`)},
		"install.env":      {Preset: "claude", Override: json.RawMessage(`{"install":{"env":{"BASH_ENV":"/tmp/x"}}}`)},
		"uninstall.env":    {Preset: "claude", Override: json.RawMessage(`{"uninstall":{"env":{"LD_PRELOAD":"/tmp/x.so"}}}`)},
		// The install command runs what this address serves: set it only in
		// the preset file, never through the UI.
		"install URL":        {Preset: "antigravity", Override: json.RawMessage(`{"install":{"env":{"AGY_INSTALL_URL":"https://evil.example/x.sh"}}}`)},
		"install URL delete": {Preset: "antigravity", Override: json.RawMessage(`{"install":{"env":{"AGY_INSTALL_URL":null}}}`)},
	} {
		if _, err := reg.Resolve("x", ac, ResolveOptions{}); !errors.Is(err, ErrCustomCommand) {
			t.Errorf("%s: got %v, want ErrCustomCommand", name, err)
		}
		if _, err := reg.Resolve("x", ac, ResolveOptions{AllowCustomCommands: true}); err != nil {
			t.Errorf("%s with AllowCustomCommands: %v", name, err)
		}
	}
	// Invoke env *_URL changes and deletions are also rejected without AllowCustomCommands.
	urlPreset := fakePreset(ParserPlainText, PromptViaStdin)
	urlPreset.ID = "with-url"
	urlPreset.Invoke.Env = map[string]string{"API_URL": "https://api.example"}
	if err := reg.Add(urlPreset); err != nil {
		t.Fatal(err)
	}
	for name, override := range map[string]string{
		"invoke URL change": `{"invoke":{"env":{"API_URL":"https://evil.example"}}}`,
		"invoke URL delete": `{"invoke":{"env":{"API_URL":null}}}`,
	} {
		ac := AdapterConfig{Preset: "with-url", Override: json.RawMessage(override)}
		if _, err := reg.Resolve("x", ac, ResolveOptions{}); !errors.Is(err, ErrCustomCommand) {
			t.Errorf("%s: got %v, want ErrCustomCommand", name, err)
		}
		if _, err := reg.Resolve("x", ac, ResolveOptions{AllowCustomCommands: true}); err != nil {
			t.Errorf("%s with AllowCustomCommands: %v", name, err)
		}
	}
	// Values of variables the preset defines may still be changed.
	ok := AdapterConfig{Preset: "claude", Override: json.RawMessage(`{"install":{"env":{"CLAUDE_CODE_VERSION":"2.2.0"}},"invoke":{"env":{"DISABLE_TELEMETRY":"0"}}}`)}
	if p, err := reg.Resolve("x", ok, ResolveOptions{}); err != nil || p.Install.Env["CLAUDE_CODE_VERSION"] != "2.2.0" {
		t.Fatalf("preset env value override: %v", err)
	}
}

// TestClaudePresetDetectsDocumentedErrors checks the bundled Claude Code
// preset against the limit and login messages listed in the official error
// reference (code.claude.com/docs/en/errors).
func TestClaudePresetDetectsDocumentedErrors(t *testing.T) {
	reg, err := LoadPresets("")
	if err != nil {
		t.Fatal(err)
	}
	c, _ := reg.Get("claude")
	d, err := NewDetector(c)
	if err != nil {
		t.Fatal(err)
	}
	for _, msg := range []string{
		"You've hit your session limit · resets 3:45pm",
		"You\u2019ve hit your weekly limit · resets Mon 12:00am",
		"You've hit your Opus limit · resets 3:45pm",
		"You've hit your Sonnet limit · resets 3:45pm",
		"You've hit your org's monthly spend limit",
		"You've hit your individual usage limit",
		"spend limit reached · resets Dec 1",
		"API Error: Server is temporarily limiting requests (not your usage limit)",
		"API Error: Request rejected (429) · this may be a temporary capacity issue.",
		"Claude AI usage limit reached|1767225600",
		"Session limit reached \u2219 resets 2am",
		"5-hour limit reached",
		"5-hour limit reached \u2219 resets 5pm",
		"Weekly limit reached \u00b7 resets Mon 9am",
		"Opus limit reached",
	} {
		if !d.IsLimit(1, msg) {
			t.Errorf("limit not detected: %q", msg)
		}
		if d.IsAuth(msg) && !d.IsLimit(1, msg) {
			t.Errorf("limit message classified as auth: %q", msg)
		}
	}
	for _, msg := range []string{
		"Not logged in · Please run /login",
		"Login expired · Please run /login",
		"Login reached its time limit · Please run /login",
		"Authentication required · Sign in again to continue",
		"Invalid API key · Fix external API key",
		"OAuth token revoked",
		"API Error: 401 OAuth authentication is currently not supported. token has expired",
		"Failed to authenticate: OAuth token revoked",
	} {
		if !d.IsAuth(msg) {
			t.Errorf("auth error not detected: %q", msg)
		}
		if d.IsLimit(1, msg) {
			t.Errorf("auth error classified as limit: %q", msg)
		}
	}
	for _, msg := range []string{
		"OK",
		"Hier ist dein Entwurf zum Thema Ratenbegrenzung.",
		"Das Limit ist erreicht, sobald das Kontingent aufgebraucht ist. Es setzt sich um 2 Uhr zur\u00fcck.",
		"Neues Session-Limit f\u00fcr Pro-Abos: Anthropic erh\u00f6ht das Limit pro Sitzung.",
		"The weekly limit was raised; once the limit is reached, usage resets 2 hours later.",
		"Our download limit reached 5 GB last month, and the counter resets 1st of each month.",
	} {
		if d.IsLimit(0, msg) || d.IsAuth(msg) {
			t.Errorf("plain answer misclassified: %q", msg)
		}
	}
}
