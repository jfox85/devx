package cmd

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/jfox85/devx/agy"
	"github.com/jfox85/devx/piagent"
	"github.com/jfox85/devx/pichat"
	"github.com/jfox85/devx/session"
	"github.com/spf13/cobra"
)

var agyChatCmd = &cobra.Command{
	Use:   "chat [-c] [--dangerously-skip-permissions]",
	Short: "Run Antigravity as a DevX web Chat (Agent Client Protocol)",
	Long: `Run agy behind DevX's web Chat instead of the agy terminal UI.

This pane runs 'agy acp' and serves the session window's Chat view in the
DevX web app and desktop app: messages, tool calls, permission prompts, stop,
models, modes (/mode plan) and agy's slash commands. While agy works, a
message can wait in the queue or redirect the current turn. A permission prompt
flags the session "agy needs your permission" until it is answered. Local
file links in replies (worktree files and agy's conversation folder) open in
the Chat's file viewer.

  -c, --continue                    resume this worktree's latest agy conversation
  --dangerously-skip-permissions    approve every tool call without asking

One process owns the conversation at a time. Press t in this pane to switch
to the agy terminal UI on the same conversation; when you quit it, the Chat
resumes. Press q to quit.

Host sessions only for now; container sessions keep the agy terminal UI.`,
	DisableFlagParsing: true,
	SilenceUsage:       true,
	RunE:               runAgyChat,
}

func init() { agyCmd.AddCommand(agyChatCmd) }

type agyChatOptions struct {
	continueLatest bool
	yolo           bool
}

func parseAgyChatArgs(args []string) (agyChatOptions, error) {
	var o agyChatOptions
	for _, a := range args {
		switch a {
		case "-c", "--continue":
			o.continueLatest = true
		case "--dangerously-skip-permissions":
			o.yolo = true
		default:
			return o, fmt.Errorf("unknown option %q for devx agy chat", a)
		}
	}
	return o, nil
}

// agyChatBridgeArgs returns node's arguments for the bridge. A conversation id
// (after a terminal hand-off) takes precedence over --continue.
// model is the one chosen for the session's first launch, if any. modelDir is
// where the bridge remembers each conversation's model, and queueDir where it
// keeps queued messages; both are outside the worktree, so repository files
// cannot stand in for them.
func agyChatBridgeArgs(bridge, bin, conversation, handoffFile, modelDir, queueDir, model string, o agyChatOptions) []string {
	// agy acp has no --settings flag and does not stop at the folder-trust
	// prompt, so unlike the TUI it needs no per-run trusted workspace.
	out := []string{bridge, "--agy", bin, "--handoff-file", handoffFile, "--model-dir", modelDir, "--queue-dir", queueDir, "--devx", devxExecutable()}
	if o.yolo {
		out = append(out, "--agy-arg", "--dangerously-skip-permissions")
	}
	if model != "" {
		out = append(out, "--model", model)
	}
	if conversation != "" {
		out = append(out, "--conversation", conversation)
	} else if o.continueLatest {
		out = append(out, "--continue")
	}
	return out
}

// parseAgyHandoff reads what the bridge left when it stopped: the
// conversation and, on a second line, the model chosen for it, if any.
func parseAgyHandoff(data []byte) (conversation, model string) {
	conversation, model, _ = strings.Cut(strings.TrimSpace(string(data)), "\n")
	return conversation, model
}

func runAgyChat(cmd *cobra.Command, args []string) error {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		return cmd.Help()
	}
	opts, err := parseAgyChatArgs(args)
	if err != nil {
		return err
	}
	name := session.GetCurrentSessionName()
	if name == "" {
		return fmt.Errorf("run devx agy chat inside an existing DevX session worktree")
	}
	store, err := session.LoadSessions()
	if err != nil {
		return err
	}
	sess := store.Sessions[name]
	if sess == nil {
		return fmt.Errorf("session not found")
	}
	if sess.IsNoWorktree() {
		return errAgyNoWorktree
	}
	pane := os.Getenv("TMUX_PANE")
	if err := validatePiChatLaunch(sess, pane, os.Getenv("DEVX_PI_AGENT_ID")); err != nil {
		return err
	}
	if p := (piagent.Tmux{}).Pane(pane); !p.Exists || p.Dead || !p.InSession(name) {
		return fmt.Errorf("current tmux pane does not belong to DevX session %q", name)
	}
	if sess.IsContainerized() {
		return fmt.Errorf("agy Chat supports host sessions only; use devx agy in container sessions")
	}
	if sess.CreatedAt.IsZero() {
		return fmt.Errorf("session has no creation time; repair its metadata before enabling Chat")
	}
	if err := pichat.IgnoreRuntimeFiles(sess.Path); err != nil {
		return err
	}
	node, err := exec.LookPath("node")
	if err != nil {
		return fmt.Errorf("agy Chat needs Node.js (node) on PATH")
	}
	runtimeDir, err := pichat.DefaultRuntimeDir()
	if err != nil {
		return err
	}
	bridge, err := pichat.WriteACPBridge(runtimeDir)
	if err != nil {
		return err
	}
	if path, err := agy.GlobalHooksPath(); err == nil {
		if _, err := agy.InstallHooks(path, devxExecutable(), true); err != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "Warning: could not install DevX agy hooks: %v\n", err)
		}
	}
	bin := agy.Command()
	handoff, err := os.CreateTemp(runtimeDir, "agy-handoff-*")
	if err != nil {
		return err
	}
	handoffFile := handoff.Name()
	handoff.Close()
	defer os.Remove(handoffFile)

	env := append(os.Environ(),
		// The bridge reports permission prompts through devx agy hook, and agy
		// passes this to its own hooks, so both flag this session.
		"SESSION_NAME="+name,
		"DEVX_PI_CHAT_DIR="+filepath.Join(sess.Path, ".devx", "pi-chat"),
		"DEVX_PI_CHAT_WORKTREE="+sess.Path,
		"DEVX_PI_CHAT_SESSION_INSTANCE="+sess.InstanceID,
		"DEVX_PI_CHAT_SESSION_CREATED_AT="+sess.CreatedAt.Format(time.RFC3339Nano))
	// Signals reach the foreground child through the terminal; the wrapper
	// stays alive so the pane does not fall back to its shell mid-run.
	sigs := make(chan os.Signal, 4)
	signal.Notify(sigs, os.Interrupt, syscall.SIGQUIT, syscall.SIGHUP, syscall.SIGTERM)
	defer signal.Stop(sigs)
	go func() {
		for sig := range sigs {
			// A closed pane or kill ends the bridge too; clean up and go.
			if sig == syscall.SIGHUP || sig == syscall.SIGTERM {
				os.Remove(handoffFile)
				os.Exit(1)
			}
		}
	}()

	conversation := ""
	for {
		startModel := agy.ModelID(sess.StartModel)
		child := exec.CommandContext(cmd.Context(), node, agyChatBridgeArgs(bridge, bin, conversation, handoffFile, filepath.Join(runtimeDir, "agy-models"), filepath.Join(runtimeDir, "agy-queues"), startModel, opts)...)
		child.Env = env
		child.Dir = sess.Path
		child.Stdin, child.Stdout, child.Stderr = cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr()
		err := runAgentChild(child, sess, startModel)
		data, _ := os.ReadFile(handoffFile)
		nextConversation, model := parseAgyHandoff(data)
		// The owner switched models in Chat, however briefly it ran: the next
		// launch must not go back to the start model.
		if startModel != "" && model != "" && model != startModel {
			_ = session.ClearStartModel(sess)
		}
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) || exitErr.ExitCode() != pichat.HandoffExitCode {
			if errors.As(err, &exitErr) {
				// os.Exit skips deferred cleanup, so remove the hand-off file first.
				os.Remove(handoffFile)
				signal.Stop(sigs)
				code := exitErr.ExitCode()
				if code < 0 {
					code = 1
				}
				os.Exit(code)
			}
			return err
		}
		// The chat ran, so its start model is used up. From here the bridge
		// remembers the conversation's model itself.
		if startModel != "" {
			_ = session.ClearStartModel(sess)
			sess.StartModel = ""
		}
		conversation = nextConversation
		tuiArgs := []string{}
		if model != "" {
			tuiArgs = append(tuiArgs, "--model", model)
		}
		if conversation != "" {
			tuiArgs = append(tuiArgs, "--conversation", conversation)
		} else {
			tuiArgs = append(tuiArgs, "-c")
		}
		if opts.yolo {
			tuiArgs = append(tuiArgs, "--dangerously-skip-permissions")
		}
		tui := exec.CommandContext(cmd.Context(), bin, agy.LaunchArgs(tuiArgs, sess.Path)...)
		tui.Dir = sess.Path
		tui.Stdin, tui.Stdout, tui.Stderr = cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr()
		if err := tui.Run(); err != nil {
			var tuiExit *exec.ExitError
			if !errors.As(err, &tuiExit) {
				return err
			}
		}
		fmt.Fprintln(cmd.OutOrStdout(), "Returning to Antigravity Chat…")
	}
}
