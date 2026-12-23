package session

import (
	"context"
	"errors"
	"fmt"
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
	if s.IsLocalOnly() {
		return []string{"this managed-agent session is closed by whoever started it"}
	}
	var blockers []string
	if s.HeldReview != nil || (s.AttentionFlag && s.EffectiveAttentionKind() == AttentionKindReview) {
		blockers = append(blockers, "a handoff or review request is still waiting for the owner")
	}
	if s.IsNoWorktree() {
		return blockers // the project directory is kept
	}
	status, err := gitOutput(s.Path, "status", "--porcelain")
	if err != nil {
		return append(blockers, fmt.Sprintf("could not check for uncommitted work: %v", err))
	}
	if status = strings.TrimRight(status, "\n"); status != "" {
		blockers = append(blockers, fmt.Sprintf("%d uncommitted or untracked file(s)", len(strings.Split(status, "\n"))))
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

// WaitToClose blocks until the agent has been stopped for the grace period,
// so its last message is complete. It returns ErrCloseCancelled when the
// request made at `at` no longer stands: it was withdrawn or replaced, a new
// turn began, or the agent stopped on a question or an error.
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
		if !ok || !s.CloseRequestedAt.Equal(at) || s.LastTurnAt.After(at) {
			return ErrCloseCancelled
		}
		state := s.AgentState()
		if (state == AgentBlocked || state == AgentFailed) && s.AttentionTime.After(at) {
			return ErrCloseCancelled
		}
		switch {
		case state == AgentWorking:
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
