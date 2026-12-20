//go:build windows

package llm

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func waitGone(t *testing.T, _ int) {
	t.Helper()
	t.Skip("Unix process group wait check not supported on Windows")
}

func TestLookPathWindowsExtensions(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"tool1.exe", "tool2.cmd", "tool3.bat", "plain.txt"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, query := range []string{"tool1", "tool1.exe", "tool2", "tool3"} {
		if got, err := LookPath(query, dir); err != nil || got == "" {
			t.Errorf("LookPath(%q) = %q, %v; want match", query, got, err)
		}
	}
	if got, err := LookPath(filepath.Join(dir, "tool1"), ""); err != nil || filepath.Ext(got) != ".exe" {
		t.Errorf("LookPath direct without ext = %q, %v", got, err)
	}
	if got, err := LookPath(filepath.Join(dir, "plain.txt"), ""); err == nil {
		t.Errorf("LookPath accepted non-executable .txt file: %q", got)
	}
}

func TestBuildEnvCaseInsensitiveWindows(t *testing.T) {
	env := BuildEnv(`C:\data`, map[string]string{"path": `C:\evil`, "Home": `C:\evil`, "Foo": "1"}, map[string]string{"FOO": "2"})
	fooCount := 0
	for _, kv := range env {
		if strings.HasPrefix(strings.ToUpper(kv), "FOO=") {
			fooCount++
		}
	}
	if fooCount != 1 {
		t.Fatalf("expected deduplicated FOO entry, got %v", env)
	}
	if got := envValue(env, "foo"); got != "2" {
		t.Fatalf("envValue(foo) = %q, want 2 (env=%v)", got, env)
	}
	if got := envValue(env, "path"); got != SearchPath(`C:\data`) {
		t.Fatalf("PATH overridden: %q", got)
	}
	if got := envValue(env, "home"); got != CLIHomeDir(`C:\data`) {
		t.Fatalf("HOME overridden: %q", got)
	}
}
