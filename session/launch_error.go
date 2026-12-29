package session

import (
	"errors"
	"fmt"
	"regexp"
	"runtime"
	"strings"
)

// ErrOutOfTerminals means the system has no pseudo-terminals left, so tmux
// cannot open another pane. Every pane of every session uses one.
var ErrOutOfTerminals = errors.New(outOfTerminalsMessage(runtime.GOOS))

func outOfTerminalsMessage(goos string) string {
	raise := ""
	if goos == "darwin" {
		// 999 is the most macOS accepts.
		raise = " or raise the limit until the next restart (sudo sysctl -w kern.tty.ptmx_max=999),"
	}
	return "this computer has no free terminals left, because every open tmux pane uses one. Close sessions you are not using," + raise + " then try again"
}

// outOfTerminals reports whether tmux output says a pane got no terminal.
// tmux reports a failed forkpty as "fork failed: <errno>": ENXIO on macOS and
// ENOSPC on Linux when no pseudo-terminal is free. Running out of processes
// gives a different errno and is not this.
func outOfTerminals(output string) bool {
	return strings.Contains(output, "fork failed: Device not configured") || strings.Contains(output, "fork failed: No space left on device")
}

// tmuxError describes a tmux command that failed.
func tmuxError(command string, err error, output []byte) error {
	if outOfTerminals(string(output)) {
		return ErrOutOfTerminals
	}
	return fmt.Errorf("tmux %s: %w: %s", command, err, strings.TrimSpace(string(output)))
}

// addedToOwnSession matches a tmuxp traceback that failed adding a window or
// pane, which means that load had already made the session itself.
var addedToOwnSession = regexp.MustCompile(`(?m)^\s*File ".*", line \d+, in (new_window|split\w*)\s*$`)

var ansiSequence = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)

// tmuxpLoadError turns a failed `tmuxp load` into an error fit to show. tmuxp
// prints a Python traceback; its last line says what went wrong.
func tmuxpLoadError(err error, output []byte) error {
	text := ansiSequence.ReplaceAllString(string(output), "")
	if outOfTerminals(text) {
		return ErrOutOfTerminals
	}
	lines := strings.Split(strings.TrimSpace(text), "\n")
	if last := strings.TrimSpace(lines[len(lines)-1]); last != "" {
		return fmt.Errorf("failed to load tmuxp session: %w: %s", err, last)
	}
	return fmt.Errorf("failed to load tmuxp session: %w", err)
}
