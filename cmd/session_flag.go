package cmd

import (
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/jfox85/devx/session"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

var (
	clearFlag     bool
	forceFlagFlag bool
	flagKind      string
	flagWorking   bool
	flagIdle      bool
)

var sessionFlagCmd = &cobra.Command{
	Use:   "flag <name> [reason]",
	Short: "Flag a session for attention",
	Long: `Flag a session to indicate it needs attention. This will show a visual indicator 
in the TUI and can be used by external tools (like Claude Code) to signal when work is complete.

Agent hooks can also report what the agent is doing:

  devx session flag <name> --working                  the agent started a turn
  devx session flag <name> --idle                     the turn stopped without needing you
  devx session flag <name> "Pi finished" --kind turn_finished
  devx session flag <name> "Rebase first?" --kind question

Kinds are turn_finished, question, permission, error, artifact, review and
manual. A question, permission or review stays flagged until it is answered or
cleared; opening the session only marks it seen, and a finished turn or a new
artifact does not replace it. Without --kind, the reasons that existing hooks
send ("Claude Done", "... is waiting for your input") are recognised and any
other text is a manual flag. A flag without --kind raised from inside the
session is skipped unless --force is given.`,
	Args: cobra.RangeArgs(1, 2),
	RunE: runSessionFlag,
}

func init() {
	sessionCmd.AddCommand(sessionFlagCmd)
	sessionFlagCmd.Flags().BoolVar(&clearFlag, "clear", false, "Clear the attention flag instead of setting it")
	sessionFlagCmd.Flags().BoolVar(&forceFlagFlag, "force", false, "Force flagging even if it's the current session")
	sessionFlagCmd.Flags().StringVar(&flagKind, "kind", "", "Why the session needs attention: turn_finished, question, permission, error, artifact, review or manual")
	sessionFlagCmd.Flags().BoolVar(&flagWorking, "working", false, "Record that the session's agent started a turn (clears its waiting flag)")
	sessionFlagCmd.Flags().BoolVar(&flagIdle, "idle", false, "Record that the agent stopped without needing you (for example a cancelled turn); leaves any flag alone")
}

func runSessionFlag(cmd *cobra.Command, args []string) error {
	sessionName := args[0]

	if flagWorking || flagIdle {
		if flagWorking && flagIdle {
			return fmt.Errorf("--working and --idle cannot be combined")
		}
		if clearFlag || len(args) > 1 || flagKind != "" {
			return fmt.Errorf("--working and --idle cannot be combined with --clear, --kind or a reason")
		}
		if err := session.SetAgentWorking(sessionName, flagWorking); err != nil {
			return fmt.Errorf("failed to record working state: %w", err)
		}
		if flagWorking {
			fmt.Printf("Marked session '%s' as working\n", sessionName)
		} else {
			fmt.Printf("Marked session '%s' as idle\n", sessionName)
		}
		// flagged=false only asks the browser to reload the list. Reporting a
		// kept flag as set would raise a notification on every turn start.
		notifyWebServer(sessionName, false, "")
		return nil
	}
	if flagKind != "" && !session.IsValidAttentionKind(flagKind) {
		return fmt.Errorf("unknown --kind %q (use turn_finished, question, permission, error, artifact, review or manual)", flagKind)
	}

	if clearFlag {
		if len(args) > 1 || flagKind != "" {
			return fmt.Errorf("--clear cannot be combined with --kind or a reason")
		}
		// Clear the flag
		if err := session.ClearAttentionFlag(sessionName); err != nil {
			return fmt.Errorf("failed to clear attention flag: %w", err)
		}
		fmt.Printf("Cleared attention flag for session '%s'\n", sessionName)
		notifyWebServer(sessionName, false, "")
		return nil
	}

	// Set the flag
	reason := "manual"
	if len(args) > 1 {
		reason = args[1]
	}

	// A plain flag raised from inside the session is skipped unless forced:
	// the owner is already looking at it. A flag with --kind is an agent
	// reporting how its turn ended, which must always be recorded.
	if !forceFlagFlag && flagKind == "" {
		currentSession := session.GetCurrentSessionName()
		if currentSession == sessionName {
			fmt.Printf("Not flagging session '%s' because it's currently active (use --force to override)\n", sessionName)
			return nil
		}
	}

	applied, err := session.FlagAttention(sessionName, reason, "manual", flagKind)
	if err != nil {
		return fmt.Errorf("failed to set attention flag: %w", err)
	}
	if !applied {
		// The session is already waiting on something this must not replace.
		// Saying "flagged" would be untrue, and so would a notification.
		open := "an open request"
		if store, err := session.LoadSessions(); err == nil {
			if sess, ok := store.GetSession(sessionName); ok && sess.AttentionFlag {
				open = fmt.Sprintf("its open %s (%s)", sess.EffectiveAttentionKind(), sess.AttentionReason)
			}
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Session '%s' keeps %s; the new flag was not recorded\n", sessionName, open)
		notifyWebServer(sessionName, false, "")
		return nil
	}

	fmt.Fprintf(cmd.OutOrStdout(), "Flagged session '%s' for attention (reason: %s)\n", sessionName, reason)
	notifyWebServer(sessionName, true, reason)
	return nil
}

// notifyWebServer fires a POST to /api/sessions/flag-notify so the browser
// learns about the flag change immediately via SSE. All errors are silently
// ignored — the web server may not be running, which is fine.
func notifyWebServer(name string, flagged bool, reason string) {
	token := viper.GetString("web_secret_token")
	port := viper.GetInt("web_port")
	if token == "" || port == 0 {
		return
	}
	flaggedStr := "false"
	if flagged {
		flaggedStr = "true"
	}
	q := url.Values{}
	q.Set("name", name)
	q.Set("flagged", flaggedStr)
	if reason != "" {
		q.Set("reason", reason)
	}
	// 127.0.0.1, not "localhost": the server binds IPv4 loopback, and the
	// token must not go to whatever answers on ::1.
	addr := fmt.Sprintf("http://127.0.0.1:%d/api/sessions/flag-notify?%s", port, q.Encode())
	req, err := http.NewRequest(http.MethodPost, addr, nil)
	if err != nil {
		return
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := (&http.Client{Timeout: 2 * time.Second}).Do(req)
	if err != nil {
		return
	}
	resp.Body.Close()
}
