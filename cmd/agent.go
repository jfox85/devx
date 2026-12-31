package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jfox85/devx/artifactbridge"
	"github.com/jfox85/devx/config"
	"github.com/jfox85/devx/piagent"
	"github.com/jfox85/devx/session"
	"github.com/jfox85/devx/version"
	"github.com/spf13/cobra"
)

// devx agent: the human-facing control surface for MCP-managed Pi agents.
// Takeover and release live here (and in the Pi TUI), never in MCP.

var agentJSONFlag bool

var agentCmd = &cobra.Command{
	Use:   "agent",
	Short: "Inspect and take control of MCP-managed Pi agents",
	Long: `Managed Pi agents run as a normal interactive Pi in a "pi-agent" tmux
window of a DevX session. Use these commands to see them, attach, and take or
release control. While a human has control, prompts queued over MCP wait.

Inside the Pi TUI, typing a message or pressing Escape also takes control;
/devx-release hands control back.`,
}

var agentListCmd = &cobra.Command{
	Use:   "list",
	Short: "List managed agents with reconciled state",
	RunE: func(cmd *cobra.Command, _ []string) error {
		m, err := newAgentManager()
		if err != nil {
			return err
		}
		views, err := m.List()
		if err != nil {
			return err
		}
		if agentJSONFlag {
			return writeJSONOut(cmd, views)
		}
		if len(views) == 0 {
			fmt.Fprintln(cmd.OutOrStdout(), "No managed Pi agents.")
			return nil
		}
		for _, v := range views {
			fmt.Fprintf(cmd.OutOrStdout(), "%s  session=%s  state=%s  control=%s(gen %d)  waiting=%d  pane=%s\n",
				v.Agent.ID, v.Agent.DevxSession, v.State, v.Agent.Lease.Holder, v.Agent.Lease.Generation, v.Waiting, v.Agent.Binding.PaneID)
		}
		return nil
	},
}

var agentStatusCmd = &cobra.Command{
	Use:   "status <agent-id>",
	Short: "Show an agent's state, control holder and tasks",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		m, err := newAgentManager()
		if err != nil {
			return err
		}
		v, err := m.AgentStatus(args[0])
		if err != nil {
			return err
		}
		tasks, err := m.Store.ListTasks(args[0])
		if err != nil {
			return err
		}
		if agentJSONFlag {
			type taskRow struct {
				ID, State, Note string
				HumanIntervened bool
				Phase           string `json:"phase"`
				Revision        int64  `json:"revision"`
				CancelOutcome   string `json:"cancel_outcome,omitempty"`
			}
			now := time.Now()
			rows := make([]taskRow, 0, len(tasks))
			for _, t := range tasks {
				rows = append(rows, taskRow{t.ID, t.State, t.Note, t.HumanIntervened, t.Phase(), t.Revision, t.CancelOutcome(now)})
			}
			return writeJSONOut(cmd, map[string]any{"agent": v, "tasks": rows})
		}
		a := v.Agent
		out := cmd.OutOrStdout()
		fmt.Fprintf(out, "Agent:       %s\nSession:     %s\nPi session:  %s\nState:       %s %s\nControl:     %s (generation %d, %s, since %s)\nPane:        %s (window %s)\nAttach:      %s\n",
			a.ID, a.DevxSession, a.PiSessionID, v.State, v.Detail, a.Lease.Holder, a.Lease.Generation, a.Lease.Reason, a.Lease.Since.Local().Format(time.RFC3339), a.Binding.PaneID, a.Binding.WindowID, v.AttachHint)
		now := time.Now()
		for _, t := range tasks {
			extra := t.Note
			if co := t.CancelOutcome(now); co != "" {
				extra = strings.TrimSpace(co + "  " + extra)
			}
			_, _ = fmt.Fprintf(out, "  %s  %-9s %-9s rev %-3d %s\n", t.ID, t.State, t.Phase(), t.Revision, extra)
		}
		return nil
	},
}

var agentAttachCmd = &cobra.Command{
	Use:   "attach <agent-id>",
	Short: "Attach to the agent's Pi window (inspect only; typing takes control)",
	Args:  cobra.ExactArgs(1),
	RunE: func(_ *cobra.Command, args []string) error {
		m, err := newAgentManager()
		if err != nil {
			return err
		}
		v, err := m.AgentStatus(args[0])
		if err != nil {
			return err
		}
		if !v.BindingOK || v.PaneForeign {
			return fmt.Errorf("agent %s binding is %s: %s", args[0], v.State, v.Detail)
		}
		a := v.Agent
		if _, err := m.Tmux.Run("select-window", "-t", a.Binding.WindowID); err != nil {
			return err
		}
		fmt.Printf("Attaching to %s (window %s). Typing a message takes control; /devx-release returns it.\n", a.DevxSession, a.Binding.WindowID)
		store, err := session.LoadSessions()
		if err != nil {
			return err
		}
		sess, ok := store.GetSession(a.DevxSession)
		if !ok {
			return fmt.Errorf("session %q not found", a.DevxSession)
		}
		return readyAttach(store, a.DevxSession, sess)
	},
}

var agentInspectLines int

var agentInspectCmd = &cobra.Command{
	Use:   "inspect <agent-id>",
	Short: "Print the agent's current Pi screen without attaching or taking control",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		m, err := newAgentManager()
		if err != nil {
			return err
		}
		out, err := m.Inspect(args[0], agentInspectLines)
		if err != nil {
			return err
		}
		fmt.Fprintln(cmd.OutOrStdout(), out)
		return nil
	},
}

var agentTakeoverCmd = &cobra.Command{
	Use:   "takeover <agent-id>",
	Short: "Take control: queued MCP prompts stop being delivered until release",
	Long: `Take control of a managed agent. After this returns, no queued MCP prompt
that had not already reached Pi will be delivered until you release. Work that
already reached Pi keeps running in the TUI, where you can interrupt it.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		m, err := newAgentManager()
		if err != nil {
			return err
		}
		a, err := m.Takeover(args[0], currentUserLabel())
		if err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "You have control of %s (generation %d). Attach with: devx agent attach %s\n", a.ID, a.Lease.Generation, a.ID)
		return nil
	},
}

var agentReleaseDrop bool

var agentReleaseCmd = &cobra.Command{
	Use:   "release <agent-id>",
	Short: "Release control back to managed dispatch",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		m, err := newAgentManager()
		if err != nil {
			return err
		}
		a, err := m.Release(args[0], currentUserLabel(), agentReleaseDrop)
		if err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Released %s (generation %d). Queued MCP prompts resume when Pi is idle.\n", a.ID, a.Lease.Generation)
		return nil
	},
}

var agentRelaunchForce bool

var agentRelaunchCmd = &cobra.Command{
	Use:   "relaunch <agent-id>",
	Short: "Restart an exited Pi, resuming the same Pi session",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		m, err := newAgentManager()
		if err != nil {
			return err
		}
		if err := m.Relaunch(args[0], agentRelaunchForce); err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Relaunched %s.\n", args[0])
		return nil
	},
}

var (
	agentAdoptPane      string
	agentAdoptPiSession string
)

var agentAdoptCmd = &cobra.Command{
	Use:   "adopt <session> --pane <%id> --pi-session <id>",
	Short: "Register an existing session's running Pi as a managed agent (no restart)",
	Long: `Register the Pi already running in one of your DevX sessions as an
MCP-managed agent, without restarting it or creating anything.

The agent starts under YOUR control, so nothing is delivered yet. Because the
running Pi was started without the DevX bridge, it cannot receive tasks until
it is relaunched once with the bridge, resuming the same conversation:

  1. devx agent adopt <session> --pane %12 --pi-session <pi-session-id>
  2. when that Pi is idle with nothing unsent:  devx agent relaunch <agent-id> --force
  3. in Pi (or with devx agent release <agent-id>):  /devx-release

Only host sessions can be adopted, and only the exact pane given is ever
touched. Find the pane with: tmux list-panes -s -t <session>
Find the Pi session id in Pi with /session.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		m, err := newAgentManager()
		if err != nil {
			return err
		}
		r, err := m.Adopt(piagent.AdoptRequest{Session: args[0], PaneID: agentAdoptPane, PiSessionID: agentAdoptPiSession, By: currentUserLabel()})
		if err != nil {
			return err
		}
		if agentJSONFlag {
			return json.NewEncoder(cmd.OutOrStdout()).Encode(r)
		}
		verb := "Adopted"
		if r.Replayed {
			verb = "Already adopted"
		}
		fmt.Fprintf(cmd.OutOrStdout(), "%s %s as %s (pane %s). You have control; nothing is delivered yet.\n"+
			"Next: when that Pi is idle, run `devx agent relaunch %s --force` to load the DevX bridge (same conversation), then /devx-release.\n",
			verb, r.Session, r.AgentID, r.Pane, r.AgentID)
		return nil
	},
}

var mcpCmd = &cobra.Command{
	Use:   "mcp",
	Short: "Local MCP servers",
}

var mcpPiCmd = &cobra.Command{
	Use:   "pi",
	Short: "Serve the managed Pi agent MCP tools over stdio",
	Long: `Serve Model Context Protocol tools for managed Pi agents over stdin/stdout.
No network listener is opened. Starting agents requires the project to be
listed in pi_mcp.allowed_projects in the DevX config. Set allowed_projects: ["*"]
to allow all current and future registered projects. Example MCP config:

  {"mcpServers": {"devx-pi": {"command": "devx", "args": ["mcp", "pi"]}}}`,
	RunE: func(cmd *cobra.Command, _ []string) error {
		m, err := newAgentManager()
		if err != nil {
			return err
		}
		s := &piagent.MCPServer{M: m, Name: "devx-pi", Version: version.Version, Client: "mcp", Extra: newArtifactBridge(m)}
		return s.Serve(cmd.InOrStdin(), cmd.OutOrStdout())
	},
}

func init() {
	rootCmd.AddCommand(agentCmd)
	agentCmd.PersistentFlags().BoolVar(&agentJSONFlag, "json", false, "JSON output")
	agentInspectCmd.Flags().IntVar(&agentInspectLines, "lines", 200, "Scrollback lines to include")
	agentReleaseCmd.Flags().BoolVar(&agentReleaseDrop, "drop-queued", false, "Cancel prompts queued while you had control instead of delivering them")
	agentRelaunchCmd.Flags().BoolVar(&agentRelaunchForce, "force", false, "Replace a Pi that still appears to be running")
	agentAdoptCmd.Flags().StringVar(&agentAdoptPane, "pane", "", "Exact tmux pane id (%N) where the session's Pi runs")
	agentAdoptCmd.Flags().StringVar(&agentAdoptPiSession, "pi-session", "", "Pi session id of that conversation (shown by /session in Pi)")
	_ = agentAdoptCmd.MarkFlagRequired("pane")
	_ = agentAdoptCmd.MarkFlagRequired("pi-session")
	agentCmd.AddCommand(agentListCmd, agentStatusCmd, agentAttachCmd, agentInspectCmd, agentTakeoverCmd, agentReleaseCmd, agentRelaunchCmd, agentAdoptCmd)
	rootCmd.AddCommand(mcpCmd)
	mcpCmd.AddCommand(mcpPiCmd)
}

func writeJSONOut(cmd *cobra.Command, v any) error {
	enc := json.NewEncoder(cmd.OutOrStdout())
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func currentUserLabel() string {
	if u := os.Getenv("USER"); u != "" {
		return "cli:" + u
	}
	return "cli"
}

// piAgentStateDir keeps managed-agent state next to sessions.json, outside
// any worktree.
func piAgentStateDir() string {
	return filepath.Join(filepath.Dir(config.GetSessionsPath()), "pi-agents")
}

// newArtifactBridge returns the artifact bridge tool provider. Its policy
// (pi_mcp.allowed_projects and pi_mcp.artifacts) is re-read from the owner's
// global DevX config on every tools/list and tool call, so edits apply
// without restarting this process or the relay; an unreadable or invalid
// config disables the bridge for that call. Project-level .devx configs and
// DEVX_* environment variables never widen it: the bridge reads only the
// owner's global file, or the file named by an explicit --config flag.
func newArtifactBridge(m *piagent.Manager) piagent.ToolProvider {
	path := artifactPolicyPath()
	return artifactbridge.New(artifactbridge.Config{StateDir: filepath.Join(piAgentStateDir(), "artifact-bridge")}, m.Store,
		func() (artifactbridge.Policy, error) { return artifactbridge.LoadPolicyFile(path) })
}

// artifactPolicyPath is the owner's global DevX config file, the same file
// pi_mcp.allowed_projects is administered in.
func artifactPolicyPath() string {
	if cfgFile != "" {
		return cfgFile
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".config", "devx", "config.yaml")
}

func newAgentManager() (*piagent.Manager, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	cfg := ownerLaunchConfig(artifactPolicyPath())
	if cfg.LaunchPolicyErr != nil {
		// stderr only: `devx mcp pi` stdout carries the protocol, and the
		// detail (paths, YAML positions) is not sent to MCP clients.
		_, _ = fmt.Fprintf(os.Stderr, "devx: pi_mcp launch policy unusable, starts and relaunches are refused: %v\n", cfg.LaunchPolicyErr)
	}
	cfg.DevxExecutable = exe
	cfg.ChatReadOnly = true
	return piagent.NewManager(piagent.NewStore(piAgentStateDir()), piagent.Tmux{}, localOnlySessionCreator{}, cfg), nil
}

// ownerLaunchConfig loads the security-sensitive launch policy
// (pi_mcp.allowed_projects, pi_command, pi_args, pass_env) directly from the
// owner's DevX config file, never through viper: viper gives a project
// .devx/config.yaml (and DEVX_* environment variables) precedence when devx
// runs inside a project, which would let a repository widen the start
// allowlist or choose the executable, arguments and environment of managed
// agents. An unusable file fails closed: no allowed projects, and starts and
// (re)launches are refused with the load error.
func ownerLaunchConfig(path string) piagent.Config {
	lp, err := artifactbridge.LoadLaunchPolicyFile(path)
	if err != nil {
		return piagent.Config{LaunchPolicyErr: err}
	}
	return piagent.Config{
		PiCommand:       lp.PiCommand,
		PiArgs:          lp.PiArgs,
		PassEnv:         lp.PassEnv,
		AgyArgs:         lp.AgyArgs,
		BoatManager:     lp.BoatManager,
		BoatTokenFile:   lp.BoatTokenFile,
		AllowedProjects: lp.AllowedProjects,
	}
}

// localOnlySessionCreator creates managed-agent sessions in local-only
// mode: a DevX session record carrying a local_only marker owned by the
// agent, plus a git worktree. It never runs `devx session create`, so no
// service ports, routes, .envrc/.tmuxp.yaml, bootstrap files, project
// template windows (editor Pi, services), Caddy/Cloudflare sync or tunnel
// reload happen. Route builders skip marked sessions forever after.
type localOnlySessionCreator struct{}

func (localOnlySessionCreator) Exists(name string) (bool, error) {
	store, err := session.LoadSessions()
	if err != nil {
		return false, err
	}
	if _, ok := store.GetSession(name); ok {
		return true, nil
	}
	// A same-named tmux session that DevX does not know about is someone
	// else's; treat it as taken.
	return session.TmuxHasSession(name), nil
}

func (localOnlySessionCreator) Create(name, project, agentID string) (piagent.CreatedSession, error) {
	registry, err := config.LoadProjectRegistry()
	if err != nil {
		return piagent.CreatedSession{}, err
	}
	p, ok := registry.Projects[project]
	if !ok || p == nil || p.Path == "" {
		return piagent.CreatedSession{}, fmt.Errorf("project %q is not registered", project)
	}
	if p.NoWorktree {
		return piagent.CreatedSession{}, piagent.Denied("project %q is a no-worktree project; managed agents need a git worktree", project)
	}
	var warnings []string
	sess, err := session.CreateLocalOnlySession(session.LocalOnlyRequest{Name: name, ProjectAlias: project, ProjectPath: p.Path, AgentID: agentID,
		FromOrigin: p.StartsFromOrigin(), DefaultBranch: p.DefaultBranch, Warn: func(w string) { warnings = append(warnings, w) }})
	if err != nil {
		if errors.Is(err, session.ErrLocalOnlyNotOwned) {
			return piagent.CreatedSession{}, piagent.Denied("%v", err)
		}
		return piagent.CreatedSession{}, err
	}
	return piagent.CreatedSession{Name: name, Path: sess.Path, Project: project, TmuxName: name,
		InstanceID: sess.InstanceID, CreatedAt: sess.CreatedAt, Warnings: warnings}, nil
}

// Adopt records agentID on an existing human-created host session (see
// session.AdoptManagedAgent) and returns where it lives. Idempotent for the
// same agent, so relaunch can use it to re-verify ownership.
func (localOnlySessionCreator) Adopt(name, agentID string) (piagent.AdoptedSession, error) {
	sess, err := session.AdoptManagedAgent(name, agentID)
	if err != nil {
		if errors.Is(err, session.ErrAdoptNotAllowed) {
			return piagent.AdoptedSession{}, piagent.Denied("%v", err)
		}
		return piagent.AdoptedSession{}, err
	}
	if !session.TmuxHasSession(name) {
		_ = session.ReleaseManagedAgent(name, agentID)
		return piagent.AdoptedSession{}, fmt.Errorf("session %q has no running tmux session", name)
	}
	return piagent.AdoptedSession{Name: name, Path: sess.Path, Project: sess.ProjectAlias, TmuxName: name,
		InstanceID: sess.InstanceID, CreatedAt: sess.CreatedAt}, nil
}

func (localOnlySessionCreator) VerifyAdopted(name string, a *piagent.Agent) (piagent.AdoptedSession, error) {
	sess, err := session.VerifyManagedAgent(name, a.ID, a.SessionInstanceID, a.SessionCreatedAt)
	if err != nil {
		if errors.Is(err, session.ErrAdoptNotAllowed) {
			return piagent.AdoptedSession{}, piagent.Denied("%v", err)
		}
		return piagent.AdoptedSession{}, err
	}
	return piagent.AdoptedSession{Name: name, Path: sess.Path, Project: sess.ProjectAlias, TmuxName: name,
		InstanceID: sess.InstanceID, CreatedAt: sess.CreatedAt}, nil
}

func (localOnlySessionCreator) ReleaseAdoption(name, agentID string) error {
	return session.ReleaseManagedAgent(name, agentID)
}

// managedSessionOwnedBy is the single rule for whether managed agent a may
// run in session sess: fail closed, managed agents only ever run in their
// own local-only session (a missing or foreign marker is a permission
// denial), and a bound agent only in the exact instance it was bound to,
// even if a restored or hand-edited record carries a marker naming it.
func managedSessionOwnedBy(name string, sess *session.Session, a *piagent.Agent) error {
	if !sess.IsLocalOnly() || sess.LocalOnly.AgentID != a.ID || sess.LocalOnly.Owner != session.LocalOnlyOwnerPiMCP {
		return piagent.Denied("session %q is not a local-only session owned by agent %s", name, a.ID)
	}
	if a.SessionInstanceID != "" && !session.MatchesBoundInstance(sess, a.SessionInstanceID, a.SessionCreatedAt) {
		return piagent.Denied("session %q is not the session instance agent %s was bound to (it was recreated)", name, a.ID)
	}
	return nil
}

func (localOnlySessionCreator) EnsureTmux(name string, a *piagent.Agent) error {
	store, err := session.LoadSessions()
	if err != nil {
		return err
	}
	sess, ok := store.GetSession(name)
	if !ok {
		return fmt.Errorf("session %q not found", name)
	}
	if err := managedSessionOwnedBy(name, sess, a); err != nil {
		return err
	}
	if err := session.EnsureLocalOnlyTmuxSession(name, sess); err != nil {
		if errors.Is(err, session.ErrLocalOnlyNotOwned) {
			return piagent.Denied("%v", err)
		}
		return err
	}
	return nil
}
