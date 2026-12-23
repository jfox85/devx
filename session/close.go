package session

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ErrCloseCancelled means a requested close no longer stands: it was
// cancelled, or something newer happened in the session.
var ErrCloseCancelled = errors.New("close cancelled")

// CloseBlockers lists what would be lost or missed if the session were removed
// now. A check that cannot be completed is a blocker, never a pass.
//
// Removal keeps the branch, so unpushedOK may accept commits that are on no
// remote (a squash-merged branch looks like this once its remote branch is
// deleted). It never accepts them on a detached HEAD, where no branch keeps them.
func CloseBlockers(s *Session, unpushedOK bool) []string {
	if s.IsContainerized() {
		return []string{"sessions running in a container cannot close themselves"}
	}
	if s.IsLocalOnly() || s.ManagedAgent != "" {
		return []string{"this managed-agent session is closed by whoever started it"}
	}
	var blockers []string
	if s.HeldReview != nil || (s.AttentionFlag && s.EffectiveAttentionKind() == AttentionKindReview) {
		blockers = append(blockers, "a handoff or review request is still waiting for the owner")
	}
	if s.IsNoWorktree() {
		return blockers // the project directory is kept
	}
	// Without its .git link, git would answer for the repository around it.
	if _, err := os.Lstat(filepath.Join(s.Path, ".git")); err != nil {
		return append(blockers, fmt.Sprintf("the session folder is no longer a git worktree: %v", err))
	}
	// Spelled out because git config can hide both kinds of change.
	status, err := gitOutput(s.Path, "status", "--porcelain", "--untracked-files=all", "--ignore-submodules=none")
	if err != nil {
		return append(blockers, fmt.Sprintf("could not check for uncommitted work: %v", err))
	}
	changed := 0
	for _, line := range strings.Split(status, "\n") {
		// The lock file is DevX's own (artifact.LockFileName): archiving
		// artifacts during removal creates it, and it never holds work.
		if line != "" && line != "?? .artifacts/.manifest.lock" {
			changed++
		}
	}
	if changed > 0 {
		blockers = append(blockers, fmt.Sprintf("%d uncommitted or untracked file(s)", changed))
	}
	// Edits to files marked assume-unchanged or skip-worktree never show in
	// git status. A sparse checkout marks the files it leaves out as
	// skip-worktree, so those count only when they are on disk. A checked-out
	// submodule keeps its own flags, stashes and commits, which removal would
	// delete, so it is always a blocker.
	files, err := gitOutput(s.Path, "ls-files", "-v", "--stage", "-z")
	if err != nil {
		return append(blockers, fmt.Sprintf("could not check for hidden changes: %v", err))
	}
	hidden, submodules := 0, 0
	for _, entry := range strings.Split(files, "\x00") {
		// "<tag> <mode> <object> <stage>\t<path>"
		info, path, ok := strings.Cut(entry, "\t")
		if !ok {
			continue
		}
		tag, rest, _ := strings.Cut(info, " ")
		full := filepath.Join(s.Path, path)
		if strings.HasPrefix(rest, "160000 ") {
			if _, err := os.Lstat(filepath.Join(full, ".git")); !os.IsNotExist(err) {
				submodules++
			}
		}
		skipWorktree := strings.EqualFold(tag, "S")
		if !skipWorktree && tag == strings.ToUpper(tag) {
			continue
		}
		if _, err := os.Lstat(full); !skipWorktree || !os.IsNotExist(err) {
			hidden++
		}
	}
	if submodules > 0 {
		blockers = append(blockers, fmt.Sprintf("%d checked-out submodule(s), whose work is not checked; the owner has to remove this session", submodules))
	}
	if hidden > 0 {
		blockers = append(blockers, fmt.Sprintf("%d file(s) marked assume-unchanged or skip-worktree, so git cannot tell whether they were edited", hidden))
	}
	out, err := gitOutput(s.Path, "rev-list", "--count", "HEAD", "--not", "--remotes")
	if err != nil {
		return append(blockers, fmt.Sprintf("could not check for unpushed commits: %v", err))
	}
	if count := strings.TrimSpace(out); count != "0" {
		if _, err := gitOutput(s.Path, "symbolic-ref", "-q", "HEAD"); err != nil {
			blockers = append(blockers, count+" commit(s) on a detached HEAD that no remote has; put them on a branch")
		} else if !unpushedOK {
			blockers = append(blockers, count+" commit(s) that no remote has; push them, or pass --unpushed-ok if they were squash-merged or the owner agreed (the local branch is kept)")
		}
	}
	return blockers
}

// RequestClose records that the session is to be removed once its agent's turn
// ends. The returned time identifies the request; a newer one replaces it.
func RequestClose(name string) (time.Time, error) {
	at := time.Now().UTC()
	return at, updateSessionQuietly(name, func(s *Session) { s.CloseRequestedAt = at })
}

// CancelClose withdraws a requested close and reports whether there was one.
func CancelClose(name string) (cancelled bool, err error) {
	err = updateSessionQuietlyIf(name, func(s *Session) bool {
		cancelled = !s.CloseRequestedAt.IsZero()
		s.CloseRequestedAt = time.Time{}
		return cancelled
	})
	return cancelled, err
}

// closeStands reports whether the close requested at `at` is still wanted: it
// was not withdrawn or replaced, no turn began since, and the agent did not
// stop on a question or an error. FlagAttention withdraws the request for
// those last two, so they count even after the flag is cleared.
func (s *Session) closeStands(at time.Time) bool {
	return s.CloseRequestedAt.Equal(at) && !s.LastTurnAt.After(at)
}

// EndClose ends the close requested at `at`, either to carry it out or to give
// it up, and reports whether it still stood. The check and the change are one
// locked write: a cancel that came first wins, and one that comes later is
// told there is nothing to cancel. A newer request is left alone.
func EndClose(name string, at time.Time) (stood bool, err error) {
	err = updateSessionQuietlyIf(name, func(s *Session) bool {
		stood = s.closeStands(at)
		if !s.CloseRequestedAt.Equal(at) {
			return false
		}
		s.CloseRequestedAt = time.Time{}
		return true
	})
	return stood && err == nil, err
}

// WaitToClose blocks until the agent has been stopped for the grace period,
// so its last message is complete. It returns ErrCloseCancelled when the
// request made at `at` no longer stands (see closeStands).
func WaitToClose(ctx context.Context, name string, at time.Time, poll, grace time.Duration) error {
	ticker := time.NewTicker(poll)
	defer ticker.Stop()
	var stoppedAt time.Time
	for {
		store, err := LoadSessions()
		if err != nil {
			return err
		}
		s, ok := store.GetSession(name)
		if !ok || !s.closeStands(at) {
			return ErrCloseCancelled
		}
		switch {
		case s.AgentState() == AgentWorking:
			stoppedAt = time.Time{}
		case stoppedAt.IsZero():
			stoppedAt = time.Now()
		case time.Since(stoppedAt) >= grace:
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
