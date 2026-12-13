package env

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func key(b byte) string {
	k := make([]byte, KeySize)
	for i := range k {
		k[i] = b
	}
	return base64.StdEncoding.EncodeToString(k)
}

func appEnv() map[string]string {
	return map[string]string{
		VarRedisURL:      "redis://:pw@redis:6379/0",
		VarDatabaseURL:   "postgres://u:p@db/zc",
		VarEncryptionKey: key(1),
		VarPublicURL:     "https://cast.example.org/",
	}
}

func TestDefaults(t *testing.T) {
	c, err := LoadFrom(MapSource(appEnv()))
	if err != nil {
		t.Fatal(err)
	}
	if c.Role != RoleAll || c.RedisPrefix != DefaultRedisPrefix || c.ListenAddr != DefaultListenAddr ||
		c.DataDir != DefaultDataDir || c.LogLevel != "info" || c.LogFormat != "json" || c.AllowCustomCommands || c.SourcesBlockPrivate {
		t.Fatalf("unexpected defaults: %+v", c)
	}
	if c.PublicURL != "https://cast.example.org" {
		t.Fatalf("public URL not trimmed: %q", c.PublicURL)
	}
	if !c.SecureCookies() || len(c.EncryptionKey) != KeySize {
		t.Fatal("expected secure cookies and a decoded key")
	}
	if strings.Contains(c.String(), "pw@") {
		t.Fatal("String leaks secrets")
	}
}

func TestRoleRequirements(t *testing.T) {
	_, err := LoadFrom(MapSource(map[string]string{VarRole: "app"}))
	if err == nil {
		t.Fatal("expected error")
	}
	for _, name := range []string{VarRedisURL, VarDatabaseURL, VarEncryptionKey, VarPublicURL} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("error does not mention %s: %v", name, err)
		}
	}
	c, err := LoadFrom(MapSource(map[string]string{VarRole: "worker", VarRedisURL: "redis://r:6379", VarAllowCustomCommands: "true"}))
	if err != nil {
		t.Fatal(err)
	}
	if !c.Role.RunsWorker() || c.Role.RunsApp() || !c.AllowCustomCommands {
		t.Fatalf("unexpected worker config: %+v", c)
	}
	if _, err := LoadFrom(MapSource(map[string]string{VarRole: "worker"})); err == nil {
		t.Fatal("worker without redis must fail")
	}
}

func TestSourcesBlockPrivate(t *testing.T) {
	m := appEnv()
	m[VarSourcesBlockPrivate] = "true"
	c, err := LoadFrom(MapSource(m))
	if err != nil {
		t.Fatal(err)
	}
	if !c.SourcesBlockPrivate || !strings.Contains(c.String(), "sourcesBlockPrivate=true") {
		t.Fatalf("unexpected config: %s", c)
	}
}

func TestFileVariants(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "key")
	if err := os.WriteFile(p, []byte(key(2)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := appEnv()
	delete(m, VarEncryptionKey)
	m[VarEncryptionKey+FileSuffix] = p
	m[VarEncryptionKeyOld] = key(3)
	c, err := LoadFrom(MapSource(m))
	if err != nil {
		t.Fatal(err)
	}
	if c.EncryptionKey[0] != 2 || c.EncryptionKeyOld[0] != 3 {
		t.Fatal("keys not loaded")
	}

	m[VarEncryptionKey] = key(4)
	if _, err := LoadFrom(MapSource(m)); err == nil || !strings.Contains(err.Error(), "both set") {
		t.Fatalf("expected both-set error, got %v", err)
	}
	delete(m, VarEncryptionKey)
	m[VarEncryptionKey+FileSuffix] = filepath.Join(dir, "missing")
	if _, err := LoadFrom(MapSource(m)); err == nil {
		t.Fatal("expected missing file error")
	}
}

func TestInvalidValues(t *testing.T) {
	cases := map[string]string{
		VarRole:                "scheduler",
		VarEncryptionKey:       base64.StdEncoding.EncodeToString([]byte("short")),
		VarAllowCustomCommands: "maybe",
		VarSourcesBlockPrivate: "sometimes",
		VarLogLevel:            "loud",
		VarLogFormat:           "xml",
		VarPublicURL:           "cast.example.org",
		VarRedisURL:            "http://redis",
		VarDatabaseURL:         "mysql://db",
	}
	for name, v := range cases {
		m := appEnv()
		m[name] = v
		if _, err := LoadFrom(MapSource(m)); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s=%q: expected error naming the variable, got %v", name, v, err)
		}
	}
	m := appEnv()
	m[VarEncryptionKeyOld] = m[VarEncryptionKey]
	if _, err := LoadFrom(MapSource(m)); err == nil {
		t.Error("identical old key must be rejected")
	}
}

func TestDatabaseURLUnescapedPassword(t *testing.T) {
	const pw = "q8Zt/xY+3kLm9Pa2Vb7Nc0Rd4Ef6Gh1Ij5Kl8Mn0Op="
	m := appEnv()
	m[VarDatabaseURL] = "postgres://zenitcast:" + pw + "@postgres:5432/zenitcast?sslmode=disable"
	_, err := LoadFrom(MapSource(m))
	if err == nil || !strings.Contains(err.Error(), "percent-encoded") {
		t.Fatalf("expected a percent-encoding hint, got %v", err)
	}
	if strings.Contains(err.Error(), "q8Zt") {
		t.Fatalf("error leaks the password: %v", err)
	}
}

func TestParseKeyEncodings(t *testing.T) {
	raw := make([]byte, KeySize)
	raw[0] = 0xfb
	raw[1] = 0xff
	for _, s := range []string{
		base64.StdEncoding.EncodeToString(raw), base64.RawStdEncoding.EncodeToString(raw),
		base64.URLEncoding.EncodeToString(raw), base64.RawURLEncoding.EncodeToString(raw),
	} {
		if _, err := ParseKey(s); err != nil {
			t.Errorf("%q: %v", s, err)
		}
	}
	if _, err := ParseKey("!!!"); err == nil {
		t.Error("expected error")
	}
}

func TestEmptyRedisPrefixAllowed(t *testing.T) {
	m := appEnv()
	m[VarRedisPrefix] = ""
	c, err := LoadFrom(MapSource(m))
	if err != nil {
		t.Fatal(err)
	}
	if c.RedisPrefix != "" {
		t.Fatalf("prefix = %q", c.RedisPrefix)
	}
}

func TestGitHubToken(t *testing.T) {
	m := appEnv()
	c, err := LoadFrom(MapSource(m))
	if err != nil || c.GitHubToken != "" {
		t.Fatalf("unset token: %q %v", c.GitHubToken, err)
	}
	p := filepath.Join(t.TempDir(), "gh")
	if err := os.WriteFile(p, []byte("ghp_secretvalue\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	m[VarGitHubToken+FileSuffix] = p
	c, err = LoadFrom(MapSource(m))
	if err != nil || c.GitHubToken != "ghp_secretvalue" {
		t.Fatalf("file token: %q %v", c.GitHubToken, err)
	}
	if s := c.String(); strings.Contains(s, "ghp_secretvalue") || !strings.Contains(s, "githubToken=<set>") {
		t.Fatalf("String = %s", s)
	}
	delete(m, VarGitHubToken+FileSuffix)
	m[VarGitHubToken] = "two words"
	if _, err := LoadFrom(MapSource(m)); err == nil || !strings.Contains(err.Error(), VarGitHubToken) {
		t.Fatalf("expected whitespace error, got %v", err)
	}
}

func TestTrustedProxies(t *testing.T) {
	m := appEnv()
	c, err := LoadFrom(MapSource(m))
	if err != nil || len(c.TrustedProxies) != 0 {
		t.Fatalf("default must trust no proxy: %v %v", c.TrustedProxies, err)
	}
	m[VarTrustedProxies] = " 10.0.0.0/8, 192.168.1.1 ,,fd00::/8"
	c, err = LoadFrom(MapSource(m))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(c.TrustedProxies, "|") != "10.0.0.0/8|192.168.1.1|fd00::/8" {
		t.Fatalf("proxies: %q", c.TrustedProxies)
	}
	for _, bad := range []string{"not-an-ip", "10.0.0.0/33", "10.0.0.1, example.org"} {
		m[VarTrustedProxies] = bad
		if _, err := LoadFrom(MapSource(m)); err == nil || !strings.Contains(err.Error(), VarTrustedProxies) {
			t.Errorf("%q: expected error, got %v", bad, err)
		}
	}
}

func TestMetricsAddr(t *testing.T) {
	m := appEnv()
	c, err := LoadFrom(MapSource(m))
	if err != nil || c.MetricsAddr != "" {
		t.Fatalf("default metrics addr: %q %v", c.MetricsAddr, err)
	}
	m[VarMetricsAddr] = ":9090"
	if c, err = LoadFrom(MapSource(m)); err != nil || c.MetricsAddr != ":9090" {
		t.Fatalf("metrics addr: %+v %v", c, err)
	}
	for _, bad := range []string{"9090", ":8080"} {
		m[VarMetricsAddr] = bad
		if _, err := LoadFrom(MapSource(m)); err == nil || !strings.Contains(err.Error(), VarMetricsAddr) {
			t.Errorf("%q: expected error, got %v", bad, err)
		}
	}
}

func TestMediaInboxAndVoiceoverEnv(t *testing.T) {
	m := appEnv()
	c, err := LoadFrom(MapSource(m))
	if err != nil {
		t.Fatal(err)
	}
	if c.MediaInboxDir != "" || c.MediaInboxMaxBytes != DefaultMediaInboxMaxBytes || c.MediaInboxPollInterval != DefaultMediaInboxPollInterval {
		t.Fatalf("unexpected media inbox defaults: %+v", c)
	}
	if !strings.Contains(c.String(), "elevenLabsKey=<unset>") {
		t.Fatalf("expected unset elevenLabsKey in String(): %s", c.String())
	}

	m[VarMediaInboxDir] = "/tmp/zc-inbox"
	m[VarMediaInboxMaxBytes] = "52428800"
	m[VarMediaInboxPollInterval] = "2s"
	m[VarElevenLabsVoiceID] = "voice-demo-01"
	sampleVal := "probe-" + strings.Repeat("x", 16)
	m[VarElevenLabsAPIKey] = sampleVal
	c, err = LoadFrom(MapSource(m))
	if err != nil {
		t.Fatal(err)
	}
	if c.MediaInboxDir != "/tmp/zc-inbox" || c.MediaInboxMaxBytes != 52428800 || c.MediaInboxPollInterval.String() != "2s" || c.ElevenLabsVoiceID != "voice-demo-01" {
		t.Fatalf("unexpected media inbox config: %+v", c)
	}
	if s := c.String(); strings.Contains(s, sampleVal) || !strings.Contains(s, "elevenLabsKey=<set>") {
		t.Fatalf("String() leaked or missed redaction: %s", s)
	}

	badWhitespace := strings.Join([]string{"bad", "value"}, " ")
	for name, bad := range map[string]string{
		VarMediaInboxMaxBytes:     "100",
		VarMediaInboxPollInterval: "100ms",
		VarElevenLabsAPIKey:       badWhitespace,
	} {
		badEnv := appEnv()
		badEnv[name] = bad
		if _, err := LoadFrom(MapSource(badEnv)); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s=%q: expected error naming variable, got %v", name, bad, err)
		}
	}
}

func TestGeminiAPIKey(t *testing.T) {
	m := appEnv()
	c, err := LoadFrom(MapSource(m))
	if err != nil || c.GeminiAPIKey != "" || !strings.Contains(c.String(), "geminiApiKey=<unset>") {
		t.Fatalf("default gemini key: %q %v (%s)", c.GeminiAPIKey, err, c.String())
	}

	const sampleKey = "gemini-test-fixture-value-01"
	p := filepath.Join(t.TempDir(), "gemini_key")
	if err := os.WriteFile(p, []byte(sampleKey+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	m[VarGeminiAPIKey+FileSuffix] = p
	c, err = LoadFrom(MapSource(m))
	if err != nil || c.GeminiAPIKey != sampleKey {
		t.Fatalf("file gemini key: %q %v", c.GeminiAPIKey, err)
	}
	if s := c.String(); strings.Contains(s, sampleKey) || !strings.Contains(s, "geminiApiKey=<set>") {
		t.Fatalf("String leaked or missed geminiApiKey: %s", s)
	}

	// Fallback to ZENITCAST_GEMINI_API_KEY when GEMINI_API_KEY is unset.
	delete(m, VarGeminiAPIKey+FileSuffix)
	m[VarZenitGeminiAPIKey] = "gemini-fallback-fixture-02"
	c, err = LoadFrom(MapSource(m))
	if err != nil || c.GeminiAPIKey != "gemini-fallback-fixture-02" {
		t.Fatalf("fallback gemini key: %q %v", c.GeminiAPIKey, err)
	}

	// GEMINI_API_KEY takes precedence over ZENITCAST_GEMINI_API_KEY.
	m[VarGeminiAPIKey] = sampleKey
	c, err = LoadFrom(MapSource(m))
	if err != nil || c.GeminiAPIKey != sampleKey {
		t.Fatalf("primary gemini key precedence: %q %v", c.GeminiAPIKey, err)
	}

	// Reject whitespace in GEMINI_API_KEY.
	m[VarGeminiAPIKey] = "bad key with spaces"
	if _, err := LoadFrom(MapSource(m)); err == nil || !strings.Contains(err.Error(), VarGeminiAPIKey) {
		t.Fatalf("expected whitespace error, got %v", err)
	}
}
