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

// tmuxpProgress matches the line tmuxp prints before it loads a file. It is
// never the reason, and can come after the traceback.
var tmuxpProgress = regexp.MustCompile(`(?m)^\[Loading\].*$`)

// maxTmuxpReason caps, in characters, how much of tmuxp's output an error shows.
const maxTmuxpReason = 300

// tmuxpReason picks out of tmuxp's output, as one line, what went wrong: the
// exception with its whole message if there is a Python traceback, otherwise
// the last line that is not blank.
func tmuxpReason(text string) string {
	// The first error is the cause. tmuxp can hit a second one by asking what
	// to do about it with nobody there to answer.
	text, _, _ = strings.Cut(text, "\nDuring handling of the above exception")
	lines := strings.Split(strings.TrimSpace(tmuxpProgress.ReplaceAllString(text, "")), "\n")
	start := len(lines) - 1
	for i := len(lines) - 1; i >= 0; i-- {
		if !strings.Contains(lines[i], "Traceback (most recent call last)") {
			continue
		}
		// Stack frames are indented; the exception is the first line that is not.
		for j := i + 1; j < len(lines); j++ {
			if lines[j] != "" && !strings.HasPrefix(lines[j], " ") {
				start = j
				break
			}
		}
		break
	}
	reason := []rune(strings.Join(strings.Fields(strings.Join(lines[start:], " ")), " "))
	if len(reason) > maxTmuxpReason {
		return string(reason[:maxTmuxpReason]) + "…"
	}
	return string(reason)
}

// tmuxpLoadError turns a failed `tmuxp load` into an error fit to show, since
// tmuxp prints a Python traceback.
func tmuxpLoadError(err error, output []byte) error {
	text := ansiSequence.ReplaceAllString(string(output), "")
	if outOfTerminals(text) {
		return ErrOutOfTerminals
	}
	if reason := tmuxpReason(text); reason != "" {
		return fmt.Errorf("failed to load tmuxp session: %w: %s", err, reason)
	}
	return fmt.Errorf("failed to load tmuxp session: %w", err)
}
