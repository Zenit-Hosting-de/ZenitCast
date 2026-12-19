package llm

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// fakeBin is the path of the fakecli binary built in TestMain.
var fakeBin string

func TestMain(m *testing.M) {
	if runtime.GOOS == "windows" {
		// tools/fakecli uses Unix syscall.Getpgid; tests that need it skip on Windows.
		os.Exit(m.Run())
	}
	dir, err := os.MkdirTemp("", "zc-fakecli-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fakeBin = filepath.Join(dir, "fakecli")
	cmd := exec.Command("go", "build", "-o", fakeBin, "github.com/Zenit-Hosting-de/ZenitCast/tools/fakecli")
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	if err := cmd.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "build fakecli:", err)
		os.RemoveAll(dir)
		os.Exit(1)
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// fakePreset returns a valid preset that invokes fakecli.
func fakePreset(parser, promptVia string, args ...string) Preset {
	return Preset{
		ID:          "fake",
		DisplayName: "Fake CLI",
		Install:     InstallSpec{VersionCommand: []string{"fakecli", "--version"}},
		Invoke: InvokeSpec{
			Command:   "fakecli",
			Args:      args,
			PromptVia: promptVia,
			ModelArg:  "--model",
			Parser:    parser,
		},
		LimitDetection: LimitDetection{
			Patterns:            []string{"usage limit reached", "rate limit", `\b429\b`},
			ResetTimePattern:    `\|(\d{10,13})`,
			DefaultPauseMinutes: 30,
		},
		AuthErrorPatterns: []string{"not logged in", "invalid api key", "please run /login"},
		HealthProbe:       HealthProbe{Prompt: "Antworte nur mit OK."},
	}
}

type fakeEnv struct {
	dataDir string
	sandbox string
}

// newFakeAdapter installs fakecli into <dataDir>/tools/bin (so PATH lookup
// is exercised) and returns an adapter with env injected into every call.
func newFakeAdapter(t *testing.T, p Preset, env map[string]string) (*CLIAdapter, fakeEnv) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fakecli requires Unix process groups")
	}
	fe := fakeEnv{dataDir: t.TempDir(), sandbox: t.TempDir()}
	bin := ToolsBinDir(fe.dataDir)
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(fakeBin, filepath.Join(bin, "fakecli")); err != nil {
		t.Fatal(err)
	}
	a, err := NewCLIAdapter(p, CLIOptions{
		DataDir:     fe.dataDir,
		SandboxRoot: fe.sandbox,
		Timeout:     20 * time.Second,
		KillGrace:   300 * time.Millisecond,
		Env:         env,
	})
	if err != nil {
		t.Fatal(err)
	}
	return a, fe
}

func assertSandboxEmpty(t *testing.T, fe fakeEnv) {
	t.Helper()
	entries, err := os.ReadDir(fe.sandbox)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("sandbox root not cleaned up: %d entries", len(entries))
	}
}
