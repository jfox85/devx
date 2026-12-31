package cmd

import (
	"fmt"
	"time"

	"github.com/jfox85/devx/session"
	"github.com/spf13/cobra"
)

var sessionAutoResumeCmd = &cobra.Command{
	Use:   "auto-resume <name> [on|off]",
	Short: "Choose whether a session continues when its provider quota comes back",
	Long: `When a Pi or Antigravity chat stops because its provider's quota ran out,
devx web waits until the quota resets and sends the agent "Please continue".
Turn that off for a session to leave it stopped. Without on or off this shows
the current setting and when the session is due to continue.

  devx session auto-resume my-feature
  devx session auto-resume my-feature off
  devx session auto-resume my-feature on

To turn it off for every session, set auto_resume: off in your own config file
(~/.config/devx/config.yaml).`,
	Args: cobra.RangeArgs(1, 2),
	RunE: func(cmd *cobra.Command, args []string) error {
		name, out := args[0], cmd.OutOrStdout()
		if len(args) == 2 {
			if args[1] != "on" && args[1] != "off" {
				return fmt.Errorf("say on or off, not %q", args[1])
			}
			if err := session.SetAutoResume(name, args[1] == "on"); err != nil {
				return fmt.Errorf("failed to update session %q: %w", name, err)
			}
			notifyWebServer(name, false, "")
		}
		store, err := session.LoadSessions()
		if err != nil {
			return err
		}
		sess, ok := store.GetSession(name)
		if !ok {
			return fmt.Errorf("%w: %s", session.ErrSessionNotFound, name)
		}
		at := sess.QuotaResumeAt(time.Now()).Local().Format("Mon 2 Jan 15:04")
		waiting := !sess.QuotaResumeAt(time.Now()).IsZero()
		switch off := sess.AutoResume == session.AutoResumeNever; {
		case !session.AutoResumeEnabled():
			fmt.Fprintf(out, "Auto-resume is off for every session (auto_resume in your config), so '%s' will not continue by itself.\n", name)
		case waiting && !off && !sess.EffectiveDoneAt().IsZero():
			fmt.Fprintf(out, "Auto-resume is on for '%s', but it is filed Done, so it will not continue unless you reopen it.\n", name)
		case off && waiting:
			fmt.Fprintf(out, "Auto-resume is off for '%s'. Its quota is due back %s.\n", name, at)
		case off:
			fmt.Fprintf(out, "Auto-resume is off for '%s'.\n", name)
		case waiting:
			fmt.Fprintf(out, "Auto-resume is on for '%s'. It is out of quota and due to continue %s.\n", name, at)
		default:
			fmt.Fprintf(out, "Auto-resume is on for '%s'.\n", name)
		}
		return nil
	},
}

func init() {
	sessionCmd.AddCommand(sessionAutoResumeCmd)
}
