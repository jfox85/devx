package cmd

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jfox85/devx/session"
	"github.com/spf13/viper"
)

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// seedMissing makes a repo and three sessions whose worktrees are gone: one
// with nothing left, one whose branch has unmerged work, one pinned with
// nothing left, plus one healthy session.
func seedMissing(t *testing.T) (home, repo string) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	oldToken := viper.GetString("web_secret_token")
	viper.Set("web_secret_token", "")
	viper.Set("disable_caddy", true)
	t.Cleanup(func() { viper.Set("web_secret_token", oldToken); viper.Set("disable_caddy", false) })

	repo = t.TempDir()
	git(t, repo, "init", "-q", "-b", "main")
	git(t, repo, "config", "user.email", "t@t")
	git(t, repo, "config", "user.name", "t")
	if err := os.WriteFile(filepath.Join(repo, "a"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, repo, "add", ".")
	git(t, repo, "commit", "-qm", "a")
	git(t, repo, "checkout", "-qb", "work")
	if err := os.WriteFile(filepath.Join(repo, "b"), []byte("b"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, repo, "add", ".")
	git(t, repo, "commit", "-qm", "b")
	git(t, repo, "checkout", "-q", "main")

	store, err := session.LoadSessions()
	if err != nil {
		t.Fatal(err)
	}
	gone := filepath.Join(t.TempDir(), "gone")
	for _, name := range []string{"empty", "work", "pinned-empty", "healthy"} {
		path := filepath.Join(gone, name)
		if name == "healthy" {
			path = t.TempDir()
		}
		if err := store.AddSessionWithProject(name, name, path, nil, "proj", repo); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.Mutate(func(fresh *session.SessionStore) error {
		fresh.Sessions["pinned-empty"].Pinned = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return home, repo
}

func pruneMissingCLI(t *testing.T, args ...string) string {
	t.Helper()
	pruneDryRun, pruneMissingFlag, forceFlag, pruneOnlyFlag = false, false, false, ""
	t.Cleanup(func() { pruneDryRun, pruneMissingFlag, forceFlag, pruneOnlyFlag = false, false, false, "" })
	if err := sessionPruneCmd.ParseFlags(args); err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	r, w, _ := os.Pipe()
	os.Stdout = w
	var out bytes.Buffer
	sessionPruneCmd.SetOut(&out)
	runErr := sessionPruneCmd.RunE(sessionPruneCmd, nil)
	_ = w.Close()
	os.Stdout = old
	captured, _ := io.ReadAll(r)
	if runErr != nil {
		t.Fatalf("prune: %v\n%s", runErr, captured)
	}
	return out.String() + string(captured)
}

func TestPruneMissingRemovesOnlySessionsWithNothingLeftToLose(t *testing.T) {
	seedMissing(t)
	out := pruneMissingCLI(t, "--missing", "--dry-run")
	for _, want := range []string{"empty", "pinned-empty (pinned; kept)", "Needs a decision", "work (1 commit not on main)"} {
		if !strings.Contains(out, want) {
			t.Errorf("dry run output lacks %q:\n%s", want, out)
		}
	}
	if store, _ := session.LoadSessions(); len(store.Sessions) != 4 {
		t.Fatal("a dry run removed sessions")
	}

	out = pruneMissingCLI(t, "--missing", "--force")
	store, _ := session.LoadSessions()
	if _, ok := store.Sessions["empty"]; ok {
		t.Errorf("empty should be removed:\n%s", out)
	}
	// Removing must not recreate the missing folder (artifact archive,
	// cleanup command and worktree removal all skip it).
	if _, err := os.Stat(filepath.Dir(store.Sessions["work"].Path)); !os.IsNotExist(err) {
		t.Errorf("the gone folder's parent was recreated: %v", err)
	}
	// Pinned sessions are kept for the owner, like auto-done does.
	for _, kept := range []string{"work", "healthy", "pinned-empty"} {
		if _, ok := store.Sessions[kept]; !ok {
			t.Errorf("%s must be kept", kept)
		}
	}
}

func TestPruneMissingOnlyRemovesTheNamedSession(t *testing.T) {
	seedMissing(t)
	pruneMissingCLI(t, "--missing", "--force", "--only", "empty")
	store, _ := session.LoadSessions()
	if _, ok := store.Sessions["empty"]; ok {
		t.Fatal("empty should be removed")
	}
	if _, ok := store.Sessions["pinned-empty"]; !ok {
		t.Fatal("--only must leave other sessions")
	}
	// Naming one with work left removes nothing, and says so as an error.
	pruneOnlyFlag, pruneMissingFlag, forceFlag = "work", true, true
	if err := sessionPruneCmd.RunE(sessionPruneCmd, nil); err == nil {
		t.Fatal("--only must fail when it removed nothing")
	}
	if store, _ := session.LoadSessions(); store.Sessions["work"] == nil {
		t.Fatal("work has unmerged commits and must stay")
	}
}

func TestRemoveIfMissingRefusesASessionWhoseWorktreeCameBack(t *testing.T) {
	seedMissing(t)
	store, _ := session.LoadSessions()
	path := store.Sessions["work"].Path
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "uncommitted.txt"), []byte("keep me"), 0o644); err != nil {
		t.Fatal(err)
	}
	forceFlag, rmIfMissingFlag = true, true
	t.Cleanup(func() { forceFlag, rmIfMissingFlag = false, false })
	if err := sessionRmCmd.RunE(sessionRmCmd, []string{"work"}); err == nil {
		t.Fatal("rm --if-missing must refuse a session whose worktree exists")
	}
	if _, err := os.Stat(filepath.Join(path, "uncommitted.txt")); err != nil {
		t.Fatalf("the restored worktree was touched: %v", err)
	}
	if store, _ := session.LoadSessions(); store.Sessions["work"] == nil {
		t.Fatal("the session was removed")
	}
}

func TestPruneMissingNeverDeletesTheMainBranch(t *testing.T) {
	_, repo := seedMissing(t)
	store, _ := session.LoadSessions()
	if err := store.AddSessionWithProject("on-main", "main", filepath.Join(t.TempDir(), "gone", "on-main"), nil, "proj", repo); err != nil {
		t.Fatal(err)
	}
	pruneMissingCLI(t, "--missing", "--force")
	if out, err := exec.Command("git", "-C", repo, "rev-parse", "--verify", "refs/heads/main").CombinedOutput(); err != nil {
		t.Fatalf("main was deleted: %s", out)
	}
}

func TestRestoreRebuildsTheWorktreeAndItsGeneratedFilesKeepingTheRecord(t *testing.T) {
	seedMissing(t)
	store, _ := session.LoadSessions()
	if err := store.Mutate(func(fresh *session.SessionStore) error {
		s := fresh.Sessions["work"]
		s.Ports = map[string]int{"ui": 4123}
		s.DisplayName = "Kept name"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	sessionRestoreCmd.SetOut(&out)
	if err := sessionRestoreCmd.RunE(sessionRestoreCmd, []string{"work"}); err != nil {
		t.Fatalf("restore: %v\n%s", err, out.String())
	}
	got, _ := session.LoadSessions()
	s := got.Sessions["work"]
	for _, f := range []string{".tmuxp.yaml", ".envrc", "b"} {
		if _, err := os.Stat(filepath.Join(s.Path, f)); err != nil {
			t.Errorf("%s missing after restore: %v", f, err)
		}
	}
	if s.Ports["ui"] != 4123 || s.DisplayName != "Kept name" {
		t.Errorf("the record changed: ports=%v name=%q", s.Ports, s.DisplayName)
	}
	envrc, _ := os.ReadFile(filepath.Join(s.Path, ".envrc"))
	if !strings.Contains(string(envrc), "4123") {
		t.Errorf(".envrc does not carry the session's port:\n%s", envrc)
	}
	// Nothing to restore from: refused.
	if err := sessionRestoreCmd.RunE(sessionRestoreCmd, []string{"empty"}); err == nil {
		t.Error("a session whose branch is gone cannot be restored")
	}
}

func TestBulkPruneLeavesAgentMadeSessionsForTheOwner(t *testing.T) {
	seedMissing(t)
	store, _ := session.LoadSessions()
	if err := store.Mutate(func(fresh *session.SessionStore) error {
		fresh.Sessions["empty"].LocalOnly = &session.LocalOnlyMeta{Owner: session.LocalOnlyOwnerPiMCP, AgentID: "pa_live"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	out := pruneMissingCLI(t, "--missing", "--force")
	if got, _ := session.LoadSessions(); got.Sessions["empty"] == nil {
		t.Fatalf("an agent-made session was removed in bulk (its agent may still be working):\n%s", out)
	}
	if !strings.Contains(out, "made by agent pa_live") {
		t.Errorf("output does not list it:\n%s", out)
	}
}

func TestARestoreThatCannotWriteItsFilesIsUndone(t *testing.T) {
	seedMissing(t)
	store, _ := session.LoadSessions()
	oldPath := store.Sessions["work"].Path
	if err := store.Mutate(func(fresh *session.SessionStore) error {
		fresh.Sessions["work"].Agent = "an-agent-that-is-gone"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// An agent that is no longer configured falls back to the default.
	if err := sessionRestoreCmd.RunE(sessionRestoreCmd, []string{"work"}); err != nil {
		t.Fatalf("restore with a gone agent: %v", err)
	}
	got, _ := session.LoadSessions()
	restoredPath := got.Sessions["work"].Path
	if _, err := os.Stat(filepath.Join(restoredPath, ".tmuxp.yaml")); err != nil {
		t.Fatalf(".tmuxp.yaml: %v", err)
	}

	// Now make file generation fail (a broken project template) and restore
	// a second time from scratch: the restore is undone.
	repo := got.Sessions["work"].ProjectPath
	git(t, repo, "worktree", "remove", "--force", restoredPath)
	if err := store.Mutate(func(fresh *session.SessionStore) error {
		fresh.Sessions["work"].Path = oldPath
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repo, ".devx"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".devx", "session.yaml.tmpl"), []byte("{{ .Nope "), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := sessionRestoreCmd.RunE(sessionRestoreCmd, []string{"work"}); err == nil || !strings.Contains(err.Error(), "undone") {
		t.Fatalf("restore with a broken template: %v", err)
	}
	if _, err := os.Stat(restoredPath); !os.IsNotExist(err) {
		t.Fatalf("the half-restored worktree was left behind: %v", err)
	}
	if got, _ := session.LoadSessions(); got.Sessions["work"].Path != oldPath {
		t.Fatalf("the record points at %s", got.Sessions["work"].Path)
	}
}
