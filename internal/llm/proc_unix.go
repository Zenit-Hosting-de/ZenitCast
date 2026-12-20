//go:build !windows && !linux

package llm

import (
	"os"
	"os/exec"
	"syscall"
)

func configureProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func terminateProcess(proc *os.Process) {
	if proc != nil {
		_ = syscall.Kill(-proc.Pid, syscall.SIGTERM)
	}
}

func killProcessGroup(proc *os.Process) {
	if proc != nil {
		_ = syscall.Kill(-proc.Pid, syscall.SIGKILL)
	}
}
