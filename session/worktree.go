package session

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type WorktreeInfo struct {
	Path   string
	Branch string
	Head   string
}

// ListWorktrees returns all git worktrees in the repository
func ListWorktrees(repoPath string) ([]WorktreeInfo, error) {
	cmd := exec.Command("git", "worktree", "list", "--porcelain")
	cmd.Dir = repoPath

	output, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("failed to list worktrees: %w", err)
	}

	return parseWorktreeOutput(output), nil
}

func parseWorktreeOutput(output []byte) []WorktreeInfo {
	var worktrees []WorktreeInfo
	var current WorktreeInfo

	scanner := bufio.NewScanner(bytes.NewReader(output))
	for scanner.Scan() {
		line := scanner.Text()

		if line == "" {
			if current.Path != "" {
				worktrees = append(worktrees, current)
				current = WorktreeInfo{}
			}
			continue
		}

		parts := strings.SplitN(line, " ", 2)
		if len(parts) != 2 {
			continue
		}

		switch parts[0] {
		case "worktree":
			current.Path = parts[1]
		case "HEAD":
			current.Head = parts[1]
		case "branch":
			current.Branch = strings.TrimPrefix(parts[1], "refs/heads/")
		}
	}

	if current.Path != "" {
		worktrees = append(worktrees, current)
	}

	return worktrees
}

// IsWorktreeCheckedOut checks if a branch is already checked out in a worktree
func IsWorktreeCheckedOut(repoPath, branchName string) (bool, string, error) {
	worktrees, err := ListWorktrees(repoPath)
	if err != nil {
		return false, "", err
	}

	for _, wt := range worktrees {
		if wt.Branch == branchName {
			return true, wt.Path, nil
		}
	}

	return false, "", nil
}

// WorktreeOptions controls optional optimizations during worktree creation.
type WorktreeOptions struct {
	// SkipFetch skips calling FetchOrigin when the caller already fetched
	// origin with --prune (for example via PrepareSessionBaseWithFreshness).
	SkipFetch bool
	// FetchSucceeded reports whether that prior fetch succeeded.
	FetchSucceeded bool
}

// Test seams for verifying redundant network calls are avoided.
var (
	runFetchOrigin    = FetchOrigin
	runBranchOnOrigin = branchOnOrigin
)

// CreateWorktree creates a new git worktree and returns the path to it.
// If the branch is already checked out in an existing worktree (anywhere in
// the repo — including paths created by external tools like Claude Code),
// that existing worktree path is returned and reused rather than failing.
// A branch that does not exist yet starts at base, or at HEAD if base is empty.
func CreateWorktree(repoPath, name string, detach bool, base string) (string, error) {
	return CreateWorktreeWithOptions(repoPath, name, detach, base, WorktreeOptions{})
}

// CreateWorktreeWithOptions is CreateWorktree with caller-supplied fetch state.
func CreateWorktreeWithOptions(repoPath, name string, detach bool, base string, opts WorktreeOptions) (string, error) {
	worktreePath := filepath.Join(repoPath, ".worktrees", name)

	// Prune stale worktree registrations upfront. This handles the case where a
	// worktree directory was deleted externally (e.g. via `devx session rm`) but
	// git's internal bookkeeping still has an entry for the path, which would
	// cause `git worktree add` to fail with "missing but already registered".
	if err := PruneWorktrees(repoPath); err != nil {
		fmt.Printf("Warning: failed to prune worktrees: %v\n", err)
	}

	// First, check if the worktree directory exists on disk
	if _, err := os.Stat(worktreePath); err == nil {
		// Directory exists, check if it's a valid worktree
		worktreeExists, err := WorktreeExists(repoPath, worktreePath)
		if err != nil {
			return "", err
		}

		if worktreeExists {
			// Worktree exists and is valid
			// Check if it's on the expected branch
			worktrees, err := ListWorktrees(repoPath)
			if err != nil {
				return "", err
			}

			for _, wt := range worktrees {
				if wt.Path == worktreePath {
					if wt.Branch == name {
						// Already on correct branch, we can reuse it
						fmt.Printf("Reusing existing worktree at %s (branch: %s)\n", worktreePath, name)
						return worktreePath, nil
					} else if !detach {
						return "", fmt.Errorf("worktree at %s exists but is on branch %s, not %s. Use --detach to override", worktreePath, wt.Branch, name)
					}
					// If detach is true, we'll remove and recreate below
					break
				}
			}

			if detach {
				// Remove the existing worktree to recreate it
				cmd := exec.Command("git", "worktree", "remove", "--force", worktreePath)
				cmd.Dir = repoPath
				if output, err := cmd.CombinedOutput(); err != nil {
					return "", fmt.Errorf("failed to remove existing worktree: %w\n%s", err, output)
				}
			}
		} else if !detach {
			// Directory exists but isn't a worktree - this shouldn't happen in normal flow
			return "", fmt.Errorf("directory %s exists but is not a git worktree. Remove it manually or use --detach", worktreePath)
		} else {
			// detach is true and directory exists but isn't a worktree
			// Remove the directory
			if err := os.RemoveAll(worktreePath); err != nil {
				return "", fmt.Errorf("failed to remove existing directory: %w", err)
			}
		}
	}

	// Fetch from origin to ensure remote refs are current (non-fatal), unless
	// the caller already fetched origin with --prune.
	if !opts.SkipFetch {
		if err := runFetchOrigin(repoPath); err != nil {
			fmt.Printf("Warning: could not fetch from origin: %v\n", err)
		}
	}

	// Check local branch first
	branchExists, err := BranchExists(repoPath, name)
	if err != nil {
		return "", err
	}

	var (
		cmd             *exec.Cmd
		output          []byte
		pullAfterCreate bool
	)
	if branchExists {
		// Local branch exists — check it out, then pull to get any remote commits
		cmd = exec.Command("git", "worktree", "add", worktreePath, name)
		pullAfterCreate = true
	} else {
		// Check for remote branch
		// Assign the outer err: it also carries the result of the create below.
		var remoteBranchExists bool
		remoteBranchExists, err = RemoteBranchExists(repoPath, name)
		if err != nil {
			return "", err
		}
		if remoteBranchExists {
			// Create local branch from remote, tracking origin.
			// We just fetched, so origin/<name> is already up-to-date.
			fmt.Printf("Found existing remote branch '%s', using it for this session.\n", name)
			cmd = exec.Command("git", "worktree", "add", "-b", name, worktreePath, "origin/"+name)
		} else {
			// No existing branch — create a new one
			output, err = addNewBranchWorktree(repoPath, name, worktreePath, base)
		}
	}

	if cmd != nil {
		cmd.Dir = repoPath
		output, err = cmd.CombinedOutput()
	}
	if err != nil {
		// Both old and new git versions report the branch-in-use error differently:
		//   old: "is already checked out at <path>"
		//   new: "is already used by worktree at <path>"
		// In both cases, find the existing worktree and adopt it for this session.
		outputStr := string(output)
		if strings.Contains(outputStr, "is already checked out") ||
			strings.Contains(outputStr, "is already used by worktree") {
			checkedOut, existingPath, checkErr := IsWorktreeCheckedOut(repoPath, name)
			if checkErr == nil && checkedOut {
				fmt.Printf("Branch '%s' is already checked out at %s, adopting it for this session.\n", name, existingPath)
				return existingPath, nil
			}
		}
		return "", fmt.Errorf("failed to create worktree: %w\n%s", err, output)
	}

	// For existing local branches, pull from remote to pick up any commits we're missing
	if pullAfterCreate {
		if pullErr := PullFromOrigin(worktreePath, name); pullErr != nil {
			fmt.Printf("Warning: could not pull latest changes for '%s': %v\n", name, pullErr)
		}

		// Check whether we're still behind remote after the pull attempt and warn if so
		behindCmd := exec.Command("git", "rev-list", "--count", fmt.Sprintf("HEAD..origin/%s", name))
		behindCmd.Dir = worktreePath
		if out, err := behindCmd.Output(); err == nil {
			if count := strings.TrimSpace(string(out)); count != "0" {
				fmt.Printf("Note: session branch '%s' is %s commit(s) behind origin/%s (branches may have diverged).\n", name, count, name)
				fmt.Printf("      Run 'git rebase origin/%s' in the session to incorporate remote changes.\n", name)
			}
		}
	}

	return worktreePath, nil
}

// FetchOrigin fetches remote refs from origin, pruning deleted branches.
// Failure is non-fatal (caller warns and continues).
func FetchOrigin(repoPath string) error {
	_, err := runBaseGit(repoPath, "fetch", "origin", "--prune")
	return err
}

// RemoteBranchExists checks if a branch exists on origin.
func RemoteBranchExists(repoPath, branchName string) (bool, error) {
	cmd := exec.Command("git", "show-ref", "--verify", "--quiet",
		fmt.Sprintf("refs/remotes/origin/%s", branchName))
	cmd.Dir = repoPath
	err := cmd.Run()
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok && exitErr.ExitCode() == 1 {
			return false, nil
		}
		return false, fmt.Errorf("failed to check remote branch existence: %w", err)
	}
	return true, nil
}

// NameInUseMessage is the text of the error for a name that must be new but
// is already in use. The web server looks for it in a failed create.
const NameInUseMessage = "already exists; pick another name"

// CreateNewWorktree creates a worktree on a branch that must not exist yet:
// not locally, not on origin, and not as a leftover directory. Unlike
// CreateWorktree it never reuses or adopts anything, so a name picked for the
// owner cannot start an agent on code somebody else put there. The branch
// starts at base, or at HEAD if base is empty.
func CreateNewWorktree(repoPath, name, base string) (string, error) {
	return CreateNewWorktreeWithOptions(repoPath, name, base, WorktreeOptions{})
}

// CreateNewWorktreeWithOptions is CreateNewWorktree with caller-supplied fetch state.
func CreateNewWorktreeWithOptions(repoPath, name, base string, opts WorktreeOptions) (string, error) {
	worktreePath := filepath.Join(repoPath, ".worktrees", name)
	if err := PruneWorktrees(repoPath); err != nil {
		fmt.Printf("Warning: failed to prune worktrees: %v\n", err)
	}
	fetchOK := opts.FetchSucceeded
	if !opts.SkipFetch {
		// Fetch so a branch somebody pushed is seen. A failed fetch is not fatal:
		// origin is still asked directly below, and the last-known refs checked.
		if err := runFetchOrigin(repoPath); err != nil {
			fmt.Printf("Warning: could not fetch from origin: %v\n", err)
			fetchOK = false
		} else {
			fetchOK = true
		}
	}
	inUse, err := NameInUse(repoPath, name)
	if err != nil {
		return "", fmt.Errorf("could not check whether %q is free: %w", name, err)
	}
	if !inUse && (!fetchOK || !hasFullHeadsRefspec(repoPath)) {
		// A clone that tracks only some branches (or whose fetch failed) may
		// lack a local remote-tracking ref for branches on origin.
		inUse = runBranchOnOrigin(repoPath, name)
	}
	if inUse {
		return "", fmt.Errorf("a branch or worktree named %q %s", name, NameInUseMessage)
	}
	// -b fails if the branch appeared in the meantime; nothing is adopted.
	if output, err := addNewBranchWorktree(repoPath, name, worktreePath, base); err != nil {
		if strings.Contains(string(output), "already exists") {
			return "", fmt.Errorf("a branch or worktree named %q %s", name, NameInUseMessage)
		}
		return "", fmt.Errorf("failed to create worktree: %w\n%s", err, output)
	}
	return worktreePath, nil
}

// hasFullHeadsRefspec reports whether origin's fetch refspec maps all remote
// heads into refs/remotes/origin/*, so a successful fetch makes local
// refs/remotes/origin/<name> authoritative without an extra git ls-remote call.
func hasFullHeadsRefspec(repoPath string) bool {
	out, err := runBaseGit(repoPath, "config", "--get-all", "remote.origin.fetch")
	if err != nil {
		return false
	}
	for _, line := range strings.Split(out, "\n") {
		spec := strings.TrimSpace(line)
		if spec == "+refs/heads/*:refs/remotes/origin/*" || spec == "refs/heads/*:refs/remotes/origin/*" {
			return true
		}
	}
	return false
}

// branchOnOrigin asks origin itself whether it has the branch. It reports
// false when origin cannot be reached or there is no origin; the caller has
// already checked the refs it has.
func branchOnOrigin(repoPath, name string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "ls-remote", "--exit-code", "--heads", "origin", "refs/heads/"+name)
	cmd.Dir = repoPath
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	return cmd.Run() == nil
}

// NameInUse reports whether a new session called name would reuse something
// that already exists in the repository: a local branch, a branch on origin
// (as last fetched) or a directory under .worktrees. A name picked for the
// owner must be free of all three, so a new session never starts on code
// somebody else put there.
func NameInUse(repoPath, name string) (bool, error) {
	if local, err := BranchExists(repoPath, name); err != nil || local {
		return local, err
	}
	if remote, err := RemoteBranchExists(repoPath, name); err != nil || remote {
		return remote, err
	}
	if _, err := os.Stat(filepath.Join(repoPath, ".worktrees", name)); err == nil {
		return true, nil
	} else if !os.IsNotExist(err) {
		return false, err
	}
	return false, nil
}

// BranchExists checks if a branch exists in the repository
func BranchExists(repoPath, branchName string) (bool, error) {
	cmd := exec.Command("git", "show-ref", "--verify", "--quiet", fmt.Sprintf("refs/heads/%s", branchName))
	cmd.Dir = repoPath

	err := cmd.Run()
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok && exitErr.ExitCode() == 1 {
			// Branch doesn't exist
			return false, nil
		}
		return false, fmt.Errorf("failed to check branch existence: %w", err)
	}

	return true, nil
}

// PruneWorktrees removes stale worktree references.
// --expire now bypasses git's default 3-month grace period so recently-deleted
// worktrees are pruned immediately rather than showing as "missing but registered".
func PruneWorktrees(repoPath string) error {
	cmd := exec.Command("git", "worktree", "prune", "--expire", "now")
	cmd.Dir = repoPath

	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("failed to prune worktrees: %w\n%s", err, output)
	}

	return nil
}

// WorktreeExists checks if a worktree exists at the specified path
func WorktreeExists(repoPath, worktreePath string) (bool, error) {
	worktrees, err := ListWorktrees(repoPath)
	if err != nil {
		return false, err
	}

	for _, wt := range worktrees {
		if wt.Path == worktreePath {
			return true, nil
		}
	}

	return false, nil
}

// PullFromOrigin pulls the latest changes from origin for the specified branch
func PullFromOrigin(repoPath, branch string) error {
	// First, check if we have uncommitted changes
	statusCmd := exec.Command("git", "status", "--porcelain")
	statusCmd.Dir = repoPath
	output, err := statusCmd.Output()
	if err != nil {
		return fmt.Errorf("failed to check git status: %w", err)
	}

	// If there are uncommitted changes, we should not pull
	if len(strings.TrimSpace(string(output))) > 0 {
		return fmt.Errorf("cannot pull: repository has uncommitted changes")
	}

	// Fetch from origin first — with a timeout so a slow/unreachable remote
	// doesn't block session creation indefinitely.
	fetchCtx, fetchCancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer fetchCancel()
	fetchCmd := exec.CommandContext(fetchCtx, "git", "fetch", "origin")
	fetchCmd.Dir = repoPath
	if output, err := fetchCmd.CombinedOutput(); err != nil {
		// Check if it's a network error or missing remote
		if strings.Contains(string(output), "Could not resolve host") ||
			strings.Contains(string(output), "unable to access") ||
			strings.Contains(string(output), "does not appear to be a git repository") {
			// Network or remote issue - return nil to continue without pulling
			return nil
		}
		return fmt.Errorf("failed to fetch from origin: %w\n%s", err, output)
	}

	// Now pull from origin
	pullCtx, pullCancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer pullCancel()
	pullCmd := exec.CommandContext(pullCtx, "git", "pull", "origin", branch, "--ff-only")
	pullCmd.Dir = repoPath
	if output, err := pullCmd.CombinedOutput(); err != nil {
		// Check for common non-fatal errors
		outputStr := string(output)
		if strings.Contains(outputStr, "Couldn't find remote ref") {
			// Branch doesn't exist on remote yet - that's OK
			return nil
		}
		if strings.Contains(outputStr, "not a valid object name") {
			// Branch doesn't exist on remote - that's OK
			return nil
		}
		if strings.Contains(outputStr, "Would overwrite") ||
			strings.Contains(outputStr, "diverged") ||
			strings.Contains(outputStr, "Not possible to fast-forward") {
			// Diverged branches or merge conflict - skip pull but don't fail.
			// Caller is responsible for informing the user.
			return nil
		}
		return fmt.Errorf("failed to pull from origin/%s: %w\n%s", branch, err, output)
	}

	return nil
}
