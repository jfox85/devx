package session

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// missingFixture makes a repo with origin, and sessions whose worktrees are
// gone in each of the ways that matter.
func missingFixture(t *testing.T) (repo string, sessions map[string]*Session) {
	t.Helper()
	_, repo, git := initGitRepoWithRemote(t)
	commit := func(file string) {
		if err := os.WriteFile(filepath.Join(repo, file), []byte(file), 0o644); err != nil {
			t.Fatal(err)
		}
		git(repo, "add", ".")
		git(repo, "commit", "-m", file)
	}
	main := func() string {
		out, err := missingGit(repo, "rev-parse", "--abbrev-ref", "HEAD")
		if err != nil {
			t.Fatal(err)
		}
		return out
	}()
	// merged: its commit is on main.
	git(repo, "checkout", "-b", "merged")
	commit("merged.txt")
	git(repo, "checkout", main)
	git(repo, "merge", "--ff-only", "merged")
	git(repo, "push", "origin", main)
	// unmerged: a commit only on this branch.
	git(repo, "checkout", "-b", "unmerged")
	commit("unmerged.txt")
	git(repo, "checkout", main)
	// remote-only: pushed, then the local branch deleted.
	git(repo, "checkout", "-b", "remote-only")
	commit("remote.txt")
	git(repo, "push", "origin", "remote-only")
	git(repo, "checkout", main)
	git(repo, "branch", "-D", "remote-only")

	gone := filepath.Join(t.TempDir(), "gone")
	mk := func(name string) *Session {
		return &Session{Name: name, Branch: name, Path: filepath.Join(gone, name), ProjectPath: repo}
	}
	alive := mk("alive")
	alive.Path = t.TempDir()
	noProject := mk("no-project")
	noProject.ProjectPath = filepath.Join(gone, "repo")
	return repo, map[string]*Session{
		"merged": mk("merged"), "unmerged": mk("unmerged"), "remote-only": mk("remote-only"),
		"vanished": mk("vanished"), "alive": alive, "no-project": noProject,
	}
}

func TestMissingWorktreesAreSortedByWhatIsLeftToLose(t *testing.T) {
	_, sessions := missingFixture(t)
	want := map[string]MissingKind{
		"merged":      MissingNothingLeft,
		"vanished":    MissingNothingLeft,
		"unmerged":    MissingUnmergedBranch,
		"remote-only": MissingRemoteBranch,
		// The repository is not there (an unmounted drive, a moved repo):
		// nobody can say what is left, so it is not "nothing".
		"no-project": MissingUnknown,
	}
	for name, kind := range want {
		got, ok := DiagnoseMissingWorktree(sessions[name])
		if !ok || got.Kind != kind {
			t.Errorf("%s: got %+v ok=%v, want %s", name, got, ok, kind)
		}
	}
	if _, ok := DiagnoseMissingWorktree(sessions["alive"]); ok {
		t.Error("a session with its worktree is not missing")
	}
	// The unmerged branch reports how many commits are not on the main branch.
	if got, _ := DiagnoseMissingWorktree(sessions["unmerged"]); got.Ahead != 1 || got.LocalBranch != true {
		t.Errorf("unmerged: %+v", got)
	}
	if got, _ := DiagnoseMissingWorktree(sessions["merged"]); !got.LocalBranch {
		t.Errorf("merged keeps its local branch: %+v", got)
	}
	// Not a git repository, or git failing: unknown, never nothing left.
	notRepo := *sessions["vanished"]
	notRepo.ProjectPath = t.TempDir()
	if got, _ := DiagnoseMissingWorktree(&notRepo); got.Kind != MissingUnknown {
		t.Errorf("not a repo: %+v", got)
	}
	// A live tmux session (or its web group) means something still runs
	// there; not being able to ask tmux is not "no".
	oldTmux := tmuxSessionState
	t.Cleanup(func() { tmuxSessionState = oldTmux })
	for _, c := range []struct {
		alive map[string]bool
		err   bool
	}{{alive: map[string]bool{"merged": true}}, {alive: map[string]bool{"merged-web": true}}, {err: true}} {
		c := c
		tmuxSessionState = func(name string) (bool, error) {
			if c.err {
				return false, errors.New("tmux: command not found")
			}
			return c.alive[name], nil
		}
		if _, ok := DiagnoseMissingWorktree(sessions["merged"]); ok {
			t.Errorf("tmux %+v: not treated as missing", c)
		}
	}
	tmuxSessionState = oldTmux
	// Local-only and container sessions have no worktree of their own here.
	// Local-only (agent-made) sessions are diagnosed the same way, and say so.
	lo := *sessions["vanished"]
	lo.LocalOnly = &LocalOnlyMeta{AgentID: "pa_1"}
	if got, ok := DiagnoseMissingWorktree(&lo); !ok || got.Kind != MissingNothingLeft || got.LocalOnlyAgent != "pa_1" {
		t.Errorf("local-only: %+v ok=%v", got, ok)
	}
	docker := *sessions["vanished"]
	docker.Target.Type = "docker"
	if _, ok := DiagnoseMissingWorktree(&docker); ok {
		t.Error("container sessions are not diagnosed")
	}
}

func TestRestoringAMissingWorktreeBringsBackTheBranch(t *testing.T) {
	repo, sessions := missingFixture(t)
	for _, name := range []string{"unmerged", "remote-only"} {
		sess := sessions[name]
		path, err := RestoreMissingWorktree(sess)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if want := filepath.Join(repo, ".worktrees", name); path != want {
			t.Errorf("%s: restored at %s, want %s", name, path, want)
		}
		out, err := missingGit(path, "rev-parse", "--abbrev-ref", "HEAD")
		if err != nil || out != name {
			t.Errorf("%s: on branch %q (%v)", name, out, err)
		}
	}
	if _, err := os.Stat(filepath.Join(repo, ".worktrees", "unmerged", "unmerged.txt")); err != nil {
		t.Errorf("the unmerged commit is not in the restored worktree: %v", err)
	}
	// Nothing to restore from: refused.
	if _, err := RestoreMissingWorktree(sessions["vanished"]); err == nil {
		t.Error("a branch that is gone everywhere cannot be restored")
	}
}

func TestAMissingMainBranchMeansUnknownNotMerged(t *testing.T) {
	setupTempHome(t)
	repo := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		if _, err := gitOutput(repo, args...); err != nil {
			t.Fatal(err)
		}
	}
	run("init", "-q", "-b", "develop")
	run("config", "user.email", "t@t")
	run("config", "user.name", "t")
	if err := os.WriteFile(filepath.Join(repo, "a"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", ".")
	run("commit", "-qm", "a")
	run("checkout", "-qb", "feature")
	if err := os.WriteFile(filepath.Join(repo, "b"), []byte("b"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", ".")
	run("commit", "-qm", "b")
	run("checkout", "-q", "develop")
	sess := &Session{Name: "feature", Branch: "feature", Path: filepath.Join(t.TempDir(), "gone"), ProjectPath: repo}
	if got, _ := DiagnoseMissingWorktree(sess); got.Kind != MissingUnknown {
		t.Fatalf("no main or master to compare with: %+v", got)
	} else if !got.LocalBranch {
		t.Fatalf("the branch is there, whatever its merge status: %+v", got)
	}
	// Not knowing whether it is merged is no reason not to bring it back.
	path, err := RestoreMissingWorktree(sess)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(path, "b")); err != nil {
		t.Fatalf("the branch's work is not in the restored worktree: %v", err)
	}
	// The session's branch being the main branch itself: never "nothing left".
	sess.Branch = "develop"
	run("remote", "add", "origin", repo)
	run("fetch", "-q", "origin")
	run("remote", "set-head", "origin", "develop")
	if got, _ := DiagnoseMissingWorktree(sess); got.Kind == MissingNothingLeft {
		t.Fatalf("the main branch itself: %+v", got)
	}
}

func TestADetachedWorktreeIsUnknown(t *testing.T) {
	_, repo, git := initGitRepoWithRemote(t)
	wt := filepath.Join(repo, ".worktrees", "detached")
	git(repo, "worktree", "add", "--detach", wt)
	if err := os.WriteFile(filepath.Join(wt, "c"), []byte("c"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(wt, "add", ".")
	git(wt, "commit", "-qm", "on a detached head")
	if err := os.RemoveAll(wt); err != nil {
		t.Fatal(err)
	}
	sess := &Session{Name: "detached", Branch: "", Path: wt, ProjectPath: repo}
	got, ok := DiagnoseMissingWorktree(sess)
	if !ok || got.Kind != MissingUnknown || !strings.Contains(got.Reason, "branch 'rescue/detached' ") {
		t.Fatalf("detached worktree with its own commit: %+v ok=%v", got, ok)
	}
}
