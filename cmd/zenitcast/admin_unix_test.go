//go:build unix

package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"syscall"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/env"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs/jobstest"
)

// serve stops gracefully on SIGTERM and exits with 0.
func TestServeStopsOnSIGTERM(t *testing.T) {
	rdb, prefix := jobstest.Redis(t)
	t.Setenv(env.VarRole, "worker")
	t.Setenv(env.VarRedisURL, os.Getenv(jobstest.EnvRedisURL))
	t.Setenv(env.VarRedisPrefix, prefix)
	t.Setenv(env.VarListenAddr, "127.0.0.1:0")
	t.Setenv(env.VarDataDir, t.TempDir())
	t.Setenv(env.VarLogLevel, "error")
	done := make(chan int, 1)
	var errOut bytes.Buffer
	go func() { done <- run([]string{"serve"}, nil, io.Discard, &errOut) }()
	// The heartbeat is written after the signal handler is installed.
	q := jobs.NewQueue(rdb, prefix)
	waitFor(t, "worker heartbeat", 30*time.Second, func() bool { ok, _ := q.WorkerAlive(context.Background()); return ok })
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("serve exit code %d: %s", code, errOut.String())
		}
	case <-time.After(30 * time.Second):
		t.Fatal("serve did not stop on SIGTERM")
	}
}
