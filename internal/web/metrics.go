package web

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/source"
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
	return promhttp.HandlerFor(reg, promhttp.HandlerOpts{Registry: reg})
}

type routeKey struct{}

type httpMetrics struct {
	requests         *prometheus.CounterVec
	duration         *prometheus.HistogramVec
	feedSyncTotal    *prometheus.CounterVec
	feedSyncItems    *prometheus.CounterVec
	feedSyncDuration *prometheus.HistogramVec
}

func newHTTPMetrics(reg *prometheus.Registry, s *Server) (*httpMetrics, error) {
	m := &httpMetrics{
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "zenitcast_http_requests_total", Help: "HTTP requests by route and status code.",
		}, []string{"method", "route", "code"}),
		duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "zenitcast_http_request_duration_seconds", Help: "HTTP request duration by route.",
			Buckets: prometheus.DefBuckets,
		}, []string{"method", "route"}),
		feedSyncTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "zenitcast_feed_sync_total", Help: "Completed feed sync runs by source type, mode (primary/fallback) and result.",
		}, []string{"source_type", "mode", "result"}),
		feedSyncItems: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "zenitcast_feed_sync_items_total", Help: "Feed items processed during sync by source type and outcome (inserted/deduplicated).",
		}, []string{"source_type", "outcome"}),
		feedSyncDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "zenitcast_feed_sync_duration_seconds", Help: "Duration of feed sync runs by source type and mode.",
			Buckets: prometheus.DefBuckets,
		}, []string{"source_type", "mode"}),
	}
	collectorsList := []prometheus.Collector{
		m.requests, m.duration, m.feedSyncTotal, m.feedSyncItems, m.feedSyncDuration,
		&stateCollector{s: s},
	}
	for _, c := range collectorsList {
		if err := reg.Register(c); err != nil {
			return nil, err
		}
	}
	return m, nil
}

// observeFeedSync records one completed source poll in Prometheus counters and
// histograms.
func (m *httpMetrics) observeFeedSync(ev source.SyncEvent) {
	if m == nil {
		return
	}
	mode := ev.Mode
	if mode == "" {
		mode = "primary"
	}
	result := ev.Result
	if result == "" {
		result = "ok"
	}
	m.feedSyncTotal.WithLabelValues(ev.SourceType, mode, result).Inc()
	m.feedSyncDuration.WithLabelValues(ev.SourceType, mode).Observe(ev.Duration.Seconds())
	if ev.Inserted > 0 {
		m.feedSyncItems.WithLabelValues(ev.SourceType, "inserted").Add(float64(ev.Inserted))
	}
	if ev.Deduplicated > 0 {
		m.feedSyncItems.WithLabelValues(ev.SourceType, "deduplicated").Add(float64(ev.Deduplicated))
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
		m.requests.WithLabelValues(r.Method, label, strconv.Itoa(rec.code())).Inc()
		if !rec.hijack {
			m.duration.WithLabelValues(r.Method, label).Observe(time.Since(start).Seconds())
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
	descTokenRefresh = prometheus.NewDesc("zenitcast_autopilot_token_refreshes_total",
		"Proactive and on-demand account token refresh outcomes.", []string{"outcome"}, nil)
	descRetryQueue = prometheus.NewDesc("zenitcast_autopilot_retry_queue_size",
		"Scheduled entries currently waiting in the smart retry queue.", nil, nil)
	descRateLimits = prometheus.NewDesc("zenitcast_autopilot_active_rate_limits",
		"Active per-account rate-limit gates.", nil, nil)
	descFeedSyncHealthy = prometheus.NewDesc("zenitcast_feed_sync_healthy",
		"1 when a source's latest feed sync is healthy, 0 when degraded, error or idle.",
		[]string{"source_id", "source_name", "source_type"}, nil)
)

func (c *stateCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- descAdapterHealth
	ch <- descQueue
	ch <- descCount
	ch <- descWorker
	ch <- descTokenRefresh
	ch <- descRetryQueue
	ch <- descRateLimits
	ch <- descFeedSyncHealthy
}

func (c *stateCollector) Collect(ch chan<- prometheus.Metric) {
	if c.s == nil || c.s.st == nil {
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
	if s.opts.Schedule != nil {
		tm := s.opts.Schedule.TokenRefreshMetrics()
		ch <- prometheus.MustNewConstMetric(descTokenRefresh, prometheus.CounterValue, float64(tm.TotalRefreshed), "refreshed")
		ch <- prometheus.MustNewConstMetric(descTokenRefresh, prometheus.CounterValue, float64(tm.TotalFailed), "failed")
		if rq, err := s.opts.Schedule.ListRetryQueue(ctx); err == nil {
			ch <- prometheus.MustNewConstMetric(descRetryQueue, prometheus.GaugeValue, float64(len(rq)))
		}
		if rls, err := s.opts.Schedule.ListActiveRateLimits(ctx); err == nil {
			ch <- prometheus.MustNewConstMetric(descRateLimits, prometheus.GaugeValue, float64(len(rls)))
		}
	}
	if sources, err := s.st.ListSources(ctx); err == nil {
		healthByID, _ := s.st.ListSourceSyncHealth(ctx)
		for _, src := range sources {
			h, ok := healthByID[src.ID]
			if !ok && s.opts.Poller != nil {
				h, ok = s.opts.Poller.SyncHealth(src.ID)
			}
			if !ok {
				h = *defaultSyncHealth(src)
			}
			v := 0.0
			if h.Status == domain.SyncHealthHealthy {
				v = 1
			}
			ch <- prometheus.MustNewConstMetric(descFeedSyncHealthy, prometheus.GaugeValue, v,
				src.ID.String(), src.Name, src.Type)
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
