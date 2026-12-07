package web

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSeparateMetrics(t *testing.T) {
	e := newEnv(t)
	if c, _, _ := e.reqAs("", "", "GET", "/metrics", nil, false); c != 200 {
		t.Fatalf("metrics on main listener by default: %d", c)
	}
	srv, err := New(Options{Store: e.st, Redis: e.srv.opts.Redis, Prefix: e.srv.opts.Prefix, Auth: e.auth,
		Settings: e.srv.opts.Settings, Keyring: e.srv.opts.Keyring, SeparateMetrics: true})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	if rec.Code != 404 || strings.Contains(rec.Body.String(), "go_goroutines") {
		t.Fatalf("metrics with separate listener: %d %s", rec.Code, rec.Body)
	}
	rec = httptest.NewRecorder()
	MetricsHandler(srv.opts.Metrics).ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "zenitcast_http_requests_total") {
		t.Fatalf("metrics handler: %d", rec.Code)
	}

	// Worker handler without registry: no /metrics.
	rec = httptest.NewRecorder()
	WorkerHandler(e.srv.opts.Redis, nil).ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	if rec.Code != 404 {
		t.Fatalf("worker metrics without registry: %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	WorkerHandler(e.srv.opts.Redis, srv.opts.Metrics).ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	if rec.Code != 200 {
		t.Fatalf("worker metrics: %d", rec.Code)
	}
}
