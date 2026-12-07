package worker

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// Input for a login CLI that does not read its terminal must not block the
// caller (the control loop, which also handles Cancel) once the PTY input
// buffer is full.
func TestSessionInputDoesNotBlockWhenChildDoesNotRead(t *testing.T) {
	dataDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dataDir, "cli-home"), 0o700); err != nil {
		t.Fatal(err)
	}
	w := &Worker{opts: Options{DataDir: dataDir}}
	ctx, cancel := context.WithCancel(context.Background())
	s := &session{id: "s", cancel: cancel}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = w.runPTY(ctx, s, []string{"/bin/sleep", "60"}, []string{"PATH=/usr/bin:/bin"}, io.Discard)
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		s.mu.Lock()
		ready := s.stdin != nil
		s.mu.Unlock()
		if ready {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("PTY not started")
		}
		time.Sleep(10 * time.Millisecond)
	}

	line := strings.Repeat("x", 4095)
	inputs := make(chan struct{})
	go func() {
		defer close(inputs)
		for range 10 {
			_ = s.input(line)
		}
	}()
	select {
	case <-inputs:
	case <-time.After(3 * time.Second):
		cancel()
		t.Fatal("session input blocked on a PTY nobody reads")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("session did not end after cancel")
	}
}

type syncBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

// Input still reaches a CLI that reads its terminal, and its output and
// exit code come back.
func TestSessionInputReachesPTY(t *testing.T) {
	dataDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dataDir, "cli-home"), 0o700); err != nil {
		t.Fatal(err)
	}
	w := &Worker{opts: Options{DataDir: dataDir}}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s := &session{id: "s", cancel: cancel}
	var out syncBuffer
	type result struct {
		code int
		err  error
	}
	done := make(chan result, 1)
	go func() {
		code, err := w.runPTY(ctx, s, []string{"/bin/sh", "-c", "read l; echo got:$l; exit 3"}, []string{"PATH=/usr/bin:/bin"}, &out)
		done <- result{code, err}
	}()
	for s.input("hello") != nil {
		if ctx.Err() != nil {
			t.Fatal("PTY not started")
		}
		time.Sleep(10 * time.Millisecond)
	}
	r := <-done
	if r.err != nil || r.code != 3 || !strings.Contains(out.String(), "got:hello") {
		t.Fatalf("code=%d err=%v out=%q", r.code, r.err, out.String())
	}
	if err := s.input("late"); err == nil {
		t.Fatal("input accepted after the session ended")
	}
}
