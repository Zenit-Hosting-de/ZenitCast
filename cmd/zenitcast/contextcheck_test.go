package main

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/source"
)

const checkFeedDoc = `{
  "version": 1,
  "items": [
    {"id": "a", "title": "Erster Anlass", "publishedAt": "2026-12-01T09:00:00Z"},
    {"id": "a", "title": "Doppelt"},
    {"id": "b", "title": "Zweiter Anlass"}
  ],
  "context": [
    {"id": "k1", "title": "Tarife", "text": "VPS ab 4,99 Euro."},
    {"id": "k2", "title": "Alt", "text": "Abgelaufene Aktion.", "validUntil": "2026-11-30T00:00:00Z"}
  ]
}`

var checkNow = time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)

func writeFeed(t *testing.T, doc string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "feed.json")
	if err := os.WriteFile(p, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCheckContextFeedFileValid(t *testing.T) {
	var out bytes.Buffer
	if err := checkContextFeed([]string{writeFeed(t, checkFeedDoc)}, nil, &out, source.HTTPOptions{}, checkNow); err != nil {
		t.Fatalf("check: %v\n%s", err, out.String())
	}
	for _, want := range []string{
		"Ergebnis: OK",
		"Anlässe (items): 2, 1 ignoriert",
		"Hintergrundwissen (context): 2",
		"aktiv: 1, abgelaufen: 1",
		"abgelaufen seit 2026-11-30T00:00:00Z",
		"Zeichen für Prompts: 23 von höchstens 8000",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("summary misses %q:\n%s", want, out.String())
		}
	}
}

func TestCheckContextFeedFileInvalid(t *testing.T) {
	doc := `{"version": 1, "items": [{"id": "a", "title": "T", "url": "javascript:alert(1)"}]}`
	var out, errOut bytes.Buffer
	if code := run([]string{"admin", "check-context-feed", writeFeed(t, doc)}, nil, &out, &errOut); code != 1 {
		t.Fatalf("exit code %d, want 1\n%s", code, out.String())
	}
	if !strings.Contains(out.String(), "Ergebnis: Fehler") || !strings.Contains(out.String(), "Stelle /items/0/url") {
		t.Fatalf("missing error with JSON pointer:\n%s", out.String())
	}

	out.Reset()
	err := checkContextFeed([]string{writeFeed(t, `{"items": []}`)}, nil, &out, source.HTTPOptions{}, checkNow)
	if !errors.Is(err, errContextFeedInvalid) || !strings.Contains(out.String(), "Pflichtfeld fehlt: version") {
		t.Fatalf("missing version: %v\n%s", err, out.String())
	}
	out.Reset()
	err = checkContextFeed([]string{writeFeed(t, `{"version": 1,`)}, nil, &out, source.HTTPOptions{}, checkNow)
	if !errors.Is(err, errContextFeedInvalid) || !strings.Contains(out.String(), "kein gültiges JSON") {
		t.Fatalf("broken JSON: %v\n%s", err, out.String())
	}
	if err := checkContextFeed([]string{filepath.Join(t.TempDir(), "missing.json")}, nil, &out, source.HTTPOptions{}, checkNow); err == nil {
		t.Fatal("missing file accepted")
	}
}

func TestCheckContextFeedStdinAndUsage(t *testing.T) {
	var out bytes.Buffer
	if err := checkContextFeed([]string{"-"}, strings.NewReader(checkFeedDoc), &out, source.HTTPOptions{}, checkNow); err != nil {
		t.Fatalf("stdin: %v", err)
	}
	for _, args := range [][]string{nil, {"a.json", "b.json"}, {"--bogus", "a.json"}} {
		if err := checkContextFeed(args, nil, &out, source.HTTPOptions{}, checkNow); err == nil {
			t.Errorf("args %q accepted", args)
		}
	}
	t.Setenv("ZC_TEST_FEED_KEY", "geheim")
	if err := checkContextFeed([]string{"a.json", "--key-env", "ZC_TEST_FEED_KEY"}, nil, &out, source.HTTPOptions{}, checkNow); err == nil ||
		!strings.Contains(err.Error(), "only used with a URL") {
		t.Errorf("key with file: %v", err)
	}
}

func TestCheckContextFeedURLWithKey(t *testing.T) {
	const key = "s3cr3t-feed-key"
	var (
		authMu  sync.Mutex
		gotAuth string
	)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		authMu.Lock()
		gotAuth = auth
		authMu.Unlock()
		if auth != "Bearer "+key {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(checkFeedDoc))
	}))
	defer srv.Close()
	opts := source.HTTPOptions{HTTPClient: srv.Client()}

	t.Setenv("ZC_TEST_FEED_KEY", key)
	var out bytes.Buffer
	if err := checkContextFeed([]string{srv.URL, "--key-env", "ZC_TEST_FEED_KEY"}, nil, &out, opts, checkNow); err != nil {
		t.Fatalf("check: %v\n%s", err, out.String())
	}
	authMu.Lock()
	lastAuth := gotAuth
	authMu.Unlock()
	if lastAuth != "Bearer "+key || !strings.Contains(out.String(), "Ergebnis: OK") {
		t.Fatalf("auth %q, output:\n%s", lastAuth, out.String())
	}
	if strings.Contains(out.String(), key) {
		t.Fatal("output contains the key")
	}

	// Without key the server answers 401.
	out.Reset()
	err := checkContextFeed([]string{srv.URL}, nil, &out, opts, checkNow)
	if !errors.Is(err, errContextFeedInvalid) || !strings.Contains(out.String(), "HTTP 401") {
		t.Fatalf("without key: %v\n%s", err, out.String())
	}

	// A key is never sent over plain HTTP.
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("plain HTTP server was contacted")
	}))
	defer plain.Close()
	out.Reset()
	err = checkContextFeed([]string{plain.URL, "--key-env", "ZC_TEST_FEED_KEY"}, nil, &out, source.HTTPOptions{HTTPClient: plain.Client()}, checkNow)
	if !errors.Is(err, errContextFeedInvalid) || !strings.Contains(out.String(), "nur über HTTPS") {
		t.Fatalf("key over http: %v\n%s", err, out.String())
	}

	// An empty or missing key variable is an error, not an unauthenticated
	// request.
	if err := checkContextFeed([]string{srv.URL, "--key-env", "ZC_TEST_FEED_KEY_UNSET"}, nil, &out, opts, checkNow); err == nil {
		t.Fatal("unset key variable accepted")
	}
}

func TestCheckContextFeedUsesSSRFGuard(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("loopback server was contacted")
	}))
	defer srv.Close()
	var out, errOut bytes.Buffer
	if code := run([]string{"admin", "check-context-feed", srv.URL}, nil, &out, &errOut); code != 1 {
		t.Fatalf("exit code %d, want 1", code)
	}
	if !strings.Contains(out.String(), "nicht erreichbar") {
		t.Fatalf("loopback not refused:\n%s", out.String())
	}
}

func TestCheckContextFeedRedactsURLUserinfo(t *testing.T) {
	const pass = "demo-feed-pass-987"
	var out bytes.Buffer
	_ = checkContextFeed([]string{"https://alice:" + pass + "@127.0.0.1:1/feed.json"}, nil, &out, source.HTTPOptions{}, checkNow)
	if strings.Contains(out.String(), pass) {
		t.Fatalf("output leaked URL password:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "alice:xxxxx@127.0.0.1:1") {
		t.Fatalf("expected redacted URL in output:\n%s", out.String())
	}
}

func TestExampleContextFeedChecks(t *testing.T) {
	var out bytes.Buffer
	p := filepath.Join("..", "..", "examples", "context-feed", "example.json")
	if err := checkContextFeed([]string{p}, nil, &out, source.HTTPOptions{}, checkNow); err != nil {
		t.Fatalf("example.json: %v\n%s", err, out.String())
	}
}
