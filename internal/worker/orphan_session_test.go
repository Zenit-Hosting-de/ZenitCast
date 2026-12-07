package worker

import (
	"context"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs/jobstest"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/llm"
)

// A session that was running when the previous worker was killed gets an
// exit event when the next worker starts, so the web terminal ends.
func TestWorkerStartEndsSessionsOfKilledWorker(t *testing.T) {
	rdb, prefix := jobstest.Redis(t)
	q := jobs.NewQueue(rdb, prefix)
	ctx := context.Background()
	const id = "orphan"
	if err := q.SaveSessionMeta(ctx, jobs.SessionMeta{ID: id, Adapter: "a", Kind: jobs.SessionInstall, StartedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := q.AddRunningSession(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := q.AppendSessionEvent(ctx, id, jobs.SessionEvent{Type: jobs.EventOutput, Text: "installing\n"}); err != nil {
		t.Fatal(err)
	}

	w, err := New(Options{Queue: q, Config: func() llm.Config { return llm.Config{} }, Presets: llm.NewPresetRegistry(),
		DataDir: t.TempDir(), ConsumerName: "test", ProbeTick: -1})
	if err != nil {
		t.Fatal(err)
	}
	wctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); _ = w.Run(wctx) }()
	defer func() { cancel(); <-done }()

	last := "0"
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		evs, next, err := q.ReadSessionEvents(ctx, id, last, 200*time.Millisecond)
		if err != nil {
			t.Fatal(err)
		}
		last = next
		for _, ev := range evs {
			if ev.Type == jobs.EventExit {
				return
			}
		}
	}
	t.Fatal("no exit event for the session of the killed worker")
}
