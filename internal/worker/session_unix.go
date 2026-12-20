//go:build unix

package worker

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"github.com/creack/pty"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/llm"
)

// inputQueue is how many input lines a login session buffers while its
// CLI does not read the terminal.
const inputQueue = 64

// runStreaming runs argv in its own process group with output (stdout and
// stderr merged) streamed to out. On ctx end the group gets SIGTERM, then
// SIGKILL after 5 seconds. Negative-PID signals are guarded so they are never
// issued after c.Wait has reaped the leader.
func runStreaming(ctx context.Context, argv, env []string, dir string, out io.Writer) (int, error) {
	path, err := llm.LookPath(argv[0], envLookup(env, "PATH"))
	if err != nil {
		return -1, fmt.Errorf("%s: %w", argv[0], err)
	}
	c := exec.Command(path, argv[1:]...)
	c.Args[0] = argv[0]
	c.Env, c.Dir = env, dir
	c.Stdout, c.Stderr = out, out
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := c.Start(); err != nil {
		return -1, err
	}

	pid := c.Process.Pid
	var killMu sync.Mutex
	reaped := false
	signal := func(sig syscall.Signal) {
		killMu.Lock()
		defer killMu.Unlock()
		if !reaped {
			_ = syscall.Kill(-pid, sig)
		}
	}

	done := make(chan struct{})
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		select {
		case <-done:
			return
		case <-ctx.Done():
		}
		signal(syscall.SIGTERM)
		t := time.NewTimer(5 * time.Second)
		defer t.Stop()
		select {
		case <-done:
		case <-t.C:
			signal(syscall.SIGKILL)
		}
	}()

	err = c.Wait()
	killMu.Lock()
	reaped = true
	killMu.Unlock()
	close(done)
	<-watchDone
	return exitCode(c.ProcessState, err), nil
}

// runPTY runs argv in a pseudo terminal; input lines go to the terminal.
func (w *Worker) runPTY(ctx context.Context, s *session, argv, env []string, out io.Writer) (int, error) {
	path, err := llm.LookPath(argv[0], envLookup(env, "PATH"))
	if err != nil {
		return -1, fmt.Errorf("%s: %w", argv[0], err)
	}
	c := exec.Command(path, argv[1:]...)
	c.Args[0] = argv[0]
	c.Env, c.Dir = env, llm.CLIHomeDir(w.opts.DataDir)
	tty, err := pty.StartWithSize(c, &pty.Winsize{Rows: 40, Cols: 120})
	if err != nil {
		return -1, err
	}
	ptmx, err := pollable(tty)
	if err != nil {
		_ = syscall.Kill(-c.Process.Pid, syscall.SIGKILL)
		_ = c.Wait()
		return -1, err
	}
	defer ptmx.Close()

	// Input is written by its own goroutine: a write blocks while the CLI
	// does not read its terminal, and only closing ptmx ends it then.
	in := make(chan string, inputQueue)
	writeDone := make(chan struct{})
	go func() {
		defer close(writeDone)
		for text := range in {
			if _, err := io.WriteString(ptmx, text); err != nil {
				return
			}
		}
	}()
	s.mu.Lock()
	s.stdin = in
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.stdin = nil
		close(in)
		s.mu.Unlock()
		_ = ptmx.Close()
		<-writeDone
	}()

	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		_, _ = io.Copy(out, ptmx) // ends with EIO when the process exits
	}()

	pid := c.Process.Pid // session leader = process group leader (Setsid)
	var killMu sync.Mutex
	reaped := false
	signal := func(sig syscall.Signal) {
		killMu.Lock()
		defer killMu.Unlock()
		if !reaped {
			_ = syscall.Kill(-pid, sig)
		}
	}

	waitDone := make(chan error, 1)
	go func() {
		err := c.Wait()
		killMu.Lock()
		reaped = true
		killMu.Unlock()
		waitDone <- err
	}()

	var werr error
	select {
	case werr = <-waitDone:
	case <-ctx.Done():
		signal(syscall.SIGTERM)
		t := time.NewTimer(3 * time.Second)
		select {
		case werr = <-waitDone:
			t.Stop()
		case <-t.C:
			signal(syscall.SIGKILL)
			werr = <-waitDone
		}
	}
	select {
	case <-readDone:
	case <-time.After(2 * time.Second):
		_ = ptmx.Close()
		<-readDone
	}
	return exitCode(c.ProcessState, werr), nil
}

// pollable returns the PTY master as a non-blocking file on Go's poller
// and closes f. Close then ends pending reads and writes; on the blocking
// file creack/pty returns, a write the CLI never reads stays blocked.
func pollable(f *os.File) (*os.File, error) {
	defer f.Close()
	fd, err := syscall.Dup(int(f.Fd()))
	if err != nil {
		return nil, err
	}
	syscall.CloseOnExec(fd)
	if err := syscall.SetNonblock(fd, true); err != nil {
		_ = syscall.Close(fd)
		return nil, err
	}
	return os.NewFile(uintptr(fd), f.Name()), nil
}
