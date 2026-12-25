package session

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/jfox85/devx/config"
)

// DoneCommandTimeout bounds one run of done_command.
const DoneCommandTimeout = 2 * time.Minute

// doneCommandOutputLimit caps how much of the command's output is kept.
const doneCommandOutputLimit = 4096

// doneCommandFor returns the done_command for a session, from the owner's
// config file only: done_commands.<project alias> wins over done_command.
// Never from a project's .devx/config.yaml (or viper, which merges it in),
// which would let a cloned repository choose a command DevX runs on its own.
func doneCommandFor(sess *Session) string {
	owner := config.OwnerConfig()
	if sess.ProjectAlias != "" {
		if command := strings.TrimSpace(owner.GetStringMapString("done_commands")[strings.ToLower(sess.ProjectAlias)]); command != "" {
			return command
		}
	}
	return strings.TrimSpace(owner.GetString("done_command"))
}

// RunDoneCommand runs the configured done_command in the session's worktree
// after the session is filed Done, for example to stop services or free disk
// while keeping the worktree. It reports whether a command ran, and its
// combined output (trimmed) for the caller to show or log.
//
// Nothing runs for a session without its own worktree on this machine:
// local-only, no-worktree (its directory is shared) and container sessions,
// or a worktree that is gone.
func RunDoneCommand(ctx context.Context, sess *Session) (bool, string, error) {
	command := doneCommandFor(sess)
	if command == "" || sess.IsLocalOnly() || sess.IsNoWorktree() || sess.IsContainerized() || sess.Path == "" {
		return false, "", nil
	}
	if info, err := os.Stat(sess.Path); err != nil || !info.IsDir() {
		return false, "", nil
	}
	ctx, cancel := context.WithTimeout(ctx, DoneCommandTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-c", command)
	cmd.Dir = sess.Path
	cmd.Env = append(prepareCleanupEnvironment(sess), "DEVX_DONE_REASON="+sess.DoneReason)
	// A child the shell started may keep the output open after the shell is
	// killed; stop waiting for it shortly after.
	cmd.WaitDelay = 2 * time.Second
	// Stop the whole process group, so children such as docker compose
	// do not outlive a timeout.
	stopProcessGroupOnCancel(cmd)
	var out limitedBuffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	text := strings.TrimSpace(out.String())
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(ctx.Err(), context.Canceled) {
			return true, text, fmt.Errorf("done_command stopped: %w", ctx.Err())
		}
		return true, text, fmt.Errorf("done_command failed: %w", err)
	}
	return true, text, nil
}

// limitedBuffer keeps the first doneCommandOutputLimit bytes written to it.
type limitedBuffer struct{ b []byte }

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if room := doneCommandOutputLimit - len(l.b); room > 0 {
		if len(p) > room {
			l.b = append(l.b, p[:room]...)
		} else {
			l.b = append(l.b, p...)
		}
	}
	return len(p), nil
}

func (l *limitedBuffer) String() string { return string(l.b) }

// RunDoneCommandIfStillDone runs done_command for the filing made at doneAt,
// unless that filing was undone, reopened or replaced by a newer one by the
// time the command would start. Callers delay it past the undo window.
func RunDoneCommandIfStillDone(ctx context.Context, name string, doneAt time.Time) (bool, string, error) {
	store, err := LoadSessions()
	if err != nil {
		return false, "", err
	}
	sess, ok := store.Sessions[name]
	if !ok || doneAt.IsZero() || !sess.EffectiveDoneAt().Equal(doneAt) {
		return false, "", nil
	}
	return RunDoneCommand(ctx, sess)
}
