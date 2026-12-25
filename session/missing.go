package session

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

// MissingKind says what is left of a session whose worktree is gone, which
// decides what is safe to do with it.
type MissingKind string

const (
	// MissingNothingLeft: no branch with work that is not on the main branch,
	// locally or on origin (or the project itself is gone). Removing the
	// record loses nothing.
	MissingNothingLeft MissingKind = "nothing_left"
	// MissingUnmergedBranch: the local branch has commits that are not on the
	// main branch. Restore the worktree or back the branch up first.
	MissingUnmergedBranch MissingKind = "unmerged_branch"
	// MissingRemoteBranch: the branch exists only on origin.
	MissingRemoteBranch MissingKind = "remote_branch"
	// MissingUnknown: DevX cannot tell what is left (the repository is not
	// there or not readable, git failed, or there is no main branch to
	// compare with). Treated like work left: never removed in bulk.
	MissingUnknown MissingKind = "unknown"
)

// tmuxSessionState reports whether a tmux session runs. tmux exits 1 for
// both "can't find session" and "no server running"; anything else (tmux
// missing from PATH, a socket error) is an error, not a no. A test seam.
var tmuxSessionState = func(name string) (bool, error) {
	err := exec.Command("tmux", "has-session", "-t", "="+name).Run()
	if err == nil {
		return true, nil
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return false, nil
	}
	if runtime.GOOS == "windows" && errors.Is(err, exec.ErrNotFound) {
		return false, nil // there is no tmux on Windows, so nothing runs in it
	}
	return false, err
}

// MissingWorktree describes a session whose worktree is gone.
type MissingWorktree struct {
	Kind MissingKind `json:"kind"`
	// LocalBranch is true when the session's branch still exists locally
	// (even fully merged); removing the session leaves it unless asked.
	LocalBranch bool `json:"local_branch"`
	// Ahead counts the branch's commits that are not on the main branch.
	Ahead int `json:"ahead,omitempty"`
	// MainBranch is the branch Ahead was counted against.
	MainBranch string `json:"main_branch,omitempty"`
	// Reason says why the kind is unknown.
	Reason string `json:"reason,omitempty"`
	// LocalOnlyAgent is the managed agent that owns a local-only session;
	// removing the session retires it.
	LocalOnlyAgent string `json:"local_only_agent,omitempty"`
}

// WorktreeGone reports, cheaply, whether a session's worktree folder is gone
// and nothing runs in its tmux session: os.Stat and one tmux call, no git.
func WorktreeGone(s *Session) bool {
	if s == nil || s.Path == "" || s.IsContainerized() || s.IsNoWorktree() {
		return false
	}
	if _, err := os.Stat(s.Path); err == nil || !os.IsNotExist(err) {
		return false
	}
	// The web terminal's group (<name>-web) can keep the windows running
	// after the base session is gone.
	for _, name := range []string{s.Name, s.Name + "-web"} {
		alive, err := tmuxSessionState(name)
		if err != nil || alive {
			return false
		}
	}
	return true
}

func missingGit(dir string, args ...string) (string, error) {
	out, err := gitOutput(dir, args...)
	return strings.TrimSpace(out), err
}

// DiagnoseMissingWorktree reports what is left of a session whose worktree
// directory is gone. It returns false for a session that still has its
// worktree (or whose folder cannot be checked), one whose tmux session is
// still running (an agent may be working there), and container sessions.
//
// It says nothing_left only when git positively says so: the branch does not
// exist locally or on origin, or every commit on it is on a main branch it
// found. Anything it cannot tell is unknown.
func DiagnoseMissingWorktree(s *Session) (MissingWorktree, bool) {
	if !WorktreeGone(s) {
		return MissingWorktree{}, false
	}
	result, ok := diagnoseMissing(s)
	if s.IsLocalOnly() {
		result.LocalOnlyAgent = s.LocalOnly.AgentID
	}
	return result, ok
}

func diagnoseMissing(s *Session) (MissingWorktree, bool) {
	unknown := func(reason string) (MissingWorktree, bool) {
		return MissingWorktree{Kind: MissingUnknown, Reason: reason}, true
	}
	repo := s.ProjectPath
	if repo == "" {
		return unknown("the session has no project folder recorded")
	}
	if info, err := os.Stat(repo); err != nil || !info.IsDir() {
		return unknown(fmt.Sprintf("the project folder %s is not there (a moved repository or an unmounted drive?)", repo))
	}
	if _, err := missingGit(repo, "rev-parse", "--git-dir"); err != nil {
		return unknown(fmt.Sprintf("%s could not be read as a git repository", repo))
	}
	// A worktree on a detached HEAD has no branch: its commits are reachable
	// only through git's record of the worktree, so DevX cannot say they are
	// safe.
	if commit, err := detachedCommit(repo, s.Path); err != nil {
		return unknown("git could not list the repository's worktrees: " + err.Error())
	} else if commit != "" {
		return unknown("the worktree was on a detached HEAD, so its commits may be on no branch. " + keepCommitHint(s, commit))
	}
	branch := s.Branch
	if branch == "" {
		branch = s.Name
	}
	main := missingMainBranch(repo)
	result := MissingWorktree{Kind: MissingNothingLeft, MainBranch: main}
	local, err := refExists(repo, "refs/heads/"+branch)
	if err != nil {
		return unknown("git could not check the branch: " + err.Error())
	}
	if local {
		result.LocalBranch = true
		// The branch can be restored even if its merge status is unknown.
		unknown := func(reason string) (MissingWorktree, bool) {
			result.Kind, result.Reason = MissingUnknown, reason
			return result, true
		}
		if main == "" {
			return unknown("the repository has no main or master branch to compare with")
		}
		if strings.TrimPrefix(main, "origin/") == branch {
			return unknown("the session's branch is the repository's main branch")
		}
		out, err := missingGit(repo, "rev-list", "--count", main+"..refs/heads/"+branch)
		if err != nil {
			return unknown("git could not count the branch's commits: " + err.Error())
		}
		if result.Ahead, err = strconv.Atoi(out); err != nil {
			return unknown("git gave an unexpected commit count")
		}
		if result.Ahead > 0 {
			result.Kind = MissingUnmergedBranch
		}
		return result, true
	}
	remote, err := refExists(repo, "refs/remotes/origin/"+branch)
	if err != nil {
		return unknown("git could not check origin's branch: " + err.Error())
	}
	if remote {
		result.Kind = MissingRemoteBranch
	}
	return result, true
}

// refExists asks git whether a ref exists. Exit 1 from --verify --quiet is a
// clear no; any other failure is an error, not a no.
func refExists(repo, ref string) (bool, error) {
	cmd := exec.Command("git", "-C", repo, "rev-parse", "--verify", "--quiet", ref)
	err := cmd.Run()
	if err == nil {
		return true, nil
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return false, nil
	}
	return false, err
}

// missingMainBranch is the branch merged work lands on: origin's HEAD, else
// a local main or master.
func missingMainBranch(repo string) string {
	if out, err := missingGit(repo, "symbolic-ref", "--quiet", "--short", "refs/remotes/origin/HEAD"); err == nil && out != "" {
		return out
	}
	for _, name := range []string{"origin/main", "origin/master", "main", "master"} {
		if _, err := missingGit(repo, "rev-parse", "--verify", "--quiet", name); err == nil {
			return name
		}
	}
	return ""
}

// RestoreMissingWorktree recreates a missing worktree at the project's usual
// place from the session's branch, local or on origin, and returns its path.
// It does not change the session record; the caller saves the new path.
func RestoreMissingWorktree(s *Session) (string, error) {
	diag, ok := DiagnoseMissingWorktree(s)
	if !ok {
		return "", fmt.Errorf("session %q is not missing its worktree", s.Name)
	}
	branch := s.Branch
	if branch == "" {
		branch = s.Name
	}
	if !diag.LocalBranch && diag.Kind != MissingRemoteBranch {
		return "", fmt.Errorf("branch %q no longer exists locally or on origin; there is nothing to restore", branch)
	}
	path := filepath.Join(s.ProjectPath, ".worktrees", branch)
	if _, err := os.Stat(path); err == nil {
		return "", fmt.Errorf("%s already exists; restore refused so nothing there is overwritten", path)
	}
	_, _ = missingGit(s.ProjectPath, "worktree", "prune")
	args := []string{"worktree", "add", path, branch}
	if !diag.LocalBranch {
		args = []string{"worktree", "add", "--track", "-b", branch, path, "origin/" + branch}
	}
	if _, err := missingGit(s.ProjectPath, args...); err != nil {
		return "", fmt.Errorf("restoring the worktree: %w", err)
	}
	return path, nil
}

// DetachedWorktreeHint says how to keep the commits of a worktree that is
// gone and was on a detached HEAD, or "" when it was not. Git's record of the
// worktree is all that points at them, and the next worktree made in the
// repository prunes it.
func DetachedWorktreeHint(s *Session) string {
	if s.ProjectPath == "" {
		return ""
	}
	commit, err := detachedCommit(s.ProjectPath, s.Path)
	if err != nil || commit == "" {
		return ""
	}
	return keepCommitHint(s, commit)
}

func keepCommitHint(s *Session, commit string) string {
	return fmt.Sprintf("To keep them: git -C %s branch %s %s", shellQuote(s.ProjectPath), shellQuote("rescue/"+s.Name), commit)
}

// detachedCommit returns the commit of the worktree git records at path if
// it is on a detached HEAD, and "" if it is on a branch or not recorded.
func detachedCommit(repo, path string) (string, error) {
	out, err := missingGit(repo, "worktree", "list", "--porcelain")
	if err != nil {
		return "", err
	}
	want := filepath.Clean(path)
	if resolved, err := filepath.EvalSymlinks(filepath.Dir(want)); err == nil {
		want = filepath.Join(resolved, filepath.Base(want))
	}
	current, head := "", ""
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSuffix(line, "\r")
		switch {
		case strings.HasPrefix(line, "worktree "):
			current, head = filepath.Clean(strings.TrimPrefix(line, "worktree ")), ""
		case strings.HasPrefix(line, "HEAD "):
			head = strings.TrimPrefix(line, "HEAD ")
		case line == "detached" && (current == filepath.Clean(path) || current == want):
			return head, nil
		}
	}
	return "", nil
}
