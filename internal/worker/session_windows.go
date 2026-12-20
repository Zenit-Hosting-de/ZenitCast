//go:build windows

package worker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"syscall"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/llm"
)

// runStreaming runs argv in its own Windows process group with output (stdout
// and stderr merged) streamed to out. On ctx end the process tree is
// terminated via taskkill /T /F, falling back to Process.Kill.
func runStreaming(ctx context.Context, argv, env []string, dir string, out io.Writer) (int, error) {
	path, err := llm.LookPath(argv[0], envLookup(env, "PATH"))
	if err != nil {
		return -1, fmt.Errorf("%s: %w", argv[0], err)
	}
	c := exec.CommandContext(ctx, path, argv[1:]...)
	c.Args[0] = argv[0]
	c.Env, c.Dir = env, dir
	c.Stdout, c.Stderr = out, out
	c.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP,
	}
	c.Cancel = func() error {
		if c.Process == nil {
			return nil
		}
		if err := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(c.Process.Pid)).Run(); err != nil {
			return c.Process.Kill()
		}
		return nil
	}
	c.WaitDelay = 5 * time.Second
	if err := c.Start(); err != nil {
		return -1, err
	}
	err = c.Wait()
	return exitCode(c.ProcessState, err), nil
}

// runPTY is unsupported on Windows.
func (w *Worker) runPTY(_ context.Context, _ *session, _, _ []string, _ io.Writer) (int, error) {
	return -1, fmt.Errorf("interactive PTY sessions are not supported on windows: %w", errors.ErrUnsupported)
}
