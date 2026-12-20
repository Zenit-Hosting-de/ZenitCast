package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestHealthURL(t *testing.T) {
	for in, want := range map[string]string{
		":8080":          "http://127.0.0.1:8080/healthz",
		"0.0.0.0:9000":   "http://127.0.0.1:9000/healthz",
		"[::]:8080":      "http://127.0.0.1:8080/healthz",
		"10.0.0.5:8080":  "http://10.0.0.5:8080/healthz",
		"localhost:1234": "http://localhost:1234/healthz",
	} {
		got, err := healthURL(in)
		if err != nil || got != want {
			t.Errorf("healthURL(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := healthURL("8080"); err == nil {
		t.Error("expected error for address without port")
	}
}

func TestCommands(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run([]string{"version"}, nil, &out, &errOut); code != 0 || !strings.HasPrefix(out.String(), "zenitcast ") {
		t.Fatalf("version: %d %q", code, out.String())
	}
	out.Reset()
	if code := run([]string{"help"}, nil, &out, &errOut); code != 0 || !strings.Contains(out.String(), "needs ZENITCAST_DATABASE_URL and") ||
		!strings.Contains(out.String(), "ZENITCAST_SOURCES_BLOCK_PRIVATE") ||
		!strings.Contains(out.String(), "Exit codes:") {
		t.Fatalf("help: %d %q", code, out.String())
	}
	out.Reset()
	if code := run([]string{"bogus"}, nil, &out, &errOut); code != 2 || !strings.Contains(errOut.String(), "unknown command") {
		t.Fatalf("unknown command: %d %q", code, errOut.String())
	}
	errOut.Reset()
	if code := run([]string{"admin", "reset"}, nil, &out, &errOut); code != 1 || !strings.Contains(errOut.String(), "--user") {
		t.Fatalf("admin reset without user: %d %q", code, errOut.String())
	}
}

func TestNoArgCommandsHelpAndExtraArgs(t *testing.T) {
	// A DB URL must not matter: --help never runs the command.
	t.Setenv("ZENITCAST_DATABASE_URL", "postgres://invalid.invalid/none")
	for _, cmd := range []string{"serve", "migrate", "healthcheck"} {
		for _, h := range []string{"--help", "-h", "-help"} {
			var out, errOut bytes.Buffer
			if code := run([]string{cmd, h}, nil, &out, &errOut); code != 0 || !strings.HasPrefix(out.String(), "Usage: zenitcast") || errOut.Len() != 0 {
				t.Fatalf("%s %s: %d %q %q", cmd, h, code, out.String(), errOut.String())
			}
		}
		var out, errOut bytes.Buffer
		if code := run([]string{cmd, "extra"}, nil, &out, &errOut); code != 2 || !strings.Contains(errOut.String(), `unexpected argument "extra"`) {
			t.Fatalf("%s extra: %d %q", cmd, code, errOut.String())
		}
	}
}

func TestAdminHelp(t *testing.T) {
	t.Setenv("ZENITCAST_DATABASE_URL", "postgres://invalid.invalid/none")
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"admin", "--help"}, "usage: zenitcast admin reset"},
		{[]string{"admin", "-h"}, "usage: zenitcast admin reset"},
		{[]string{"admin", "reset", "--help"}, "usage: zenitcast admin reset --user"},
		{[]string{"admin", "reset", "--user", "x", "-h"}, "usage: zenitcast admin reset --user"},
		{[]string{"admin", "rotate-keys", "--help"}, "usage: zenitcast admin rotate-keys"},
		{[]string{"admin", "check-context-feed", "--help"}, "usage: zenitcast admin check-context-feed"},
		{[]string{"admin", "check-context-feed", "feed.json", "-help"}, "usage: zenitcast admin check-context-feed"},
	} {
		var out, errOut bytes.Buffer
		if code := run(tc.args, nil, &out, &errOut); code != 0 || !strings.HasPrefix(out.String(), tc.want) || errOut.Len() != 0 {
			t.Fatalf("%v: %d %q %q", tc.args, code, out.String(), errOut.String())
		}
	}
	var out, errOut bytes.Buffer
	if code := run([]string{"admin"}, nil, &out, &errOut); code != 1 || !strings.Contains(errOut.String(), "usage:") {
		t.Fatalf("admin without subcommand: %d %q", code, errOut.String())
	}
}

func TestHealthcheckCommand(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			w.WriteHeader(404)
			return
		}
		w.Write([]byte(`{"status":"ok"}`))
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	t.Setenv("ZENITCAST_LISTEN_ADDR", u.Host)
	var out, errOut bytes.Buffer
	if code := run([]string{"healthcheck"}, nil, &out, &errOut); code != 0 {
		t.Fatalf("healthcheck: %d %s", code, errOut.String())
	}
	srv.Close()
	if code := run([]string{"healthcheck"}, nil, &out, &errOut); code != 1 {
		t.Fatalf("healthcheck against closed server: %d", code)
	}
}

func TestCloseAppPartsNilSafe(t *testing.T) {
	closeAppParts(nil)
	closeAppParts(&appParts{})
}

func TestKeyVersionState(t *testing.T) {
	if got := keyVersionState("1", 1, 0); got != "current key" {
		t.Fatalf("current key: got %q", got)
	}
	if got := keyVersionState("0", 1, 0); got != "unknown key" {
		t.Fatalf("version 0 with unset old key must be unknown, got %q", got)
	}
	if got := keyVersionState("2", 1, 2); got != "old key" {
		t.Fatalf("old key: got %q", got)
	}
	if got := keyVersionState("3", 1, 2); got != "unknown key" {
		t.Fatalf("unknown key: got %q", got)
	}
}

func TestAdminResetRejectsExtraArgs(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run([]string{"admin", "reset", "--user", "admin", "extra"}, nil, &out, &errOut); code != 1 ||
		!strings.Contains(errOut.String(), `unexpected argument "extra"`) {
		t.Fatalf("admin reset extra arg: code=%d stderr=%q", code, errOut.String())
	}
}
