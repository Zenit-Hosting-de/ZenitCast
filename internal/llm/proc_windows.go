//go:build windows

package llm

import (
	"os"
	"os/exec"
)

func configureProcessGroup(_ *exec.Cmd) {}

func terminateProcess(proc *os.Process) {
	if proc != nil {
		_ = proc.Kill()
	}
}

func killProcessGroup(proc *os.Process) {
	if proc != nil {
		_ = proc.Kill()
	}
}
