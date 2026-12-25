package session

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// seedAutoDone makes a session in project /repo on branch name, last active
// at `active`.
func seedAutoDone(t *testing.T, name string, active time.Time, mutate func(*Session)) {
	t.Helper()
	store, err := LoadSessions()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AddSession(name, name, "/repo/.worktrees/"+name, nil); err != nil {
		t.Fatal(err)
	}
	if err := store.Mutate(func(fresh *SessionStore) error {
		s := fresh.Sessions[name]
		s.ProjectPath = "/repo"
		s.CreatedAt, s.UpdatedAt = active, active
		if mutate != nil {
			mutate(s)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// prs is a fake PR lookup for /repo: branch -> PR.
func prs(states map[string]PRInfo) PRLookup {
	return func(_ context.Context, repo string) (map[string]PRInfo, error) {
		if repo != "/repo" {
			return nil, errors.New("unknown repo")
		}
		return states, nil
	}
}

func pr(state string, at time.Time) PRInfo { return PRInfo{State: state, At: at} }

// noCommits is a commit lookup that finds none.
func noCommits(string) time.Time { return time.Time{} }

func runAutoDone(t *testing.T, opts AutoDoneOptions) []AutoDoneResult {
	t.Helper()
	if opts.LastCommit == nil {
		opts.LastCommit = noCommits
	}
	results, err := RunAutoDone(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	return results
}

func TestAutoDoneFilesMergedClosedAndIdleSessions(t *testing.T) {
	setupTempHome(t)
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	recent := now.Add(-time.Hour)
	old := now.Add(-8 * 24 * time.Hour)
	seedAutoDone(t, "merged", recent, nil)
	seedAutoDone(t, "closed", recent, nil)
	seedAutoDone(t, "open-pr", old, nil) // an open PR keeps an idle session
	seedAutoDone(t, "idle", old, nil)
	seedAutoDone(t, "busy", recent, nil)

	justNow := now.Add(-30 * time.Minute)
	results := runAutoDone(t, AutoDoneOptions{Now: now, IdleAfter: 7 * 24 * time.Hour, LookupPRs: prs(map[string]PRInfo{
		"merged": pr(PRMerged, justNow), "closed": pr(PRClosed, justNow), "open-pr": pr(PROpen, time.Time{}),
	})})
	got := map[string]string{}
	for _, r := range results {
		if !r.Filed {
			t.Errorf("%s was not filed", r.Name)
		}
		got[r.Name] = r.Reason
	}
	want := map[string]string{"merged": "PR merged", "closed": "PR closed without merging", "idle": "No activity for 8 days"}
	if len(got) != len(want) {
		t.Fatalf("filed %v, want %v", got, want)
	}
	for name, reason := range want {
		if got[name] != reason {
			t.Errorf("%s: reason %q, want %q", name, got[name], reason)
		}
		s := reload(t, name)
		if s.EffectiveDoneAt().IsZero() || s.DoneReason != reason {
			t.Errorf("%s: done=%v reason=%q", name, s.DoneAt, s.DoneReason)
		}
		// Filing is not activity.
		if !s.UpdatedAt.Equal(map[bool]time.Time{true: old, false: recent}[name == "idle"]) {
			t.Errorf("%s: UpdatedAt moved to %v", name, s.UpdatedAt)
		}
	}
	for _, name := range []string{"open-pr", "busy"} {
		if !reload(t, name).DoneAt.IsZero() {
			t.Errorf("%s should not be filed", name)
		}
	}
}

func TestAutoDoneLeavesAloneWhatStillNeedsYouOrWasKeptOnPurpose(t *testing.T) {
	setupTempHome(t)
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	old := now.Add(-30 * 24 * time.Hour)
	cases := map[string]func(*Session){
		"never":    func(s *Session) { s.AutoDone = AutoDoneNever },
		"pinned":   func(s *Session) { s.Pinned = true },
		"snoozed":  func(s *Session) { s.SnoozedUntil, s.SnoozedSince = now.Add(time.Hour), old },
		"working":  func(s *Session) { s.WorkingSince = now.Add(-time.Minute) },
		"question": func(s *Session) { flagAt(s, AttentionKindQuestion, old) },
		"perm":     func(s *Session) { flagAt(s, AttentionKindPermission, old) },
		"review":   func(s *Session) { flagAt(s, AttentionKindReview, old) },
		"error":    func(s *Session) { flagAt(s, AttentionKindError, old) },
		// Recent activity of any kind counts, not only UpdatedAt.
		"attached": func(s *Session) { s.LastAttached = now.Add(-time.Hour) },
		"turn":     func(s *Session) { s.LastTurnAt = now.Add(-time.Hour) },
		"flagged":  func(s *Session) { flagAt(s, AttentionKindTurnFinished, now.Add(-time.Hour)) },
	}
	merged := map[string]PRInfo{}
	for name, mutate := range cases {
		seedAutoDone(t, name, old, mutate)
		merged[name] = pr(PRMerged, now.Add(-time.Minute))
	}
	// A filing already in place is not filed again (its time and reason stay).
	seedAutoDone(t, "done", old, func(s *Session) { s.DoneAt, s.DoneReason = old, "" })

	results := runAutoDone(t, AutoDoneOptions{Now: now, IdleAfter: 7 * 24 * time.Hour, LookupPRs: prs(merged)})
	for _, r := range results {
		// A merged PR files even a recently active session; the rest must stay.
		if r.Name != "attached" && r.Name != "turn" && r.Name != "flagged" {
			t.Errorf("%s was filed (%s)", r.Name, r.Reason)
		}
	}
	for name := range cases {
		s := reload(t, name)
		filed := !s.EffectiveDoneAt().IsZero()
		if want := name == "attached" || name == "turn" || name == "flagged"; filed != want {
			t.Errorf("%s: filed=%v want %v", name, filed, want)
		}
	}
	if s := reload(t, "done"); !s.DoneAt.Equal(old) || s.DoneReason != "" {
		t.Errorf("an existing filing was changed: %v %q", s.DoneAt, s.DoneReason)
	}
}

func TestAutoDoneDryRunChangesNothing(t *testing.T) {
	setupTempHome(t)
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	seedAutoDone(t, "idle", now.Add(-10*24*time.Hour), nil)
	results := runAutoDone(t, AutoDoneOptions{Now: now, IdleAfter: 7 * 24 * time.Hour, DryRun: true})
	if len(results) != 1 || results[0].Filed || results[0].Reason != "No activity for 10 days" {
		t.Fatalf("results = %+v", results)
	}
	if !reload(t, "idle").DoneAt.IsZero() {
		t.Fatal("a dry run filed the session")
	}
}

func TestAFailedPRLookupLeavesThatRepositorysQuietSessionsAlone(t *testing.T) {
	setupTempHome(t)
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	// It may have an open PR that nobody could see.
	seedAutoDone(t, "idle", now.Add(-8*24*time.Hour), nil)
	// No repository to ask about: idle filing goes ahead.
	seedAutoDone(t, "loose", now.Add(-8*24*time.Hour), func(s *Session) { s.ProjectPath = "" })
	failing := func(context.Context, string) (map[string]PRInfo, error) { return nil, errors.New("gh: not logged in") }
	var warnings []string
	results := runAutoDone(t, AutoDoneOptions{Now: now, IdleAfter: 7 * 24 * time.Hour, LookupPRs: failing, Warn: func(msg string) { warnings = append(warnings, msg) }})
	if len(results) != 1 || results[0].Name != "loose" {
		t.Fatalf("results = %+v", results)
	}
	// The failure is said once per repository, not hidden.
	if len(warnings) != 1 || !strings.Contains(warnings[0], "/repo") || !strings.Contains(warnings[0], "gh: not logged in") || !strings.Contains(warnings[0], "left alone") {
		t.Fatalf("warnings = %q", warnings)
	}
	// Without PR lookups at all (--no-prs) quiet sessions are filed.
	if results := runAutoDone(t, AutoDoneOptions{Now: now, IdleAfter: 7 * 24 * time.Hour, DryRun: true}); len(results) != 1 || results[0].Name != "idle" {
		t.Fatalf("no lookups: %+v", results)
	}
}

func TestAPRFilesASessionOnlyIfItEndedAfterTheSessionsLastActivity(t *testing.T) {
	setupTempHome(t)
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	created := now.Add(-2 * time.Hour)
	// A new session reusing a branch whose old PR merged months ago.
	seedAutoDone(t, "reused", created, nil)
	// The owner kept working after the PR merged.
	seedAutoDone(t, "after", now.Add(-5*24*time.Hour), func(s *Session) { s.LastTurnAt = now.Add(-time.Hour) })
	// The PR merged after the last work: filed.
	seedAutoDone(t, "shipped", now.Add(-5*24*time.Hour), nil)
	results := runAutoDone(t, AutoDoneOptions{Now: now, IdleAfter: 7 * 24 * time.Hour, LookupPRs: prs(map[string]PRInfo{
		"reused":  pr(PRMerged, now.Add(-90*24*time.Hour)),
		"after":   pr(PRMerged, now.Add(-2*24*time.Hour)),
		"shipped": pr(PRClosed, now.Add(-2*24*time.Hour)),
	})})
	if len(results) != 1 || results[0].Name != "shipped" || results[0].Reason != "PR closed without merging" {
		t.Fatalf("results = %+v", results)
	}
}

func TestReopeningWakingAndCommittingCountAsActivity(t *testing.T) {
	setupTempHome(t)
	now := time.Now()
	old := now.Add(-30 * 24 * time.Hour)
	seedAutoDone(t, "reopened", old, func(s *Session) { s.DoneAt, s.DoneReason = old, "No activity for 9 days" })
	seedAutoDone(t, "woken", old, func(s *Session) { s.SnoozedUntil, s.SnoozedSince = now.Add(time.Hour), old })
	seedAutoDone(t, "snooze-ended", old, func(s *Session) { s.SnoozedUntil, s.SnoozedSince = now.Add(-time.Hour), old })
	seedAutoDone(t, "committed", old, nil)
	seedAutoDone(t, "kept", old, func(s *Session) { s.DoneAt, s.DoneReason = old, "PR merged" })
	if err := SetDone("reopened", false); err != nil {
		t.Fatal(err)
	}
	if err := Wake("woken"); err != nil {
		t.Fatal(err)
	}
	if err := KeepSession("kept"); err != nil {
		t.Fatal(err)
	}
	commits := func(path string) time.Time {
		if strings.HasSuffix(path, "/committed") {
			return now.Add(-time.Hour)
		}
		return time.Time{}
	}
	results := runAutoDone(t, AutoDoneOptions{Now: now, IdleAfter: 7 * 24 * time.Hour, LastCommit: commits, LookupPRs: prs(map[string]PRInfo{
		"reopened": pr(PRMerged, old.Add(time.Hour)),
	})})
	if len(results) != 0 {
		t.Fatalf("filed %+v", results)
	}
	if k := reload(t, "kept"); k.AutoDone != AutoDoneNever || !k.DoneAt.IsZero() || k.DoneReason != "" || !k.UpdatedAt.Equal(old) {
		t.Fatalf("kept: %+v", k)
	}
}

func TestACancelledRunStopsWithoutFiling(t *testing.T) {
	setupTempHome(t)
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	seedAutoDone(t, "idle", now.Add(-8*24*time.Hour), nil)
	ctx, cancel := context.WithCancel(context.Background())
	lookup := func(ctx context.Context, _ string) (map[string]PRInfo, error) {
		cancel()
		return nil, ctx.Err()
	}
	if _, err := RunAutoDone(ctx, AutoDoneOptions{Now: now, IdleAfter: 7 * 24 * time.Hour, LookupPRs: lookup, LastCommit: noCommits}); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if !reload(t, "idle").DoneAt.IsZero() {
		t.Fatal("a cancelled run filed a session")
	}
}

func TestAutoDoneDoesNotFileASessionThatChangedSinceItLooked(t *testing.T) {
	setupTempHome(t)
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	seedAutoDone(t, "idle", now.Add(-8*24*time.Hour), nil)
	// The agent starts a turn between the look and the write.
	lookup := func(context.Context, string) (map[string]PRInfo, error) {
		if err := SetAgentWorking("idle", true); err != nil {
			t.Fatal(err)
		}
		return map[string]PRInfo{}, nil
	}
	results := runAutoDone(t, AutoDoneOptions{Now: now, IdleAfter: 7 * 24 * time.Hour, LookupPRs: lookup})
	if len(results) != 0 || !reload(t, "idle").DoneAt.IsZero() {
		t.Fatalf("filed a session whose agent just started: %+v", results)
	}
}

func TestAutoDoneSwitchAndManualFilingClearTheReason(t *testing.T) {
	seedSession(t, "s1")
	if err := SetAutoDone("s1", false); err != nil {
		t.Fatal(err)
	}
	if reload(t, "s1").AutoDone != AutoDoneNever {
		t.Fatal("the never switch was not stored")
	}
	if err := SetAutoDone("s1", true); err != nil {
		t.Fatal(err)
	}
	if reload(t, "s1").AutoDone != "" {
		t.Fatal("the switch did not go back to the default")
	}
	// A reason belongs to an automatic filing; filing by hand has none.
	store, _ := LoadSessions()
	_ = store.UpdateSession("s1", func(s *Session) { s.DoneReason = "PR merged" })
	if err := SetDone("s1", true); err != nil {
		t.Fatal(err)
	}
	if err := SetDone("s1", false); err != nil {
		t.Fatal(err)
	}
	if reload(t, "s1").DoneReason != "" {
		t.Fatal("reopening must clear the automatic reason")
	}
}

func flagAt(s *Session, kind string, at time.Time) {
	s.AttentionFlag, s.AttentionReason, s.AttentionSource = true, "x", "manual"
	s.AttentionKind, s.AttentionTime, s.AttentionKindAt = kind, at, at
}

func TestGitHubPRStatesKeepTheNewestPRPerBranch(t *testing.T) {
	got, err := parseGitHubPRs([]byte(`[
		{"headRefName":"fix","state":"CLOSED","updatedAt":"2026-12-01T00:00:00Z","closedAt":"2026-12-01T00:00:00Z"},
		{"headRefName":"fix","state":"OPEN","updatedAt":"2026-12-10T00:00:00Z"},
		{"headRefName":"done","state":"MERGED","updatedAt":"2026-12-06T00:00:00Z","mergedAt":"2026-12-05T00:00:00Z","closedAt":"2026-12-05T00:00:00Z"},
		{"headRefName":"done","state":"CLOSED","updatedAt":"2026-11-01T00:00:00Z","closedAt":"2026-11-01T00:00:00Z"},
		{"headRefName":"patch-1","state":"CLOSED","updatedAt":"2026-12-05T00:00:00Z","closedAt":"2026-12-05T00:00:00Z","isCrossRepository":true},
		{"headRefName":"","state":"OPEN","updatedAt":"2026-12-05T00:00:00Z"}
	]`), []byte(`[{"headRefName":"old-open","state":"OPEN","updatedAt":"2025-01-01T00:00:00Z"}]`))
	if err != nil {
		t.Fatal(err)
	}
	merged := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	// A fork's branch is not ours; an old open PR listed separately still counts.
	if len(got) != 3 || got["fix"].State != PROpen || got["done"].State != PRMerged || !got["done"].At.Equal(merged) || got["old-open"].State != PROpen {
		t.Fatalf("states = %v", got)
	}
	if _, err := parseGitHubPRs([]byte("not json"), nil); err == nil {
		t.Fatal("expected an error for output it cannot read")
	}
}

func TestFilingByHandAfterAReopenDropsTheOldAutomaticReason(t *testing.T) {
	setupTempHome(t)
	now := time.Now()
	seedAutoDone(t, "s", now.Add(-10*24*time.Hour), nil)
	if results := runAutoDone(t, AutoDoneOptions{Now: now, IdleAfter: 7 * 24 * time.Hour}); len(results) != 1 {
		t.Fatalf("results = %+v", results)
	}
	time.Sleep(2 * time.Millisecond)
	if err := NoteTurnStarted("s", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := SetAgentWorking("s", false); err != nil {
		t.Fatal(err)
	}
	if _, err := FileDone("s"); err != nil {
		t.Fatal(err)
	}
	if s := reload(t, "s"); s.EffectiveDoneAt().IsZero() || s.DoneReason != "" {
		t.Fatalf("done=%v reason=%q", s.EffectiveDoneAt(), s.DoneReason)
	}
}
