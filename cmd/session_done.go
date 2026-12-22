package cmd

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jfox85/devx/session"
	"github.com/spf13/cobra"
)

var (
	reopenDoneFlag bool
	autoFlag       string
)

var sessionDoneCmd = &cobra.Command{
	Use:   "done <name>",
	Short: "File a session as Done",
	Long: `File a session as Done. It moves to the Done shelf and is unpinned. Its
worktree, branch, ports and tmux session are kept, and a new prompt or flag
reopens it. Filing a session also closes any question it was waiting on.

A coordinating agent can use this for worker sessions once it has read their
result.

If done_command is set in your own config file (done_commands.<project
alias> for one project; never from a project's .devx/config.yaml), it runs in
the worktree after a new filing, for example to stop services or
free disk. It gets SESSION_NAME, SESSION_BRANCH, WORKTREE_PATH, the port and
host variables and DEVX_DONE_REASON. A failing command is a warning; the
session stays filed.

With --auto never the session is kept out of automatic filing (devx session
auto-done) and is not filed now; --auto on puts it back.

  devx session done my-feature
  devx session done my-feature --reopen
  devx session done my-feature --auto never`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		name := args[0]
		if autoFlag != "" {
			if autoFlag != "never" && autoFlag != "on" {
				return fmt.Errorf("--auto must be never or on")
			}
			if reopenDoneFlag {
				return fmt.Errorf("--auto cannot be combined with --reopen")
			}
			if err := session.SetAutoDone(name, autoFlag == "on"); err != nil {
				return fmt.Errorf("failed to update session %q: %w", name, err)
			}
			if autoFlag == "never" {
				fmt.Fprintf(cmd.OutOrStdout(), "Session '%s' will not be filed automatically\n", name)
			} else {
				fmt.Fprintf(cmd.OutOrStdout(), "Session '%s' can be filed automatically again\n", name)
			}
			notifyWebServer(name, false, "")
			return nil
		}
		if reopenDoneFlag {
			if err := session.SetDone(name, false); err != nil {
				return fmt.Errorf("failed to update session %q: %w", name, err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Reopened session '%s'\n", name)
		} else {
			state, err := session.FileDone(name)
			if err != nil {
				return fmt.Errorf("failed to update session %q: %w", name, err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Marked session '%s' as done\n", name)
			// Only a new filing runs done_command; one already in place ran
			// it (or will) when it was made.
			if state.Changed {
				runDoneCommandFor(cmd.OutOrStdout(), cmd.ErrOrStderr(), name, state.DoneAt)
			}
		}
		// Reuse the flag notification so an open web UI reloads its list.
		notifyWebServer(name, false, "")
		return nil
	},
}

func init() {
	sessionCmd.AddCommand(sessionDoneCmd)
	sessionDoneCmd.Flags().BoolVar(&reopenDoneFlag, "reopen", false, "Move the session back out of Done")
	sessionDoneCmd.Flags().StringVar(&autoFlag, "auto", "", "never: keep this session out of automatic filing; on: allow it again")
}

// runDoneCommandFor runs done_command for a filing that still stands and
// prints its output; a failure is a warning, the filing stays.
func runDoneCommandFor(out, errOut io.Writer, name string, doneAt time.Time) {
	// done_command runs in its own process group, out of reach of the
	// terminal's Ctrl-C; stop it ourselves when devx is interrupted.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ran, text, err := session.RunDoneCommandIfStillDone(ctx, name, doneAt)
	if text != "" {
		if err != nil {
			fmt.Fprintln(errOut, text)
		} else {
			fmt.Fprintln(out, text)
		}
	}
	if err != nil {
		fmt.Fprintf(errOut, "Warning: %v (session '%s' stays filed)\n", err, name)
	} else if ran {
		fmt.Fprintf(out, "Ran done_command for '%s'\n", name)
	}
}
