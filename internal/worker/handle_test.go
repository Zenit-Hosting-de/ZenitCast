package worker

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs/jobstest"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/llm"
)

// funcAdapter is an adapter whose Generate is a function.
type funcAdapter struct {
	id  string
	gen func(ctx context.Context, req llm.Request) llm.Result
}

func (a funcAdapter) ID() string { return a.id }
func (a funcAdapter) Generate(ctx context.Context, req llm.Request) llm.Result {
	return a.gen(ctx, req)
}
func (a funcAdapter) Health(context.Context) llm.Health { return llm.Health{Status: domain.HealthUp} }

// newJobWorker returns an idle worker whose adapters all use gen.
func newJobWorker(t *testing.T, gen func(ctx context.Context, req llm.Request) llm.Result, mod func(*Options)) (*Worker, *jobs.Queue) {
	t.Helper()
	rdb, prefix := jobstest.Redis(t)
	q := jobs.NewQueue(rdb, prefix)
	if err := q.EnsureGroups(context.Background()); err != nil {
		t.Fatal(err)
	}
	cfg := llm.Config{}
	cfg.ApplyDefaults()
	opts := Options{
		Queue: q, Config: func() llm.Config { return cfg }, ConsumerName: "w", ProbeTick: -1,
		AdapterFactory: func(ja jobs.JobAdapter, _ map[string]string) (llm.Adapter, error) {
			return funcAdapter{id: ja.ID, gen: gen}, nil
		},
	}
	if mod != nil {
		mod(&opts)
	}
	w, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	return w, q
}

func testJob() jobs.Job {
	return jobs.Job{ID: uuid.New(), Task: "drafts", Prompt: "p", Strategy: llm.StrategyPrimaryFallback,
		Adapters: []jobs.JobAdapter{{ID: "a", Config: llm.AdapterConfig{Enabled: true}}},
		Retry:    llm.RetryConfig{MaxAttempts: 1, Multiplier: 1}, EnqueuedAt: time.Now()}
}

// results returns the messages on the results stream.
func results(t *testing.T, q *jobs.Queue) []jobs.Message {
	t.Helper()
	ds, err := q.ConsumeMessages(context.Background(), "app", 100, 100*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	var out []jobs.Message
	for _, d := range ds {
		if d.Err != nil {
			t.Fatal(d.Err)
		}
		out = append(out, d.Message)
	}
	return out
}

func waiting(t *testing.T, q *jobs.Queue) int64 {
	t.Helper()
	st, err := q.Stats(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return st.Waiting
}

// Malformed stream entries are dropped (and so deleted, with any injected
// secrets); when the job id is readable the app learns that the job failed.
func TestHandleDropsMalformedJobs(t *testing.T) {
	id := uuid.New()
	tests := []struct {
		name       string
		values     []any
		wantFailed bool
	}{
		{"no payload", []any{"other", "x"}, false},
		{"undecodable payload", []any{"p", "{not json"}, false},
		{"readable id, bad field", []any{"p", `{"id":"` + id.String() + `","task":"drafts","env":{"a":{"TOKEN":"secret"}},"timeoutNs":"soon"}`}, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			w, q := newJobWorker(t, func(context.Context, llm.Request) llm.Result {
				calls.Add(1)
				return llm.Result{Status: llm.StatusSuccess, Text: "x"}
			}, nil)
			ctx := context.Background()
			if err := q.Redis().XAdd(ctx, &redis.XAddArgs{Stream: q.Keys().Jobs(), Values: tc.values}).Err(); err != nil {
				t.Fatal(err)
			}
			ds, err := q.Consume(ctx, "w", 1, time.Second)
			if err != nil || len(ds) != 1 || ds[0].Err == nil {
				t.Fatalf("deliveries %+v %v", ds, err)
			}
			w.handle(ctx, ds[0])
			if calls.Load() != 0 {
				t.Fatal("malformed job was run")
			}
			if n := waiting(t, q); n != 0 {
				t.Fatalf("%d entries left in the jobs stream", n)
			}
			msgs := results(t, q)
			if !tc.wantFailed {
				if len(msgs) != 0 {
					t.Fatalf("messages %+v", msgs)
				}
				return
			}
			if len(msgs) != 1 || msgs[0].JobID != id || msgs[0].Result == nil ||
				msgs[0].Result.Status != domain.JobFailed || !strings.Contains(msgs[0].Result.Error, "nicht gelesen") {
				t.Fatalf("messages %+v", msgs)
			}
		})
	}
}

func TestExecuteFailures(t *testing.T) {
	block := func(ctx context.Context, _ llm.Request) llm.Result {
		<-ctx.Done()
		return llm.Result{Status: llm.StatusTimeout, Err: ctx.Err()}
	}
	tests := []struct {
		name    string
		mod     func(j *jobs.Job)
		want    string
		maxTime time.Duration
	}{
		{"invalid schema", func(j *jobs.Job) { j.Schema = json.RawMessage(`{"type": 5}`) }, "Ungültiges Antwort-Schema", time.Second},
		{"job timeout", func(j *jobs.Job) { j.Timeout = 200 * time.Millisecond }, "", 5 * time.Second},
		{"disabled adapter", func(j *jobs.Job) { j.Adapters[0].Config.Enabled = false }, "deaktiviert", time.Second},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w, _ := newJobWorker(t, block, nil)
			j := testJob()
			tc.mod(&j)
			start := time.Now()
			res, _ := w.Execute(context.Background(), j)
			if el := time.Since(start); el > tc.maxTime {
				t.Fatalf("took %s", el)
			}
			if res == nil || res.Status != domain.JobFailed || res.JobID != j.ID || !strings.Contains(res.Error, tc.want) {
				t.Fatalf("result %+v", res)
			}
		})
	}
}

// A job interrupted by shutdown is neither answered nor acknowledged, so
// another worker reclaims it; a reclaimed job then runs normally.
func TestShutdownLeavesJobForReclaim(t *testing.T) {
	started := make(chan struct{}, 1)
	var calls atomic.Int32
	gen := func(ctx context.Context, _ llm.Request) llm.Result {
		if calls.Add(1) == 1 {
			started <- struct{}{}
			<-ctx.Done()
			return llm.Result{Status: llm.StatusFailed, Err: ctx.Err()}
		}
		return llm.Result{Status: llm.StatusSuccess, Text: "fertig"}
	}
	w, q := newJobWorker(t, gen, func(o *Options) { o.ReclaimIdle = 50 * time.Millisecond })
	ctx := context.Background()
	j := testJob()
	if err := q.Publish(ctx, j); err != nil {
		t.Fatal(err)
	}
	ds, err := q.Consume(ctx, "w", 1, time.Second)
	if err != nil || len(ds) != 1 {
		t.Fatalf("deliveries %+v %v", ds, err)
	}
	sctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); w.handle(sctx, ds[0]) }()
	<-started
	cancel()
	<-done
	for _, m := range results(t, q) {
		if m.Kind != jobs.KindStarted {
			t.Fatalf("message after shutdown: %+v", m)
		}
	}
	if st, _ := q.Stats(ctx); st.Pending != 1 {
		t.Fatalf("interrupted job not pending: %+v", st)
	}

	time.Sleep(100 * time.Millisecond)
	w.reclaimOnce(ctx)
	w.wg.Wait()
	var res *jobs.Result
	for _, m := range results(t, q) {
		if m.Kind == jobs.KindResult {
			res = m.Result
		}
	}
	if res == nil || res.Status != domain.JobDone || res.Text != "fertig" {
		t.Fatalf("result after reclaim %+v", res)
	}
	if n := waiting(t, q); n != 0 {
		t.Fatalf("reclaimed job not removed (%d entries)", n)
	}
}

func TestLimiter(t *testing.T) {
	var maxN atomic.Int32
	maxN.Store(1)
	l := newLimiter(func() int { return int(maxN.Load()) })
	ctx := context.Background()
	if !l.acquire(ctx) {
		t.Fatal("first acquire failed")
	}

	// At the limit, acquire waits for a release.
	got := make(chan bool, 1)
	go func() { got <- l.acquire(ctx) }()
	select {
	case <-got:
		t.Fatal("acquire beyond the limit")
	case <-time.After(100 * time.Millisecond):
	}
	l.release()
	select {
	case ok := <-got:
		if !ok {
			t.Fatal("acquire after release failed")
		}
	case <-time.After(time.Second):
		t.Fatal("release did not wake the waiter")
	}

	// A canceled context ends the wait.
	cctx, cancel := context.WithCancel(ctx)
	go func() { got <- l.acquire(cctx) }()
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case ok := <-got:
		if ok {
			t.Fatal("acquire succeeded on a canceled context")
		}
	case <-time.After(time.Second):
		t.Fatal("cancel did not end the wait")
	}

	// A raised maximum is picked up without a release.
	go func() { got <- l.acquire(ctx) }()
	time.Sleep(50 * time.Millisecond)
	maxN.Store(2)
	select {
	case ok := <-got:
		if !ok {
			t.Fatal("acquire failed")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("raised maximum not picked up")
	}
	l.mu.Lock()
	running := l.running
	l.mu.Unlock()
	if running != 2 {
		t.Fatalf("running = %d, want 2", running)
	}
}
