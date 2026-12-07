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
