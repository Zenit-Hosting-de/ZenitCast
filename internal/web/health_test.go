package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

func readyzChecks(t *testing.T, e *testEnv) (int, map[string]string) {
	t.Helper()
	c, raw, _ := e.reqAs("", "", "GET", "/readyz", nil, false)
	var body struct {
		Checks map[string]string `json:"checks"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("readyz body %s: %v", raw, err)
	}
	return c, body.Checks
}

func TestReadyzEncryptionKey(t *testing.T) {
	e := newEnv(t)
	cur := e.srv.opts.Keyring.CurrentVersion()

	if c, checks := readyzChecks(t, e); c != 200 || checks["encryption_key"] != "ok" {
		t.Fatalf("empty database: %d %v", c, checks)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	ctx := t.Context()
	must(e.st.PutSecret(ctx, &store.Secret{Scope: "oauth", Name: "current", ValueEnc: []byte{1}, Nonce: []byte{1}, KeyVersion: cur}))
	if c, checks := readyzChecks(t, e); c != 200 || checks["encryption_key"] != "ok" {
		t.Fatalf("current key only: %d %v", c, checks)
	}

	// A value sealed with a key that is not configured (e.g. a restored
	// dump with a different ZENITCAST_ENCRYPTION_KEY) makes the app unready.
	other := cur + 1
	must(e.st.PutSecret(ctx, &store.Secret{Scope: "oauth", Name: "foreign", ValueEnc: []byte{1}, Nonce: []byte{1}, KeyVersion: other}))
	if c, checks := readyzChecks(t, e); c != 503 || checks["encryption_key"] != "mismatch" || checks["database"] != "ok" {
		t.Fatalf("foreign key: %d %v", c, checks)
	}

	// With the other key configured as old key (rotation in progress) the
	// values can be opened again.
	e.srv.opts.KeyVersions = []int{cur, other}
	if c, checks := readyzChecks(t, e); c != 200 || checks["encryption_key"] != "ok" {
		t.Fatalf("old key configured: %d %v", c, checks)
	}
}

func TestWorkerHandlerReadyzNilRedis(t *testing.T) {
	h := WorkerHandler(nil, nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("worker readyz with nil redis: got %d, want %d", rec.Code, http.StatusServiceUnavailable)
	}
	var body struct {
		Status string            `json:"status"`
		Checks map[string]string `json:"checks"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("worker readyz body %q: %v", rec.Body.String(), err)
	}
	if body.Status != "unavailable" || body.Checks["redis"] != "unavailable" {
		t.Fatalf("worker readyz body: %+v", body)
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("worker readyz missing security headers: %v", rec.Header())
	}
}
