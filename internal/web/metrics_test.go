package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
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

func TestMetricsNilSafe(t *testing.T) {
	var nilMetrics *Metrics
	nilMetrics.RecordDiscordInteraction("command", "ok")
	nilMetrics.RecordMediaAutoSelect("ai")

	zeroMetrics := &Metrics{}
	zeroMetrics.RecordDiscordInteraction("ping", "ok")
	zeroMetrics.RecordMediaAutoSelect("upload")
}

func TestMetricsCustomCountersAndBoundedLabels(t *testing.T) {
	reg := NewMetricsRegistry()
	m, err := newHTTPMetrics(reg, nil)
	if err != nil {
		t.Fatal(err)
	}

	m.RecordDiscordInteraction("command", "ok")
	m.RecordDiscordInteraction(" COMMAND ", " OK ")
	m.RecordDiscordInteraction("approve", "forbidden")
	m.RecordDiscordInteraction("user-id-12345", "unexpected-status")
	m.RecordDiscordInteraction("", "")

	m.RecordMediaAutoSelect("ai")
	m.RecordMediaAutoSelect(" MCP ")
	m.RecordMediaAutoSelect("upload")
	m.RecordMediaAutoSelect("mux")
	m.RecordMediaAutoSelect("unbounded-provider-999")
	m.RecordMediaAutoSelect("")

	rec := httptest.NewRecorder()
	MetricsHandler(reg).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("metrics scrape: %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`zenitcast_discord_interactions_total{kind="command",outcome="ok"} 2`,
		`zenitcast_discord_interactions_total{kind="approve",outcome="forbidden"} 1`,
		`zenitcast_discord_interactions_total{kind="other",outcome="other"} 2`,
		`zenitcast_media_auto_select_total{source="ai"} 1`,
		`zenitcast_media_auto_select_total{source="mcp"} 1`,
		`zenitcast_media_auto_select_total{source="upload"} 1`,
		`zenitcast_media_auto_select_total{source="mux"} 1`,
		`zenitcast_media_auto_select_total{source="other"} 2`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing metric line %q in:\n%s", want, body)
		}
	}
	for _, forbidden := range []string{"user-id-12345", "unexpected-status", "unbounded-provider-999"} {
		if strings.Contains(body, forbidden) {
			t.Errorf("unbounded label value %q leaked into metrics output", forbidden)
		}
	}
}

func TestMetricsConcurrentRecording(t *testing.T) {
	reg := NewMetricsRegistry()
	m, err := newHTTPMetrics(reg, nil)
	if err != nil {
		t.Fatal(err)
	}
	h := MetricsHandler(reg)

	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 25 {
				m.RecordDiscordInteraction("component", "ok")
				m.RecordMediaAutoSelect("ai")
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for range 10 {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
			if rec.Code != http.StatusOK {
				t.Errorf("concurrent scrape: %d", rec.Code)
			}
		}
	}()
	wg.Wait()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := rec.Body.String()
	for _, want := range []string{
		`zenitcast_discord_interactions_total{kind="component",outcome="ok"} 200`,
		`zenitcast_media_auto_select_total{source="ai"} 200`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing metric line %q in:\n%s", want, body)
		}
	}
}

func TestNormalizeHTTPMethod(t *testing.T) {
	for method, want := range map[string]string{
		http.MethodGet:     http.MethodGet,
		http.MethodHead:    http.MethodHead,
		http.MethodPost:    http.MethodPost,
		http.MethodPut:     http.MethodPut,
		http.MethodPatch:   http.MethodPatch,
		http.MethodDelete:  http.MethodDelete,
		http.MethodOptions: http.MethodOptions,
		"TRACE":            "OTHER",
		"PROPFIND":         "OTHER",
		"CUSTOM_VERB_123":  "OTHER",
		"get":              "OTHER",
		"":                 "OTHER",
	} {
		if got := normalizeHTTPMethod(method); got != want {
			t.Errorf("normalizeHTTPMethod(%q) = %q, want %q", method, got, want)
		}
	}

	reg := NewMetricsRegistry()
	m, err := newHTTPMetrics(reg, nil)
	if err != nil {
		t.Fatal(err)
	}
	h := m.middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusMethodNotAllowed)
	}))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("ARBITRARY_FLOOD_METHOD", "/x", nil))
	rec := httptest.NewRecorder()
	MetricsHandler(reg).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := rec.Body.String()
	if strings.Contains(body, "ARBITRARY_FLOOD_METHOD") {
		t.Fatalf("unbounded HTTP method leaked into metrics:\n%s", body)
	}
	if !strings.Contains(body, `zenitcast_http_requests_total{code="405",method="OTHER",route="unmatched"} 1`) {
		t.Fatalf("expected OTHER method counter in metrics:\n%s", body)
	}
	if !strings.Contains(body, `zenitcast_http_request_duration_seconds_count{method="OTHER",route="unmatched"} 1`) {
		t.Fatalf("expected OTHER method duration in metrics:\n%s", body)
	}
}
