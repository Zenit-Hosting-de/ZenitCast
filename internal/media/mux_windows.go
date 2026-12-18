//go:build windows

package media

import (
	"os/exec"
	"time"
)

func configureMuxCmd(cmd *exec.Cmd) {
	// Windows does not support Unix process groups via Setpgid.
}

func killMuxProcess(cmd *exec.Cmd, waitCh <-chan error, _ time.Duration) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = cmd.Process.Kill()
	<-waitCh
}
