package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jfox85/devx/session"
	"github.com/spf13/cobra"
)

var (
	autoDoneDryRunFlag   bool
	autoDoneIdleDaysFlag int
	autoDoneNoPRsFlag    bool
	autoDoneJSONFlag     bool
	// autoDonePRLookup is a test seam.
	autoDonePRLookup session.PRLookup = session.GitHubPRs
)

var sessionAutoDoneCmd = &cobra.Command{
	Use:   "auto-done",
	Short: "File finished sessions as Done",
	Long: `File sessions that are clearly finished on the Done shelf: their pull
request was merged or closed, or nothing has happened in them for --idle-days.
Nothing is deleted: the worktree, branch and tmux session stay, and a new
prompt or flag reopens the session.

A session is left alone when it is pinned, snoozed, working, waiting on a
question, permission request, review or error, or set to never be filed
automatically (devx session done <name> --auto never). An open pull request
keeps a session however long it has been quiet.

A merged or closed pull request files a session only if it ended after the
session's last activity (an agent turn, a flag, opening it, a commit in its
worktree, or reopening or waking it), so an old PR on a reused branch, or
work after the merge, keeps it. Pull requests from forks are ignored.

Pull requests are looked up with the GitHub CLI (gh). If that fails for a
repository, its sessions are left alone this run and a warning is printed.
With --no-prs only quiet sessions are filed.

  devx session auto-done --dry-run
  devx session auto-done --idle-days 14
  devx session auto-done --no-prs`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		if autoDoneIdleDaysFlag < 0 {
			return errors.New("--idle-days cannot be negative (0 turns idle filing off)")
		}
		if cmd.Context() == nil {
			cmd.SetContext(context.Background())
		}
		opts := session.AutoDoneOptions{
			IdleAfter: time.Duration(autoDoneIdleDaysFlag) * 24 * time.Hour,
			DryRun:    autoDoneDryRunFlag,
		}
		if !autoDoneNoPRsFlag {
			opts.LookupPRs = autoDonePRLookup
		}
		opts.Warn = func(msg string) { fmt.Fprintln(cmd.ErrOrStderr(), "Warning:", msg) }
		results, err := session.RunAutoDone(cmd.Context(), opts)
		if err != nil {
			return err
		}
		out := cmd.OutOrStdout()
		if autoDoneJSONFlag {
			if results == nil {
				results = []session.AutoDoneResult{}
			}
			// done_command output goes to stderr so stdout stays JSON.
			for _, r := range results {
				if r.Filed {
					runDoneCommandFor(cmd.ErrOrStderr(), cmd.ErrOrStderr(), r.Name, r.DoneAt)
				}
			}
			if len(results) > 0 && !autoDoneDryRunFlag {
				notifyWebServer(results[0].Name, false, "")
			}
			enc := json.NewEncoder(out)
			enc.SetIndent("", "  ")
			return enc.Encode(results)
		}
		if len(results) == 0 {
			fmt.Fprintln(out, "Nothing to file.")
			return nil
		}
		for _, r := range results {
			if autoDoneDryRunFlag {
				fmt.Fprintf(out, "Would file %s: %s\n", r.Name, r.Reason)
			} else {
				fmt.Fprintf(out, "Filed %s: %s\n", r.Name, r.Reason)
				runDoneCommandFor(out, cmd.ErrOrStderr(), r.Name, r.DoneAt)
			}
		}
		if !autoDoneDryRunFlag {
			// Ask an open web UI to reload its list once.
			notifyWebServer(results[0].Name, false, "")
		}
		return nil
	},
}

func init() {
	sessionCmd.AddCommand(sessionAutoDoneCmd)
	sessionAutoDoneCmd.Flags().BoolVar(&autoDoneDryRunFlag, "dry-run", false, "Show what would be filed without changing anything")
	sessionAutoDoneCmd.Flags().IntVar(&autoDoneIdleDaysFlag, "idle-days", 7, "File sessions with no activity for this many days (0 turns this off)")
	sessionAutoDoneCmd.Flags().BoolVar(&autoDoneNoPRsFlag, "no-prs", false, "Do not look up pull requests")
	sessionAutoDoneCmd.Flags().BoolVar(&autoDoneJSONFlag, "json", false, "Print the results as JSON")
}
