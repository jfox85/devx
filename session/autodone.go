package session

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Auto-Done files sessions that are clearly finished on the Done shelf:
// its pull request was merged or closed, or nothing has happened in it for a
// while. Filing is only a filing: the worktree, branch and tmux session stay,
// and any new flag or turn reopens the session. A session can opt out.

// AutoDoneNever is the Session.AutoDone value that keeps a session out of
// automatic filing.
const AutoDoneNever = "never"

// PR states as reported by a PRLookup.
const (
	PROpen   = "open"
	PRMerged = "merged"
	PRClosed = "closed"
)

// DefaultAutoDoneIdle is how long a session must be quiet before it is filed.
const DefaultAutoDoneIdle = 7 * 24 * time.Hour

// PRInfo is the most recent pull request for a branch: its state, and when
// it was merged or closed.
type PRInfo struct {
	State string
	At    time.Time
}

// PRLookup returns the most recent pull request for each branch of the
// repository at repoPath. Branches without a PR are left out.
type PRLookup func(ctx context.Context, repoPath string) (map[string]PRInfo, error)

// AutoDoneOptions controls one run.
type AutoDoneOptions struct {
	// Now is the time the run happens at; zero means time.Now().
	Now time.Time
	// IdleAfter files sessions quiet for this long. Zero turns idle filing off.
	IdleAfter time.Duration
	// LookupPRs finds pull requests. Nil skips PR-based filing.
	LookupPRs PRLookup
	// LastCommit returns the time of the newest commit in a worktree, or zero.
	// Nil asks git.
	LastCommit func(worktree string) time.Time
	// DryRun reports what would be filed and changes nothing.
	DryRun bool
	// Warn is told about problems that do not stop the run, such as a
	// repository whose pull requests could not be checked.
	Warn func(string)
}

// AutoDoneResult is one session the run filed, or would file.
type AutoDoneResult struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
	Filed  bool   `json:"filed"`
	// DoneAt is the filing's time, for RunDoneCommandIfStillDone.
	DoneAt time.Time `json:"-"`
}

// autoDoneInputs is what one run knows besides the session records.
type autoDoneInputs struct {
	now       time.Time
	idleAfter time.Duration
	prs       map[string]map[string]PRInfo
	// unchecked repositories had a PR lookup fail: an open PR there would
	// go unseen, so their sessions are left alone.
	unchecked map[string]bool
	commits   map[string]time.Time
}

// RunAutoDone files every session that qualifies and reports them, sorted by
// name. If the PR lookup fails for a repository, its sessions are left alone
// this run, since an open PR there would go unseen.
func RunAutoDone(ctx context.Context, opts AutoDoneOptions) ([]AutoDoneResult, error) {
	in := autoDoneInputs{now: opts.Now, idleAfter: opts.IdleAfter, prs: map[string]map[string]PRInfo{}, unchecked: map[string]bool{}, commits: map[string]time.Time{}}
	if in.now.IsZero() {
		in.now = time.Now()
	}
	lastCommit := opts.LastCommit
	if lastCommit == nil {
		lastCommit = func(path string) time.Time { return gitLastCommit(ctx, path) }
	}
	store, err := LoadSessions()
	if err != nil {
		return nil, fmt.Errorf("failed to load sessions: %w", err)
	}
	if opts.LookupPRs != nil {
		for _, repo := range autoDoneRepos(store) {
			states, err := opts.LookupPRs(ctx, repo)
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if err != nil {
				in.unchecked[repo] = true
				if opts.Warn != nil {
					opts.Warn(fmt.Sprintf("could not check pull requests in %s, so its sessions are left alone: %v", repo, err))
				}
				continue
			}
			in.prs[repo] = states
		}
	}
	names := make([]string, 0, len(store.Sessions))
	for name := range store.Sessions {
		names = append(names, name)
	}
	sort.Strings(names)

	var results []AutoDoneResult
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return results, err
		}
		s := store.Sessions[name]
		// The commit time is only worth asking git for when the session
		// could be filed at all.
		if autoDoneReason(s, in) == "" {
			continue
		}
		if s.Path != "" && !s.IsNoWorktree() {
			in.commits[s.Path] = lastCommit(s.Path)
		}
		reason := autoDoneReason(s, in)
		if reason == "" {
			continue
		}
		if opts.DryRun {
			results = append(results, AutoDoneResult{Name: name, Reason: reason})
			continue
		}
		// Decided again under the lock, on the record as it is now: the agent
		// may have started a turn, or the owner flagged or pinned it, since
		// the list was read.
		filed := false
		err := updateSessionQuietlyIf(name, func(s *Session) bool {
			if autoDoneReason(s, in) != reason {
				return false
			}
			s.markDone(in.now)
			s.DoneReason = reason
			filed = true
			return true
		})
		if err != nil {
			return results, err
		}
		if filed {
			results = append(results, AutoDoneResult{Name: name, Reason: reason, Filed: true, DoneAt: in.now})
		}
	}
	return results, nil
}

// autoDoneReason says why a session should be filed now, or "" if it should
// not. The owner's own choices win: a session they pinned, snoozed or marked
// "never" is left alone, and so is one still waiting on them or still working.
// A merged or closed PR files a session only if it ended after the last sign
// of life, so an old PR on a reused branch, or work after the merge, keeps it.
func autoDoneReason(s *Session, in autoDoneInputs) string {
	if s == nil || s.AutoDone == AutoDoneNever || s.Pinned || s.IsLocalOnly() || (in.unchecked[s.ProjectPath] && !s.IsNoWorktree()) {
		return ""
	}
	if !s.EffectiveDoneAt().IsZero() || s.SnoozedAt(in.now) || !s.EffectiveWorkingSince().IsZero() {
		return ""
	}
	if s.AttentionFlag {
		switch s.EffectiveAttentionKind() {
		case AttentionKindQuestion, AttentionKindPermission, AttentionKindReview, AttentionKindError:
			return ""
		}
	}
	last := autoDoneLastActivity(s, in)
	pr := in.prs[s.ProjectPath][autoDoneBranch(s)]
	switch pr.State {
	case PROpen:
		// Somebody may still review or merge it.
		return ""
	case PRMerged, PRClosed:
		if pr.At.After(last) {
			if pr.State == PRMerged {
				return "PR merged"
			}
			return "PR closed without merging"
		}
	}
	if in.idleAfter <= 0 {
		return ""
	}
	idle := in.now.Sub(last)
	if idle < in.idleAfter {
		return ""
	}
	return fmt.Sprintf("No activity for %d days", int(idle/(24*time.Hour)))
}

// autoDoneLastActivity is the latest sign of life in a session: work in it,
// opening it, an agent turn, a flag, bringing it back by hand, the end of a
// snooze, or a commit in its worktree.
func autoDoneLastActivity(s *Session, in autoDoneInputs) time.Time {
	last := s.CreatedAt
	candidates := []time.Time{s.UpdatedAt, s.LastAttached, s.LastTurnAt, s.AttentionTime, s.ReturnedAt, in.commits[s.Path]}
	if !s.SnoozedUntil.IsZero() && !s.SnoozedUntil.After(in.now) {
		candidates = append(candidates, s.SnoozedUntil)
	}
	for _, t := range candidates {
		if t.After(last) {
			last = t
		}
	}
	return last
}

// gitLastCommit is the commit time of HEAD in a worktree, or zero.
func gitLastCommit(ctx context.Context, worktree string) time.Time {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "git", "-C", worktree, "log", "-1", "--format=%ct").Output()
	if err != nil {
		return time.Time{}
	}
	secs, err := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
	if err != nil {
		return time.Time{}
	}
	return time.Unix(secs, 0)
}

func autoDoneBranch(s *Session) string {
	if s.Branch != "" {
		return s.Branch
	}
	return s.Name
}

// autoDoneRepos lists the repositories of the sessions that could be filed,
// so PRs are looked up once per repository.
func autoDoneRepos(store *SessionStore) []string {
	seen := map[string]bool{}
	var repos []string
	for _, s := range store.Sessions {
		if s == nil || s.ProjectPath == "" || seen[s.ProjectPath] || s.AutoDone == AutoDoneNever || s.IsLocalOnly() || s.IsNoWorktree() {
			continue
		}
		seen[s.ProjectPath] = true
		repos = append(repos, s.ProjectPath)
	}
	sort.Strings(repos)
	return repos
}

// SetAutoDone turns automatic filing on (the default) or off for a session.
// It is a setting, not activity.
func SetAutoDone(sessionName string, enabled bool) error {
	return updateSessionQuietly(sessionName, func(s *Session) {
		if enabled {
			s.AutoDone = ""
		} else {
			s.AutoDone = AutoDoneNever
		}
	})
}

// KeepSession brings a session DevX filed by itself back out of Done and
// keeps it out of automatic filing from now on, in one write.
func KeepSession(sessionName string) error {
	return updateSessionQuietly(sessionName, func(s *Session) {
		s.AutoDone = AutoDoneNever
		s.DoneAt, s.DoneReason = time.Time{}, ""
		s.ReturnedAt = time.Now()
	})
}

// GitHubPRs looks up pull requests with the GitHub CLI: the most recent of
// every state, plus every open one (so an old open PR is not missed). PRs
// from forks are ignored: their branch names are not this repository's.
func GitHubPRs(ctx context.Context, repoPath string) (map[string]PRInfo, error) {
	recent, err := ghPRList(ctx, repoPath, "all", "200")
	if err != nil {
		return nil, err
	}
	open, err := ghPRList(ctx, repoPath, "open", "1000")
	if err != nil {
		return nil, err
	}
	return parseGitHubPRs(recent, open)
}

func ghPRList(ctx context.Context, repoPath, state, limit string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "gh", "pr", "list", "--state", state, "--limit", limit, "--json", "headRefName,state,updatedAt,mergedAt,closedAt,isCrossRepository")
	cmd.Dir = repoPath
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if msg := strings.TrimSpace(strings.SplitN(stderr.String(), "\n", 2)[0]); msg != "" {
			return nil, fmt.Errorf("gh pr list: %s", msg)
		}
		return nil, fmt.Errorf("gh pr list: %w", err)
	}
	return out, nil
}

type ghPR struct {
	HeadRefName       string    `json:"headRefName"`
	State             string    `json:"state"`
	UpdatedAt         time.Time `json:"updatedAt"`
	MergedAt          time.Time `json:"mergedAt"`
	ClosedAt          time.Time `json:"closedAt"`
	IsCrossRepository bool      `json:"isCrossRepository"`
}

// parseGitHubPRs keeps the newest PR per branch from recent; an open PR,
// from either list, wins over a closed or merged one.
func parseGitHubPRs(recent, open []byte) (map[string]PRInfo, error) {
	var list, openList []ghPR
	if err := json.Unmarshal(recent, &list); err != nil {
		return nil, fmt.Errorf("reading gh output: %w", err)
	}
	if len(open) > 0 {
		if err := json.Unmarshal(open, &openList); err != nil {
			return nil, fmt.Errorf("reading gh output: %w", err)
		}
	}
	newest := map[string]time.Time{}
	states := map[string]PRInfo{}
	for _, pr := range append(list, openList...) {
		if pr.HeadRefName == "" || pr.IsCrossRepository {
			continue
		}
		var info PRInfo
		switch strings.ToUpper(pr.State) {
		case "OPEN":
			info = PRInfo{State: PROpen}
		case "MERGED":
			info = PRInfo{State: PRMerged, At: pr.MergedAt}
		case "CLOSED":
			info = PRInfo{State: PRClosed, At: pr.ClosedAt}
		default:
			continue
		}
		if info.At.IsZero() && info.State != PROpen {
			info.At = pr.UpdatedAt
		}
		existing, seen := states[pr.HeadRefName]
		switch {
		case !seen:
		case existing.State == PROpen:
			continue
		case info.State != PROpen && !pr.UpdatedAt.After(newest[pr.HeadRefName]):
			continue
		}
		newest[pr.HeadRefName] = pr.UpdatedAt
		states[pr.HeadRefName] = info
	}
	return states, nil
}
