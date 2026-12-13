package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/audit"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/crypto"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/env"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs/jobstest"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/web"
)

// runCmd runs the command line and returns exit code, stdout and stderr.
func runCmd(t *testing.T, stdin string, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := run(args, strings.NewReader(stdin), &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestDatabaseCommandsRequireDatabaseURL(t *testing.T) {
	t.Setenv(env.VarDatabaseURL, "")
	for _, args := range [][]string{
		{"migrate"},
		{"admin", "rotate-keys"},
		{"admin", "reset", "--user", "admin"},
	} {
		code, _, errOut := runCmd(t, "", args...)
		if code != 1 || !strings.Contains(errOut, env.VarDatabaseURL+" is required") {
			t.Errorf("%v: %d %q", args, code, errOut)
		}
	}
	// An invalid variable is reported before anything else.
	t.Setenv(env.VarRole, "bogus")
	if code, _, errOut := runCmd(t, "", "migrate"); code != 1 || !strings.Contains(errOut, env.VarRole) {
		t.Errorf("migrate with invalid role: %d %q", code, errOut)
	}
}

func TestMigrateCommand(t *testing.T) {
	_ = storetest.URL(t)
	_, dbURL := storetest.NewUnmigrated(t)
	t.Setenv(env.VarDatabaseURL, dbURL)
	code, out, errOut := runCmd(t, "", "migrate")
	if code != 0 || !regexp.MustCompile(`^database schema is at version [1-9]\d*\n$`).MatchString(out) {
		t.Fatalf("migrate: %d %q %q", code, out, errOut)
	}
	// Idempotent.
	if code2, out2, _ := runCmd(t, "", "migrate"); code2 != 0 || out2 != out {
		t.Fatalf("second migrate: %d %q, first %q", code2, out2, out)
	}
}

func TestRotateKeysArgumentErrors(t *testing.T) {
	t.Setenv(env.VarDatabaseURL, "postgres://invalid.invalid/none")
	key := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32))
	other := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{2}, 32))

	if code, _, errOut := runCmd(t, "", "admin", "rotate-keys", "extra"); code != 1 ||
		!strings.Contains(errOut, "usage: zenitcast admin rotate-keys") {
		t.Errorf("extra argument: %d %q", code, errOut)
	}
	t.Setenv(env.VarEncryptionKey, "")
	t.Setenv(env.VarEncryptionKeyOld, other)
	if code, _, errOut := runCmd(t, "", "admin", "rotate-keys"); code != 1 ||
		!strings.Contains(errOut, env.VarEncryptionKey+" is required") {
		t.Errorf("without key: %d %q", code, errOut)
	}
	t.Setenv(env.VarEncryptionKey, key)
	t.Setenv(env.VarEncryptionKeyOld, key)
	if code, _, errOut := runCmd(t, "", "admin", "rotate-keys"); code != 1 || !strings.Contains(errOut, "must differ") {
		t.Errorf("same keys: %d %q", code, errOut)
	}
}

func TestAdminResetErrors(t *testing.T) {
	t.Setenv(env.VarDatabaseURL, "postgres://invalid.invalid/none")
	for _, tc := range []struct {
		stdin string
		args  []string
		want  string
	}{
		{"", []string{"--bogus"}, "usage: zenitcast admin reset"},
		{"", []string{"--user", "  "}, "--user is required"},
		{"", []string{"--user", "admin", "--password-stdin"}, "empty password on stdin"},
		{"\n", []string{"--user", "admin", "--password-stdin"}, "empty password on stdin"},
	} {
		code, _, errOut := runCmd(t, tc.stdin, append([]string{"admin", "reset"}, tc.args...)...)
		if code != 1 || !strings.Contains(errOut, tc.want) {
			t.Errorf("%v: %d %q, want %q", tc.args, code, errOut, tc.want)
		}
	}
}

func TestAdminReset(t *testing.T) {
	_ = storetest.URL(t)
	st, dbURL := storetest.NewUnmigrated(t)
	ctx := context.Background()
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	svc, err := auth.New(auth.Options{Store: st, Audit: audit.New(st, log), Logger: log})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateUser(ctx, "test", auth.UserInput{Username: "alice", DisplayName: "Alice",
		Password: "initial-password-123", Role: domain.RoleAdmin}); err != nil {
		t.Fatal(err)
	}
	login := func(password string) bool {
		_, _, err := svc.Login(ctx, "alice", password, auth.ClientInfo{IP: "127.0.0.1"})
		return err == nil
	}
	t.Setenv(env.VarDatabaseURL, dbURL)

	if code, _, errOut := runCmd(t, "", "admin", "reset", "--user", "nobody"); code != 1 ||
		!strings.Contains(errOut, `user "nobody" not found`) {
		t.Fatalf("unknown user: %d %q", code, errOut)
	}

	// Generated password, printed once; the user name is normalized.
	code, out, errOut := runCmd(t, "", "admin", "reset", "--user", " Alice ")
	m := regexp.MustCompile(`New password for alice: (\S+)\n`).FindStringSubmatch(out)
	if code != 0 || m == nil || !strings.Contains(out, "All sessions of the user were ended.") {
		t.Fatalf("reset: %d %q %q", code, out, errOut)
	}
	if !login(m[1]) || login("initial-password-123") {
		t.Fatal("generated password does not replace the old one")
	}

	// Password from stdin (CRLF trimmed), never echoed.
	code, out, errOut = runCmd(t, "stdin-password-4567\r\nignored\n", "admin", "reset", "--user", "alice", "--password-stdin")
	if code != 0 || !strings.Contains(out, "Password for alice updated.") || strings.Contains(out, "stdin-password") {
		t.Fatalf("reset from stdin: %d %q %q", code, out, errOut)
	}
	if !login("stdin-password-4567") {
		t.Fatal("password from stdin not set")
	}
	// Stdin without a trailing newline works too.
	if code, _, errOut := runCmd(t, "no-newline-password-89", "admin", "reset", "--user", "alice", "--password-stdin"); code != 0 {
		t.Fatalf("reset from stdin without newline: %d %q", code, errOut)
	}
	if !login("no-newline-password-89") {
		t.Fatal("password without newline not set")
	}
}

func TestHealthcheckErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "down", http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	t.Setenv(env.VarListenAddr, u.Host)
	if code, out, errOut := runCmd(t, "", "healthcheck"); code != 1 || !strings.Contains(errOut, "unhealthy: HTTP 503") || out != "" {
		t.Errorf("unhealthy: %d %q %q", code, out, errOut)
	}
	t.Setenv(env.VarListenAddr, "no-port")
	if code, _, errOut := runCmd(t, "", "healthcheck"); code != 1 || !strings.Contains(errOut, `invalid listen address "no-port"`) {
		t.Errorf("invalid address: %d %q", code, errOut)
	}
	t.Setenv(env.VarRole, "bogus")
	if code, _, errOut := runCmd(t, "", "healthcheck"); code != 1 || !strings.Contains(errOut, env.VarRole) {
		t.Errorf("invalid environment: %d %q", code, errOut)
	}
}

func TestServeInvalidEnvironment(t *testing.T) {
	t.Setenv(env.VarRole, "worker")
	t.Setenv(env.VarRedisURL, "")
	if code, _, errOut := runCmd(t, ""); code != 1 || !strings.Contains(errOut, env.VarRedisURL+" is required") {
		t.Errorf("serve without redis: %d %q", code, errOut)
	}
	// The app role needs the database, the key and the public URL.
	t.Setenv(env.VarRole, "app")
	t.Setenv(env.VarRedisURL, "redis://127.0.0.1:1")
	t.Setenv(env.VarDatabaseURL, "")
	t.Setenv(env.VarEncryptionKey, "")
	t.Setenv(env.VarPublicURL, "")
	code, _, errOut := runCmd(t, "", "serve")
	for _, v := range []string{env.VarDatabaseURL, env.VarEncryptionKey, env.VarPublicURL} {
		if code != 1 || !strings.Contains(errOut, v) {
			t.Errorf("serve app role without %s: %d %q", v, code, errOut)
		}
	}
}

// serve stops gracefully on SIGTERM and exits with 0.
func TestServeStopsOnSIGTERM(t *testing.T) {
	rdb, prefix := jobstest.Redis(t)
	t.Setenv(env.VarRole, "worker")
	t.Setenv(env.VarRedisURL, os.Getenv(jobstest.EnvRedisURL))
	t.Setenv(env.VarRedisPrefix, prefix)
	t.Setenv(env.VarListenAddr, "127.0.0.1:0")
	t.Setenv(env.VarDataDir, t.TempDir())
	t.Setenv(env.VarLogLevel, "error")
	done := make(chan int, 1)
	var errOut bytes.Buffer
	go func() { done <- run([]string{"serve"}, nil, io.Discard, &errOut) }()
	// The heartbeat is written after the signal handler is installed.
	q := jobs.NewQueue(rdb, prefix)
	waitFor(t, "worker heartbeat", 30*time.Second, func() bool { ok, _ := q.WorkerAlive(context.Background()); return ok })
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("serve exit code %d: %s", code, errOut.String())
		}
	case <-time.After(30 * time.Second):
		t.Fatal("serve did not stop on SIGTERM")
	}
}

// DefaultRegistry registers every built-in connector and reads the OAuth
// clients from the vault on each use.
func TestDefaultRegistry(t *testing.T) {
	_ = storetest.URL(t)
	st := storetest.New(t)
	key, _ := crypto.RandomBytes(32)
	kr, err := crypto.NewKeyring(key, nil)
	if err != nil {
		t.Fatal(err)
	}
	v := web.NewVault(st, kr)
	reg := DefaultRegistry(v, &env.Config{PublicURL: "https://zenitcast.example"})
	got := reg.Platforms()
	slices.Sort(got)
	if want := []string{"bluesky", "discord", "linkedin", "mastodon", "meta", "reddit", "tiktok", "x", "youtube"}; !slices.Equal(got, want) {
		t.Fatalf("platforms = %v", got)
	}
	ctx := context.Background()
	for _, p := range []string{domain.PlatformLinkedIn, domain.PlatformX, domain.PlatformReddit, domain.PlatformMeta, domain.PlatformTikTok, domain.PlatformYouTube} {
		oc, ok := reg.OAuth(p)
		if !ok {
			t.Fatalf("%s is not an OAuth connector", p)
		}
		settings := json.RawMessage(`{}`)
		if p == domain.PlatformReddit {
			// Reddit requires a User-Agent per account.
			settings = json.RawMessage(`{"userAgent":"web:test:1.0 (by /u/test)"}`)
		}
		if _, err := oc.BeginOAuth(ctx, settings, "https://zenitcast.example/cb", "state"); err == nil {
			t.Errorf("%s: BeginOAuth without a configured client succeeded", p)
		}
		// Configured later in the UI: used without rebuilding the registry.
		if err := v.SetOAuthClient(ctx, p, web.OAuthClient{ClientID: "id-" + p, ClientSecret: "secret-" + p}); err != nil {
			t.Fatal(err)
		}
		b, err := oc.BeginOAuth(ctx, settings, "https://zenitcast.example/cb", "state")
		if err != nil {
			t.Fatalf("%s: BeginOAuth: %v", p, err)
		}
		if !strings.Contains(b.AuthorizeURL, "id-"+p) || strings.Contains(b.AuthorizeURL, "secret-"+p) {
			t.Errorf("%s: authorize URL %q", p, b.AuthorizeURL)
		}
	}
}
