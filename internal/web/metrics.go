package web

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

// NewMetricsRegistry returns a Prometheus registry with the Go runtime and
// process collectors. Pass it to Options.Metrics and to worker.NewMetrics
// so that /metrics serves everything of the process.
func NewMetricsRegistry() *prometheus.Registry {
	reg := prometheus.NewRegistry()
	reg.MustRegister(collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	return reg
}

// MetricsHandler serves the registry in the Prometheus text format.
func MetricsHandler(reg *prometheus.Registry) http.Handler {
	if reg == nil {
		reg = prometheus.NewRegistry()
	}
	return promhttp.HandlerFor(reg, promhttp.HandlerOpts{Registry: reg})
}

type routeKey struct{}

// Metrics holds the web package's Prometheus metrics. A nil *Metrics records
// nothing.
type Metrics struct {
	requests            *prometheus.CounterVec
	duration            *prometheus.HistogramVec
	discordInteractions *prometheus.CounterVec
	mediaAutoSelect     *prometheus.CounterVec
}

// httpMetrics is kept as an alias for Server.metrics.
type httpMetrics = Metrics

func newHTTPMetrics(reg *prometheus.Registry, s *Server) (*Metrics, error) {
	m := &Metrics{
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "zenitcast_http_requests_total", Help: "HTTP requests by route and status code.",
		}, []string{"method", "route", "code"}),
		duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "zenitcast_http_request_duration_seconds", Help: "HTTP request duration by route.",
			Buckets: prometheus.DefBuckets,
		}, []string{"method", "route"}),
		discordInteractions: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "zenitcast_discord_interactions_total", Help: "Discord interactions by kind and outcome.",
		}, []string{"kind", "outcome"}),
		mediaAutoSelect: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "zenitcast_media_auto_select_total", Help: "Automatic media selections by source.",
		}, []string{"source"}),
	}
	for _, c := range []prometheus.Collector{m.requests, m.duration, m.discordInteractions, m.mediaAutoSelect, &stateCollector{s: s}} {
		if err := reg.Register(c); err != nil {
			return nil, err
		}
	}
	return m, nil
}

// RecordDiscordInteraction increments zenitcast_discord_interactions_total
// with bounded low-cardinality labels. Safe to call on a nil receiver.
func (m *Metrics) RecordDiscordInteraction(kind, outcome string) {
	if m == nil || m.discordInteractions == nil {
		return
	}
	m.discordInteractions.WithLabelValues(normalizeDiscordKind(kind), normalizeDiscordOutcome(outcome)).Inc()
}

// RecordMediaAutoSelect increments zenitcast_media_auto_select_total with a
// bounded low-cardinality source label. Safe to call on a nil receiver.
func (m *Metrics) RecordMediaAutoSelect(source string) {
	if m == nil || m.mediaAutoSelect == nil {
		return
	}
	m.mediaAutoSelect.WithLabelValues(normalizeMediaAutoSelectSource(source)).Inc()
}

func normalizeDiscordKind(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "ping", "command", "component", "modal", "autocomplete",
		"status", "queue", "help", "next", "idea",
		"approve", "reject", "regenerate":
		return strings.ToLower(strings.TrimSpace(kind))
	default:
		return "other"
	}
}

func normalizeDiscordOutcome(outcome string) string {
	switch strings.ToLower(strings.TrimSpace(outcome)) {
	case "ok", "error", "unauthorized", "forbidden", "rate_limited",
		"invalid", "not_found", "conflict", "unavailable", "disabled":
		return strings.ToLower(strings.TrimSpace(outcome))
	default:
		return "other"
	}
}

func normalizeMediaAutoSelectSource(source string) string {
	switch domain.MediaSource(strings.ToLower(strings.TrimSpace(source))) {
	case domain.MediaSourceAI, domain.MediaSourceMCP, domain.MediaSourceUpload, domain.MediaSourceMux:
		return strings.ToLower(strings.TrimSpace(source))
	default:
		return "other"
	}
}

func normalizeHTTPMethod(method string) string {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions:
		return method
	default:
		return "OTHER"
	}
}

// middleware records request counts by the matched route pattern (never the
// raw path, so ids do not explode the label space).
func (m *httpMetrics) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		route := new(string)
		rec := recorderOf(w)
		next.ServeHTTP(rec, r.WithContext(context.WithValue(r.Context(), routeKey{}, route)))
		label := *route
		if label == "" {
			label = "unmatched"
		}
		method := normalizeHTTPMethod(r.Method)
		m.requests.WithLabelValues(method, label, strconv.Itoa(rec.code())).Inc()
		if !rec.hijack {
			m.duration.WithLabelValues(method, label).Observe(time.Since(start).Seconds())
		}
	})
}

// captureRoute stores the pattern the mux matched for the metrics
// middleware. It wraps the mux directly.
func captureRoute(mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mux.ServeHTTP(w, r)
		if p, ok := r.Context().Value(routeKey{}).(*string); ok && p != nil {
			*p = r.Pattern
		}
	})
}

// stateCollector exposes application state read on scrape: adapter
// health, queue sizes and dashboard counters.
type stateCollector struct{ s *Server }

var (
	descAdapterHealth = prometheus.NewDesc("zenitcast_llm_adapter_health",
		"1 for the current health of each LLM adapter.", []string{"adapter", "health"}, nil)
	descQueue = prometheus.NewDesc("zenitcast_llm_queue_jobs",
		"LLM jobs in the Redis queue by state.", []string{"state"}, nil)
	descCount = prometheus.NewDesc("zenitcast_items",
		"Current number of items by kind (review queue, schedule, failures).", []string{"kind"}, nil)
	descWorker = prometheus.NewDesc("zenitcast_worker_alive",
		"1 when a worker heartbeat is present.", nil, nil)
)

func (c *stateCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- descAdapterHealth
	ch <- descQueue
	ch <- descCount
	ch <- descWorker
}

func (c *stateCollector) Collect(ch chan<- prometheus.Metric) {
	if c.s == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	s := c.s
	if states, err := s.adapterStates(ctx); err == nil {
		for _, a := range states {
			ch <- prometheus.MustNewConstMetric(descAdapterHealth, prometheus.GaugeValue, 1, a.Adapter, string(a.Health))
		}
	}
	if s.opts.Queue != nil {
		if st, err := s.opts.Queue.Stats(ctx); err == nil {
			ch <- prometheus.MustNewConstMetric(descQueue, prometheus.GaugeValue, float64(st.Waiting), "waiting")
			ch <- prometheus.MustNewConstMetric(descQueue, prometheus.GaugeValue, float64(st.Pending), "pending")
			ch <- prometheus.MustNewConstMetric(descQueue, prometheus.GaugeValue, float64(st.Delayed), "delayed")
		}
		if ok, err := s.opts.Queue.WorkerAlive(ctx); err == nil {
			v := 0.0
			if ok {
				v = 1
			}
			ch <- prometheus.MustNewConstMetric(descWorker, prometheus.GaugeValue, v)
		}
	}
	if dc, err := s.st.DashboardCounts(ctx, s.now()); err == nil {
		for kind, v := range map[string]int{
			"pending_review": dc.PendingReview, "new_ideas": dc.NewIdeas, "scheduled": dc.Scheduled,
			"failed_drafts": dc.Failed, "failed_entries": dc.FailedEntries, "published_last_week": dc.PublishedLastWeek,
			"running_jobs": dc.RunningJobs, "failed_jobs": dc.FailedJobs,
		} {
			ch <- prometheus.MustNewConstMetric(descCount, prometheus.GaugeValue, float64(v), kind)
		}
	}
}

// adapterView is the shape of an entry of GET /api/llm/adapters.
type adapterView struct {
	ID          string              `json:"id"`
	DisplayName string              `json:"displayName"`
	Preset      string              `json:"preset"`
	Enabled     bool                `json:"enabled"`
	State       domain.AdapterState `json:"state"`
	Vendor      vendorView          `json:"vendor"`
	HasToken    bool                `json:"hasToken"`
}

type vendorView struct {
	Name     string `json:"name"`
	TermsURL string `json:"termsUrl"`
}
