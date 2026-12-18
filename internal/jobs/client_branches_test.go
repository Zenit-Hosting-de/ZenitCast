package jobs_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/llm"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
)

// switchableConfig is an "llm" configuration that a test can change while
// a client uses it.
type switchableConfig struct {
	mu  sync.Mutex
	cfg llm.Config
}

func (s *switchableConfig) get() llm.Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg
}

func (s *switchableConfig) set(cfg llm.Config) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cfg = cfg
}

// noAdapterConfig routes every task to no adapter.
func noAdapterConfig() llm.Config {
	cfg := llm.Config{Adapters: map[string]llm.AdapterConfig{}}
	cfg.ApplyDefaults()
	cfg.Routing.Default.Adapters = nil
	return cfg
}

func TestNewClientRequiresOptions(t *testing.T) {
	if _, err := jobs.NewClient(jobs.ClientOptions{}); err == nil {
		t.Fatal("client without queue, store and config accepted")
	}
}

func TestEnqueueSpecValidation(t *testing.T) {
	ctx := context.Background()
	c, q, st := newClient(t)
	tests := []struct {
		name    string
		spec    jobs.Spec
		wantErr error // nil: any error
	}{
		{name: "no task", spec: jobs.Spec{Prompt: "p"}},
		{name: "invalid schema", spec: jobs.Spec{Task: "drafts", Schema: json.RawMessage(`{"type":42}`)}},
		{name: "invalid raw correlation", spec: jobs.Spec{Task: "drafts", Correlation: json.RawMessage(`{bad`)}},
		{name: "invalid byte correlation", spec: jobs.Spec{Task: "drafts", Correlation: []byte(`{bad`)}},
		{name: "unmarshalable correlation", spec: jobs.Spec{Task: "drafts", Correlation: map[string]any{"f": func() {}}}},
		{name: "route without adapters", spec: jobs.Spec{Task: "drafts", Route: &llm.RouteConfig{Strategy: llm.StrategyFanOut}},
			wantErr: jobs.ErrNoAdapters},
	}
	before, err := st.ListLLMJobs(ctx, store.LLMJobFilter{Limit: 100})
	must(t, err)
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			row, err := c.EnqueueSpec(ctx, tc.spec)
			if err == nil || row != nil {
				t.Fatalf("EnqueueSpec = %+v, %v; want error", row, err)
			}
			if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
		})
	}
	// Rejected specs leave neither a row nor a queue entry behind.
	after, err := st.ListLLMJobs(ctx, store.LLMJobFilter{Limit: 100})
	must(t, err)
	if len(after) != len(before) {
		t.Fatalf("rejected specs created %d rows", len(after)-len(before))
	}
	if s, _ := q.Stats(ctx); s.Waiting != 0 || s.Delayed != 0 {
		t.Fatalf("rejected specs were queued: %+v", s)
	}
}

func TestEnqueueSpecOptions(t *testing.T) {
	ctx := context.Background()
	c, q, _ := newClient(t)
	tests := []struct {
		name     string
		spec     jobs.Spec
		wantCorr string
		check    func(t *testing.T, job jobs.Job)
	}{
		{name: "raw correlation kept as is", wantCorr: `{"a":1}`,
			spec: jobs.Spec{Task: "drafts", Correlation: json.RawMessage(`{"a":1}`)}},
		{name: "byte correlation kept as is", wantCorr: `[1,2]`,
			spec: jobs.Spec{Task: "drafts", Correlation: []byte(`[1,2]`)}},
		{name: "empty raw correlation is none", wantCorr: ``,
			spec: jobs.Spec{Task: "drafts", Correlation: json.RawMessage{}}},
		{name: "route override with unknown adapter",
			spec: jobs.Spec{Task: "drafts", ExpectJSON: true, Timeout: time.Minute,
				Route: &llm.RouteConfig{Strategy: llm.StrategyFanOut, Adapters: []string{"ghost", "agy"}}},
			check: func(t *testing.T, job jobs.Job) {
				if job.Strategy != llm.StrategyFanOut || len(job.Adapters) != 2 || job.Adapters[0].ID != "ghost" ||
					job.Adapters[0].Preset != nil || job.Adapters[1].Preset == nil || !job.ExpectJSON || job.Timeout != time.Minute {
					t.Fatalf("job = %+v", job)
				}
				if _, ok := job.Env["ghost"]; ok {
					t.Fatal("secrets for an unknown adapter")
				}
			}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			row, err := c.EnqueueSpec(ctx, tc.spec)
			must(t, err)
			if string(row.Correlation) != tc.wantCorr {
				t.Fatalf("correlation = %q, want %q", row.Correlation, tc.wantCorr)
			}
			ds, err := q.Consume(ctx, "w", 1, time.Second)
			if err != nil || len(ds) != 1 || ds[0].Job.ID != row.ID {
				t.Fatalf("consume = %+v, %v", ds, err)
			}
			must(t, q.Ack(ctx, ds[0].StreamID))
			if tc.check != nil {
				tc.check(t, ds[0].Job)
			}
		})
	}
}

// A delayed job goes to the delayed set, not to the jobs stream.
func TestEnqueueDelayed(t *testing.T) {
	ctx := context.Background()
	c, q, _ := newClient(t)
	_, err := c.EnqueueSpec(ctx, jobs.Spec{Task: "drafts", Prompt: "p", Delay: time.Hour})
	must(t, err)
	if s, _ := q.Stats(ctx); s.Waiting != 0 || s.Delayed != 1 {
		t.Fatalf("stats = %+v, want one delayed job", s)
	}
}

// When Redis is unreachable the row must not stay QUEUED (it would never be
// processed): it is marked FAILED with a readable error.
func TestEnqueuePublishFailureMarksJobFailed(t *testing.T) {
	ctx := context.Background()
	st := storetest.New(t)
	dead := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", DialTimeout: 100 * time.Millisecond, MaxRetries: -1})
	t.Cleanup(func() { _ = dead.Close() })
	c, _, _ := newClientOn(t, jobs.NewQueue(dead, "zcdead:"), st)
	for _, delay := range []time.Duration{0, time.Hour} {
		row, err := c.EnqueueSpec(ctx, jobs.Spec{Task: "drafts", Prompt: "p", Delay: delay})
		if err == nil || row == nil {
			t.Fatalf("delay %v: EnqueueSpec = %+v, %v; want publish error with row", delay, row, err)
		}
		if row.Status != domain.JobFailed {
			t.Fatalf("delay %v: returned row status = %s", delay, row.Status)
		}
		got, err := st.GetLLMJob(ctx, row.ID)
		must(t, err)
		var res jobs.StoredResult
		must(t, json.Unmarshal(got.Result, &res))
		if got.Status != domain.JobFailed || !strings.Contains(res.Error, "Warteschlange") {
			t.Fatalf("delay %v: stored job = %+v (%+v)", delay, got, res)
		}
	}
}

// A failing secrets lookup does not block the job; it runs without the
// injected environment.
func TestEnqueueSecretsError(t *testing.T) {
	ctx := context.Background()
	q := newQueue(t)
	c, err := jobs.NewClient(jobs.ClientOptions{Queue: q, Store: storetest.New(t), Config: testConfig,
		Secrets: func(context.Context, string) (map[string]string, error) { return nil, errors.New("vault locked") }})
	must(t, err)
	row, err := c.Enqueue(ctx, "drafts", "p", nil, nil)
	must(t, err)
	ds, err := q.Consume(ctx, "w", 1, time.Second)
	if err != nil || len(ds) != 1 || ds[0].Job.ID != row.ID || ds[0].Job.Env != nil {
		t.Fatalf("consume = %+v, %v", ds, err)
	}
}

// A stored request that cannot be decoded is reported and the job is not
// requeued.
func TestRetryCorruptStoredRequest(t *testing.T) {
	ctx := context.Background()
	c, _, st := newClient(t)
	row := &domain.LLMJob{Task: "drafts", Status: domain.JobFailed, Strategy: "primary-fallback", Request: json.RawMessage(`[1]`)}
	must(t, st.CreateLLMJob(ctx, row))
	if _, err := c.Retry(ctx, row.ID); err == nil || !strings.Contains(err.Error(), "stored request") {
		t.Fatalf("retry err = %v", err)
	}
	if got, _ := st.GetLLMJob(ctx, row.ID); got.Status != domain.JobFailed {
		t.Fatalf("status = %s", got.Status)
	}
}

// Recovery of jobs whose task routes to no adapter fails them with a
// message instead of publishing an unrunnable job; a corrupt stored request
// is reported.
func TestRecoverLostEdgeCases(t *testing.T) {
	ctx := context.Background()
	sc := &switchableConfig{cfg: noAdapterConfig()}
	q, st := newQueue(t), storetest.New(t)
	c, err := jobs.NewClient(jobs.ClientOptions{Queue: q, Store: st, Config: sc.get})
	must(t, err)
	old := time.Now().Add(-time.Hour)
	mk := func(status domain.LLMJobStatus, req string) uuid.UUID {
		t.Helper()
		row := &domain.LLMJob{Task: "drafts", Status: status, Strategy: "primary-fallback", Request: json.RawMessage(req), CreatedAt: old}
		must(t, st.CreateLLMJob(ctx, row))
		return row.ID
	}
	noRoute := mk(domain.JobRunning, `{"prompt":"p","adapters":["claude"]}`)
	corrupt := mk(domain.JobQueued, `[1]`)

	if n, err := c.RecoverLost(ctx, 0); err != nil || n != 0 {
		t.Fatalf("first scan: %d %v", n, err)
	}
	n, err := c.RecoverLost(ctx, 0)
	if n != 0 || err == nil || !strings.Contains(err.Error(), corrupt.String()) {
		t.Fatalf("second scan: %d %v; want error for the corrupt job only", n, err)
	}
	if strings.Contains(err.Error(), noRoute.String()) {
		t.Fatalf("job without route reported as error: %v", err)
	}
	got, err := st.GetLLMJob(ctx, noRoute)
	must(t, err)
	var res jobs.StoredResult
	_ = json.Unmarshal(got.Result, &res)
	if got.Status != domain.JobFailed || !strings.Contains(res.Error, "kein Adapter") {
		t.Fatalf("job without route = %+v (%+v)", got, res)
	}
	if s, _ := q.Stats(ctx); s.Waiting != 0 {
		t.Fatalf("unrunnable job published: %+v", s)
	}
}

// RunRecovery scans right away and stops with its context.
func TestRunRecoveryStops(t *testing.T) {
	c, _, _ := newClient(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		c.RunRecovery(ctx, jobs.RecoveryOptions{Interval: 10 * time.Millisecond})
		close(done)
	}()
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("RunRecovery did not stop")
	}
}

func TestEnqueueSpecBeforePublishHook(t *testing.T) {
	ctx := context.Background()
	c, q, st := newClient(t)
	var calledWith uuid.UUID
	row, err := c.EnqueueSpec(ctx, jobs.Spec{
		Task: "drafts", Prompt: "p",
		BeforePublish: func(ctx context.Context, job *domain.LLMJob) error {
			calledWith = job.ID
			// Job row must already exist in the store.
			if _, err := st.GetLLMJob(ctx, job.ID); err != nil {
				return err
			}
			// Nothing may be published yet.
			if s, _ := q.Stats(ctx); s.Waiting != 0 {
				return errors.New("job already published before hook returned")
			}
			return nil
		},
	})
	must(t, err)
	if calledWith != row.ID {
		t.Fatalf("hook job = %s, want %s", calledWith, row.ID)
	}
	if s, _ := q.Stats(ctx); s.Waiting != 1 {
		t.Fatalf("waiting = %d, want 1", s.Waiting)
	}

	hookErr := errors.New("fk failed")
	failed, err := c.EnqueueSpec(ctx, jobs.Spec{
		Task: "drafts", Prompt: "p",
		BeforePublish: func(context.Context, *domain.LLMJob) error { return hookErr },
	})
	if !errors.Is(err, hookErr) || failed == nil || failed.Status != domain.JobFailed {
		t.Fatalf("failed hook: row=%+v err=%v", failed, err)
	}
	if s, _ := q.Stats(ctx); s.Waiting != 1 {
		t.Fatalf("failed hook published job: %+v", s)
	}
}

func TestEnqueueSecretsRevocationAndTimestamp(t *testing.T) {
	ctx := context.Background()
	q := newQueue(t)
	c, err := jobs.NewClient(jobs.ClientOptions{
		Queue: q, Store: storetest.New(t), Config: testConfig,
		Secrets: func(context.Context, string) (map[string]string, error) { return nil, nil },
	})
	must(t, err)
	before := time.Now().UTC().Add(-time.Second)
	row, err := c.Enqueue(ctx, "drafts", "p", nil, nil)
	must(t, err)
	ds, err := q.Consume(ctx, "w", 1, time.Second)
	if err != nil || len(ds) != 1 || ds[0].Job.ID != row.ID {
		t.Fatalf("consume = %+v, %v", ds, err)
	}
	for _, aid := range []string{"claude", "agy"} {
		env, ok := ds[0].Job.Env[aid]
		if !ok || len(env) != 0 {
			t.Fatalf("expected explicit empty map for revoked secret %q, got ok=%v env=%v (full=%+v)", aid, ok, env, ds[0].Job.Env)
		}
		at := ds[0].Job.EnvAt[aid]
		if at.Before(before) {
			t.Fatalf("expected EnvAt[%q] >= %v, got %v", aid, before, at)
		}
	}
}
