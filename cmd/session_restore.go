package cmd

import (
	"fmt"
	"os/exec"
	"strings"

	"github.com/jfox85/devx/caddy"
	"github.com/jfox85/devx/config"
	"github.com/jfox85/devx/session"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

var sessionRestoreCmd = &cobra.Command{
	Use:   "restore <name>",
	Short: "Recreate a session's deleted worktree from its branch",
	Long: `Recreate the worktree of a session whose worktree folder was deleted, from
the session's branch (local, or on origin), and rebuild the files DevX
generates in it (.envrc, .tmuxp.yaml, bootstrap files). The session keeps its
ports, routes, name and state; nothing is restarted.

  devx session restore my-feature`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		name := args[0]
		store, err := session.LoadSessions()
		if err != nil {
			return fmt.Errorf("failed to load sessions: %w", err)
		}
		sess, ok := store.GetSession(name)
		if !ok {
			return fmt.Errorf("session '%s' not found", name)
		}
		if sess.IsLocalOnly() {
			return fmt.Errorf("session '%s' was made by an agent (local-only); remove it, or ask the agent to start again", name)
		}
		path, err := session.RestoreMissingWorktree(sess)
		if err != nil {
			return err
		}
		restored := *sess
		restored.Path = path
		// Files first, then the record: a restore that cannot write its
		// files is undone, so the session still shows its repair panel.
		if err := regenerateSessionFiles(&restored); err != nil {
			return undoRestore(sess.ProjectPath, path, fmt.Errorf("could not rebuild the session's files: %w", err))
		}
		if err := store.UpdateSession(name, func(s *session.Session) { s.Path = path }); err != nil {
			return undoRestore(sess.ProjectPath, path, fmt.Errorf("could not save the restored session: %w", err))
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Restored session '%s' at %s\n", name, path)
		notifyWebServer(name, false, "")
		return nil
	},
}

func init() {
	sessionCmd.AddCommand(sessionRestoreCmd)
}

// regenerateSessionFiles writes the files session create puts in a worktree,
// from the session's existing record: bootstrap files, .envrc and
// .tmuxp.yaml with the same ports and routes.
func regenerateSessionFiles(sess *session.Session) error {
	cfg, err := config.GetProjectConfig(sess.ProjectPath)
	if err != nil {
		return fmt.Errorf("failed to load project config: %w", err)
	}
	if cfg == nil {
		if cfg, err = config.LoadConfig(); err != nil {
			return fmt.Errorf("failed to load config: %w", err)
		}
	}
	if err := session.CopyBootstrapFiles(sess.ProjectPath, sess.Path, cfg.BootstrapFiles); err != nil {
		return fmt.Errorf("failed to copy bootstrap files: %w", err)
	}
	hostnames := map[string]string{}
	for service := range sess.Ports {
		if h := caddy.BuildHostname(sess.Name, service, sess.ProjectAlias); h != "" {
			hostnames[service] = h
		}
	}
	external := map[string]string{}
	if domain := viper.GetString("external_domain"); domain != "" {
		for service := range sess.Ports {
			if h := caddy.BuildExternalHostname(sess.Name, service, sess.ProjectAlias, domain); h != "" {
				external[service] = h
			}
		}
	}
	if err := session.GenerateEnvrc(sess.Path, session.EnvrcData{Ports: sess.Ports, Routes: hostnames, ExternalRoutes: external, Name: sess.Name}); err != nil {
		return fmt.Errorf("failed to generate .envrc: %w", err)
	}
	agentName := config.ResolveAgentName(sess.Agent, cfg.DefaultAgent)
	agent, agentCommand, err := config.AgentCommand(agentName, sess.AgentYolo)
	if err != nil {
		// The session's agent is no longer configured: use the default.
		fallback := config.ResolveAgentName("", cfg.DefaultAgent)
		if agent, agentCommand, err = config.AgentCommand(fallback, sess.AgentYolo); err != nil {
			return err
		}
		fmt.Printf("Agent %q is no longer configured; the restored session uses %q\n", agentName, fallback)
		agentName = fallback
	}
	data := session.TmuxpData{
		Name: sess.Name, Path: sess.Path, Ports: sess.Ports, Routes: hostnames, ExternalRoutes: external,
		AgentName: agentName, AgentLabel: agent.Label, AgentCommand: agentCommand,
	}
	if err := session.GenerateTmuxpConfig(sess.Path, data, sess.ProjectPath); err != nil {
		return fmt.Errorf("failed to generate tmuxp config: %w", err)
	}
	return nil
}

// undoRestore removes a worktree restore just added. It was created moments
// ago from a branch, so it holds nothing new. It returns cause, saying whether
// anything was left behind.
func undoRestore(repo, path string, cause error) error {
	if out, err := exec.Command("git", "-C", repo, "worktree", "remove", "--force", path).CombinedOutput(); err != nil {
		return fmt.Errorf("%w. The half-made worktree at %s could not be removed (%s); remove it before trying again", cause, path, strings.TrimSpace(string(out)))
	}
	return fmt.Errorf("%w. The restore was undone", cause)
}
