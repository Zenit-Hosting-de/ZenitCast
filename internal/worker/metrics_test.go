package worker

import (
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/redis/go-redis/v9"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/llm"
)

func metricValue(t *testing.T, reg *prometheus.Registry, name string, labels map[string]string) float64 {
	t.Helper()
	mfs, err := reg.Gather()
	if err != nil {
		t.Fatalf("Gather: %v", err)
	}
	for _, mf := range mfs {
		if mf.GetName() != name {
			continue
		}
		for _, m := range mf.GetMetric() {
			if matchLabels(m.GetLabel(), labels) {
				switch mf.GetType() {
				case dto.MetricType_COUNTER:
					return m.GetCounter().GetValue()
				case dto.MetricType_GAUGE:
					return m.GetGauge().GetValue()
				}
			}
		}
	}
	t.Fatalf("metric %s with labels %v not found", name, labels)
	return 0
}

func matchLabels(got []*dto.LabelPair, want map[string]string) bool {
	if len(got) != len(want) {
		return false
	}
	for _, lp := range got {
		if want[lp.GetName()] != lp.GetValue() {
			return false
		}
	}
	return true
}

func TestWorkerAutopilotMetricsAndStatus(t *testing.T) {
	reg := prometheus.NewRegistry()
	m, err := NewMetrics(reg)
	if err != nil {
		t.Fatalf("NewMetrics: %v", err)
	}

	m.setRunning(2)
	m.observeDeferred(domain.TaskDrafts)
	m.observeReclaimed("reclaimed")
	m.observeReclaimed("exceeded")
	m.observeHeartbeat(true)
	m.observeHeartbeat(false)

	if got := metricValue(t, reg, "zenitcast_worker_running_jobs", nil); got != 2 {
		t.Fatalf("runningJobs = %v, want 2", got)
	}
	if got := metricValue(t, reg, "zenitcast_worker_deferred_jobs_total", map[string]string{"task": domain.TaskDrafts}); got != 1 {
		t.Fatalf("deferredJobs = %v, want 1", got)
	}
	if got := metricValue(t, reg, "zenitcast_worker_reclaimed_jobs_total", map[string]string{"outcome": "reclaimed"}); got != 1 {
		t.Fatalf("reclaimed = %v, want 1", got)
	}
	if got := metricValue(t, reg, "zenitcast_worker_reclaimed_jobs_total", map[string]string{"outcome": "exceeded"}); got != 1 {
		t.Fatalf("exceeded = %v, want 1", got)
	}
	if got := metricValue(t, reg, "zenitcast_worker_heartbeats_total", map[string]string{"status": "ok"}); got != 1 {
		t.Fatalf("heartbeats ok = %v, want 1", got)
	}
	if got := metricValue(t, reg, "zenitcast_worker_heartbeats_total", map[string]string{"status": "error"}); got != 1 {
		t.Fatalf("heartbeats error = %v, want 1", got)
	}

	// Verify Worker.Status() telemetry without any database dependency.
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	q := jobs.NewQueue(rdb, "zc:test:")
	w, err := New(Options{
		Queue:        q,
		Config:       func() llm.Config { return llm.Config{} },
		Presets:      &llm.PresetRegistry{},
		ConsumerName: "worker-telemetry",
		Metrics:      m,
	})
	if err != nil {
		t.Fatalf("worker.New: %v", err)
	}
	w.completedJobs.Add(3)
	w.failedJobs.Add(1)
	w.deferredJobs.Add(2)
	w.reclaimedJobs.Add(1)
	now := time.Now().UTC()
	w.hbMu.Lock()
	w.lastHeartbeat = &now
	w.hbMu.Unlock()

	st := w.Status()
	if st.ConsumerName != "worker-telemetry" || st.CompletedJobs != 3 || st.FailedJobs != 1 ||
		st.DeferredJobs != 2 || st.ReclaimedJobs != 1 || st.LastHeartbeatAt == nil {
		t.Fatalf("unexpected worker status: %+v", st)
	}
}
