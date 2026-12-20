package jobs_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs"
)

func resultMsg(id uuid.UUID, status domain.LLMJobStatus) jobs.Message {
	return jobs.Message{Kind: jobs.KindResult, JobID: id,
		Result: &jobs.Result{JobID: id, Task: "ideas", Status: status, Text: "x"}}
}

// A failing handler is retried up to HandlerAttempts times; once it
// succeeded or gave up, the job is marked handled and a redelivery does not
// run it again. A panic counts as a failure and does not crash the consumer.
func TestResultHandlerRetries(t *testing.T) {
	tests := []struct {
		name      string
		attempts  int
		failFirst int  // handler fails this many calls, then succeeds
		panics    bool // failures panic instead of returning an error
		wantCalls int
	}{
		{"succeeds first time", 3, 0, false, 1},
		{"succeeds on retry", 3, 2, false, 3},
		{"gives up after attempts", 3, 10, false, 3},
		{"panic is recovered and retried", 2, 1, true, 2},
		{"zero attempts means one", 0, 10, false, 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			c, q, st := newClient(t)
			row, err := c.Enqueue(ctx, "ideas", "p", nil, nil)
			must(t, err)
			rc := jobs.NewResultConsumer(q, st, nil)
			rc.HandlerAttempts = tc.attempts
			rc.HandlerBackoff = time.Millisecond
			var calls atomic.Int32
			rc.Register("ideas", func(context.Context, domain.LLMJob, jobs.Result) error {
				n := int(calls.Add(1))
				if n <= tc.failFirst {
					if tc.panics {
						panic("boom")
					}
					return errors.New("handler failed")
				}
				return nil
			})
			msg := resultMsg(row.ID, domain.JobDone)
			must(t, rc.Handle(ctx, msg))
			if got := int(calls.Load()); got != tc.wantCalls {
				t.Fatalf("handler calls = %d, want %d", got, tc.wantCalls)
			}
			// Handled (also after giving up): a redelivery is a no-op.
			must(t, rc.Handle(ctx, msg))
			if got := int(calls.Load()); got != tc.wantCalls {
				t.Fatalf("handler calls after redelivery = %d, want %d", got, tc.wantCalls)
			}
		})
	}
}

// A shutdown between handler retries gives the lease up and reports an
// error, so the message stays pending and the next delivery runs the
// handler again instead of waiting for the lease to expire.
func TestResultHandlerShutdownBetweenRetries(t *testing.T) {
	c, q, st := newClient(t)
	row, err := c.Enqueue(context.Background(), "ideas", "p", nil, nil)
	must(t, err)
	rc := jobs.NewResultConsumer(q, st, nil)
	rc.HandlerBackoff = time.Hour // would block if the shutdown were ignored
	ctx, cancel := context.WithCancel(context.Background())
	var calls atomic.Int32
	rc.Register("ideas", func(context.Context, domain.LLMJob, jobs.Result) error {
		if calls.Add(1) == 1 {
			cancel()
			return errors.New("transient")
		}
		return nil
	})
	msg := resultMsg(row.ID, domain.JobDone)
	err = rc.Handle(ctx, msg)
	if err == nil || !strings.Contains(err.Error(), "interrupted") {
		t.Fatalf("Handle during shutdown = %v, want interrupted error", err)
	}
	if n := calls.Load(); n != 1 {
		t.Fatalf("handler calls during shutdown = %d, want 1", n)
	}
	// The lease was released: a redelivery runs the handler right away.
	must(t, rc.Handle(context.Background(), msg))
	if n := calls.Load(); n != 2 {
		t.Fatalf("handler calls after redelivery = %d, want 2", n)
	}
	must(t, rc.Handle(context.Background(), msg))
	if n := calls.Load(); n != 2 {
		t.Fatalf("handler ran again after it was handled: %d", n)
	}
}

// Handle's edge cases: malformed or unknown messages, non-final statuses
// and results for unknown jobs.
func TestHandleEdgeCases(t *testing.T) {
	ctx := context.Background()
	c, q, st := newClient(t)
	rc := jobs.NewResultConsumer(q, st, nil)
	var calls atomic.Int32
	rc.Register("ideas", func(context.Context, domain.LLMJob, jobs.Result) error {
		calls.Add(1)
		return nil
	})

	if err := rc.Handle(ctx, jobs.Message{Kind: jobs.KindResult, JobID: uuid.New()}); err == nil {
		t.Fatal("result message without result accepted")
	}
	must(t, rc.Handle(ctx, jobs.Message{Kind: "bogus", JobID: uuid.New()}))
	// Unknown jobs: started/deferred/result are ignored (no error, so the
	// message is acknowledged instead of retried forever).
	unknown := uuid.New()
	must(t, rc.Handle(ctx, jobs.Message{Kind: jobs.KindStarted, JobID: unknown}))
	must(t, rc.Handle(ctx, jobs.Message{Kind: jobs.KindDeferred, JobID: unknown}))
	must(t, rc.Handle(ctx, resultMsg(unknown, domain.JobDone)))
	if calls.Load() != 0 {
		t.Fatal("handler ran for an unknown job")
	}

	// A result with a non-final status is stored as FAILED.
	row, err := c.Enqueue(ctx, "ideas", "p", nil, nil)
	must(t, err)
	must(t, rc.Handle(ctx, resultMsg(row.ID, domain.JobRunning)))
	j, err := st.GetLLMJob(ctx, row.ID)
	must(t, err)
	if j.Status != domain.JobFailed || j.FinishedAt == nil {
		t.Fatalf("job = %+v, want FAILED", j)
	}
	if calls.Load() != 1 {
		t.Fatalf("handler calls = %d, want 1", calls.Load())
	}
	// A late "started" for a final job does not move it back to RUNNING.
	must(t, rc.Handle(ctx, jobs.Message{Kind: jobs.KindStarted, JobID: row.ID}))
	if j, _ := st.GetLLMJob(ctx, row.ID); j.Status != domain.JobFailed {
		t.Fatalf("status after late started = %s", j.Status)
	}
}

// Run acknowledges malformed entries (they can never succeed) and leaves a
// message whose handler fails to persist pending, so it is not lost.
func TestRunAcksMalformedAndKeepsFailedPending(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c, q, st := newClient(t)
	row, err := c.Enqueue(ctx, "ideas", "p", nil, nil)
	must(t, err)
	rdb := q.Redis()
	results := q.Keys().Results()
	must(t, rdb.XAdd(ctx, &redis.XAddArgs{Stream: results, Values: []any{"p", "{not json"}}).Err())
	must(t, rdb.XAdd(ctx, &redis.XAddArgs{Stream: results, Values: []any{"other", "x"}}).Err())
	// A result message without result cannot be persisted: stays pending.
	must(t, q.PublishMessage(ctx, jobs.Message{Kind: jobs.KindResult, JobID: row.ID}))
	// A valid one is processed and deleted.
	must(t, q.PublishMessage(ctx, resultMsg(row.ID, domain.JobDone)))

	rc := jobs.NewResultConsumer(q, st, nil)
	done := make(chan struct{})
	go func() { _ = rc.Run(ctx); close(done) }()
	waitFor(t, func() bool {
		j, err := st.GetLLMJob(ctx, row.ID)
		return err == nil && j.Status == domain.JobDone
	})
	waitFor(t, func() bool { n, _ := rdb.XLen(ctx, results).Result(); return n == 1 })
	p, err := rdb.XPending(ctx, results, jobs.AppGroup).Result()
	must(t, err)
	if p.Count != 1 {
		t.Fatalf("pending results = %d, want 1 (the unpersistable message)", p.Count)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
}

// ApplyState covers the state transitions of llm_adapter_state.
func TestApplyStateTransitions(t *testing.T) {
	ctx := context.Background()
	_, _, st := newClient(t)
	until := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	probed := time.Now().Add(-time.Minute).UTC().Truncate(time.Second)
	tests := []struct {
		name    string
		seed    []jobs.AdapterStateUpdate
		update  jobs.AdapterStateUpdate
		missing bool
		check   func(t *testing.T, s *domain.AdapterState)
	}{
		{name: "no adapter is ignored", update: jobs.AdapterStateUpdate{Health: domain.HealthUp}, missing: true},
		{name: "no health is ignored", update: jobs.AdapterStateUpdate{Adapter: "a", Version: "1"}, missing: true},
		{name: "health only", update: jobs.AdapterStateUpdate{Adapter: "a", Health: domain.HealthUp, ProbedAt: &probed},
			check: func(t *testing.T, s *domain.AdapterState) {
				if s.Health != domain.HealthUp || s.LastProbeAt == nil || !s.LastProbeAt.Equal(probed) {
					t.Fatalf("state = %+v", s)
				}
			}},
		{name: "version on a new adapter",
			update: jobs.AdapterStateUpdate{Adapter: "a", Health: domain.HealthUp, Version: "1.2"},
			check: func(t *testing.T, s *domain.AdapterState) {
				if s.InstalledVersion != "1.2" || s.Health != domain.HealthUp {
					t.Fatalf("state = %+v", s)
				}
			}},
		{name: "clear version keeps pause out",
			seed: []jobs.AdapterStateUpdate{
				{Adapter: "a", Health: domain.HealthUp, Version: "1.2"},
				{Adapter: "a", Health: domain.HealthPaused, PausedUntil: &until, Reason: "limit"},
			},
			update: jobs.AdapterStateUpdate{Adapter: "a", Health: domain.HealthDisabled, ClearVersion: true},
			check: func(t *testing.T, s *domain.AdapterState) {
				if s.InstalledVersion != "" || s.Health != domain.HealthDisabled || s.PausedUntil != nil || s.PauseReason != "" {
					t.Fatalf("state = %+v", s)
				}
			}},
		{name: "pause with version keeps both",
			update: jobs.AdapterStateUpdate{Adapter: "a", Health: domain.HealthPaused, Version: "2.0", PausedUntil: &until,
				Reason: "limit", ProbedAt: &probed},
			check: func(t *testing.T, s *domain.AdapterState) {
				if s.InstalledVersion != "2.0" || s.Health != domain.HealthPaused || s.PausedUntil == nil ||
					!s.PausedUntil.Equal(until) || s.PauseReason != "limit" || s.LastProbeAt == nil {
					t.Fatalf("state = %+v", s)
				}
			}},
	}
	for i, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// A fresh adapter id per case keeps the cases independent.
			id := "adapter-" + uuid.NewString()[:8] + "-" + string(rune('a'+i))
			for _, u := range tc.seed {
				u.Adapter = id
				must(t, jobs.ApplyState(ctx, st, u))
			}
			u := tc.update
			if u.Adapter != "" {
				u.Adapter = id
			}
			must(t, jobs.ApplyState(ctx, st, u))
			s, err := st.GetAdapterState(ctx, id)
			if tc.missing {
				if err == nil {
					t.Fatalf("state written: %+v", s)
				}
				return
			}
			must(t, err)
			tc.check(t, s)
		})
	}
}

// Commands may carry secrets (credential archives, tokens): they are
// deleted from the control stream as soon as they were read. Malformed
// entries are reported, not dropped silently.
func TestConsumeCommandsDeletesEntries(t *testing.T) {
	ctx := context.Background()
	q := newQueue(t)
	must(t, q.SendCommand(ctx, jobs.Command{ID: "c1", Type: "probe", Adapter: "claude", Env: map[string]string{"TOKEN": "s"}}))
	must(t, q.Redis().XAdd(ctx, &redis.XAddArgs{Stream: q.Keys().Control(), Values: []any{"p", "{bad"}}).Err())
	ds, err := q.ConsumeCommands(ctx, "w", time.Second)
	must(t, err)
	if len(ds) != 2 || ds[0].Err != nil || ds[0].Command.Env["TOKEN"] != "s" || ds[0].Command.SentAt.IsZero() || ds[1].Err == nil {
		t.Fatalf("commands = %+v", ds)
	}
	if n, _ := q.Redis().XLen(ctx, q.Keys().Control()).Result(); n != 0 {
		t.Fatalf("control stream still holds %d entries (secrets left in Redis)", n)
	}
	ds, err = q.ConsumeCommands(ctx, "w", 50*time.Millisecond)
	if err != nil || len(ds) != 0 {
		t.Fatalf("second read = %+v, %v", ds, err)
	}
}

func TestSessionEventsAndMeta(t *testing.T) {
	ctx := context.Background()
	q := newQueue(t)
	if _, err := q.SessionMeta(ctx, "nope"); !errors.Is(err, jobs.ErrUnknownSession) {
		t.Fatalf("unknown session err = %v", err)
	}
	meta := jobs.SessionMeta{ID: "s1", Adapter: "claude", Actor: "admin", StartedAt: time.Now().UTC().Truncate(time.Second)}
	must(t, q.SaveSessionMeta(ctx, meta))
	got, err := q.SessionMeta(ctx, "s1")
	if err != nil || got.Adapter != "claude" || !got.StartedAt.Equal(meta.StartedAt) {
		t.Fatalf("meta = %+v, %v", got, err)
	}
	if ttl, _ := q.Redis().TTL(ctx, q.Keys().SessionMeta("s1")).Result(); ttl <= 0 || ttl > jobs.SessionTTL {
		t.Fatalf("meta ttl = %v", ttl)
	}

	evs, last, err := q.ReadSessionEvents(ctx, "s1", "", 10*time.Millisecond)
	if err != nil || len(evs) != 0 || last != "0" {
		t.Fatalf("empty read = %v %q %v", evs, last, err)
	}
	must(t, q.AppendSessionEvent(ctx, "s1", jobs.SessionEvent{Type: jobs.EventOutput, Text: "a"}))
	must(t, q.Redis().XAdd(ctx, &redis.XAddArgs{Stream: q.Keys().Session("s1"), Values: []any{"p", "{bad"}}).Err())
	must(t, q.AppendSessionEvent(ctx, "s1", jobs.SessionEvent{Type: jobs.EventExit, Code: 3}))
	evs, last, err = q.ReadSessionEvents(ctx, "s1", "0", 0)
	if err != nil || len(evs) != 2 || evs[0].Text != "a" || evs[1].Code != 3 {
		t.Fatalf("events = %+v, %v", evs, err)
	}
	// Reading on from the last id (which is the malformed-skipping tail)
	// returns nothing new.
	evs, last2, err := q.ReadSessionEvents(ctx, "s1", last, 10*time.Millisecond)
	if err != nil || len(evs) != 0 || last2 != last {
		t.Fatalf("read after last = %+v %q %v", evs, last2, err)
	}
	if ttl, _ := q.Redis().TTL(ctx, q.Keys().Session("s1")).Result(); ttl <= 0 {
		t.Fatalf("session stream has no expiry: %v", ttl)
	}

	must(t, q.AddRunningSession(ctx, "s1"))
	must(t, q.AddRunningSession(ctx, "s2"))
	must(t, q.RemoveRunningSession(ctx, "s1"))
	if ss, err := q.RunningSessions(ctx); err != nil || len(ss) != 1 || ss[0] != "s2" {
		t.Fatalf("running sessions = %v %v", ss, err)
	}
}

func TestWorkerHeartbeat(t *testing.T) {
	ctx := context.Background()
	q := newQueue(t)
	if alive, err := q.WorkerAlive(ctx); err != nil || alive {
		t.Fatalf("alive before heartbeat = %v %v", alive, err)
	}
	if id, err := q.WorkerID(ctx); err != nil || id != "" {
		t.Fatalf("worker id before heartbeat = %q %v", id, err)
	}
	must(t, q.SetWorkerAlive(ctx, "w/1/now", 200*time.Millisecond))
	if alive, _ := q.WorkerAlive(ctx); !alive {
		t.Fatal("not alive after heartbeat")
	}
	if id, _ := q.WorkerID(ctx); id != "w/1/now" {
		t.Fatalf("worker id = %q", id)
	}
	// ClearWorkerAlive must not remove a heartbeat held by another worker.
	must(t, q.ClearWorkerAlive(ctx, "other-worker"))
	if id, _ := q.WorkerID(ctx); id != "w/1/now" {
		t.Fatalf("wrong worker cleared heartbeat: %q", id)
	}
	must(t, q.ClearWorkerAlive(ctx, "w/1/now"))
	if alive, _ := q.WorkerAlive(ctx); alive {
		t.Fatal("heartbeat not cleared by matching owner")
	}
	must(t, q.SetWorkerAlive(ctx, "w/1/exp", 150*time.Millisecond))
	waitFor(t, func() bool { alive, _ := q.WorkerAlive(ctx); return !alive })
}

func TestReclaimMessagesFromCursorAndPoisonDrop(t *testing.T) {
	ctx := context.Background()
	c, q, st := newClient(t)
	row, err := c.Enqueue(ctx, "ideas", "p", nil, nil)
	must(t, err)
	must(t, q.PublishMessage(ctx, jobs.Message{Kind: jobs.KindResult, JobID: row.ID}))
	must(t, q.PublishMessage(ctx, jobs.Message{Kind: jobs.KindStarted, JobID: row.ID}))

	// Deliver both to a dead consumer.
	ds, err := q.ConsumeMessages(ctx, "dead", 10, time.Second)
	must(t, err)
	if len(ds) != 2 {
		t.Fatalf("got %d deliveries, want 2", len(ds))
	}
	time.Sleep(30 * time.Millisecond)

	// Cursor advances when reclaiming one at a time.
	first, next, err := q.ReclaimMessagesFrom(ctx, "c1", 10*time.Millisecond, "0-0", 1)
	must(t, err)
	if len(first) != 1 || next == "0-0" || next == "" {
		t.Fatalf("first reclaim = %+v next=%q", first, next)
	}
	second, _, err := q.ReclaimMessagesFrom(ctx, "c1", 10*time.Millisecond, next, 1)
	must(t, err)
	if len(second) != 1 || second[0].StreamID == first[0].StreamID {
		t.Fatalf("second reclaim = %+v", second)
	}

	// Delivery count increases on reclaim.
	poisonID := ds[0].StreamID
	if cnt, err := q.MessageDeliveries(ctx, poisonID); err != nil || cnt != 2 {
		t.Fatalf("deliveries = %d, %v; want 2", cnt, err)
	}
	_ = st
}

// RunMover moves due jobs until its context ends.
func TestRunMover(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := newQueue(t)
	must(t, q.PublishDelayed(ctx, jobs.Job{ID: uuid.New(), Task: "a"}, time.Now().Add(50*time.Millisecond)))
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); q.RunMover(ctx, 0) }()
	waitFor(t, func() bool { st, _ := q.Stats(ctx); return st.Waiting == 1 && st.Delayed == 0 })
	cancel()
	wg.Wait()
}

// A malformed reply is an error, not an empty successful reply.
func TestWaitReplyMalformed(t *testing.T) {
	ctx := context.Background()
	q := newQueue(t)
	must(t, q.Redis().RPush(ctx, q.Keys().Reply("c1"), "{bad").Err())
	if r, err := q.WaitReply(ctx, "c1", time.Second); err == nil {
		t.Fatalf("malformed reply accepted: %+v", r)
	}
}
