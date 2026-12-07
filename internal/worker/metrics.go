package worker

import (
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/llm"
)

// Metrics are the worker's Prometheus metrics. A nil *Metrics records
// nothing.
type Metrics struct {
	calls       *prometheus.CounterVec
	callSeconds *prometheus.HistogramVec
	jobs        *prometheus.CounterVec
	jobSeconds  *prometheus.HistogramVec
}

// NewMetrics creates and registers the metrics
// zenitcast_llm_calls_total{adapter,task,status},
// zenitcast_llm_duration_seconds{adapter,task},
// zenitcast_llm_jobs_total{task,status} and
// zenitcast_llm_job_duration_seconds{task}.
func NewMetrics(reg prometheus.Registerer) (*Metrics, error) {
	m := &Metrics{
		calls: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "zenitcast_llm_calls_total", Help: "LLM adapter invocations by status.",
		}, []string{"adapter", "task", "status"}),
		callSeconds: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "zenitcast_llm_duration_seconds", Help: "Duration of LLM adapter invocations.",
			Buckets: []float64{1, 2, 5, 10, 20, 30, 60, 120, 180, 300},
		}, []string{"adapter", "task"}),
		jobs: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "zenitcast_llm_jobs_total", Help: "Finished LLM jobs by status.",
		}, []string{"task", "status"}),
		jobSeconds: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "zenitcast_llm_job_duration_seconds", Help: "Duration of LLM jobs.",
			Buckets: []float64{1, 5, 10, 30, 60, 120, 300, 600, 1200},
		}, []string{"task"}),
	}
	if reg != nil {
		for _, c := range []prometheus.Collector{m.calls, m.callSeconds, m.jobs, m.jobSeconds} {
			if err := reg.Register(c); err != nil {
				return nil, err
			}
		}
	}
	return m, nil
}

func (m *Metrics) observeCall(c llm.CallRecord) {
	if m == nil {
		return
	}
	m.calls.WithLabelValues(c.Adapter, c.Task, string(c.Status.CallStatus())).Inc()
	m.callSeconds.WithLabelValues(c.Adapter, c.Task).Observe(c.Duration.Seconds())
}

func (m *Metrics) observeJob(task string, status domain.LLMJobStatus, d time.Duration) {
	if m == nil {
		return
	}
	m.jobs.WithLabelValues(task, string(status)).Inc()
	m.jobSeconds.WithLabelValues(task).Observe(d.Seconds())
}
