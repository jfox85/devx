package cmd

import (
	"fmt"
	"time"

	"github.com/jfox85/devx/session"
	"github.com/spf13/cobra"
)

var (
	snoozeForFlag   time.Duration
	snoozeUntilFlag string
	snoozeWakeFlag  bool
)

var sessionSnoozeCmd = &cobra.Command{
	Use:   "snooze <name>",
	Short: "Hide a session until a time",
	Long: `Hide a session from the main list until a time. It keeps its worktree,
branch and tmux session. It comes back by itself at that time, and earlier if
its agent asks a question, needs a permission or fails, or if you send it a
prompt.

  devx session snooze my-feature --for 2h
  devx session snooze my-feature --until 2026-01-05T09:00:00-08:00
  devx session snooze my-feature --wake`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		name := args[0]
		if snoozeWakeFlag {
			if snoozeForFlag != 0 || snoozeUntilFlag != "" {
				return fmt.Errorf("--wake cannot be combined with --for or --until")
			}
			if err := session.Wake(name); err != nil {
				return fmt.Errorf("failed to wake session %q: %w", name, err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Woke session '%s'\n", name)
			notifyWebServer(name, false, "")
			return nil
		}
		var until time.Time
		switch {
		case snoozeForFlag != 0 && snoozeUntilFlag != "":
			return fmt.Errorf("use --for or --until, not both")
		case snoozeForFlag < 0:
			return fmt.Errorf("--for must be a positive duration")
		case snoozeForFlag != 0:
			until = time.Now().Add(snoozeForFlag)
		case snoozeUntilFlag != "":
			parsed, err := time.Parse(time.RFC3339, snoozeUntilFlag)
			if err != nil {
				return fmt.Errorf("--until must be an RFC 3339 time such as 2026-01-05T09:00:00-08:00")
			}
			until = parsed
		default:
			return fmt.Errorf("say how long with --for (for example 2h) or --until")
		}
		if err := session.Snooze(name, until); err != nil {
			return fmt.Errorf("failed to snooze session %q: %w", name, err)
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Snoozed session '%s' until %s\n", name, until.Local().Format("Mon 2 Jan 15:04"))
		notifyWebServer(name, false, "")
		return nil
	},
}

func init() {
	sessionCmd.AddCommand(sessionSnoozeCmd)
	sessionSnoozeCmd.Flags().DurationVar(&snoozeForFlag, "for", 0, "How long to snooze, for example 90m or 48h")
	sessionSnoozeCmd.Flags().StringVar(&snoozeUntilFlag, "until", "", "When the session comes back, as an RFC 3339 time")
	sessionSnoozeCmd.Flags().BoolVar(&snoozeWakeFlag, "wake", false, "End the snooze now")
}
