//go:build windows

package session

import "os/exec"

// stopProcessGroupOnCancel leaves the default: only the process is killed.
func stopProcessGroupOnCancel(cmd *exec.Cmd) {}
