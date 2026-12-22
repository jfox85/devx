//go:build !windows

package session

import (
	"os/exec"
	"syscall"
)

// stopProcessGroupOnCancel runs cmd in its own process group and kills the
// whole group when its context ends.
func stopProcessGroupOnCancel(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}
