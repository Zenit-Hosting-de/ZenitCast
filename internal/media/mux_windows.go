//go:build windows

package media

import (
	"context"
	"os/exec"
	"strconv"
	"syscall"
	"time"
)

func configureMuxCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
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
	if grace <= 0 {
		grace = DefaultMuxKillGrace
	}
	killCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	killCmd := exec.CommandContext(killCtx, "taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid))
	killCmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	err := killCmd.Run()
	cancel()
	if err != nil {
		_ = cmd.Process.Kill()
	}
	timer := time.NewTimer(grace)
	defer timer.Stop()
	select {
	case <-waitCh:
	case <-timer.C:
	}
}
