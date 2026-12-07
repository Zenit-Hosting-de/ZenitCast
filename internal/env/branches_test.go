package env

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
)

func TestSlogLevelAndLogger(t *testing.T) {
	cases := []struct {
		level, format string
		want          slog.Level
	}{
		{"debug", "json", slog.LevelDebug},
		{"info", "json", slog.LevelInfo},
		{"warn", "text", slog.LevelWarn},
		{"warning", "text", slog.LevelWarn},
		{"error", "json", slog.LevelError},
		{"", "json", slog.LevelInfo}, // unset falls back to info
	}
	for _, tc := range cases {
		c := &Config{LogLevel: tc.level, LogFormat: tc.format}
		if got := c.SlogLevel(); got != tc.want {
			t.Errorf("SlogLevel(%q) = %v, want %v", tc.level, got, tc.want)
		}
		var buf bytes.Buffer
		log := c.NewLogger(&buf)
		log.Debug("dbg")
		log.Error("boom", "k", "v")
		out := buf.String()
		if strings.Contains(out, "dbg") != (tc.want == slog.LevelDebug) {
			t.Errorf("level %q: debug output = %q", tc.level, out)
		}
		if tc.format == "json" {
			var m map[string]any
			lines := strings.Split(strings.TrimSpace(out), "\n")
			if err := json.Unmarshal([]byte(lines[len(lines)-1]), &m); err != nil || m["msg"] != "boom" {
				t.Errorf("format json: %q (%v)", out, err)
			}
		} else if !strings.Contains(out, "msg=boom k=v") {
			t.Errorf("format text: %q", out)
		}
	}
}

func TestParseDefaultsToProcessEnvironment(t *testing.T) {
	t.Setenv(VarRole, "WORKER")
	t.Setenv(VarRedisURL, "redis://localhost:6379")
	t.Setenv(VarLogLevel, "DEBUG")
	c, err := Parse(Source{})
	if err != nil {
		t.Fatal(err)
	}
	if c.Role != RoleWorker || c.RedisURL != "redis://localhost:6379" || c.LogLevel != "debug" {
		t.Fatalf("unexpected config %+v", c)
	}
	c2, err := Load()
	if err != nil || c2.Role != RoleWorker {
		t.Fatalf("Load: %+v %v", c2, err)
	}
	t.Setenv(VarRedisURL, "")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), VarRedisURL) {
		t.Fatalf("Load without redis: %v", err)
	}
}

// TestErrorsDoNotLeakSecrets: invalid secret values must be named but never
// quoted, since the error ends up in the startup log.
func TestErrorsDoNotLeakSecrets(t *testing.T) {
	shortKey := base64.StdEncoding.EncodeToString([]byte("geheim-kurz-123"))
	cases := []struct {
		name, value, secret string
	}{
		{VarEncryptionKey, shortKey, shortKey},
		{VarEncryptionKey, "not base64 !!secretpart", "secretpart"},
		{VarEncryptionKeyOld, shortKey, shortKey},
		{VarEncryptionKeyOld, "%%%oldsecret%%%", "oldsecret"},
		{VarRedisURL, "http://:redispw@redis:6379", "redispw"},
		{VarDatabaseURL, "mysql://u:dbsecret@db/zc", "dbsecret"},
		{VarGitHubToken, "ghp_tok en", "ghp_tok"},
	}
	for _, tc := range cases {
		m := appEnv()
		m[tc.name] = tc.value
		_, err := LoadFrom(MapSource(m))
		if err == nil || !strings.Contains(err.Error(), tc.name) {
			t.Errorf("%s=%q: expected error naming the variable, got %v", tc.name, tc.value, err)
			continue
		}
		if strings.Contains(err.Error(), tc.secret) {
			t.Errorf("%s: error leaks the value: %v", tc.name, err)
		}
	}
}

func TestFileVariantReadError(t *testing.T) {
	m := appEnv()
	delete(m, VarDatabaseURL)
	m[VarDatabaseURL+FileSuffix] = "/run/secrets/db"
	src := MapSource(m)
	src.ReadFile = func(string) ([]byte, error) { return nil, errors.New("permission denied") }
	_, err := LoadFrom(src)
	if err == nil || !strings.Contains(err.Error(), VarDatabaseURL+FileSuffix) || !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("expected read error naming the _FILE variable, got %v", err)
	}
	// An empty _FILE variable is ignored in favour of the plain variable.
	m = appEnv()
	m[VarDatabaseURL+FileSuffix] = ""
	src = MapSource(m)
	src.ReadFile = func(string) ([]byte, error) { t.Fatal("file read for empty _FILE"); return nil, nil }
	if _, err := LoadFrom(src); err != nil {
		t.Fatal(err)
	}
	// File contents keep inner whitespace but lose trailing line breaks.
	m = appEnv()
	delete(m, VarSetupKey)
	m[VarSetupKey+FileSuffix] = "/run/secrets/setup"
	src = MapSource(m)
	src.ReadFile = func(string) ([]byte, error) { return []byte("abc def\r\n\n"), nil }
	c, err := LoadFrom(src)
	if err != nil || c.SetupKey != "abc def" {
		t.Fatalf("setup key from file: %q %v", c.SetupKey, err)
	}
}

func TestValidateForRoles(t *testing.T) {
	full, err := LoadFrom(MapSource(appEnv()))
	if err != nil {
		t.Fatal(err)
	}
	worker := &Config{RedisURL: "redis://r"}
	cases := []struct {
		name    string
		c       *Config
		role    Role
		missing []string
	}{
		{"app complete", full, RoleApp, nil},
		{"worker needs only redis", worker, RoleWorker, nil},
		{"app needs db, key, url", worker, RoleApp, []string{VarDatabaseURL, VarEncryptionKey, VarPublicURL}},
		{"all is app plus worker", worker, RoleAll, []string{VarDatabaseURL, VarEncryptionKey, VarPublicURL}},
		{"empty worker", &Config{}, RoleWorker, []string{VarRedisURL}},
		{"invalid role", full, Role("cron"), []string{"invalid"}},
	}
	for _, tc := range cases {
		err := tc.c.ValidateFor(tc.role)
		if len(tc.missing) == 0 {
			if err != nil {
				t.Errorf("%s: %v", tc.name, err)
			}
			continue
		}
		if err == nil {
			t.Errorf("%s: expected error", tc.name)
			continue
		}
		for _, v := range tc.missing {
			if !strings.Contains(err.Error(), v) {
				t.Errorf("%s: %v does not mention %s", tc.name, err, v)
			}
		}
	}
}

func TestSecureCookiesAndStringRedaction(t *testing.T) {
	m := appEnv()
	m[VarSetupKey] = "setup-secret"
	m[VarGitHubToken] = "ghp_secret"
	c, err := LoadFrom(MapSource(m))
	if err != nil {
		t.Fatal(err)
	}
	if !c.SecureCookies() {
		t.Fatal("https public URL must enable secure cookies")
	}
	s := c.String()
	for _, secret := range []string{"setup-secret", "ghp_secret", ":pw@", "u:p@", m[VarEncryptionKey]} {
		if strings.Contains(s, secret) {
			t.Errorf("String() leaks %q: %s", secret, s)
		}
	}
	if (&Config{PublicURL: "http://cast.example.org"}).SecureCookies() {
		t.Fatal("http public URL must not enable secure cookies")
	}
}
