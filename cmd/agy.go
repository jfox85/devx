package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/jfox85/devx/agy"
	"github.com/jfox85/devx/session"
	"github.com/spf13/cobra"
)

var agyCmd = &cobra.Command{
	Use:   "agy [agy options...]",
	Short: "Run the Antigravity CLI (agy) in a DevX session",
	Long: `Run agy in the current DevX session worktree. All arguments are passed to agy:

  devx agy -c                                   continue this worktree's latest conversation
  devx agy -c --dangerously-skip-permissions    same, without permission prompts

DevX adds two things:
  - It trusts the session worktree for this run (agy's --settings, never
    saved), so new worktrees do not stop at agy's folder-trust prompt.
  - It installs DevX's agy hooks once (~/.gemini/config/hooks.json), which flag
    the session when agy finishes a turn or asks a question and clear the flag
    when a new turn starts. See 'devx agy init-hooks'.

The binary is "agy" from PATH; set agy.command in the DevX config to override.`,
	DisableFlagParsing: true,
	SilenceUsage:       true,
	RunE:               runAgy,
}

var agyHookCmd = &cobra.Command{
	Use:    "hook",
	Short:  "agy lifecycle hook handler (reads the hook payload on stdin)",
	Hidden: true,
	Args:   cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		runAgyHook(cmd.InOrStdin(), cmd.OutOrStdout())
		return nil
	},
}

var agyInitHooksDryRun bool
var agyInitHooksQuiet bool

var agyInitHooksCmd = &cobra.Command{
	Use:   "init-hooks",
	Short: "Install DevX's agy hooks for session status",
	Long: `Add DevX's named entry ("` + agy.HookName + `") to agy's user hooks file,
~/.gemini/config/hooks.json, keeping every other hook. The hooks run
'devx agy hook', which only acts inside DevX sessions:

  - Stop (agy finished its turn): flag "` + agy.ReasonWaiting + `"
    (or "` + agy.ReasonError + `" when the turn ended on an error or limit)
  - ask_question tool: flag "` + agy.ReasonQuestion + `"
  - SessionStart / first model call of a turn: clear DevX's agy flag

'devx agy' installs these automatically; this command is for agy sessions
started some other way. A backup of an existing file is written once to
hooks.json.devx-backup.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		path, err := agy.GlobalHooksPath()
		if err != nil {
			return err
		}
		bin := devxExecutable()
		if agyInitHooksDryRun {
			if agy.HooksInstalled(path, bin) {
				fmt.Fprintf(cmd.OutOrStdout(), "DevX agy hooks are already installed in %s\n", path)
				return nil
			}
			spec, _ := json.MarshalIndent(map[string]any{agy.HookName: agy.HookSpec(bin)}, "", "  ")
			fmt.Fprintf(cmd.OutOrStdout(), "Would add to %s:\n%s\n", path, spec)
			return nil
		}
		res, err := agy.InstallHooks(path, bin, true)
		if err != nil {
			return err
		}
		if agyInitHooksQuiet {
			return nil
		}
		if !res.Changed {
			fmt.Fprintf(cmd.OutOrStdout(), "DevX agy hooks are already installed in %s\n", path)
			return nil
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Installed DevX agy hooks in %s\n", path)
		if res.BackupPath != "" {
			fmt.Fprintf(cmd.OutOrStdout(), "Backup: %s\n", res.BackupPath)
		}
		fmt.Fprintln(cmd.OutOrStdout(), "Running agy sessions pick them up after a restart (or /hooks).")
		return nil
	},
}

func init() {
	rootCmd.AddCommand(agyCmd)
	agyCmd.AddCommand(agyHookCmd, agyInitHooksCmd)
	agyInitHooksCmd.Flags().BoolVar(&agyInitHooksDryRun, "dry-run", false, "show the entry without writing it")
	agyInitHooksCmd.Flags().BoolVarP(&agyInitHooksQuiet, "quiet", "q", false, "print nothing")
}

// errAgyNoWorktree: DevX tells agy to trust the session's folder, and here
// that is a folder other sessions share, with other repositories inside it.
var errAgyNoWorktree = errors.New("this session has no worktree of its own, and only Pi is set up to run there; run agy directly to use it without DevX")

func runAgy(cmd *cobra.Command, args []string) error {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		return cmd.Help()
	}
	worktree := ""
	current := &session.Session{}
	if name := session.GetCurrentSessionName(); name != "" {
		if store, err := session.LoadSessions(); err == nil {
			if sess := store.Sessions[name]; sess != nil {
				if sess.IsNoWorktree() {
					return errAgyNoWorktree
				}
				worktree, current = sess.Path, sess
				args = withAgyStartModel(sess, args)
				// The user is starting agy here, so an earlier agy "waiting"
				// flag is stale. agy fires no hook when it resumes a
				// conversation, so clear it at launch.
				if sess.AttentionFlag && agy.OwnsReason(sess.AttentionReason) && clearAgyAttention(store, name) {
					notifyWebServer(name, false, "")
				}
			}
		}
	}
	if worktree != "" {
		if path, err := agy.GlobalHooksPath(); err == nil {
			if res, err := agy.InstallHooks(path, devxExecutable(), true); err != nil {
				fmt.Fprintf(cmd.ErrOrStderr(), "Warning: could not install DevX agy hooks: %v\n", err)
			} else if res.Changed {
				fmt.Fprintf(cmd.ErrOrStderr(), "Installed DevX agy session-status hooks in %s\n", path)
			}
		}
	}

	child := exec.Command(agy.Command(), agy.LaunchArgs(args, worktree)...)
	child.Stdin = cmd.InOrStdin()
	child.Stdout = cmd.OutOrStdout()
	child.Stderr = cmd.ErrOrStderr()
	// The terminal delivers Ctrl-C/Ctrl-\ to agy too; agy decides what they
	// mean (cancel a turn, exit). The wrapper must outlive agy so the pane's
	// shell does not take the terminal back while agy still runs. Catch and
	// drop them with Notify rather than signal.Ignore: an ignored disposition
	// is inherited across exec, which would make agy and its children ignore
	// Ctrl-C too.
	sigs := make(chan os.Signal, 4)
	signal.Notify(sigs, os.Interrupt, syscall.SIGQUIT)
	defer signal.Stop(sigs)
	go func() {
		for range sigs {
		}
	}()
	err := runAgentChild(child, current, agy.ModelID(current.StartModel))
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		os.Exit(exitErr.ExitCode())
	}
	return err
}

// withAgyStartModel puts the agy model chosen for the session's first launch
// before the caller's own arguments, so an explicit --model there still wins.
func withAgyStartModel(sess *session.Session, args []string) []string {
	id := agy.ModelID(sess.StartModel)
	if id == "" {
		return args
	}
	return append([]string{"--model", id}, args...)
}

// clearAgyAttention clears the session flag only if agy set it, checked in
// the same locked update so another tool's newer flag is never cleared.
func clearAgyAttention(store *session.SessionStore, name string) bool {
	cleared := false
	err := store.UpdateSession(name, func(s *session.Session) {
		if s.AttentionFlag && agy.OwnsReason(s.AttentionReason) {
			s.ResetAttention()
			cleared = true
		}
	})
	return err == nil && cleared
}

// runAgyHook handles one agy hook call. It always answers "{}" (agy parses
// hook stdout strictly) and never fails the hook: DevX status is best effort.
func runAgyHook(stdin io.Reader, stdout io.Writer) {
	defer fmt.Fprintln(stdout, "{}")
	data, err := io.ReadAll(io.LimitReader(stdin, 4<<20))
	if err != nil {
		return
	}
	var ev agy.HookEvent
	if json.Unmarshal(data, &ev) != nil {
		return
	}
	action := agy.Decide(ev)
	if !action.Set && !action.Clear && !action.Idle {
		return
	}
	name := strings.TrimSpace(os.Getenv("SESSION_NAME"))
	if name == "" {
		name = session.GetCurrentSessionName()
	}
	if name == "" {
		return
	}
	store, err := session.LoadSessions()
	if err != nil {
		return
	}
	sess := store.Sessions[name]
	if sess == nil {
		return
	}
	if action.Clear || action.Idle {
		changed := false
		if action.Clear && sess.AttentionFlag && agy.OwnsReason(sess.AttentionReason) {
			changed = clearAgyAttention(store, name)
		}
		// Record the working state after the clear, so a flag another tool set
		// is still never cleared by agy. Whether there is a working mark to
		// end is decided under the store's lock, not from the copy read above:
		// a turn start written a moment ago must not be missed.
		changed = session.SetAgentWorkingKeepingFlag(name, action.Working) == nil && (action.Working || !sess.WorkingSince.IsZero()) || changed
		if changed {
			notifyWebServer(name, false, "")
		}
		return
	}
	if sess.AttentionFlag && sess.AttentionReason == action.Reason {
		return
	}
	if applied, err := session.FlagAttention(name, action.Reason, "agy", ""); err == nil {
		notifyWebServer(name, applied, action.Reason)
	}
}

// devxExecutable is the absolute path hooks run. It prefers the devx on PATH
// so every devx build (installed CLI, desktop sibling, dev builds) writes the
// same hooks.json entry instead of rewriting it, and falls back to this
// binary when devx is not on PATH.
func devxExecutable() string {
	if path, err := exec.LookPath("devx"); err == nil {
		if abs, err := filepath.Abs(path); err == nil {
			return abs
		}
	}
	exe, err := os.Executable()
	if err != nil {
		return "devx"
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	// The desktop app hosts a sibling CLI; never point hooks at the GUI.
	if filepath.Base(exe) == "devx-desktop" {
		return filepath.Join(filepath.Dir(exe), "devx")
	}
	if strings.HasSuffix(exe, ".test") {
		return "devx"
	}
	return exe
}
