package cmd

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/jfox85/devx/agy"
	artifactpkg "github.com/jfox85/devx/artifact"
	"github.com/jfox85/devx/config"
	"github.com/jfox85/devx/piagent"
	"github.com/jfox85/devx/session"
	"github.com/jfox85/devx/target"
	"github.com/spf13/cobra"
)

var handoffFlags struct{ session, title, project, agent, model, target, name string }

// handoffMaxPrompt is what the web start box accepts for a first prompt.
const handoffMaxPrompt = 64 << 10

var handoffCmd = &cobra.Command{
	Use:     "handoff [flags] <prompt.md|->",
	Aliases: []string{"side-task"},
	Short:   "Write up a side task for a fresh session; you keep working on yours",
	Long: `Save a prompt for a separate task, for the owner to review and start in a new
session with another agent, model or machine setup.

YOU KEEP RUNNING. This does not end your turn, pass on your work or your
context, or start anything. Use it when something came up that is worth doing
but does not belong in this session: a configuration or computer-use task
that needs other tools, or a feature idea you know enough about to write the
implementation prompt. Then carry on with what you were doing. If your own
task depends on the result, say so to the owner instead of waiting for it.

The new session knows nothing about this one. Write the prompt so it stands
alone: the goal and why, what you already found out, exact paths, URLs, names
and commands, constraints, and how to tell it is done. Never put secrets in
it; say where they are kept.

The flags are suggestions; the owner can change them all. --project defaults
to this session's project. Use a project without a worktree (such as a
scratch project) for work that is not a code change.`,
	Example: `  devx handoff --title "Put docs behind Cloudflare Access" --project scratch prompt.md
  devx handoff --title "Export as CSV" --model anthropic/claude-opus-5-5 - <<'PROMPT'
  Add CSV export to ...
  PROMPT`,
	Args: cobra.ExactArgs(1),
	RunE: runHandoff,
}

func init() {
	rootCmd.AddCommand(handoffCmd)
	f := handoffCmd.Flags()
	f.StringVar(&handoffFlags.title, "title", "", "What the side task is, in a few words (required)")
	f.StringVar(&handoffFlags.project, "project", "", "Project to run it in (default: this session's)")
	f.StringVar(&handoffFlags.agent, "agent", "", "Agent to run it: "+strings.Join(config.AgentNames(), ", ")+" (default: the project's)")
	f.StringVar(&handoffFlags.model, "model", "", "Model to start with: provider/model for Pi, or a model from 'agy models' with --agent agy or agy-chat; without --agent it means Pi (default: the agent's own default)")
	f.StringVar(&handoffFlags.target, "target", "", "Where it runs: host, docker or gatepost (default: the project's)")
	f.StringVar(&handoffFlags.name, "name", "", "Branch and session name (default: made from the prompt)")
	f.StringVar(&handoffFlags.session, "session", "", "Session the handoff comes from (default: current session)")
}

func runHandoff(cmd *cobra.Command, args []string) error {
	title := strings.Join(strings.Fields(handoffFlags.title), " ")
	if title == "" {
		return errors.New("--title is required")
	}
	if !session.IsValidDisplayName(title) {
		return fmt.Errorf("--title is too long (max %d characters)", session.MaxDisplayNameLen)
	}
	sess, err := resolveArtifactSession(handoffFlags.session)
	if err != nil {
		return err
	}
	prompt, err := readHandoffPrompt(cmd, args[0])
	if err != nil {
		return err
	}
	h, err := handoffSettings(cmd.ErrOrStderr(), sess)
	if err != nil {
		return err
	}
	added, err := artifactpkg.Add(sess, artifactpkg.AddOptions{
		Reader:      bytes.NewReader(prompt),
		Source:      "-",
		Destination: artifactpkg.Slugify(title) + ".md",
		Folder:      artifactpkg.HandoffFolder,
		Type:        "document",
		Title:       title,
		Agent:       os.Getenv("DEVX_AGENT"),
		Retention:   artifactpkg.ArchiveRetention,
		Tags:        []string{artifactpkg.HandoffTag},
		Handoff:     h,
	})
	if err != nil {
		return err
	}
	if err := session.FlagHandoff(sess.Name, title); err != nil {
		// Non-fatal: sessions.json may be read-only inside a container.
		fmt.Fprintf(cmd.ErrOrStderr(), "warning: could not flag the session: %v\n", err)
	}
	notifyWebServer(sess.Name, true, "Handoff ready: "+title)
	fmt.Fprintf(cmd.OutOrStdout(), `Saved the side task %q for the owner to review: %s
Nothing has started, and it may never be. Your own task is unchanged: carry on with it now.
`, title, artifactpkg.WebPath(sess.Name, added.File))
	return nil
}

func readHandoffPrompt(cmd *cobra.Command, source string) ([]byte, error) {
	in := cmd.InOrStdin()
	if source != "-" {
		f, err := os.Open(source)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		in = f
	}
	prompt, err := io.ReadAll(io.LimitReader(in, handoffMaxPrompt+1))
	if err != nil {
		return nil, fmt.Errorf("reading the prompt: %w", err)
	}
	switch {
	case len(bytes.TrimSpace(prompt)) == 0:
		return nil, errors.New("the prompt is empty")
	case len(prompt) > handoffMaxPrompt:
		return nil, fmt.Errorf("the prompt is over %d KB; put the detail in files and name them in the prompt", handoffMaxPrompt>>10)
	case !utf8.Valid(prompt):
		return nil, errors.New("the prompt must be UTF-8 text")
	}
	return prompt, nil
}

// handoffSettings checks the suggestions now, while the agent that made them
// can still correct a wrong one.
func handoffSettings(warn io.Writer, sess *session.Session) (*artifactpkg.Handoff, error) {
	h := &artifactpkg.Handoff{Project: handoffFlags.project, Agent: handoffFlags.agent, Target: handoffFlags.target, Name: handoffFlags.name}
	if h.Project == "" {
		if h.Project = sess.ProjectAlias; h.Project == "" {
			return nil, errors.New("this session has no project; say where the side task runs with --project (see devx project list)")
		}
	} else if registry, err := config.LoadProjectRegistry(); err != nil {
		return nil, err
	} else if _, err := registry.GetProject(h.Project); err != nil {
		aliases := make([]string, 0, len(registry.Projects))
		for alias := range registry.Projects {
			aliases = append(aliases, alias)
		}
		sort.Strings(aliases)
		return nil, fmt.Errorf("unknown --project %q; use one of: %s", h.Project, strings.Join(aliases, ", "))
	}
	if h.Agent != "" {
		if _, _, err := config.AgentCommand(h.Agent, false); err != nil {
			return nil, err
		}
	}
	if h.Target != "" {
		if _, err := target.Resolve(h.Target); err != nil {
			return nil, err
		}
	}
	if h.Name != "" && !session.IsValidSessionName(h.Name) {
		return nil, fmt.Errorf("invalid --name %q", h.Name)
	}
	if handoffFlags.model != "" {
		if h.Agent == "" {
			h.Agent = config.DefaultAgentName
		}
		if agy.IsAgent(h.Agent) {
			if err := agyModelUsable(h); err != nil {
				return nil, err
			}
		}
		model, err := resolveAgentModel(h.Agent, handoffFlags.model)
		var catalog *piagent.ModelCatalogError
		var agyCatalog *agy.ModelsError
		if errors.As(err, &catalog) || errors.As(err, &agyCatalog) {
			// The agent may not be installed where this one runs. The start
			// box checks the model again.
			fmt.Fprintf(warn, "warning: could not check the model: %v\n", errors.Unwrap(err))
			model, err = strings.TrimSpace(handoffFlags.model), nil
			if agy.IsAgent(h.Agent) && agy.ModelID(model) == "" {
				model = agy.Model{ID: model}.Ref()
			}
		}
		if err != nil {
			return nil, err
		}
		h.Model = model
	}
	return h, nil
}

// passesModelOn reports an agent whose configured command is not DevX's own
// wrapper, the only thing that hands a start model to the agent.
func passesModelOn(agent, command string) error {
	wrapper := "devx pi"
	if agy.IsAgent(agent) {
		wrapper = "devx agy"
	}
	if !strings.HasPrefix(command, wrapper) {
		return fmt.Errorf("--model needs the %s agent to be started with %q; your config starts it with %q", agent, wrapper, command)
	}
	return nil
}

// agyModelUsable reports why a session of this handoff could not start on an
// agy model: only host sessions in a worktree run DevX's agy wrapper.
func agyModelUsable(h *artifactpkg.Handoff) error {
	_, command, err := config.AgentCommand(h.Agent, false)
	if err != nil {
		return err
	}
	if err := passesModelOn(h.Agent, command); err != nil {
		return err
	}
	path := ""
	if registry, err := config.LoadProjectRegistry(); err == nil {
		if p, err := registry.GetProject(h.Project); err == nil && p != nil {
			if p.NoWorktree {
				return fmt.Errorf("project %q has no worktree, so only Pi runs there; leave out --agent or choose another project", h.Project)
			}
			path = p.Path
		}
	}
	where := h.Target
	if where == "" {
		// Not shared viper: here it holds the target of the project this
		// session belongs to, not the one the handoff is for.
		global := os.Getenv("DEVX_TARGET")
		if global == "" {
			global = config.OwnerConfig().GetString("target")
		}
		where = config.ResolveProjectTarget(path, global)
	}
	if where != "host" {
		return fmt.Errorf("--model works for Antigravity in host sessions only, and this one would run on %s; add --target host or leave out --model", where)
	}
	return nil
}

// resolveAgyModel is a test seam.
var resolveAgyModel = agy.ResolveModel

// resolveAgentModel checks a start model against what agent offers. Empty
// means the agent's own default.
func resolveAgentModel(agent, requested string) (string, error) {
	switch {
	case strings.TrimSpace(requested) == "":
		return "", nil
	case agy.IsAgent(agent):
		return resolveAgyModel(requested)
	case agent != config.DefaultAgentName:
		return "", fmt.Errorf("--model works with Pi and Antigravity only, not %q", agent)
	}
	return resolveStartModel(requested)
}

// resolveStartEffort checks an effort level against what the start model
// supports. Empty means the agent's own default.
func resolveStartEffort(agent, model, requested string) (string, error) {
	switch {
	case strings.TrimSpace(requested) == "":
		return "", nil
	case agy.IsAgent(agent):
		return "", errors.New("--effort works with Pi only; Antigravity's effort is part of the model, so pick its High, Medium or Low --model")
	case agent != config.DefaultAgentName:
		return "", fmt.Errorf("--effort works with Pi only, not %q", agent)
	case model == "":
		return "", errors.New("--effort needs --model: the levels depend on the model")
	}
	owner := config.OwnerConfig()
	return piagent.NewModelCatalog(owner.GetString("pi_mcp.pi_command"), owner.GetStringSlice("pi_mcp.pi_args")).ResolveEffort(model, requested)
}

// resolveStartModel checks a model against what Pi offers and returns its
// provider/model form. Empty means Pi's default. A test seam.
var resolveStartModel = func(requested string) (string, error) {
	if strings.TrimSpace(requested) == "" {
		return "", nil
	}
	owner := config.OwnerConfig()
	return piagent.NewModelCatalog(owner.GetString("pi_mcp.pi_command"), owner.GetStringSlice("pi_mcp.pi_args")).ResolveModel(requested)
}
