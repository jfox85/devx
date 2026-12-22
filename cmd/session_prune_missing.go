package cmd

import (
	"fmt"
	"os/exec"
	"sort"
	"strings"

	"github.com/jfox85/devx/session"
)

// missingSession pairs a session with what is left of it.
type missingSession struct {
	sess *session.Session
	diag session.MissingWorktree
}

// findMissingSessions lists sessions whose worktree is gone, sorted by name.
func findMissingSessions() ([]missingSession, error) {
	store, err := session.LoadSessions()
	if err != nil {
		return nil, fmt.Errorf("failed to load sessions: %w", err)
	}
	var out []missingSession
	for _, sess := range store.Sessions {
		if pruneOnlyFlag != "" && sess.Name != pruneOnlyFlag {
			continue
		}
		if diag, ok := session.DiagnoseMissingWorktree(sess); ok {
			out = append(out, missingSession{sess: sess, diag: diag})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].sess.Name < out[j].sess.Name })
	return out, nil
}

func describeMissing(m missingSession) string {
	label := m.sess.Name
	if m.sess.Pinned {
		label += " (pinned; kept)"
	}
	if m.diag.LocalOnlyAgent != "" {
		label += " (made by agent " + m.diag.LocalOnlyAgent + "; removing it retires the agent)"
	}
	switch m.diag.Kind {
	case session.MissingUnknown:
		return label + " (can't tell what is left: " + m.diag.Reason + ")"
	case session.MissingUnmergedBranch:
		plural := "s"
		if m.diag.Ahead == 1 {
			plural = ""
		}
		main := strings.TrimPrefix(m.diag.MainBranch, "origin/")
		return fmt.Sprintf("%s (%d commit%s not on %s)", label, m.diag.Ahead, plural, main)
	case session.MissingRemoteBranch:
		return label + " (branch only on origin)"
	}
	if m.diag.LocalBranch {
		return label + " (branch fully merged; it is deleted too)"
	}
	return label
}

func runPruneMissing() (retErr error) {
	missing, err := findMissingSessions()
	if err != nil {
		return err
	}
	var safe, decide []missingSession
	for _, m := range missing {
		// Agent-made (local-only) sessions are left for the owner: their own
		// tmux is an empty placeholder, so a stopped tmux says nothing about
		// whether the agent still works, and removing retires it.
		if m.diag.Kind == session.MissingNothingLeft && !m.sess.Pinned && m.diag.LocalOnlyAgent == "" {
			safe = append(safe, m)
		} else {
			decide = append(decide, m)
		}
	}
	if len(missing) == 0 {
		fmt.Println("No sessions are missing their worktree.")
		if pruneOnlyFlag != "" && !pruneDryRun {
			return fmt.Errorf("session %q is not missing its worktree", pruneOnlyFlag)
		}
		return nil
	}
	if len(safe) > 0 {
		fmt.Printf("Worktree gone, nothing left to lose (%d):\n", len(safe))
		for _, m := range safe {
			fmt.Printf("  %s\n", describeMissing(m))
		}
	}
	if len(decide) > 0 {
		fmt.Printf("Needs a decision; kept (%d). Open each in the web UI to restore or remove it:\n", len(decide))
		for _, m := range decide {
			fmt.Printf("  %s\n", describeMissing(m))
		}
	}
	if pruneDryRun || len(safe) == 0 {
		if pruneDryRun {
			fmt.Println("Dry run only; no sessions removed.")
		}
		if pruneOnlyFlag != "" && !pruneDryRun {
			return fmt.Errorf("session %q was not removed: it is not missing its worktree, or has work left", pruneOnlyFlag)
		}
		return nil
	}
	if !forceFlag {
		fmt.Printf("Remove %d session(s) whose worktree is gone? (y/N): ", len(safe))
		var response string
		_, _ = fmt.Scanln(&response)
		if response != "y" && response != "Y" && response != "yes" && response != "Yes" {
			fmt.Println("Aborted")
			return nil
		}
	}
	removed := 0
	defer func() {
		if removed == 0 {
			return
		}
		if err := syncAllCaddyRoutes(); err != nil {
			fmt.Printf("Warning: failed to sync Caddy routes: %v\n", err)
		}
		if err := syncAllCloudflareRoutes(); err != nil && retErr == nil {
			retErr = fmt.Errorf("removed %d session(s) locally, but failed to sync Cloudflare routes: %w", removed, err)
		}
	}()
	var lastErr error
	for _, m := range safe {
		if err := removeMissingSession(m.sess.Name); err != nil {
			fmt.Printf("Skipping %s: %v\n", m.sess.Name, err)
			lastErr = err
			continue
		}
		removed++
	}
	fmt.Printf("Removed %d session(s).\n", removed)
	// One named session (the web's Remove): not removing it is a failure.
	if pruneOnlyFlag != "" && removed == 0 {
		if lastErr == nil {
			lastErr = fmt.Errorf("session %q was not removed: it is not missing its worktree, or has work left", pruneOnlyFlag)
		}
		return lastErr
	}
	return nil
}

// removeMissingSession removes a session whose worktree is gone, if that is
// still true and it still has nothing left to lose, and deletes its local
// branch when that branch is fully merged.
func removeMissingSession(name string) error {
	store, err := session.LoadSessions()
	if err != nil {
		return err
	}
	sess, ok := store.GetSession(name)
	if !ok {
		return fmt.Errorf("already removed")
	}
	diag, missing := session.DiagnoseMissingWorktree(sess)
	if !missing || diag.Kind != session.MissingNothingLeft {
		return fmt.Errorf("no longer safe to remove; check it in the web UI")
	}
	if (sess.Pinned || sess.IsLocalOnly()) && pruneOnlyFlag != name {
		return fmt.Errorf("pinned or made by an agent; kept")
	}
	if err := removeSessionByName(name, removeSessionOptions{SkipConfirm: true, SyncRoutes: false, OnlyIfMissing: true}); err != nil {
		return err
	}
	if diag.LocalBranch && !isMainBranch(sess.ProjectPath, sess.Branch, diag.MainBranch) {
		branch := sess.Branch
		if branch == "" {
			branch = name
		}
		// -d, not -D: git refuses if the branch is not merged after all.
		if out, err := exec.Command("git", "-C", sess.ProjectPath, "branch", "-d", branch).CombinedOutput(); err != nil {
			fmt.Printf("Warning: kept branch %s: %s\n", branch, strings.TrimSpace(string(out)))
		}
	}
	return nil
}

// isMainBranch reports whether branch is the repository's main branch, which
// is never deleted.
func isMainBranch(repo, branch, main string) bool {
	if branch == "" {
		return false
	}
	switch branch {
	case "main", "master", strings.TrimPrefix(main, "origin/"):
		return true
	}
	out, err := exec.Command("git", "-C", repo, "symbolic-ref", "--quiet", "--short", "HEAD").Output()
	return err == nil && strings.TrimSpace(string(out)) == branch
}
