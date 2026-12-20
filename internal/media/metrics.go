package media

import (
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

type mediaMetrics struct {
	generationsTotal   *prometheus.CounterVec
	generationDuration *prometheus.HistogramVec
	uploadsTotal       *prometheus.CounterVec
	mcpToolCallsTotal  *prometheus.CounterVec
	muxTotal           *prometheus.CounterVec
}

func newMediaMetrics() *mediaMetrics {
	return &mediaMetrics{
		generationsTotal: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "zenitcast_media_generations_total",
				Help: "Total number of asynchronous media generation jobs by kind, source, and status.",
			},
			[]string{"kind", "source", "status"},
		),
		generationDuration: prometheus.NewHistogramVec(
			prometheus.HistogramOpts{
				Name:    "zenitcast_media_generation_duration_seconds",
				Help:    "Duration of media generation jobs in seconds by kind and source.",
				Buckets: prometheus.DefBuckets,
			},
			[]string{"kind", "source"},
		),
		uploadsTotal: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "zenitcast_media_uploads_total",
				Help: "Total number of local media uploads by kind and status.",
			},
			[]string{"kind", "status"},
		),
		mcpToolCallsTotal: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "zenitcast_mcp_tool_calls_total",
				Help: "Total number of MCP media tool calls by server and status.",
			},
			[]string{"server", "status"},
		),
		muxTotal: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "zenitcast_media_mux_total",
				Help: "Total number of FFmpeg audio/video mux attempts by status.",
			},
			[]string{"status"},
		),
	}
}

func (m *mediaMetrics) collectors() []prometheus.Collector {
	return []prometheus.Collector{
		m.generationsTotal,
		m.generationDuration,
		m.uploadsTotal,
		m.mcpToolCallsTotal,
		m.muxTotal,
	}
}

// RegisterMetrics registers ZenitCast media Prometheus collectors on reg.
// Passing nil or calling it repeatedly on the same Service is a no-op.
func (s *Service) RegisterMetrics(reg prometheus.Registerer) error {
	if s == nil || reg == nil {
		return nil
	}
	s.metricsMu.Lock()
	defer s.metricsMu.Unlock()
	if s.metrics != nil {
		return nil
	}
	m := newMediaMetrics()
	collectors := m.collectors()
	registered := make([]prometheus.Collector, 0, len(collectors))
	for _, c := range collectors {
		if err := reg.Register(c); err != nil {
			for _, prev := range registered {
				reg.Unregister(prev)
			}
			return err
		}
		registered = append(registered, c)
	}
	s.metrics = m
	return nil
}

func (s *Service) currentMetrics() *mediaMetrics {
	if s == nil {
		return nil
	}
	s.metricsMu.RLock()
	defer s.metricsMu.RUnlock()
	return s.metrics
}

func (s *Service) recordGeneration(kind domain.MediaKind, source domain.MediaSource, status string, dur time.Duration) {
	m := s.currentMetrics()
	if m == nil {
		return
	}
	k := string(kind)
	src := string(source)
	m.generationsTotal.WithLabelValues(k, src, status).Inc()
	if dur >= 0 {
		m.generationDuration.WithLabelValues(k, src).Observe(dur.Seconds())
	}
}

func (s *Service) recordUpload(kind domain.MediaKind, status string) {
	m := s.currentMetrics()
	if m == nil {
		return
	}
	k := string(kind)
	if k == "" {
		k = "unknown"
	}
	m.uploadsTotal.WithLabelValues(k, status).Inc()
}

func (s *Service) recordMCPToolCall(server, status string) {
	m := s.currentMetrics()
	if m == nil {
		return
	}
	m.mcpToolCallsTotal.WithLabelValues(server, status).Inc()
}

func (s *Service) recordMux(status string) {
	m := s.currentMetrics()
	if m == nil {
		return
	}
	m.muxTotal.WithLabelValues(status).Inc()
}
