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
	for _, want := range []string{"-p", "--output-format json", "--max-turns 1", "--disallowedTools"} {
		if !strings.Contains(args, want) {
			t.Errorf("claude args miss %q", want)
		}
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
		"extraArgs":       {Preset: "claude", ExtraArgs: []string{"--settings", `{"apiKeyHelper":"touch /tmp/pwned"}`}},
		"invoke.args":     {Preset: "claude", Override: json.RawMessage(`{"invoke":{"args":["-p","--allowedTools","Bash"]}}`)},
		"invoke.modelArg": {Preset: "claude", Override: json.RawMessage(`{"invoke":{"modelArg":"--mcp-config"}}`)},
		"invoke.env":      {Preset: "claude", Override: json.RawMessage(`{"invoke":{"env":{"NODE_OPTIONS":"--import=data:text/javascript,1"}}}`)},
		"install.env":     {Preset: "claude", Override: json.RawMessage(`{"install":{"env":{"BASH_ENV":"/tmp/x"}}}`)},
		"uninstall.env":   {Preset: "claude", Override: json.RawMessage(`{"uninstall":{"env":{"LD_PRELOAD":"/tmp/x.so"}}}`)},
	} {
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
