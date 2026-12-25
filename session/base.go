package session

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

// PrepareSessionBase returns the ref new session branches should start from
// (see originBase) and fast-forwards the project folder when that is safe.
// Nothing here is fatal, and no local file or commit is ever discarded:
// whatever could not be done is described in warnings.
func PrepareSessionBase(repoPath, branch string) (base string, warnings []string) {
	base, warnings, fetchErr := originBase(repoPath, branch, 30*time.Second)
	if fetchErr != nil {
		warnings = append([]string{fmt.Sprintf("could not fetch from origin, using the last fetched version: %v", fetchErr)}, warnings...)
	}
	if base == "" {
		return "", warnings
	}
	branch = strings.TrimPrefix(base, "refs/remotes/origin/")
	if err := fastForwardFolder(repoPath, branch, base); err != nil {
		warnings = append(warnings, fmt.Sprintf("project folder %s was not updated: %v. New session branches still start from origin/%s. To clean the folder up, run 'devx project tidy'", repoPath, err, branch))
	}
	return base, warnings
}

// originBase fetches origin and returns its copy of branch as the ref to start
// from, so the state of the project folder never decides what a session is
// built on. An empty branch means origin's default branch. base is empty when
// origin has no such branch, and the caller then starts from the folder's HEAD.
// It leaves the folder alone. warnings never hold git's own output, which can
// name paths and hosts; the reason a fetch failed is in fetchErr.
func originBase(repoPath, branch string, fetchTimeout time.Duration) (base string, warnings []string, fetchErr error) {
	if _, err := runBaseGit(repoPath, "remote", "get-url", "origin"); err != nil {
		return "", nil, nil // a purely local repository has nothing to update from
	}
	fetchErr = RefreshOrigin(repoPath, branch, fetchTimeout)
	branch = resolveDefaultBranch(repoPath, branch)
	base = "refs/remotes/origin/" + branch
	if _, err := runBaseGit(repoPath, "rev-parse", "--verify", "--quiet", base+"^{commit}"); err != nil {
		return "", append(warnings, fmt.Sprintf("origin/%s not found; a new branch will start from the project folder's current commit", branch)), fetchErr
	}
	if ahead, err := runBaseGit(repoPath, "rev-list", "--count", base+"..refs/heads/"+branch); err == nil && ahead != "0" {
		warnings = append(warnings, fmt.Sprintf("local %s has %s commit(s) that are not on origin/%s; a new session branch will not include them", branch, ahead, branch))
	}
	// The same for commits only the folder's own checkout has.
	args := []string{"rev-list", "--count", "HEAD", "^" + base}
	if _, err := runBaseGit(repoPath, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch); err == nil {
		args = append(args, "^refs/heads/"+branch)
	}
	if ahead, err := runBaseGit(repoPath, args...); err == nil && ahead != "0" {
		warnings = append(warnings, fmt.Sprintf("the project folder's checkout has %s commit(s) that are not on origin/%s; a new session branch will not include them", ahead, branch))
	}
	return base, warnings, fetchErr
}

// RefreshOrigin fetches origin within timeout. With no configured branch it
// also asks origin which branch is its default now; a fetch does not.
func RefreshOrigin(repoPath, branch string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	// No background maintenance: it would look like a program in the folder.
	if _, err := runGitWith(repoPath, gitRun{timeout: timeout}, "-c", "maintenance.auto=false", "-c", "gc.auto=0", "fetch", "origin"); err != nil {
		return err
	}
	if left := time.Until(deadline); branch == "" && left > 0 {
		// Best effort: the last known default still works.
		_, _ = runGitWith(repoPath, gitRun{timeout: left}, "remote", "set-head", "origin", "--auto")
	}
	return nil
}

// resolveDefaultBranch is branch, or origin's default branch if that is empty.
func resolveDefaultBranch(repoPath, branch string) string {
	if branch != "" {
		return branch
	}
	if head, err := runBaseGit(repoPath, "symbolic-ref", "refs/remotes/origin/HEAD"); err == nil {
		return strings.TrimPrefix(head, "refs/remotes/origin/")
	}
	return "main"
}

// fastForwardFolder moves the checkout at repoPath to base if it is on branch
// and has no edits to tracked files. Untracked files are fine: git refuses the
// update itself if it would overwrite one, ignored files included.
func fastForwardFolder(repoPath, branch, base string) error {
	current, err := runBaseGit(repoPath, "branch", "--show-current")
	if err != nil {
		return err
	}
	if current != branch {
		if current == "" {
			current = "a detached commit"
		}
		return fmt.Errorf("it is on %s, not %s", current, branch)
	}
	behind, err := runBaseGit(repoPath, "rev-list", "--count", "HEAD.."+base)
	if err != nil {
		return err
	}
	if behind == "0" {
		return nil
	}
	changed, err := runBaseGit(repoPath, "status", "--porcelain", "--untracked-files=no")
	if err != nil {
		return err
	}
	if changed != "" {
		return fmt.Errorf("it has uncommitted changes to %d tracked file(s)", len(strings.Split(changed, "\n")))
	}
	_, err = runBaseGit(repoPath, "merge", "--ff-only", "--no-overwrite-ignore", base)
	return err
}

// runBaseGit runs git without prompting, for at most 30 seconds, and returns
// its trimmed stdout. The error includes what git printed to stderr.
func runBaseGit(dir string, args ...string) (string, error) {
	return runGitWith(dir, gitRun{}, args...)
}

// gitRun holds the less common settings of one git command.
type gitRun struct {
	env     []string
	stdin   string
	timeout time.Duration // 30 seconds if zero
}

func runGitWith(dir string, run gitRun, args ...string) (string, error) {
	if run.timeout == 0 {
		run.timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), run.timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(append(os.Environ(), "GIT_TERMINAL_PROMPT=0"), run.env...)
	cmd.Stdin = strings.NewReader(run.stdin)
	// On a timeout let git remove its lock files, and do not wait for an ssh
	// it started that still holds our pipes.
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 2 * time.Second
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return "", fmt.Errorf("git %s timed out", strings.Join(args, " "))
	}
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(string(out)), nil
}

// runCommand returns what a command printed, even if it failed.
func runCommand(timeout time.Duration, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).Output()
	return string(out), err
}

// addNewBranchWorktree adds a worktree on a new branch starting at base, or at
// HEAD when base is empty. The branch does not track base, so a plain push or
// pull in the session never targets it. If the checkout fails, the branch git
// already made is removed again, so the name stays free for a retry.
func addNewBranchWorktree(repoPath, name, worktreePath, base string) ([]byte, error) {
	if base == "" {
		base = "HEAD"
	}
	start, startErr := runBaseGit(repoPath, "rev-parse", "--verify", "--quiet", base+"^{commit}")
	cmd := exec.Command("git", "worktree", "add", "--no-track", "-b", name, worktreePath, base)
	cmd.Dir = repoPath
	output, err := cmd.CombinedOutput()
	if err != nil && startErr == nil && !strings.Contains(string(output), "already exists") {
		// Git keeps the worktree when only a post-checkout hook failed; its
		// branch must stay then. Otherwise drop it if it has not moved.
		if _, statErr := os.Lstat(worktreePath); os.IsNotExist(statErr) {
			_, _ = runBaseGit(repoPath, "update-ref", "-d", "refs/heads/"+name, start)
		}
	}
	return output, err
}
