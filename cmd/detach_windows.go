//go:build windows

package cmd

import (
	"os/exec"
	"syscall"
)

// detachProcess lets cmd outlive the console it is started from.
func detachProcess(cmd *exec.Cmd) {
	const detachedProcess = 0x00000008
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: detachedProcess | syscall.CREATE_NEW_PROCESS_GROUP}
}
