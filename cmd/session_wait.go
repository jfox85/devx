package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/jfox85/devx/session"
	"github.com/spf13/cobra"
)

// Exit codes of `devx session wait`. 0 means every agent finished or was idle,
// 1 is a usage or lookup error.
const (
	waitExitBlocked = 2   // an agent is waiting on a question or permission
	waitExitFailed  = 3   // an agent's turn ended in an error
	waitExitTimeout = 124 // still working when --timeout ran out (as timeout(1))
	// waitExitNotStarted: with --start-within, no turn started in time, so
	// there is no result; the state shown is what the turn before left.
	waitExitNotStarted = 4
)

var (
	waitTimeoutFlag     time.Duration
	waitStartWithinFlag time.Duration
	waitAnyFlag         bool
	waitJSONFlag        bool
	// waitPoll is how often the session records are read; tests shorten it.
	waitPoll = time.Second
)

var sessionWaitCmd = &cobra.Command{
	Use:   "wait <name>...",
	Short: "Wait until a session's agent stops working",
	Long: `Block until the agent in each named session stops working, then say how its
turn ended. A coordinating agent can use this instead of polling its workers.

The exit code is the worst result:
  0    every agent finished its turn or was idle
  2    an agent is blocked on a question or a permission request
  3    an agent's turn ended in an error
  4    with --start-within, an agent did not start a turn in time
  124  an agent was still working when --timeout ran out

An agent that is not working when the wait starts ends it at once. Right after
sending a prompt, pass --start-within to give the agent time to begin.

Right after sending a prompt, --start-within also makes the wait ignore what
the turn before left behind: only a turn or flag newer than the wait counts.
With --json each result has "ended": false when it is not how a turn ended
(the wait was cut short by --any or the timeout, or no turn ever started).

Agent state comes from the session's hooks (Pi, Claude and Antigravity report
it; Codex does not), so a session without them always reads as idle. Claude
cannot say why it stopped: a Claude agent waiting on a permission or a
question reads as finished.

  devx session wait worker-1
  devx session wait worker-1 worker-2 --timeout 20m
  devx session wait worker-1 worker-2 --any --json
  devx session wait worker-1 --start-within 30s`,
	Args:         cobra.MinimumNArgs(1),
	SilenceUsage: true,
	Run: func(cmd *cobra.Command, args []string) {
		code, err := runSessionWait(cmd, args)
		if err != nil {
			fmt.Fprintln(cmd.ErrOrStderr(), "Error:", err)
		}
		if code != 0 {
			os.Exit(code)
		}
	},
}

// runSessionWait waits for the named sessions and returns the exit code.
func runSessionWait(cmd *cobra.Command, names []string) (int, error) {
	if waitTimeoutFlag < 0 || waitStartWithinFlag < 0 {
		return 1, errors.New("--timeout and --start-within cannot be negative")
	}
	parent := cmd.Context()
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	if waitTimeoutFlag > 0 {
		var stop context.CancelFunc
		ctx, stop = context.WithTimeout(ctx, waitTimeoutFlag)
		defer stop()
	}

	results := make([]session.WaitResult, len(names))
	errs := make([]error, len(names))
	var wg sync.WaitGroup
	for i, name := range names {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i], errs[i] = session.WaitForAgent(ctx, name, session.WaitOptions{Poll: waitPoll, StartWithin: waitStartWithinFlag})
			// One answer is enough with --any, and a session that cannot be
			// read ends the wait for all of them.
			if waitAnyFlag || (errs[i] != nil && ctx.Err() == nil) {
				cancel()
			}
		}()
	}
	wg.Wait()

	timedOut := false
	for i, err := range errs {
		switch {
		case err == nil:
		case errors.Is(err, context.DeadlineExceeded):
			timedOut = true
		case errors.Is(err, context.Canceled):
			// Stopped because another session ended the wait.
		default:
			return 1, fmt.Errorf("session %q: %w", names[i], err)
		}
	}

	out := cmd.OutOrStdout()
	if waitJSONFlag {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		if err := enc.Encode(results); err != nil {
			return 1, err
		}
	} else {
		for _, result := range results {
			fmt.Fprintln(out, describeWaitResult(result))
		}
	}

	code := 0
	// A result that did not end is either cut short (by the timeout, or by
	// another session under --any) or an agent that never started a turn
	// within --start-within. Only the second is reported as such.
	anyEnded, notStarted := false, false
	for _, result := range results {
		if result.Ended {
			anyEnded = true
		} else if result.State != session.AgentWorking {
			notStarted = true
		}
	}
	if timedOut || (waitAnyFlag && anyEnded) {
		notStarted = false
	}
	for _, result := range results {
		if !result.Ended {
			// What an agent that never started a turn was showing is not a
			// result of this wait.
			continue
		}
		switch result.State {
		case session.AgentFailed:
			code = waitExitFailed
		case session.AgentBlocked:
			if code != waitExitFailed {
				code = waitExitBlocked
			}
		}
	}
	if code == 0 && timedOut {
		code = waitExitTimeout
	}
	if code == 0 && notStarted {
		code = waitExitNotStarted
	}
	return code, nil
}

// describeWaitResult is one line such as
// "worker-1: blocked (question): Should I commit it?".
func describeWaitResult(result session.WaitResult) string {
	line := result.Name + ": " + result.State
	if !result.Ended && result.State != session.AgentWorking {
		// Not how a turn ended: the agent had not started one when the wait
		// stopped, so this is only what was there before.
		return line + " (no turn started)"
	}
	if result.State == session.AgentBlocked && result.Kind != "" {
		line += " (" + result.Kind + ")"
	}
	if result.Reason != "" && result.State != session.AgentWorking && result.State != session.AgentIdle {
		line += ": " + result.Reason
	}
	return line
}

func init() {
	sessionCmd.AddCommand(sessionWaitCmd)
	sessionWaitCmd.Flags().DurationVar(&waitTimeoutFlag, "timeout", 30*time.Minute, "Give up after this long (0 waits without limit)")
	sessionWaitCmd.Flags().DurationVar(&waitStartWithinFlag, "start-within", 0, "Give an idle agent this long to start a turn before reporting it idle")
	sessionWaitCmd.Flags().BoolVar(&waitAnyFlag, "any", false, "Return as soon as one agent stops, instead of waiting for all")
	sessionWaitCmd.Flags().BoolVar(&waitJSONFlag, "json", false, "Print the results as JSON")
}
