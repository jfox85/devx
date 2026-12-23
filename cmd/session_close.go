package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/jfox85/devx/config"
	"github.com/jfox85/devx/session"
	"github.com/spf13/cobra"
)

var (
	closeUnpushedOK bool
	closeCancel     bool
	closeRequest    string

	closePoll    = time.Second
	closeGrace   = 5 * time.Second
	closeTimeout = 15 * time.Minute
	// startCloseFinisher is replaced in tests.
	startCloseFinisher = startDetachedCloseFinisher
)

var sessionCloseCmd = &cobra.Command{
	Use:   "close",
	Short: "Remove the current session once its agent's turn ends",
	Long: `Remove the session this command runs in, for an agent whose owner asked it to
close the session when it is done. Agents: run this only when the owner asked
for it in this session, and as the last thing you do.

It refuses while there are uncommitted or untracked files, commits no remote
has, or a handoff or review request the owner has not dealt with. Ignored
files are not checked. Otherwise the session is removed as by 'devx session
rm' a few seconds after the turn ends. The branch is kept.

A new prompt after the turn ends, or an agent that stops on a question or an
error, cancels the close. The checks run again just before removal; if they
or the removal fail, the session is flagged.

The end of a turn is known from the agent's hooks (Pi, Claude and Antigravity
report it). Without them, as with Codex, the session is removed a few seconds
after this command, and a new prompt does not cancel it.

  devx session close
  devx session close --unpushed-ok   # the commits were squash-merged
  devx session close --cancel`,
	Args:         cobra.NoArgs,
	SilenceUsage: true,
	RunE:         runSessionClose,
}

// sessionCloseFinishCmd is the detached half of `session close`: it outlives
// the tmux session it removes.
var sessionCloseFinishCmd = &cobra.Command{
	Use:          "close-finish <name>",
	Hidden:       true,
	Args:         cobra.ExactArgs(1),
	SilenceUsage: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		at, err := time.Parse(time.RFC3339Nano, closeRequest)
		if err != nil {
			return fmt.Errorf("invalid --request: %w", err)
		}
		return finishSessionClose(args[0], at, closeUnpushedOK)
	},
}

func init() {
	sessionCmd.AddCommand(sessionCloseCmd, sessionCloseFinishCmd)
	sessionCloseCmd.Flags().BoolVar(&closeUnpushedOK, "unpushed-ok", false, "Close even though some commits are on no remote (the local branch is kept)")
	sessionCloseCmd.Flags().BoolVar(&closeCancel, "cancel", false, "Withdraw a close that has not happened yet")
	sessionCloseFinishCmd.Flags().BoolVar(&closeUnpushedOK, "unpushed-ok", false, "")
	sessionCloseFinishCmd.Flags().StringVar(&closeRequest, "request", "", "")
}

func runSessionClose(cmd *cobra.Command, _ []string) error {
	name := session.GetCurrentSessionName()
	if name == "" {
		return errors.New("not inside a devx session")
	}
	// Removing the wrong session cannot be undone, so the two ways of telling
	// which one this is must agree.
	if env := os.Getenv("SESSION_NAME"); env != "" && env != name {
		return fmt.Errorf("unclear which session this is (SESSION_NAME is %q, but this runs in %q); not closing", env, name)
	}
	if closeCancel {
		cancelled, err := session.CancelClose(name)
		if err != nil {
			return err
		}
		if cancelled {
			fmt.Fprintf(cmd.OutOrStdout(), "Session '%s' will not be closed\n", name)
		} else {
			fmt.Fprintf(cmd.OutOrStdout(), "Session '%s' has no close to cancel (none was requested, or removal has already begun)\n", name)
		}
		return nil
	}
	store, err := session.LoadSessions()
	if err != nil {
		return fmt.Errorf("failed to load sessions: %w", err)
	}
	sess, ok := store.GetSession(name)
	if !ok {
		return fmt.Errorf("session '%s' not found", name)
	}
	if blockers := session.CloseBlockers(sess, closeUnpushedOK); len(blockers) > 0 {
		return fmt.Errorf("session '%s' was not closed:\n  - %s", name, strings.Join(blockers, "\n  - "))
	}
	at, err := session.RequestClose(name)
	if err != nil {
		return err
	}
	if err := startCloseFinisher(sess, at, closeUnpushedOK); err != nil {
		_, _ = session.EndClose(name, at)
		return fmt.Errorf("could not start closing session '%s': %w", name, err)
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Session '%s' will be removed a few seconds after this turn ends. End your turn now.\nIf the owner asks for anything else first, run: devx session close --cancel\n", name)
	return nil
}

func startDetachedCloseFinisher(sess *session.Session, at time.Time, unpushedOK bool) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	args := []string{"session", "close-finish", "--request", at.Format(time.RFC3339Nano)}
	if unpushedOK {
		args = append(args, "--unpushed-ok")
	}
	if cfgFile != "" {
		abs, err := filepath.Abs(cfgFile)
		if err != nil {
			return err
		}
		args = append(args, "--config", abs)
	}
	child := exec.Command(self, append(args, "--", sess.Name)...)
	// Not the worktree, which is about to go. The project directory finds the
	// project's own config, including its cleanup_command.
	stateDir := filepath.Dir(config.GetSessionsPath())
	child.Dir = sess.ProjectPath
	if child.Dir == "" {
		child.Dir = stateDir
	}
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "TMUX=") && !strings.HasPrefix(e, "TMUX_PANE=") {
			child.Env = append(child.Env, e)
		}
	}
	logFile, err := os.OpenFile(filepath.Join(stateDir, "session-close.log"), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer logFile.Close()
	child.Stdout, child.Stderr = logFile, logFile
	detachProcess(child)
	if err := child.Start(); err != nil {
		return err
	}
	return child.Process.Release()
}

// finishSessionClose waits for the turn to end, checks again and removes the
// session. Nobody watches its output, so a failure is raised as a flag.
func finishSessionClose(name string, at time.Time, unpushedOK bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), closeTimeout)
	defer cancel()
	err := session.WaitToClose(ctx, name, at, closePoll, closeGrace)
	if errors.Is(err, context.DeadlineExceeded) {
		err = errors.New("the agent's turn did not end in time")
	}
	if err == nil {
		err = checkStillSafe(name, unpushedOK)
	}
	if !errors.Is(err, session.ErrCloseCancelled) {
		// The checks can take a while. From here on the close is either
		// carried out or reported, unless it was cancelled meanwhile.
		stood, endErr := session.EndClose(name, at)
		if endErr != nil {
			err = endErr
		} else if !stood {
			err = session.ErrCloseCancelled
		}
	}
	if errors.Is(err, session.ErrCloseCancelled) {
		fmt.Printf("Close of session '%s' was cancelled\n", name)
		return nil
	}
	if err == nil {
		// Unlike `rm --force`, a failure to archive artifacts stops the
		// removal, and so does a folder that cannot be removed. Work written
		// while the session shuts down is caught by one more check.
		err = removeSessionByName(name, removeSessionOptions{SkipConfirm: true, SyncRoutes: true, KeepOnFailure: true,
			BeforeDelete: func(*session.Session) error { return checkStillSafe(name, unpushedOK) }})
	}
	if err != nil {
		reason := "Could not close session: " + strings.ReplaceAll(err.Error(), "\n", " ")
		// Fails when the session itself is gone and only a later step failed.
		if flagErr := session.SetAttention(name, reason, "session-close", session.AttentionKindError); flagErr == nil {
			notifyWebServer(name, true, reason)
		}
		return err
	}
	return nil
}

func checkStillSafe(name string, unpushedOK bool) error {
	store, err := session.LoadSessions()
	if err != nil {
		return err
	}
	sess, ok := store.GetSession(name)
	if !ok {
		return session.ErrCloseCancelled // already removed
	}
	if blockers := session.CloseBlockers(sess, unpushedOK); len(blockers) > 0 {
		return errors.New(strings.Join(blockers, "; "))
	}
	return nil
}
