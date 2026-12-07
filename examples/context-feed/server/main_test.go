package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
	rec := httptest.NewRecorder()
	feedHandler(p, "").ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/zenitcast/context.json", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("invalid document: status %d", rec.Code)
	}
}
