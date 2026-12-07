// Package jobstest provides test helpers for the job queue, the router and
// the worker: a Redis client with a unique key prefix per test and the
// fakecli test binary.
package jobstest

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/llm"
)

// EnvRedisURL names the environment variable with the test Redis URL.
const EnvRedisURL = "ZENITCAST_TEST_REDIS_URL"

// Redis returns a client for the test Redis and a unique key prefix. The
// test is skipped when EnvRedisURL is unset. All keys below the prefix are
// deleted and the client is closed on cleanup.
func Redis(t testing.TB) (redis.UniversalClient, string) {
	t.Helper()
	u := os.Getenv(EnvRedisURL)
	if u == "" {
		t.Skip(EnvRedisURL + " not set; skipping Redis integration test")
	}
	opt, err := redis.ParseURL(u)
	if err != nil {
		t.Fatalf("parse %s: %v", EnvRedisURL, err)
	}
	rdb := redis.NewClient(opt)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := rdb.Ping(ctx).Err(); err != nil {
		t.Fatalf("redis ping: %v", err)
	}
	prefix := "zctest:" + strings.ReplaceAll(uuid.NewString()[:13], "-", "") + ":"
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		iter := rdb.Scan(ctx, 0, prefix+"*", 500).Iterator()
		var keys []string
		for k := range iter.Vals(ctx) {
			keys = append(keys, k)
		}
		if len(keys) > 0 {
			rdb.Del(ctx, keys...)
		}
		rdb.Close()
	})
	return rdb, prefix
}

var (
	fakeOnce sync.Once
	fakePath string
	fakeErr  error
)

// FakeCLI builds tools/fakecli once per test binary and returns its path.
func FakeCLI(t testing.TB) string {
	t.Helper()
	fakeOnce.Do(func() {
		dir, err := os.MkdirTemp("", "zc-fakecli-")
		if err != nil {
			fakeErr = err
			return
		}
		fakePath = filepath.Join(dir, "fakecli")
		cmd := exec.Command("go", "build", "-o", fakePath, "github.com/Zenit-Hosting-de/ZenitCast/tools/fakecli")
		if out, err := cmd.CombinedOutput(); err != nil {
			fakeErr = fmt.Errorf("build fakecli: %v: %s", err, out)
		}
	})
	if fakeErr != nil {
		t.Fatal(fakeErr)
	}
	return fakePath
}

// InstallFakeCLI links fakecli as <dataDir>/tools/bin/<name> so the CLI
// adapter finds it on its PATH.
func InstallFakeCLI(t testing.TB, dataDir, name string) {
	t.Helper()
	bin := filepath.Join(dataDir, "tools", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(FakeCLI(t), filepath.Join(bin, name)); err != nil {
		t.Fatal(err)
	}
}

// FakePreset returns a preset "fake" around fakecli: invoke reads the prompt
// from stdin (plain-text parser), install links the fakecli binary from
// $FAKECLI_BIN into the tools directory, uninstall removes it, login is a
// small interactive shell script ("Code: " prompt, answers "Danke <code>",
// exit code 3) and the version command is "fakecli --version".
// Behaviour per adapter is set with overrides of invoke.env (FAKECLI_*).
func FakePreset(t testing.TB) llm.Preset {
	return llm.Preset{
		ID: "fake", DisplayName: "Fake CLI",
		Vendor: llm.Vendor{Name: "Test", TermsURL: "https://example.org/terms"},
		Install: llm.InstallSpec{
			Command: []string{"sh", "-c",
				`printf '\033[32minstalliere fakecli\033[0m\r\n'; mkdir -p "$ZENITCAST_TOOLS_BIN" && ln -sf "$FAKECLI_BIN" "$ZENITCAST_TOOLS_BIN/fakecli"`},
			VersionCommand: []string{"fakecli", "--version"},
			Env:            map[string]string{"FAKECLI_BIN": FakeCLI(t)},
		},
		Uninstall: llm.CommandSpec{Command: []string{"sh", "-c", `rm -f "$ZENITCAST_TOOLS_BIN/fakecli"; echo entfernt`}},
		Login: llm.LoginSpec{Mode: "pty", Command: []string{"sh", "-c",
			`printf '\033]8;;https://example.org/login\033\\Code: \033]8;;\033\\'; read code; echo "Danke $code"; exit 3`}},
		Invoke: llm.InvokeSpec{Command: "fakecli", PromptVia: llm.PromptViaStdin, Parser: llm.ParserPlainText,
			Env: fakeEnvDefaults()},
		LimitDetection: llm.LimitDetection{
			Patterns: []string{"usage limit reached"}, ResetTimePattern: `\|(\d{10,13})`, DefaultPauseMinutes: 30,
		},
		AuthErrorPatterns: []string{"invalid api key", "please run /login"},
		HealthProbe:       llm.HealthProbe{Prompt: "Antworte nur mit OK.", IntervalMinutes: 60},
	}
}

// fakeEnvDefaults declares every FAKECLI_* variable (empty means the
// fakecli default), so adapter overrides may set them without
// AllowCustomCommands.
func fakeEnvDefaults() map[string]string {
	env := map[string]string{}
	for _, k := range []string{"MODE", "OUTPUT", "PROMPT_FILE", "STATE", "SLEEP", "IGNORE_TERM",
		"PID_FILE", "RESET", "LIMIT_IN", "SIZE", "EXIT"} {
		env["FAKECLI_"+k] = ""
	}
	return env
}

// FakeAdapterConfig returns an adapter config for preset "fake" with the
// given FAKECLI_* environment.
func FakeAdapterConfig(env map[string]string) llm.AdapterConfig {
	patch, _ := json.Marshal(map[string]any{"invoke": map[string]any{"env": env}})
	return llm.AdapterConfig{Preset: "fake", Enabled: true, TimeoutSeconds: 20, Override: patch}
}
