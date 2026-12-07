package worker

import (
	"context"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs/jobstest"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/llm"
)

// A worker restarted in place keeps its hostname and, under tini, its pid.
// Its heartbeat identity must change anyway, so the app notices the restart
// and sends the stored adapter tokens again.
func TestHeartbeatIdentityChangesOnRestart(t *testing.T) {
	rdb, prefix := jobstest.Redis(t)
	q := jobs.NewQueue(rdb, prefix)
	heartbeat := func() string {
		w, err := New(Options{Queue: q, Config: func() llm.Config { return llm.Config{} }, Presets: llm.NewPresetRegistry(),
			ConsumerName: "worker-0", Heartbeat: time.Second})
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { defer close(done); w.heartbeatLoop(ctx) }()
		defer func() { cancel(); <-done }()
		for range 100 {
			if id, err := q.WorkerID(context.Background()); err != nil {
				t.Fatal(err)
			} else if id != "" {
				return id
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("no heartbeat")
		return ""
	}
	first, second := heartbeat(), heartbeat()
	if first == second {
		t.Fatalf("heartbeat identity %q did not change on restart", first)
	}
}
