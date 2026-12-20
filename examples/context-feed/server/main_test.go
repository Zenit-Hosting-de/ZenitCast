package main

import (
	"bytes"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFeedHandler(t *testing.T) {
	p := filepath.Join(t.TempDir(), "feed.json")
	if err := os.WriteFile(p, []byte(`{"version":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	h := feedHandler(p, "k3y")
	for auth, want := range map[string]int{
		"":            http.StatusUnauthorized,
		"Bearer nope": http.StatusUnauthorized,
		"Basic k3y":   http.StatusUnauthorized,
		"Bearer k3y":  http.StatusOK,
	} {
		req := httptest.NewRequest(http.MethodGet, "/zenitcast/context.json", nil)
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("Authorization %q: status %d, want %d", auth, rec.Code, want)
		}
		if want == http.StatusOK && rec.Body.String() != `{"version":1}` {
			t.Errorf("body %q", rec.Body.String())
		}
	}

	if err := os.WriteFile(p, []byte(`{"version":`), 0o600); err != nil {
		t.Fatal(err)
	}
	var logBuf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logBuf)
	defer log.SetOutput(origOut)

	rec := httptest.NewRecorder()
	feedHandler(p, "").ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/zenitcast/context.json", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("invalid document: status %d", rec.Code)
	}
	if !strings.Contains(logBuf.String(), "invalid JSON") {
		t.Errorf("expected invalid JSON log, got %q", logBuf.String())
	}

	// Oversized file should be rejected by LimitReader and logged distinctly.
	logBuf.Reset()
	big := append([]byte(`{"pad":"`), bytes.Repeat([]byte("a"), maxDocBytes)...)
	big = append(big, []byte(`"}`)...)
	if err := os.WriteFile(p, big, 0o600); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	feedHandler(p, "").ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/zenitcast/context.json", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("oversized document: status %d", rec.Code)
	}
	if !strings.Contains(logBuf.String(), "exceeds maximum size") {
		t.Errorf("expected size overflow log, got %q", logBuf.String())
	}

	// Missing file should fail with open error logged distinctly.
	logBuf.Reset()
	missing := filepath.Join(t.TempDir(), "missing.json")
	rec = httptest.NewRecorder()
	feedHandler(missing, "").ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/zenitcast/context.json", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("missing document: status %d", rec.Code)
	}
	if !strings.Contains(logBuf.String(), "open failed") {
		t.Errorf("expected open failed log, got %q", logBuf.String())
	}
}
