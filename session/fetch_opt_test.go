package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCreateNewWorktreeWithOptionsSkipsDuplicateFetchAndLsRemoteOnFullRefspec(t *testing.T) {
	_, cloneDir, _ := initGitRepoWithRemote(t)

	// PrepareSessionBaseWithFreshness fetches origin once with --prune.
	res := PrepareSessionBaseWithFreshness(cloneDir, "main", 0)
	if !res.FetchAttempted || !res.FetchSucceeded {
		t.Fatalf("expected fetch attempted and succeeded, got %+v", res)
	}

	origFetch := runFetchOrigin
	origLsRemote := runBranchOnOrigin
	t.Cleanup(func() {
		runFetchOrigin = origFetch
		runBranchOnOrigin = origLsRemote
	})

	fetchCalls := 0
	lsRemoteCalls := 0
	runFetchOrigin = func(repoPath string) error {
		fetchCalls++
		return origFetch(repoPath)
	}
	runBranchOnOrigin = func(repoPath, name string) bool {
		lsRemoteCalls++
		return origLsRemote(repoPath, name)
	}

	wt, err := CreateNewWorktreeWithOptions(cloneDir, "fast-branch", res.Base, WorktreeOptions{
		SkipFetch:      res.FetchAttempted,
		FetchSucceeded: res.FetchSucceeded,
	})
	if err != nil {
		t.Fatalf("CreateNewWorktreeWithOptions failed: %v", err)
	}
	if fetchCalls != 0 {
		t.Errorf("expected 0 duplicate FetchOrigin calls, got %d", fetchCalls)
	}
	if lsRemoteCalls != 0 {
		t.Errorf("expected 0 ls-remote calls on standard full refspec after successful fetch, got %d", lsRemoteCalls)
	}
	if _, err := os.Stat(wt); err != nil {
		t.Errorf("worktree missing at %s: %v", wt, err)
	}
}

func TestCreateNewWorktreeWithOptionsStillRunsLsRemoteOnNarrowRefspecOrFailedFetch(t *testing.T) {
	bareDir, cloneDir, runGit := initGitRepoWithRemote(t)
	out := mustGit(t, cloneDir, "branch", "--show-current")
	mainBranch := strings.TrimSpace(out)

	other := t.TempDir()
	runGit(other, "clone", bareDir, ".")
	runGit(other, "config", "user.email", "test@test.com")
	runGit(other, "config", "user.name", "Test")
	runGit(other, "checkout", "-b", "narrow-remote")
	runGit(other, "commit", "--allow-empty", "-m", "remote")
	runGit(other, "push", "origin", "narrow-remote")

	// Restrict fetch refspec to main only.
	runGit(cloneDir, "config", "remote.origin.fetch", "+refs/heads/"+mainBranch+":refs/remotes/origin/"+mainBranch)

	origLsRemote := runBranchOnOrigin
	t.Cleanup(func() { runBranchOnOrigin = origLsRemote })
	lsRemoteCalls := 0
	runBranchOnOrigin = func(repoPath, name string) bool {
		lsRemoteCalls++
		return origLsRemote(repoPath, name)
	}

	_, err := CreateNewWorktreeWithOptions(cloneDir, "narrow-remote", "", WorktreeOptions{
		SkipFetch:      true,
		FetchSucceeded: true,
	})
	if err == nil || !strings.Contains(err.Error(), NameInUseMessage) {
		t.Fatalf("expected NameInUse error for narrow refspec, got %v", err)
	}
	if lsRemoteCalls != 1 {
		t.Errorf("expected 1 ls-remote call for narrow refspec, got %d", lsRemoteCalls)
	}

	// Restore full refspec, but mark prior fetch as failed -> must still call ls-remote.
	runGit(cloneDir, "config", "remote.origin.fetch", "+refs/heads/*:refs/remotes/origin/*")
	lsRemoteCalls = 0
	_, err = CreateNewWorktreeWithOptions(cloneDir, "brand-new-after-fail", "", WorktreeOptions{
		SkipFetch:      true,
		FetchSucceeded: false,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if lsRemoteCalls != 1 {
		t.Errorf("expected 1 ls-remote call when prior fetch failed, got %d", lsRemoteCalls)
	}
}

func TestPrepareSessionBaseWithFreshnessSkipsRecentPrefetch(t *testing.T) {
	cloneDir, git := repoBehindOrigin(t)

	// Prefetch populates the freshness marker.
	if err := PrefetchOrigin(cloneDir, "main", 30*time.Second); err != nil {
		t.Fatalf("PrefetchOrigin failed: %v", err)
	}
	if !IsOriginFetchFresh(cloneDir, time.Minute) {
		t.Fatal("expected origin fetch to be fresh immediately after PrefetchOrigin")
	}

	// Point origin to a broken URL; a fresh PrepareSessionBaseWithFreshness
	// should skip hitting the network and still succeed with refs/remotes/origin/main.
	git(cloneDir, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "broken-origin"))

	res := PrepareSessionBaseWithFreshness(cloneDir, "main", time.Minute)
	if res.Base != "refs/remotes/origin/main" {
		t.Errorf("base = %q, want refs/remotes/origin/main", res.Base)
	}
	if !res.FetchAttempted || !res.FetchSucceeded {
		t.Errorf("expected cached fresh fetch to report attempted+succeeded, got %+v", res)
	}
	if len(res.Warnings) != 0 {
		t.Errorf("expected no warnings on fresh cached fetch, got %v", res.Warnings)
	}

	// With freshness=0 (stale/disabled), it must try the network and warn.
	staleRes := PrepareSessionBaseWithFreshness(cloneDir, "main", 0)
	if staleRes.FetchSucceeded {
		t.Errorf("expected stale fetch against broken origin to fail")
	}
	if len(staleRes.Warnings) == 0 {
		t.Errorf("expected fetch warning when freshness=0 against broken origin")
	}
}
