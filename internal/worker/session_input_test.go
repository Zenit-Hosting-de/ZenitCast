package worker

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs"
)

// Input for a login CLI that does not read its terminal must not block the
// caller (the control loop, which also handles Cancel) once the PTY input
// buffer is full.
func TestSessionInputDoesNotBlockWhenChildDoesNotRead(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix-only test")
	}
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
	if runtime.GOOS == "windows" {
		t.Skip("Unix-only test")
	}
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

// An input line the session cannot queue is not dropped silently: the
// session output (and with it the web terminal) gets a notice.
func TestSessionInputDroppedIsReported(t *testing.T) {
	w, q := newIdleWorker(t, nil, nil, nil)
	ctx := context.Background()
	s := &session{id: "full", cancel: func() {}, stdin: make(chan string, 1)}
	s.stdin <- "busy\r"
	w.sessMu.Lock()
	w.sessions[s.id] = s
	w.sessMu.Unlock()

	w.dispatch(ctx, jobs.Command{Type: jobs.CmdInput, SessionID: "full", Text: "code"})
	out, _ := sessionEvents(t, q, "full")
	if !strings.Contains(out, "Eingabe verworfen") {
		t.Fatalf("output %q, want notice about dropped input", out)
	}
	if got := <-s.stdin; got != "busy\r" || len(s.stdin) != 0 {
		t.Fatalf("queued input %q (len %d)", got, len(s.stdin))
	}

	// A session without input (install) reports the same.
	w.sessMu.Lock()
	w.sessions["install"] = &session{id: "install", cancel: func() {}}
	w.sessMu.Unlock()
	w.dispatch(ctx, jobs.Command{Type: jobs.CmdInput, SessionID: "install", Text: "y"})
	if out, _ := sessionEvents(t, q, "install"); !strings.Contains(out, "Eingabe verworfen") {
		t.Fatalf("install output %q", out)
	}
}

// A session whose output exceeds what its stream keeps says so in the
// stream, so a terminal that connects late knows that output is missing.
func TestSessionOutputMarksTruncation(t *testing.T) {
	old := truncationNoticeEvery
	truncationNoticeEvery = 3
	t.Cleanup(func() { truncationNoticeEvery = old })
	w, q := newIdleWorker(t, nil, nil, nil)
	out := &sessionOutput{ctx: context.Background(), w: w, id: "long"}
	for i := range 7 {
		out.line("zeile " + string(rune('a'+i)))
	}
	text, _ := sessionEvents(t, q, "long")
	if n := strings.Count(text, "ältere Ausgabe wird nicht mehr angezeigt"); n != 2 {
		t.Fatalf("%d notices in %q, want 2", n, text)
	}
	if !strings.Contains(text, "zeile g") {
		t.Fatalf("output lost: %q", text)
	}
}
