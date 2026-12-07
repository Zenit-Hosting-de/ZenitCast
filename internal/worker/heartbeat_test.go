package worker

import (
	"context"
	"log/slog"
	"strings"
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

// A second worker on the same Redis overwrites the heartbeat; the worker
// notices and logs an error (only one worker is supported).
func TestHeartbeatDetectsSecondWorker(t *testing.T) {
	rdb, prefix := jobstest.Redis(t)
	q := jobs.NewQueue(rdb, prefix)
	var buf syncBuffer
	w, err := New(Options{Queue: q, Config: func() llm.Config { return llm.Config{} }, Presets: llm.NewPresetRegistry(),
		ConsumerName: "worker-0", Heartbeat: 20 * time.Millisecond, Logger: slog.New(slog.NewTextHandler(&buf, nil))})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); w.heartbeatLoop(ctx) }()
	defer func() { cancel(); <-done }()
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(buf.String(), "another worker") {
		if time.Now().After(deadline) {
			t.Fatalf("no warning about the second worker; log %q", buf.String())
		}
		if id, _ := q.WorkerID(ctx); id != "" && !strings.HasPrefix(id, "worker-1/") {
			_ = q.SetWorkerAlive(ctx, "worker-1/1/x", time.Second)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if strings.Count(buf.String(), "another worker") != 1 {
		t.Fatalf("warning not rate limited: %q", buf.String())
	}
}

// A single worker does not warn.
func TestHeartbeatSingleWorkerDoesNotWarn(t *testing.T) {
	rdb, prefix := jobstest.Redis(t)
	q := jobs.NewQueue(rdb, prefix)
	var buf syncBuffer
	w, err := New(Options{Queue: q, Config: func() llm.Config { return llm.Config{} }, Presets: llm.NewPresetRegistry(),
		ConsumerName: "worker-0", Heartbeat: 10 * time.Millisecond, Logger: slog.New(slog.NewTextHandler(&buf, nil))})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	w.heartbeatLoop(ctx)
	if strings.Contains(buf.String(), "another worker") {
		t.Fatalf("false warning: %q", buf.String())
	}
}
