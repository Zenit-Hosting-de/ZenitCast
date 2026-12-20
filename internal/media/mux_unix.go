//go:build !windows

package media

import (
	"os/exec"
	"syscall"
	"time"
)

func configureMuxCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func killMuxProcess(cmd *exec.Cmd, waitCh <-chan error, grace time.Duration) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	select {
	case <-waitCh:
		return
	default:
	}
	pgid := cmd.Process.Pid
	// Attempt graceful SIGTERM to the entire process group first.
	_ = syscall.Kill(-pgid, syscall.SIGTERM)

	timer := time.NewTimer(grace)
	defer timer.Stop()

	select {
	case <-waitCh:
		return
	case <-timer.C:
		_ = syscall.Kill(-pgid, syscall.SIGKILL)
		<-waitCh
	}
}
