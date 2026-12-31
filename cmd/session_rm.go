package cmd

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	artifactpkg "github.com/jfox85/devx/artifact"
	"github.com/jfox85/devx/piagent"
	"github.com/jfox85/devx/session"
	"github.com/jfox85/devx/target"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

var (
	forceFlag bool
	// rmIfMissingFlag removes the session only if its worktree folder is
	// still gone; the web's Remove uses it so a restore that lands in
	// between is never undone.
	rmIfMissingFlag bool
)

var sessionRmCmd = &cobra.Command{
	Use:   "rm <name>",
	Short: "Remove a development session",
	Long:  `Remove a development session, including worktree, routes, and metadata.`,
	Args:  cobra.ExactArgs(1),
	RunE:  runSessionRm,
}

func init() {
	sessionCmd.AddCommand(sessionRmCmd)
	sessionRmCmd.Flags().String("expected-instance", "", "Refuse to remove a replacement session")
	sessionRmCmd.Flags().BoolVarP(&forceFlag, "force", "f", false, "Force removal without confirmation")
	sessionRmCmd.Flags().BoolVar(&rmIfMissingFlag, "if-missing", false, "Remove only if the session's worktree folder is gone and its tmux is not running")
}

func runSessionRm(cmd *cobra.Command, args []string) error {
	instance, _ := cmd.Flags().GetString("expected-instance")
	return removeSessionByName(args[0], removeSessionOptions{ExpectedInstance: instance,
		SkipConfirm:      forceFlag,
		DiscardArtifacts: forceFlag,
		SyncRoutes:       true,
		OnlyIfMissing:    rmIfMissingFlag,
	})
}

type removeSessionOptions struct {
	ExpectedInstance string
	SkipConfirm      bool
	DiscardArtifacts bool
	SyncRoutes       bool
	// OnlyIfMissing refuses unless the worktree folder is gone and tmux is
	// not running, checked on the record just loaded.
	OnlyIfMissing bool
	// BeforeDelete runs right before the session's folder is deleted, once
	// its tmux is stopped and the cleanup command has run. An error stops the
	// removal and keeps the session.
	BeforeDelete func(*session.Session) error
	Batch        bool
	Expected     *session.Session // snapshot shown to the user during batch confirmation
}

func sameRemovalTarget(current, expected *session.Session) bool {
	return current != nil && current.Name == expected.Name && current.InstanceID == expected.InstanceID &&
		current.CreatedAt.Equal(expected.CreatedAt) && current.Path == expected.Path && current.WorkDir == expected.WorkDir &&
		current.ProjectPath == expected.ProjectPath && current.IsLocalOnly() == expected.IsLocalOnly()
}

func removeSessionByName(name string, opts removeSessionOptions) error {
	if !session.IsValidSessionName(name) {
		return fmt.Errorf("invalid session name %q", name)
	}
	// Load existing sessions
	store, err := session.LoadSessions()
	if err != nil {
		return fmt.Errorf("failed to load sessions: %w", err)
	}

	// Check if session exists
	sess, exists := store.GetSession(name)
	if !exists {
		return fmt.Errorf("session '%s' not found", name)
	}

	if sess == nil || sess.Name != name || !filepath.IsAbs(sess.Path) {
		return fmt.Errorf("invalid session record for %q", name)
	}
	if opts.ExpectedInstance != "" && (sess.InstanceID != opts.ExpectedInstance || sess.IsLocalOnly() || sess.IsNoWorktree()) {
		return fmt.Errorf("session changed before removal")
	}
	if opts.Expected != nil && !sameRemovalTarget(sess, opts.Expected) {
		return fmt.Errorf("session %q changed after selection, refusing removal", name)
	}

	if opts.OnlyIfMissing && !session.WorktreeGone(sess) {
		return fmt.Errorf("session '%s' has its worktree folder (or its tmux is running); not removed", name)
	}

	// Confirm deletion unless force flag is used
	if !opts.SkipConfirm {
		if sess.IsNoWorktree() {
			fmt.Printf("This will remove session '%s' (no worktree; %s is kept)\n", name, sess.WorkDir)
		} else {
			fmt.Printf("This will remove session '%s' and its worktree at %s\n", name, sess.Path)
		}
		fmt.Print("Are you sure? (y/N): ")

		var response string
		_, _ = fmt.Scanln(&response)

		if response != "y" && response != "Y" && response != "yes" && response != "Yes" {
			fmt.Println("Aborted")
			return nil
		}

		// The registry may have changed while the confirmation prompt was open.
		fresh, err := session.LoadSessions()
		if err != nil {
			return err
		}
		if !sameRemovalTarget(fresh.Sessions[name], sess) {
			return fmt.Errorf("session %q changed during confirmation", name)
		}
		sess = fresh.Sessions[name]
	}
	info, statErr := os.Lstat(sess.Path)
	if statErr != nil && !os.IsNotExist(statErr) {
		return statErr
	}
	existsOnDisk := statErr == nil
	if existsOnDisk && !info.IsDir() {
		return fmt.Errorf("expected worktree directory at %q", sess.Path)
	}
	if opts.Batch && existsOnDisk && !sess.IsNoWorktree() {
		if err := validateManualWorktreeRemoval(sess); err != nil {
			return fmt.Errorf("inspect external worktree individually: %w", err)
		}
	}

	if err := session.ClearEditorPID(name); err != nil {
		fmt.Printf("Warning: failed to clear editor PID: %v\n", err)
	}

	// For targets with their own tmux server, stop it before tearing down host-side
	// tmux sessions used by the web terminal.
	if err := target.KillTmuxServer(sess.Target); err != nil {
		fmt.Printf("Warning: failed to kill target tmux server: %v\n", err)
	}
	if err := killTmuxSession(name); err != nil {
		fmt.Printf("Warning: failed to kill tmux session: %v\n", err)
	}
	if err := killTmuxSession(name + "-web"); err != nil {
		fmt.Printf("Warning: failed to kill web tmux session: %v\n", err)
	}

	// A worktree folder that is gone stays gone: the steps below that work
	// in it (artifact archive, cleanup command, worktree removal) are skipped
	// rather than recreating the folder.
	_, statErr = os.Stat(sess.Path)
	worktreeGone := !sess.IsContainerized() && sess.Path != "" && os.IsNotExist(statErr)

	// Archive retained artifacts before cleanup or worktree deletion. Archive
	// failures must block normal removal so retention=archive artifacts are not
	// silently lost. --force is the explicit discard path.
	if worktreeGone {
		fmt.Printf("Worktree folder %s is gone; skipping artifacts, cleanup command and worktree removal\n", sess.Path)
	} else if archiveDir, count, err := artifactpkg.ArchiveSessionArtifacts(sess); err != nil {
		if !opts.DiscardArtifacts {
			return fmt.Errorf("failed to archive retained artifacts; rerun single-session rm with --force to discard and remove session anyway: %w", err)
		}
		fmt.Printf("Warning: failed to archive artifacts; continuing because artifact discard was allowed: %v\n", err)
	} else if count > 0 {
		fmt.Printf("Archived %d artifact(s) to %s\n", count, archiveDir)
	}

	// A bulk clear can span unrelated projects. Never run the invoking
	// directory's cleanup command in another project's worktree.
	if !worktreeGone && !opts.Batch && !sess.IsLocalOnly() && !sess.IsNoWorktree() {
		if err := runSessionCleanup(sess); err != nil {
			fmt.Printf("Warning: failed to run cleanup command: %v\n", err)
		}
	}
	if sess.IsContainerized() {
		tgt, err := target.Resolve(sess.TargetType())
		if err != nil {
			return err
		}
		if err := tgt.Stop(context.Background(), sess.Target); err != nil {
			return fmt.Errorf("failed to stop %s target, metadata retained for retry: %w", sess.TargetType(), err)
		}
		fmt.Printf("Stopped target runtime '%s'\n", target.RuntimeName(sess.Target))
	}

	if opts.BeforeDelete != nil {
		if err := opts.BeforeDelete(sess); err != nil {
			return err
		}
	}
	// Keep the final identity check, worktree removal and slot reconciliation
	// together. User hooks and runtime shutdown must stay outside the lock.
	if err := store.Mutate(func(fresh *session.SessionStore) error {
		if !sameRemovalTarget(fresh.Sessions[name], sess) {
			return fmt.Errorf("session %q changed during removal, preserving current metadata", name)
		}
		if sess.IsNoWorktree() {
			if err := session.RemoveNoWorktreeState(sess); err != nil {
				return fmt.Errorf("failed to remove session state dir: %w", err)
			}
		} else if worktreeGone {
			if hint := session.DetachedWorktreeHint(sess); hint != "" {
				fmt.Printf("Warning: the worktree was on a detached HEAD, and its commits may be on no branch. %s\n", hint)
			}
		} else {
			if err := removeGitWorktree(sess); err != nil {
				return fmt.Errorf("failed to remove git worktree, metadata retained for retry: %w", err)
			}
		}
		// Clean up per-session uploads directory.
		if home, err := os.UserHomeDir(); err == nil {
			uploadsDir := filepath.Join(home, ".devx", "uploads", name)
			_ = os.RemoveAll(uploadsDir)
		}
		if err := removeGatepostStateDir(sess); err != nil {
			return fmt.Errorf("failed to remove Gatepost state dir; session metadata retained for cleanup retry: %w", err)
		}

		// Remove any persisted cleanup-review details for this session. A failure
		// here should not block teardown, but surface it so stray artifacts are not
		// silently left behind. (RemoveSessionReviewDetails already treats a missing
		// file as success.)
		if err := session.RemoveSessionReviewDetails(name); err != nil {
			fmt.Printf("Warning: failed to remove review details: %v\n", err)
		}

		delete(fresh.Sessions, name)
		fresh.ReconcileSlots()
		return nil
	}); err != nil {
		return fmt.Errorf("remove session %q: %w", name, err)
	}

	notifyWebServer(name, false, "")
	retireSessionAgents(os.Stdout, name, sess, newAgentManager)
	// A local-only session was never in any route config, so removing it
	// needs no shared route rewrite or tunnel reload.
	if opts.SyncRoutes && !sess.IsLocalOnly() {
		// Sync Caddy routes after removal
		if err := syncAllCaddyRoutes(); err != nil {
			fmt.Printf("Warning: failed to sync Caddy routes: %v\n", err)
		}
		if err := syncAllCloudflareRoutes(); err != nil {
			return fmt.Errorf("removed session %q locally, but failed to sync Cloudflare routes: %w", name, err)
		}
	}
	fmt.Printf("Removed session '%s'\n", name)
	return nil
}

func runSessionCleanup(sess *session.Session) error {
	if !sess.IsContainerized() {
		return session.RunCleanupCommandForShell(sess)
	}
	command := viper.GetString("cleanup_command")
	if command == "" {
		return nil
	}
	fmt.Println("Running cleanup command inside container...")
	cleanup := target.ExecInSession(sess.Target, []string{"sh", "-c", command}, false)
	cleanup.Stdout = os.Stdout
	cleanup.Stderr = os.Stderr
	return cleanup.Run()
}

// retireSessionAgents retires the removed session's managed agents. The
// removal itself has already happened, so failures are warnings, but they are
// always printed: a silent failure would leave agents active that still point
// at the removed session name.
func retireSessionAgents(out io.Writer, name string, sess *session.Session, open func() (*piagent.Manager, error)) {
	retire := ""
	if sess.IsLocalOnly() && sess.LocalOnly.AgentID != "" {
		retire = sess.LocalOnly.AgentID
	} else if sess.ManagedAgent != "" {
		retire = sess.ManagedAgent // adopted via `devx agent adopt`
	}
	m, err := open()
	if err != nil {
		_, _ = fmt.Fprintf(out, "Warning: could not open the managed-agent store, so no agent of session %q was retired: %v\n", name, err)
		return
	}
	agents, lerr := m.Store.ListAgents()
	if lerr != nil {
		_, _ = fmt.Fprintf(out, "Warning: could not list managed agents (agents bound to this session instance may stay active): %v\n", lerr)
	}
	for _, id := range agentsToRetire(name, sess, retire, agents) {
		if err := m.RetireForSession(id, name); err != nil {
			_, _ = fmt.Fprintf(out, "Warning: failed to retire managed agent %s: %v\n", id, err)
		}
	}
}

// agentsToRetire returns the agents to retire when session name (record
// sess) is removed: the agent named by its marker, plus any agent BOUND to
// this exact session instance whose marker an older writer dropped. The
// match is the agent's recorded instance id (or, for an id-less record, its
// exact created_at), so only agents of this removed session are retired,
// never ones bound to an earlier or later session that reused the name.
func agentsToRetire(name string, sess *session.Session, marker string, agents []*piagent.Agent) []string {
	seen := map[string]bool{}
	var out []string
	add := func(id string) {
		if id != "" && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	add(marker)
	for _, a := range agents {
		if a == nil || a.RetiredAt != nil || a.DevxSession != name || a.SessionInstanceID == "" {
			continue
		}
		if (sess.InstanceID != "" && a.SessionInstanceID == sess.InstanceID) ||
			(sess.InstanceID == "" && !a.SessionCreatedAt.IsZero() && a.SessionCreatedAt.Equal(sess.CreatedAt)) {
			add(a.ID)
		}
	}
	return out
}

func removeGatepostStateDir(sess *session.Session) error {
	dir := sess.Target.Gatepost.SessionDir
	if dir == "" {
		dir = sess.Target.Gatepost.AgentHomeDir
		if dir != "" {
			dir = filepath.Dir(dir)
		}
	}
	if dir == "" {
		return nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	root := filepath.Join(home, ".local", "share", "devx", "gatepost")
	cleanRoot, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	cleanDir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	lexicalRel, err := filepath.Rel(cleanRoot, cleanDir)
	if err != nil {
		return err
	}
	if lexicalRel == "." || strings.HasPrefix(lexicalRel, ".."+string(filepath.Separator)) || lexicalRel == ".." || filepath.IsAbs(lexicalRel) {
		return fmt.Errorf("refusing to remove Gatepost state outside %s: %s", cleanRoot, cleanDir)
	}
	if err := rejectSymlinksInPath(home, cleanRoot); err != nil {
		return err
	}
	if info, err := os.Lstat(cleanRoot); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing to remove Gatepost state through symlinked root: %s", cleanRoot)
	} else if os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	resolvedRoot, err := filepath.EvalSymlinks(cleanRoot)
	if err != nil {
		return err
	}
	if info, err := os.Lstat(cleanDir); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing to remove symlinked Gatepost state directory: %s", cleanDir)
	} else if os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	resolvedDir, err := filepath.EvalSymlinks(cleanDir)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(resolvedRoot, resolvedDir)
	if err != nil {
		return err
	}
	if rel == "." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || rel == ".." || filepath.IsAbs(rel) {
		return fmt.Errorf("refusing to remove Gatepost state outside %s: %s", resolvedRoot, resolvedDir)
	}
	if err := os.RemoveAll(resolvedDir); err != nil {
		return err
	}
	fmt.Printf("Removed Gatepost state directory\n")
	return nil
}

func rejectSymlinksInPath(base, target string) error {
	cleanBase, err := filepath.Abs(base)
	if err != nil {
		return err
	}
	cleanTarget, err := filepath.Abs(target)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(cleanBase, cleanTarget)
	if err != nil || rel == "." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || rel == ".." || filepath.IsAbs(rel) {
		return nil
	}
	cur := cleanBase
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		cur = filepath.Join(cur, part)
		info, err := os.Lstat(cur)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing to remove Gatepost state through symlinked path component: %s", cur)
		}
	}
	return nil
}

func killTmuxSession(sessionName string) error {
	// Check if tmux is available
	if _, err := exec.LookPath("tmux"); err != nil {
		return nil // tmux not available, skip
	}

	// Try to kill the session
	// "=name" forces exact matching so "/" in session names is literal.
	cmd := exec.Command("tmux", "kill-session", "-t", "="+sessionName)
	err := cmd.Run()

	// Don't treat "session not found" as an error
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok && exitErr.ExitCode() == 1 {
			return nil // session doesn't exist, which is fine
		}
		return err
	}

	fmt.Printf("Killed tmux session '%s'\n", sessionName)
	return nil
}

func removeGitWorktree(sess *session.Session) error {
	worktreePath := sess.Path
	info, err := os.Stat(worktreePath)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	// A branch already checked out in the project root can be adopted.
	// Deregister that session without removing the main checkout.
	if root, err := os.Stat(sess.ProjectPath); err == nil && os.SameFile(info, root) {
		fmt.Println("Keeping the adopted project checkout")
		return nil
	}

	// Use git worktree remove command with --force flag as specified in requirements.
	// This is allowed for paths registered with git; if it fails, manual fallback
	// is gated by validateManualWorktreeRemoval below.
	cmd := exec.Command("git", "worktree", "remove", "--force", worktreePath)
	if sess.ProjectPath != "" {
		cmd.Dir = sess.ProjectPath
	}
	output, err := cmd.CombinedOutput()
	if err != nil {
		// Never override a Git refusal (for example a locked checkout).
		if _, statErr := os.Lstat(filepath.Join(worktreePath, ".git")); !os.IsNotExist(statErr) {
			return fmt.Errorf("git worktree remove: %w: %s", err, strings.TrimSpace(string(output)))
		}
		// Manual cleanup is only for leftover directories under .worktrees.
		if err := validateManualWorktreeRemoval(sess); err != nil {
			return fmt.Errorf("refusing manual worktree removal after git error %q: %w", strings.TrimSpace(string(output)), err)
		}
		if removeErr := os.RemoveAll(worktreePath); removeErr != nil {
			return fmt.Errorf("failed to remove worktree: git error: %v; manual removal error: %v",
				string(output), removeErr)
		}
		fmt.Printf("Manually removed worktree directory\n")
	} else {
		fmt.Printf("Removed git worktree\n")
	}

	return nil
}

func validateManualWorktreeRemoval(sess *session.Session) error {
	worktreePath, err := filepath.Abs(sess.Path)
	if err != nil {
		return fmt.Errorf("invalid worktree path: %w", err)
	}
	if realPath, err := filepath.EvalSymlinks(worktreePath); err == nil {
		worktreePath = realPath
	}
	projectPath := sess.ProjectPath
	if projectPath == "" {
		marker := string(filepath.Separator) + ".worktrees" + string(filepath.Separator)
		if idx := strings.LastIndex(worktreePath, marker); idx >= 0 {
			projectPath = worktreePath[:idx]
		}
	}
	if projectPath == "" {
		return fmt.Errorf("session has no project path for worktree ownership validation")
	}
	projectPath, err = filepath.Abs(projectPath)
	if err != nil {
		return fmt.Errorf("invalid project path: %w", err)
	}
	if realProject, err := filepath.EvalSymlinks(projectPath); err == nil {
		projectPath = realProject
	}
	managedRoot := filepath.Join(projectPath, ".worktrees")
	if realRoot, err := filepath.EvalSymlinks(managedRoot); err == nil {
		managedRoot = realRoot
	}
	rel, err := filepath.Rel(managedRoot, worktreePath)
	if err != nil || rel == "." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || rel == ".." || filepath.IsAbs(rel) {
		return fmt.Errorf("worktree path %q is not under managed root %q", worktreePath, managedRoot)
	}
	return nil
}
