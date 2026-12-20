package jobs_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs/jobstest"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/llm"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
)

func newQueue(t *testing.T) *jobs.Queue {
	rdb, prefix := jobstest.Redis(t)
	q := jobs.NewQueue(rdb, prefix)
	if err := q.EnsureGroups(context.Background()); err != nil {
		t.Fatal(err)
	}
	return q
}

func TestPublishConsumeAck(t *testing.T) {
	ctx := context.Background()
	q := newQueue(t)
	job := jobs.Job{ID: uuid.New(), Task: "drafts", Prompt: "p", Env: map[string]map[string]string{"a": {"TOKEN": "s"}}}
	if err := q.Publish(ctx, job); err != nil {
		t.Fatal(err)
	}
	ds, err := q.Consume(ctx, "w1", 10, time.Second)
	if err != nil || len(ds) != 1 || ds[0].Job.ID != job.ID || ds[0].Job.Env["a"]["TOKEN"] != "s" {
		t.Fatalf("consume = %+v, %v", ds, err)
	}
	if err := q.Ack(ctx, ds[0].StreamID); err != nil {
		t.Fatal(err)
	}
	st, err := q.Stats(ctx)
	if err != nil || st.Waiting != 0 || st.Pending != 0 {
		t.Fatalf("stats after ack = %+v, %v (entry must be deleted)", st, err)
	}
}

func TestDelayedMover(t *testing.T) {
	ctx := context.Background()
	q := newQueue(t)
	now := time.Now()
	early := jobs.Job{ID: uuid.New(), Task: "a"}
	late := jobs.Job{ID: uuid.New(), Task: "b"}
	if err := q.PublishDelayed(ctx, early, now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := q.PublishDelayed(ctx, late, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if n, err := q.MoveDue(ctx, now); err != nil || n != 0 {
		t.Fatalf("moved %d, %v", n, err)
	}
	if n, err := q.MoveDue(ctx, now.Add(2*time.Second)); err != nil || n != 1 {
		t.Fatalf("moved %d, %v", n, err)
	}
	ds, _ := q.Consume(ctx, "w", 10, 100*time.Millisecond)
	if len(ds) != 1 || ds[0].Job.ID != early.ID {
		t.Fatalf("got %+v", ds)
	}
	if st, _ := q.Stats(ctx); st.Delayed != 1 {
		t.Fatalf("delayed = %d", st.Delayed)
	}
}

func TestReclaimStuckJob(t *testing.T) {
	ctx := context.Background()
	q := newQueue(t)
	job := jobs.Job{ID: uuid.New(), Task: "drafts"}
	if err := q.Publish(ctx, job); err != nil {
		t.Fatal(err)
	}
	// Consumer "dead" reads the job and never acknowledges it.
	if ds, _ := q.Consume(ctx, "dead", 1, time.Second); len(ds) != 1 {
		t.Fatal("not delivered")
	}
	time.Sleep(150 * time.Millisecond)
	// A heartbeat keeps a running job from being reclaimed.
	rs, err := q.Reclaim(ctx, "alive", time.Hour, 10)
	if err != nil || len(rs) != 0 {
		t.Fatalf("reclaimed too early: %+v %v", rs, err)
	}
	rs, err = q.Reclaim(ctx, "alive", 100*time.Millisecond, 10)
	if err != nil || len(rs) != 1 || rs[0].Job.ID != job.ID || rs[0].Deliveries != 2 {
		t.Fatalf("reclaim = %+v, %v", rs, err)
	}
	if err := q.Touch(ctx, "alive", rs[0].StreamID); err != nil {
		t.Fatal(err)
	}
	if rs, _ := q.Reclaim(ctx, "other", 100*time.Millisecond, 10); len(rs) != 0 {
		t.Fatalf("touched job reclaimed: %+v", rs)
	}
	// count <= 0 returns nil immediately.
	if rs, err := q.Reclaim(ctx, "other", 0, 0); err != nil || rs != nil {
		t.Fatalf("Reclaim(count=0) = %+v, %v", rs, err)
	}
	if rs, err := q.Reclaim(ctx, "other", 0, -5); err != nil || rs != nil {
		t.Fatalf("Reclaim(count=-5) = %+v, %v", rs, err)
	}
}

func TestReclaimRespectsCountCap(t *testing.T) {
	ctx := context.Background()
	q := newQueue(t)
	for range 3 {
		if err := q.Publish(ctx, jobs.Job{ID: uuid.New(), Task: "drafts"}); err != nil {
			t.Fatal(err)
		}
	}
	if ds, err := q.Consume(ctx, "dead", 3, time.Second); err != nil || len(ds) != 3 {
		t.Fatalf("consume = %d, %v", len(ds), err)
	}
	time.Sleep(120 * time.Millisecond)
	rs, err := q.Reclaim(ctx, "alive", 50*time.Millisecond, 2)
	if err != nil || len(rs) != 2 {
		t.Fatalf("reclaim(count=2) = %d, %v", len(rs), err)
	}
	rs, err = q.Reclaim(ctx, "alive", 50*time.Millisecond, 2)
	if err != nil || len(rs) != 1 {
		t.Fatalf("second reclaim = %d, %v", len(rs), err)
	}
}

func TestReplyRoundTrip(t *testing.T) {
	ctx := context.Background()
	q := newQueue(t)
	if _, err := q.WaitReply(ctx, "c1", time.Second); err != jobs.ErrReplyTimeout {
		t.Fatalf("err = %v", err)
	}
	go func() { _ = q.Reply(ctx, "c1", jobs.Reply{OK: true}) }()
	r, err := q.WaitReply(ctx, "c1", 2*time.Second)
	if err != nil || !r.OK {
		t.Fatalf("reply = %+v %v", r, err)
	}
}

func testConfig() llm.Config {
	cfg := llm.Config{
		Adapters: map[string]llm.AdapterConfig{
			"claude": {Preset: "claude", Enabled: true},
			"agy":    {Preset: "antigravity", Enabled: true},
		},
		Routing: llm.RoutingConfig{
			Default: llm.RouteConfig{Strategy: llm.StrategyPrimaryFallback, Adapters: []string{"claude", "agy"}},
			Tasks:   map[string]llm.RouteConfig{"ideas": {Strategy: llm.StrategyRoundRobin, Adapters: []string{"agy"}}},
		},
	}
	cfg.ApplyDefaults()
	return cfg
}

func newClient(t *testing.T) (*jobs.Client, *jobs.Queue, *store.Store) {
	return newClientOn(t, newQueue(t), storetest.New(t))
}

func newClientOn(t *testing.T, q *jobs.Queue, st *store.Store) (*jobs.Client, *jobs.Queue, *store.Store) {
	reg, err := llm.LoadPresets("")
	if err != nil {
		t.Fatal(err)
	}
	c, err := jobs.NewClient(jobs.ClientOptions{
		Queue: q, Store: st, Config: testConfig, Presets: reg,
		Secrets: func(_ context.Context, id string) (map[string]string, error) {
			if id == "claude" {
				return map[string]string{"CLAUDE_CODE_OAUTH_TOKEN": "secret"}, nil
			}
			return nil, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return c, q, st
}

func TestEnqueueAndResultConsumer(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c, q, st := newClient(t)
	schema := json.RawMessage(`{"type":"object","required":["text"]}`)
	row, err := c.Enqueue(ctx, "drafts", "Schreib was", schema, map[string]string{"ideaId": "x"})
	if err != nil {
		t.Fatal(err)
	}
	if row.Status != domain.JobQueued || row.Strategy != "primary-fallback" || string(row.Correlation) != `{"ideaId":"x"}` {
		t.Fatalf("row = %+v", row)
	}
	var stored map[string]any
	_ = json.Unmarshal(row.Request, &stored)
	if _, leaked := stored["env"]; leaked || stored["prompt"] != "Schreib was" {
		t.Fatalf("stored request = %s", row.Request)
	}
	ds, err := q.Consume(ctx, "w", 1, time.Second)
	if err != nil || len(ds) != 1 {
		t.Fatalf("consume: %v %v", ds, err)
	}
	job := ds[0].Job
	if job.ID != row.ID || len(job.Adapters) != 2 || job.Adapters[0].ID != "claude" || job.Adapters[0].Preset == nil ||
		job.Env["claude"]["CLAUDE_CODE_OAUTH_TOKEN"] != "secret" || job.Retry.MaxAttempts != 3 {
		t.Fatalf("job = %+v", job)
	}

	rc := jobs.NewResultConsumer(q, st, nil)
	var mu sync.Mutex
	var got []jobs.Result
	rc.Register("drafts", func(_ context.Context, j domain.LLMJob, r jobs.Result) error {
		mu.Lock()
		defer mu.Unlock()
		var corr map[string]string
		_ = json.Unmarshal(j.Correlation, &corr)
		if j.Status != domain.JobDone || corr["ideaId"] != "x" {
			t.Errorf("handler job = %+v", j)
		}
		got = append(got, r)
		return nil
	})
	go func() { _ = rc.Run(ctx) }()

	until := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	must(t, q.PublishMessage(ctx, jobs.Message{Kind: jobs.KindStarted, JobID: job.ID}))
	res := &jobs.Result{
		JobID: job.ID, Task: "drafts", Status: domain.JobDone, Adapter: "agy", Text: `{"text":"hi"}`,
		JSON: json.RawMessage(`{"text":"hi"}`), Variants: []jobs.Variant{{Adapter: "agy", Text: "t"}},
		Calls: []llm.CallRecord{
			{Adapter: "claude", Task: "drafts", Status: llm.StatusLimitReached, Attempt: 1, StartedAt: time.Now()},
			{Adapter: "agy", Task: "drafts", Status: llm.StatusSuccess, Attempt: 1, StartedAt: time.Now()},
		},
	}
	states := []jobs.AdapterStateUpdate{{Adapter: "claude", Health: domain.HealthPaused, PausedUntil: &until, Reason: "limit"}}
	msg := jobs.Message{Kind: jobs.KindResult, JobID: job.ID, Result: res, States: states}
	must(t, q.PublishMessage(ctx, msg))
	must(t, q.PublishMessage(ctx, msg)) // duplicate delivery is ignored

	waitFor(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(got) == 1
	})
	time.Sleep(300 * time.Millisecond)
	mu.Lock()
	if len(got) != 1 {
		t.Fatalf("handler called %d times", len(got))
	}
	mu.Unlock()
	j, _ := st.GetLLMJob(ctx, job.ID)
	if j.Status != domain.JobDone || j.FinishedAt == nil {
		t.Fatalf("job = %+v", j)
	}
	calls, _ := st.ListLLMCalls(ctx, store.LLMCallFilter{JobID: &job.ID})
	if len(calls) != 2 {
		t.Fatalf("calls = %d", len(calls))
	}
	as, err := st.GetAdapterState(ctx, "claude")
	if err != nil || as.Health != domain.HealthPaused || as.PausedUntil == nil || !as.PausedUntil.Equal(until) {
		t.Fatalf("adapter state = %+v %v", as, err)
	}
	// Version update via a state message.
	must(t, rc.Handle(ctx, jobs.Message{Kind: jobs.KindState, States: []jobs.AdapterStateUpdate{{Adapter: "claude", Health: domain.HealthUp, Version: "2.1.0"}}}))
	as, _ = st.GetAdapterState(ctx, "claude")
	if as.Health != domain.HealthUp || as.InstalledVersion != "2.1.0" || as.PausedUntil != nil {
		t.Fatalf("adapter state = %+v", as)
	}
}

func TestRetryFailedJob(t *testing.T) {
	ctx := context.Background()
	c, q, st := newClient(t)
	row, err := c.Enqueue(ctx, "ideas", "p", nil, nil)
	must(t, err)
	ds, _ := q.Consume(ctx, "w", 1, time.Second)
	must(t, q.Ack(ctx, ds[0].StreamID))
	rc := jobs.NewResultConsumer(q, st, nil)
	must(t, rc.Handle(ctx, jobs.Message{Kind: jobs.KindResult, JobID: row.ID,
		Result: &jobs.Result{JobID: row.ID, Task: "ideas", Status: domain.JobFailed, Error: "kaputt"}}))
	if _, err := c.Retry(ctx, uuid.New()); err == nil {
		t.Fatal("retry of unknown job succeeded")
	}
	again, err := c.Retry(ctx, row.ID)
	must(t, err)
	if again.Status != domain.JobQueued {
		t.Fatalf("status = %s", again.Status)
	}
	ds, _ = q.Consume(ctx, "w", 1, time.Second)
	if len(ds) != 1 || ds[0].Job.ID != row.ID || ds[0].Job.Strategy != llm.StrategyRoundRobin || ds[0].Job.Prompt != "p" {
		t.Fatalf("requeued = %+v", ds)
	}
	// Retrying a queued job is a conflict.
	if _, err := c.Retry(ctx, row.ID); err == nil {
		t.Fatal("retry of queued job succeeded")
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met in time")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// A shutdown while a result handler runs must not cut the handler off: the
// job is already final, so a redelivery would not run it again.
func TestHandlerSurvivesShutdown(t *testing.T) {
	c, q, st := newClient(t)
	row, err := c.Enqueue(context.Background(), "ideas", "p", nil, nil)
	must(t, err)
	rc := jobs.NewResultConsumer(q, st, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	handled := make(chan struct{}, 1)
	rc.Register("ideas", func(hctx context.Context, _ domain.LLMJob, _ jobs.Result) error {
		cancel() // shutdown begins while the handler runs
		select {
		case <-hctx.Done():
			return hctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
		handled <- struct{}{}
		return nil
	})
	must(t, rc.Handle(ctx, jobs.Message{Kind: jobs.KindResult, JobID: row.ID,
		Result: &jobs.Result{JobID: row.ID, Task: "ideas", Status: domain.JobDone, Text: "x"}}))
	select {
	case <-handled:
	default:
		t.Fatal("handler was cut off by the shutdown")
	}
}

// A crash after the result was committed but before its handler finished
// leaves the message unacknowledged: the redelivery must still run the
// handler, exactly once.
func TestResultHandlerRunsAfterCrashBeforeHandler(t *testing.T) {
	ctx := context.Background()
	c, q, st := newClient(t)
	row, err := c.Enqueue(ctx, "ideas", "p", nil, nil)
	must(t, err)
	// The crashed consumer committed the result, the handler never ran.
	if _, err := st.UpdateLLMJobStatus(ctx, row.ID, domain.JobQueued, domain.JobDone, json.RawMessage(`{"text":"x"}`)); err != nil {
		t.Fatal(err)
	}
	rc := jobs.NewResultConsumer(q, st, nil)
	calls := 0
	rc.Register("ideas", func(context.Context, domain.LLMJob, jobs.Result) error {
		calls++
		return nil
	})
	msg := jobs.Message{Kind: jobs.KindResult, JobID: row.ID,
		Result: &jobs.Result{JobID: row.ID, Task: "ideas", Status: domain.JobDone, Text: "x"}}
	must(t, rc.Handle(ctx, msg))
	if calls != 1 {
		t.Fatalf("handler calls after redelivery = %d, want 1", calls)
	}
	// Once handled, a further redelivery does not run it again.
	must(t, rc.Handle(ctx, msg))
	if calls != 1 {
		t.Fatalf("handler calls after second redelivery = %d, want 1", calls)
	}
}

// A redelivery (e.g. reclaimed from a slow consumer) must not run the
// handler while another consumer still runs it; the message stays pending.
func TestResultHandlerNotRunConcurrently(t *testing.T) {
	ctx := context.Background()
	c, q, st := newClient(t)
	row, err := c.Enqueue(ctx, "ideas", "p", nil, nil)
	must(t, err)
	rc := jobs.NewResultConsumer(q, st, nil)
	var mu sync.Mutex
	calls := 0
	started, release := make(chan struct{}), make(chan struct{})
	rc.Register("ideas", func(context.Context, domain.LLMJob, jobs.Result) error {
		mu.Lock()
		calls++
		n := calls
		mu.Unlock()
		if n == 1 {
			close(started)
			<-release
		}
		return nil
	})
	msg := jobs.Message{Kind: jobs.KindResult, JobID: row.ID,
		Result: &jobs.Result{JobID: row.ID, Task: "ideas", Status: domain.JobDone, Text: "x"}}
	done := make(chan error, 1)
	go func() { done <- rc.Handle(ctx, msg) }()
	<-started
	if err := rc.Handle(ctx, msg); err == nil {
		t.Fatal("redelivery during a running handler was acknowledged")
	}
	close(release)
	must(t, <-done)
	must(t, rc.Handle(ctx, msg))
	mu.Lock()
	defer mu.Unlock()
	if calls != 1 {
		t.Fatalf("handler calls = %d, want 1", calls)
	}
}

// A retried job is handled again when its new result arrives.
func TestRetriedJobResultIsHandledAgain(t *testing.T) {
	ctx := context.Background()
	c, q, st := newClient(t)
	row, err := c.Enqueue(ctx, "ideas", "p", nil, nil)
	must(t, err)
	rc := jobs.NewResultConsumer(q, st, nil)
	calls := 0
	rc.Register("ideas", func(context.Context, domain.LLMJob, jobs.Result) error {
		calls++
		return nil
	})
	must(t, rc.Handle(ctx, jobs.Message{Kind: jobs.KindResult, JobID: row.ID,
		Result: &jobs.Result{JobID: row.ID, Task: "ideas", Status: domain.JobFailed, Error: "kaputt"}}))
	if _, err := c.Retry(ctx, row.ID); err != nil {
		t.Fatal(err)
	}
	must(t, rc.Handle(ctx, jobs.Message{Kind: jobs.KindResult, JobID: row.ID,
		Result: &jobs.Result{JobID: row.ID, Task: "ideas", Status: domain.JobDone, Text: "x"}}))
	if calls != 2 {
		t.Fatalf("handler calls = %d, want 2", calls)
	}
}

// The calls of an attempt that ends deferred are stored once, also when the
// deferred message is delivered again.
func TestDeferredMessageStoresCalls(t *testing.T) {
	ctx := context.Background()
	c, q, st := newClient(t)
	row, err := c.Enqueue(ctx, "ideas", "p", nil, nil)
	must(t, err)
	rc := jobs.NewResultConsumer(q, st, nil)
	must(t, rc.Handle(ctx, jobs.Message{Kind: jobs.KindStarted, JobID: row.ID}))
	msg := jobs.Message{Kind: jobs.KindDeferred, JobID: row.ID, Task: "ideas", Until: time.Now().Add(time.Hour),
		Calls: []llm.CallRecord{{Adapter: "claude", Task: "ideas", Status: llm.StatusLimitReached, Attempt: 1, StderrExcerpt: "usage limit reached", StartedAt: time.Now()}}}
	must(t, rc.Handle(ctx, msg))
	must(t, rc.Handle(ctx, msg))
	j, _ := st.GetLLMJob(ctx, row.ID)
	if j.Status != domain.JobQueued {
		t.Fatalf("job status = %s", j.Status)
	}
	calls, err := st.ListLLMCalls(ctx, store.LLMCallFilter{JobID: &row.ID})
	must(t, err)
	if len(calls) != 1 || calls[0].Status != domain.CallLimit || calls[0].StderrExcerpt != "usage limit reached" {
		t.Fatalf("calls = %+v", calls)
	}
}

func TestMediaImageJSONRoundTrip(t *testing.T) {
	srcBytes := []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a}
	outBytes := []byte("generated-image-payload")
	sentAt := time.Date(2026, 12, 20, 15, 45, 0, 0, time.UTC)

	cmd := jobs.Command{
		ID:      "cmd-1",
		Type:    jobs.CmdMediaImage,
		Adapter: "agy",
		MediaImage: &jobs.MediaImageCommand{
			Prompt:         "a calm podcast studio at dusk",
			NegativePrompt: "blurry text",
			Model:          "gemini-nano-banana-3",
			AspectRatio:    "16:9",
			Width:          1280,
			Height:         720,
			SourceImage:    srcBytes,
			SourceMIME:     "image/png",
			TimeoutSeconds: 90,
		},
		SentAt: sentAt,
	}
	rawCmd, err := json.Marshal(cmd)
	if err != nil {
		t.Fatalf("marshal cmd: %v", err)
	}
	var cmdMap map[string]any
	if err := json.Unmarshal(rawCmd, &cmdMap); err != nil {
		t.Fatalf("unmarshal cmd map: %v", err)
	}
	if cmdMap["type"] != "media_image" {
		t.Fatalf("type = %v, want media_image", cmdMap["type"])
	}
	miMap, ok := cmdMap["mediaImage"].(map[string]any)
	if !ok {
		t.Fatalf("mediaImage missing or wrong type: %T", cmdMap["mediaImage"])
	}
	if got := miMap["sourceImage"]; got != base64.StdEncoding.EncodeToString(srcBytes) {
		t.Fatalf("sourceImage = %v, want base64 %q", got, base64.StdEncoding.EncodeToString(srcBytes))
	}
	var gotCmd jobs.Command
	if err := json.Unmarshal(rawCmd, &gotCmd); err != nil {
		t.Fatalf("unmarshal cmd: %v", err)
	}
	if gotCmd.Type != jobs.CmdMediaImage || gotCmd.MediaImage == nil ||
		gotCmd.MediaImage.Prompt != cmd.MediaImage.Prompt ||
		gotCmd.MediaImage.NegativePrompt != cmd.MediaImage.NegativePrompt ||
		gotCmd.MediaImage.Model != cmd.MediaImage.Model ||
		gotCmd.MediaImage.AspectRatio != cmd.MediaImage.AspectRatio ||
		gotCmd.MediaImage.Width != cmd.MediaImage.Width ||
		gotCmd.MediaImage.Height != cmd.MediaImage.Height ||
		!bytes.Equal(gotCmd.MediaImage.SourceImage, srcBytes) ||
		gotCmd.MediaImage.SourceMIME != cmd.MediaImage.SourceMIME ||
		gotCmd.MediaImage.TimeoutSeconds != cmd.MediaImage.TimeoutSeconds ||
		!gotCmd.SentAt.Equal(sentAt) {
		t.Fatalf("round-tripped cmd mismatch: %+v", gotCmd)
	}

	reply := jobs.Reply{
		OK: true,
		MediaImage: &jobs.MediaImageReply{
			Data:      outBytes,
			MIMEType:  "image/webp",
			Width:     1280,
			Height:    720,
			Model:     "gemini-nano-banana-3",
			CostHint:  "low",
			ErrorKind: "rate_limited",
		},
	}
	rawReply, err := json.Marshal(reply)
	if err != nil {
		t.Fatalf("marshal reply: %v", err)
	}
	var replyMap map[string]any
	if err := json.Unmarshal(rawReply, &replyMap); err != nil {
		t.Fatalf("unmarshal reply map: %v", err)
	}
	mrMap, ok := replyMap["mediaImage"].(map[string]any)
	if !ok {
		t.Fatalf("reply mediaImage missing or wrong type: %T", replyMap["mediaImage"])
	}
	if got := mrMap["data"]; got != base64.StdEncoding.EncodeToString(outBytes) {
		t.Fatalf("reply data = %v, want base64 %q", got, base64.StdEncoding.EncodeToString(outBytes))
	}
	var gotReply jobs.Reply
	if err := json.Unmarshal(rawReply, &gotReply); err != nil {
		t.Fatalf("unmarshal reply: %v", err)
	}
	if !gotReply.OK || gotReply.MediaImage == nil ||
		!bytes.Equal(gotReply.MediaImage.Data, outBytes) ||
		gotReply.MediaImage.MIMEType != reply.MediaImage.MIMEType ||
		gotReply.MediaImage.Width != reply.MediaImage.Width ||
		gotReply.MediaImage.Height != reply.MediaImage.Height ||
		gotReply.MediaImage.Model != reply.MediaImage.Model ||
		gotReply.MediaImage.CostHint != reply.MediaImage.CostHint ||
		gotReply.MediaImage.ErrorKind != reply.MediaImage.ErrorKind {
		t.Fatalf("round-tripped reply mismatch: %+v", gotReply)
	}

	// Verify omitempty on minimal structs.
	minCmdRaw, err := json.Marshal(jobs.Command{
		ID:         "cmd-min",
		Type:       jobs.CmdMediaImage,
		MediaImage: &jobs.MediaImageCommand{Prompt: "minimal"},
	})
	if err != nil {
		t.Fatalf("marshal min cmd: %v", err)
	}
	var minCmdMap map[string]any
	if err := json.Unmarshal(minCmdRaw, &minCmdMap); err != nil {
		t.Fatalf("unmarshal min cmd map: %v", err)
	}
	minMI := minCmdMap["mediaImage"].(map[string]any)
	for _, k := range []string{"negativePrompt", "model", "aspectRatio", "width", "height", "sourceImage", "sourceMime", "timeoutSeconds"} {
		if _, present := minMI[k]; present {
			t.Fatalf("expected %q to be omitted from minimal MediaImageCommand: %s", k, minCmdRaw)
		}
	}

	minReplyRaw, err := json.Marshal(jobs.Reply{OK: true})
	if err != nil {
		t.Fatalf("marshal min reply: %v", err)
	}
	var minReplyMap map[string]any
	if err := json.Unmarshal(minReplyRaw, &minReplyMap); err != nil {
		t.Fatalf("unmarshal min reply map: %v", err)
	}
	if _, present := minReplyMap["mediaImage"]; present {
		t.Fatalf("expected mediaImage to be omitted from Reply: %s", minReplyRaw)
	}

	emptyMIReplyRaw, err := json.Marshal(jobs.Reply{OK: false, MediaImage: &jobs.MediaImageReply{}})
	if err != nil {
		t.Fatalf("marshal empty mediaImage reply: %v", err)
	}
	var emptyMIReplyMap map[string]any
	if err := json.Unmarshal(emptyMIReplyRaw, &emptyMIReplyMap); err != nil {
		t.Fatalf("unmarshal empty mediaImage reply map: %v", err)
	}
	emptyMR := emptyMIReplyMap["mediaImage"].(map[string]any)
	for _, k := range []string{"data", "mimeType", "width", "height", "model", "costHint", "errorKind"} {
		if _, present := emptyMR[k]; present {
			t.Fatalf("expected %q to be omitted from empty MediaImageReply: %s", k, emptyMIReplyRaw)
		}
	}
}
