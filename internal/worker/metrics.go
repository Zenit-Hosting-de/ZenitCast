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
	calls         *prometheus.CounterVec
	callSeconds   *prometheus.HistogramVec
	jobs          *prometheus.CounterVec
	jobSeconds    *prometheus.HistogramVec
	runningJobs   prometheus.Gauge
	deferredJobs  *prometheus.CounterVec
	reclaimedJobs *prometheus.CounterVec
	heartbeats    *prometheus.CounterVec
}

// WorkerStatus is an in-memory telemetry snapshot of a running worker
// (no database dependency).
type WorkerStatus struct {
	ConsumerName    string     `json:"consumerName"`
	RunningJobs     int        `json:"runningJobs"`
	CompletedJobs   int64      `json:"completedJobs"`
	FailedJobs      int64      `json:"failedJobs"`
	DeferredJobs    int64      `json:"deferredJobs"`
	ReclaimedJobs   int64      `json:"reclaimedJobs"`
	LastHeartbeatAt *time.Time `json:"lastHeartbeatAt,omitempty"`
	StartedAt       time.Time  `json:"startedAt"`
}

// NewMetrics creates and registers the worker metrics:
// zenitcast_llm_calls_total{adapter,task,status},
// zenitcast_llm_duration_seconds{adapter,task},
// zenitcast_llm_jobs_total{task,status},
// zenitcast_llm_job_duration_seconds{task},
// zenitcast_worker_running_jobs,
// zenitcast_worker_deferred_jobs_total{task},
// zenitcast_worker_reclaimed_jobs_total{outcome} and
// zenitcast_worker_heartbeats_total{status}.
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
		runningJobs: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "zenitcast_worker_running_jobs", Help: "Number of jobs currently being executed by this worker.",
		}),
		deferredJobs: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "zenitcast_worker_deferred_jobs_total", Help: "LLM jobs deferred due to paused/rate-limited adapters.",
		}, []string{"task"}),
		reclaimedJobs: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "zenitcast_worker_reclaimed_jobs_total", Help: "Stuck LLM jobs reclaimed or failed after exceeding max deliveries.",
		}, []string{"outcome"}),
		heartbeats: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "zenitcast_worker_heartbeats_total", Help: "Worker heartbeat updates by outcome.",
		}, []string{"status"}),
	}
	if reg != nil {
		for _, c := range []prometheus.Collector{
			m.calls, m.callSeconds, m.jobs, m.jobSeconds,
			m.runningJobs, m.deferredJobs, m.reclaimedJobs, m.heartbeats,
		} {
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

func (m *Metrics) setRunning(n int) {
	if m == nil {
		return
	}
	m.runningJobs.Set(float64(n))
}

func (m *Metrics) observeDeferred(task string) {
	if m == nil {
		return
	}
	m.deferredJobs.WithLabelValues(task).Inc()
}

func (m *Metrics) observeReclaimed(outcome string) {
	if m == nil {
		return
	}
	m.reclaimedJobs.WithLabelValues(outcome).Inc()
}

func (m *Metrics) observeHeartbeat(ok bool) {
	if m == nil {
		return
	}
	status := "ok"
	if !ok {
		status = "error"
	}
	m.heartbeats.WithLabelValues(status).Inc()
}
