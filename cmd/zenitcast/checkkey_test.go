package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/crypto"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/env"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
)

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// An instance started with a different ZENITCAST_ENCRYPTION_KEY than the
// stored data (e.g. a dump restored without its Secret) logs one error and
// stays unready.
func TestStartupWithDifferentKey(t *testing.T) {
	otherKey, _ := crypto.RandomBytes(32)
	logs := &syncBuffer{}
	in := startInstanceWith(t, func(cfg *env.Config, o *Options) {
		seedOldKey(t, cfg.DatabaseURL, otherKey)
		o.Logger = slog.New(slog.NewTextHandler(io.MultiWriter(logs, testWriter{t}), &slog.HandlerOptions{Level: slog.LevelWarn}))
	})

	resp, err := http.Get(in.base + "/readyz")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var body struct {
		Status string            `json:"status"`
		Checks map[string]string `json:"checks"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusServiceUnavailable || body.Checks["encryption_key"] != "mismatch" ||
		body.Checks["database"] != "ok" || body.Checks["redis"] != "ok" {
		t.Fatalf("readyz: %d %+v", resp.StatusCode, body)
	}
	// /healthz (liveness) stays ok: restarting would not help.
	if r, err := http.Get(in.base + "/healthz"); err != nil || r.StatusCode != http.StatusOK {
		t.Fatalf("healthz: %v %v", r, err)
	} else {
		r.Body.Close()
	}
	out := logs.String()
	if n := strings.Count(out, "level=ERROR"); n != 1 ||
		!strings.Contains(out, keyMismatchDoc) || !strings.Contains(out, "unreadable_values=2") {
		t.Fatalf("want exactly one ERROR with counts and doc link, got:\n%s", out)
	}
}

// A matching key keeps /readyz green.
func TestStartupWithMatchingKey(t *testing.T) {
	in := startInstanceWith(t, func(cfg *env.Config, o *Options) {
		seedOldKey(t, cfg.DatabaseURL, cfg.EncryptionKey)
	})
	resp, err := http.Get(in.base + "/readyz")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"encryption_key":"ok"`) {
		t.Fatalf("readyz: %d %s", resp.StatusCode, raw)
	}
}

func TestAdminCheckKey(t *testing.T) {
	_, dbURL := storetest.NewUnmigrated(t)
	dataKey, _ := crypto.RandomBytes(32)
	otherKey, _ := crypto.RandomBytes(32)
	seedOldKey(t, dbURL, dataKey)
	b64 := base64.StdEncoding.EncodeToString
	t.Setenv(env.VarDatabaseURL, dbURL)
	t.Setenv(env.VarEncryptionKeyOld, "")

	check := func(wantCode int, want ...string) {
		t.Helper()
		var out, errOut bytes.Buffer
		code := run([]string{"admin", "check-key"}, nil, &out, &errOut)
		all := out.String() + errOut.String()
		if code != wantCode {
			t.Fatalf("exit %d, want %d:\n%s", code, wantCode, all)
		}
		for _, w := range want {
			if !strings.Contains(all, w) {
				t.Fatalf("output lacks %q:\n%s", w, all)
			}
		}
	}

	// Wrong key: exit code 1 with the counts per stored version.
	t.Setenv(env.VarEncryptionKey, b64(otherKey))
	check(1,
		fmt.Sprintf("Current key version (%s): %d", env.VarEncryptionKey, crypto.KeyVersion(otherKey)),
		"Old key version ("+env.VarEncryptionKeyOld+"): not set",
		fmt.Sprintf("Stored values with key version %d: 2 (unknown key)", crypto.KeyVersion(dataKey)),
		"2 stored values use an encryption key that is not configured", keyMismatchDoc)

	// The data key as old key (rotation in progress) is fine.
	t.Setenv(env.VarEncryptionKeyOld, b64(dataKey))
	check(0, fmt.Sprintf("Stored values with key version %d: 2 (old key)", crypto.KeyVersion(dataKey)), "ok:")

	// The data key as current key.
	t.Setenv(env.VarEncryptionKeyOld, "")
	t.Setenv(env.VarEncryptionKey, b64(dataKey))
	check(0, fmt.Sprintf("Stored values with key version %d: 2 (current key)", crypto.KeyVersion(dataKey)), "ok:")

	// Missing key and extra arguments.
	t.Setenv(env.VarEncryptionKey, "")
	check(1, env.VarEncryptionKey+" is required")
	var out, errOut bytes.Buffer
	if code := run([]string{"admin", "check-key", "extra"}, nil, &out, &errOut); code != 1 ||
		!strings.Contains(errOut.String(), "usage: zenitcast admin check-key") {
		t.Fatalf("extra argument: %d %q", code, errOut.String())
	}
	out.Reset()
	if code := run([]string{"admin", "check-key", "--help"}, nil, &out, &errOut); code != 0 ||
		!strings.HasPrefix(out.String(), "usage: zenitcast admin check-key") {
		t.Fatalf("help: %d %q", code, out.String())
	}
}
