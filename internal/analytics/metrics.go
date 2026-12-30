package analytics

import (
	"errors"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// Metric outcome labels for zenitcast_analytics_sync_total.
const (
	OutcomeOK           = "ok"
	OutcomeEmpty        = "empty"
	OutcomeRateLimited  = "rate_limited"
	OutcomeAuthError    = "auth_error"
	OutcomeNotFound     = "not_found"
	OutcomeMissingToken = "missing_token"
	OutcomeTimeout      = "timeout"
	OutcomeError        = "error"
)

// AnalyticsMetrics holds Prometheus collectors for analytics sync operations.
// All methods are nil-safe so a Collector without metrics configured behaves
// as a no-op.
type AnalyticsMetrics struct {
	syncTotal       *prometheus.CounterVec
	syncDuration    *prometheus.HistogramVec
	snapshotsStored *prometheus.CounterVec
}

func newAnalyticsMetricsCollectors() *AnalyticsMetrics {
	return &AnalyticsMetrics{
		syncTotal: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "zenitcast_analytics_sync_total",
				Help: "Total number of publication analytics sync attempts by platform and outcome.",
			},
			[]string{"platform", "outcome"},
		),
		syncDuration: prometheus.NewHistogramVec(
			prometheus.HistogramOpts{
				Name:    "zenitcast_analytics_sync_duration_seconds",
				Help:    "Duration of publication analytics sync attempts in seconds by platform.",
				Buckets: prometheus.DefBuckets,
			},
			[]string{"platform"},
		),
		snapshotsStored: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "zenitcast_analytics_snapshots_stored_total",
				Help: "Total number of metric snapshots persisted by platform.",
			},
			[]string{"platform"},
		),
	}
}

// RegisterMetrics creates and registers AnalyticsMetrics on reg.
// Passing a nil registry returns (nil, nil). On registration failure any
// previously registered collectors from this call are unregistered.
func RegisterMetrics(reg *prometheus.Registry) (*AnalyticsMetrics, error) {
	if reg == nil {
		return nil, nil
	}
	m := newAnalyticsMetricsCollectors()
	if err := m.registerOn(reg); err != nil {
		return nil, err
	}
	return m, nil
}

// NewMetrics creates AnalyticsMetrics and registers them on reg when non-nil.
// If collectors are already registered on reg, the existing collectors are
// reused instead of panicking. Passing nil (including a typed nil
// *prometheus.Registry) returns an unregistered AnalyticsMetrics instance that
// is safe to use in tests.
func NewMetrics(reg prometheus.Registerer) *AnalyticsMetrics {
	if pr, ok := reg.(*prometheus.Registry); ok && pr == nil {
		reg = nil
	}
	m := newAnalyticsMetricsCollectors()
	if reg == nil {
		return m
	}
	m.syncTotal = registerOrReuseCounterVec(reg, m.syncTotal)
	m.syncDuration = registerOrReuseHistogramVec(reg, m.syncDuration)
	m.snapshotsStored = registerOrReuseCounterVec(reg, m.snapshotsStored)
	return m
}

func (m *AnalyticsMetrics) registerOn(reg prometheus.Registerer) error {
	cols := []prometheus.Collector{m.syncTotal, m.syncDuration, m.snapshotsStored}
	registered := make([]prometheus.Collector, 0, len(cols))
	for _, c := range cols {
		if err := reg.Register(c); err != nil {
			for _, prev := range registered {
				reg.Unregister(prev)
			}
			return err
		}
		registered = append(registered, c)
	}
	return nil
}

func registerOrReuseCounterVec(reg prometheus.Registerer, cv *prometheus.CounterVec) *prometheus.CounterVec {
	if err := reg.Register(cv); err != nil {
		var are prometheus.AlreadyRegisteredError
		if errors.As(err, &are) {
			if existing, ok := are.ExistingCollector.(*prometheus.CounterVec); ok {
				return existing
			}
		}
	}
	return cv
}

func registerOrReuseHistogramVec(reg prometheus.Registerer, hv *prometheus.HistogramVec) *prometheus.HistogramVec {
	if err := reg.Register(hv); err != nil {
		var are prometheus.AlreadyRegisteredError
		if errors.As(err, &are) {
			if existing, ok := are.ExistingCollector.(*prometheus.HistogramVec); ok {
				return existing
			}
		}
	}
	return hv
}

// ObserveSync records the outcome and duration of a single publication sync attempt.
func (m *AnalyticsMetrics) ObserveSync(platform, outcome string, d time.Duration) {
	if m == nil {
		return
	}
	p := normalizeMetricLabel(platform)
	o := normalizeMetricLabel(outcome)
	if m.syncTotal != nil {
		m.syncTotal.WithLabelValues(p, o).Inc()
	}
	if m.syncDuration != nil && d >= 0 {
		m.syncDuration.WithLabelValues(p).Observe(d.Seconds())
	}
}

// IncSnapshotsStored increments the stored metric snapshot counter for platform.
func (m *AnalyticsMetrics) IncSnapshotsStored(platform string) {
	if m == nil || m.snapshotsStored == nil {
		return
	}
	m.snapshotsStored.WithLabelValues(normalizeMetricLabel(platform)).Inc()
}

func normalizeMetricLabel(v string) string {
	s := strings.ToLower(strings.TrimSpace(v))
	if s == "" {
		return "unknown"
	}
	return s
}
