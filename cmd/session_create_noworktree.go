package cmd

import (
	"fmt"
	"os"

	"github.com/jfox85/devx/config"
	"github.com/jfox85/devx/session"
)

// createNoWorktreeSession creates a session of a no-worktree project: a
// private state dir with a Pi-only tmux layout that runs in the project
// directory. It creates no worktree, branch, ports, routes, .envrc or
// bootstrap files, pulls nothing and never uses the project's templates.
func createNoWorktreeSession(name, projectAlias string, project *config.Project, store *session.SessionStore, targetFlag, startModel string) error {
	if targetFlag != "" && targetFlag != "host" {
		return fmt.Errorf("project '%s' is a no-worktree project; only the host target is supported", projectAlias)
	}
	// Every session here shares one directory, so an agent that resumes "the
	// latest conversation in this directory" would pick up another session's.
	// Only Pi can be tied to its own conversation.
	if agentFlag != "" && agentFlag != config.DefaultAgentName {
		return fmt.Errorf("project '%s' is a no-worktree project; only Pi can run there, not %q", projectAlias, agentFlag)
	}
	startModel, err := resolveAgentModel(config.DefaultAgentName, startModel)
	if err != nil {
		return err
	}
	startEffort, err := resolveStartEffort(config.DefaultAgentName, startModel, effortFlag)
	if err != nil {
		return err
	}
	info, err := os.Stat(project.Path)
	if err != nil || !info.IsDir() {
		return fmt.Errorf("project directory %s is not available", project.Path)
	}

	if existing, ok := store.GetSession(name); ok {
		if !reuseFlag {
			return fmt.Errorf("session '%s' already exists; use --reuse to open it or 'devx session rm %s' first", name, name)
		}
		if !existing.IsNoWorktree() || existing.WorkDir != project.Path {
			return fmt.Errorf("session '%s' already exists and is not a no-worktree session of project '%s'", name, projectAlias)
		}
		if _, err := os.Stat(existing.Path); err != nil {
			if _, err := session.PrepareNoWorktreeStateDir(name, true); err != nil {
				return err
			}
			if err := session.GenerateNoWorktreeTmuxpConfig(existing); err != nil {
				return fmt.Errorf("failed to generate tmuxp config: %w", err)
			}
		}
		fmt.Printf("Reusing existing session '%s' in %s\n", name, existing.WorkDir)
		if !noTmuxFlag {
			launchExistingSessionTmux(name, existing)
		}
		return nil
	}

	stateDir, err := session.PrepareNoWorktreeStateDir(name, false)
	if err != nil {
		return err
	}
	if err := store.AddNoWorktreeSession(name, stateDir, project.Path, projectAlias, project.Path); err != nil {
		return fmt.Errorf("failed to save session metadata: %w", err)
	}
	created, ok := store.GetSession(name)
	if !ok {
		return fmt.Errorf("session '%s' was not recorded", name)
	}
	if err := store.UpdateSession(name, func(s *session.Session) {
		s.Agent = config.DefaultAgentName
		s.StartModel = startModel
		s.StartEffort = startEffort
	}); err != nil {
		fmt.Printf("Warning: failed to record session agent: %v\n", err)
	}
	if createDisplayNameFlag != "" {
		if err := store.UpdateSession(name, func(s *session.Session) { s.DisplayName = createDisplayNameFlag }); err != nil {
			fmt.Printf("Warning: failed to set display-name: %v\n", err)
		}
	}
	if err := session.GenerateNoWorktreeTmuxpConfig(created); err != nil {
		// Leave nothing half-made behind: the record and state dir go again.
		_ = session.RemoveNoWorktreeState(created)
		_ = store.RemoveSession(name)
		return fmt.Errorf("failed to generate tmuxp config: %w", err)
	}

	fmt.Printf("Created session '%s' in %s (no worktree)\n", name, project.Path)
	if !noTmuxFlag {
		launchCreatedSessionTmux(name, created)
	}
	return nil
}
