//go:build !windows

package cmd

import (
	"os/exec"
	"syscall"
)

// detachProcess lets cmd outlive the terminal it is started from.
func detachProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}
