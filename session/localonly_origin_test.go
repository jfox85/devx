package session

import (
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLocalOnlySessionStartsFromOrigin(t *testing.T) {
	setupTempHome(t)
	clone, git := repoBehindOrigin(t)
	git(clone, "commit", "--allow-empty", "-m", "unpushed")
	git(clone, "checkout", "-b", "feature")
	writeFile(t, clone, "README.md", "edited")
	head := mustGit(t, clone, "rev-parse", "HEAD")

	var warnings []string
	create := func(name string, fromOrigin bool) *Session {
		t.Helper()
		warnings = nil
		sess, err := CreateLocalOnlySession(LocalOnlyRequest{Name: name, ProjectAlias: "p", ProjectPath: clone, AgentID: "pa_1",
			FromOrigin: fromOrigin, DefaultBranch: "main", Warn: func(w string) { warnings = append(warnings, w) }})
		if err != nil {
			t.Fatal(err)
		}
		return sess
	}

	fresh := create("lo-fresh", true)
	wantFile(t, fresh.Path, "README.md", "newer")
	if len(warnings) != 1 || !strings.Contains(warnings[0], "not on origin/main") {
		t.Errorf("warnings = %q", warnings)
	}
	// The project folder is left exactly as it was.
	wantFile(t, clone, "README.md", "edited")
	if got := mustGit(t, clone, "rev-parse", "HEAD"); got != head {
		t.Errorf("project folder moved to %s", got)
	}

	// A resumed start keeps the agent's branch, with or without its checkout.
	git(fresh.Path, "commit", "--allow-empty", "-m", "agent work")
	work := mustGit(t, fresh.Path, "rev-parse", "HEAD")
	create("lo-fresh", true)
	git(clone, "worktree", "remove", "--force", fresh.Path)
	create("lo-fresh", true)
	if got := mustGit(t, fresh.Path, "rev-parse", "HEAD"); got != work || len(warnings) != 0 {
		t.Errorf("resume moved the branch to %s, warnings %q", got, warnings)
	}

	// Turned off: the folder's current commit.
	if off := create("lo-off", false); mustGit(t, off.Path, "rev-parse", "HEAD") != head {
		t.Error("auto-pull false must start from the folder")
	}
}

func TestLocalOnlySessionDoesNotWaitForAHangingRemote(t *testing.T) {
	setupTempHome(t)
	clone, git := repoBehindOrigin(t)
	old := localOnlyFetchTimeout
	localOnlyFetchTimeout = 300 * time.Millisecond
	t.Cleanup(func() { localOnlyFetchTimeout = old })
	// Connections are accepted by the system but never answered.
	silent, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = silent.Close() })
	git(clone, "remote", "set-url", "origin", "git://"+silent.Addr().String()+"/repo")

	var warnings []string
	start := time.Now()
	sess, err := CreateLocalOnlySession(LocalOnlyRequest{Name: "lo-hang", ProjectAlias: "p", ProjectPath: clone, AgentID: "pa_1",
		FromOrigin: true, DefaultBranch: "main", Warn: func(w string) { warnings = append(warnings, w) }})
	if err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("took %v", took)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "could not fetch") || strings.Contains(warnings[0], "127.0.0.1") {
		t.Errorf("warnings = %q", warnings)
	}
	if sess.Path != filepath.Join(clone, ".worktrees", "lo-hang") {
		t.Errorf("path = %s", sess.Path)
	}
	wantFile(t, sess.Path, "README.md", "init")
}
