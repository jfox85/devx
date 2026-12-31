package cmd

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"time"

	"github.com/jfox85/devx/agy"
	"github.com/jfox85/devx/config"
	"github.com/jfox85/devx/piagent"
	"github.com/jfox85/devx/pichat"
	"github.com/jfox85/devx/session"
	"github.com/jfox85/devx/web"
	"github.com/spf13/cobra"
)

var piChatPane = regexp.MustCompile(`^%[0-9]+$`)

func validatePiChatLaunch(sess *session.Session, pane, managed string) error {
	if !piChatPane.MatchString(pane) {
		return fmt.Errorf("run devx pi in a DevX tmux pane")
	}
	if managed != "" || sess.ManagedAgent != "" || sess.LocalOnly != nil {
		return fmt.Errorf("Pi Chat currently supports human-owned sessions; managed agents keep their existing TUI")
	}
	if sess.Target.Type != "" && sess.Target.Type != "host" && sess.Target.Type != "docker" && sess.Target.Type != "gatepost" {
		return fmt.Errorf("Pi Chat does not support target %q", sess.Target.Type)
	}
	if sess.IsContainerized() && !regexp.MustCompile(`^[a-f0-9]{64}$`).MatchString(sess.Target.ContainerID) {
		return fmt.Errorf("container Pi Chat needs the recorded full container ID")
	}
	return nil
}
func piChatArgs(defaults, args []string, extension string) []string {
	// Explicit extensions still load with --no-extensions. Put the bridge before
	// user options so a Pi option terminator cannot turn it into prompt text.
	out := []string{"-e", extension}
	out = append(out, defaults...)
	return append(out, args...)
}

var piCmd = &cobra.Command{
	Use:   "pi [Pi options...]",
	Short: "Run interactive Pi with the optional web Chat/Terminal view",
	Long: `Run Pi in the current human-owned DevX tmux pane, with a structured
web conversation view of the same process. Other tabs and TUIs are unchanged.
All arguments are passed to Pi, for example:

  devx pi --model anthropic-cli/claude-opus-5-5
  devx pi --continue

Open this session in DevX Web and choose Chat or Terminal. Chat supports native
commands, attachments and standard questions; Terminal handles custom widgets
and commands marked Terminal-only. Send requires an empty terminal editor;
while Pi works, explicitly choose Queue follow-up or Redirect now.
Existing Pi processes need to be
resumed through this command to opt in. Human-owned host connections then
apply routine Chat bridge updates automatically when idle, without restarting Pi.
Updates wait for queued input, dialogs, terminal drafts and pending requests.
Managed/container connections retain manual bridge updates.
For Docker/Gatepost targets, run this host wrapper in a dedicated host tmux
pane of the session. It executes Pi inside the verified container without
restarting another pane or publishing a port. Pi must be installed in the image.
pi_mcp.pi_command and pi_mcp.pi_args from your own config are honored.`,
	DisableFlagParsing: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
			return cmd.Help()
		}
		name := session.GetCurrentSessionName()
		if name == "" {
			return fmt.Errorf("run devx pi inside an existing DevX session worktree")
		}
		store, err := session.LoadSessions()
		if err != nil {
			return err
		}
		sess := store.Sessions[name]
		if sess == nil {
			return fmt.Errorf("session not found")
		}
		pane := os.Getenv("TMUX_PANE")
		if err := validatePiChatLaunch(sess, pane, os.Getenv("DEVX_PI_AGENT_ID")); err != nil {
			return err
		}
		p := (piagent.Tmux{}).Pane(pane)
		if !p.Exists || p.Dead || !p.InSession(name) {
			return fmt.Errorf("current tmux pane does not belong to DevX session %q", name)
		}
		// Recreated sessions are fenced by both instance and creation time. A legacy
		// record without creation time cannot safely advertise a capability.
		if sess.CreatedAt.IsZero() {
			return fmt.Errorf("session has no creation time; repair its metadata before enabling Chat")
		}
		// A no-worktree session's state dir is not a repository; git would
		// walk up and edit whatever repository contains it.
		if !sess.IsNoWorktree() {
			if err := pichat.IgnoreRuntimeFiles(sess.Path); err != nil {
				return err
			}
		}
		args = withStartModel(sess, args)
		if sess.IsContainerized() {
			return runContainerPiChat(cmd, sess, pane, args)
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		extension, err := pichat.WriteExtension(filepath.Join(home, ".config", "devx", "pi-chat"))
		if err != nil {
			return err
		}
		defer os.Remove(extension)
		bin := config.OwnerConfig().GetString("pi_mcp.pi_command")
		if bin == "" {
			bin = "pi"
		}
		child := exec.CommandContext(cmd.Context(), bin, piChatArgs(config.OwnerConfig().GetStringSlice("pi_mcp.pi_args"), args, extension)...)
		child.Env = append(os.Environ(), "DEVX_PI_CHAT_DIR="+filepath.Join(sess.Path, ".devx", "pi-chat"), "DEVX_PI_CHAT_WORKTREE="+sess.Path, "DEVX_PI_CHAT_SESSION_INSTANCE="+sess.InstanceID, "DEVX_PI_CHAT_SESSION_CREATED_AT="+sess.CreatedAt.Format(time.RFC3339Nano))
		child.Stdin = cmd.InOrStdin()
		child.Stdout = cmd.OutOrStdout()
		child.Stderr = cmd.ErrOrStderr()
		return runAgentChild(child, sess, piStartModel(sess))
	},
}

// withStartModel puts the model and effort chosen for the session's first launch before
// the caller's own arguments, so an explicit --model there still wins.
func withStartModel(sess *session.Session, args []string) []string {
	model := piStartModel(sess)
	if model == "" {
		return args
	}
	chosen := []string{"--model", model}
	if sess.StartEffort != "" {
		chosen = append(chosen, "--thinking", sess.StartEffort)
	}
	return append(chosen, args...)
}

// piStartModel is the session's start model if it is one of Pi's; an agy
// model chosen for the session means nothing to Pi.
func piStartModel(sess *session.Session) string {
	if agy.ModelID(sess.StartModel) != "" {
		return ""
	}
	return sess.StartModel
}

// startModelSettled is how long an agent must run before its start model counts as
// used. One that quits sooner (not signed in, say) gets it again next time.
var startModelSettled = 20 * time.Second

// runAgentChild runs an agent and, once it is up, drops the start model it was
// given: the next launch resumes the conversation on whatever model it is on by
// then. With none given, one chosen for another agent is left for that agent.
func runAgentChild(child *exec.Cmd, sess *session.Session, given string) error {
	if err := child.Start(); err != nil {
		return err
	}
	if given == "" {
		return child.Wait()
	}
	done := make(chan error, 1)
	go func() { done <- child.Wait() }()
	select {
	case err := <-done:
		return err
	case <-time.After(startModelSettled):
	}
	// Nothing is printed on failure: the agent owns the screen by now.
	_ = session.ClearStartModel(sess)
	return <-done
}

func init() { rootCmd.AddCommand(piCmd) }

func containerPiChatArgs(sess *session.Session, pane, id, bin string, defaults, args []string) []string {
	out := []string{"exec", "-it", "--workdir", "/workspace"}
	for _, value := range []string{"TMUX_PANE=" + pane, "DEVX_PI_CHAT_DIR=/tmp/devx-pi-chat-registry", "DEVX_PI_CHAT_WORKTREE=" + sess.Path, "DEVX_PI_CHAT_CONTAINER_ID=" + id, "DEVX_PI_CHAT_SESSION_INSTANCE=" + sess.InstanceID, "DEVX_PI_CHAT_SESSION_CREATED_AT=" + sess.CreatedAt.Format(time.RFC3339Nano)} {
		out = append(out, "--env", value)
	}
	out = append(out, id, bin)
	return append(out, piChatArgs(defaults, args, "/workspace/.devx/pi-chat/bridge-container.mjs")...)
}
func runContainerPiChat(cmd *cobra.Command, sess *session.Session, pane string, args []string) error {
	id, err := web.VerifyPiChatContainer(cmd.Context(), sess)
	if err != nil {
		return fmt.Errorf("container identity or worktree mount could not be verified")
	}
	if err = installContainerPiChat(sess.Path); err != nil {
		return fmt.Errorf("install container Chat source: %w", err)
	}
	bin := config.OwnerConfig().GetString("pi_mcp.pi_command")
	if bin == "" {
		bin = "pi"
	}
	child := exec.CommandContext(cmd.Context(), "docker", containerPiChatArgs(sess, pane, id, bin, config.OwnerConfig().GetStringSlice("pi_mcp.pi_args"), args)...)
	child.Stdin = cmd.InOrStdin()
	child.Stdout = cmd.OutOrStdout()
	child.Stderr = cmd.ErrOrStderr()
	return runAgentChild(child, sess, piStartModel(sess))
}
