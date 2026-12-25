package cmd

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/jfox85/devx/config"
	"github.com/jfox85/devx/session"
)

// A messy project folder used to make every create fail. No auto-pull setting:
// starting from origin is the default.
func TestSessionCreateWorksWhenTheAutoPullFolderIsDirty(t *testing.T) {
	requireIsolatedTestEnv(t)
	t.Cleanup(func() { projectFlag, noTmuxFlag = "", false })
	git := func(dir string, args ...string) {
		t.Helper()
		c := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
		c.Dir = dir
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	bare, work := t.TempDir(), t.TempDir()
	readme := filepath.Join(work, "README.md")
	git(bare, "init", "--bare")
	git(work, "init", "-b", "main")
	if err := os.WriteFile(readme, []byte("committed"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(work, "add", ".")
	git(work, "commit", "-m", "initial")
	git(work, "remote", "add", "origin", bare)
	git(work, "push", "origin", "main")
	if err := os.WriteFile(readme, []byte("edited"), 0o644); err != nil {
		t.Fatal(err)
	}

	registry, err := config.LoadProjectRegistry()
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.AddProject("dirty-test", &config.Project{Name: "x", Path: work, DefaultBranch: "main"}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		rootCmd.SetArgs([]string{"session", "rm", "dirty-one", "-f"})
		_ = rootCmd.Execute()
		_ = registry.RemoveProject("dirty-test")
	})

	rootCmd.SetArgs([]string{"session", "create", "dirty-one", "--project", "dirty-test", "--no-tmux"})
	if err := rootCmd.Execute(); err != nil {
		t.Fatalf("create: %v", err)
	}
	store, err := session.LoadSessions()
	if err != nil {
		t.Fatal(err)
	}
	sess, ok := store.GetSession("dirty-one")
	if !ok {
		t.Fatal("session not recorded")
	}
	for path, want := range map[string]string{filepath.Join(sess.Path, "README.md"): "committed", readme: "edited"} {
		if got, err := os.ReadFile(path); err != nil || string(got) != want {
			t.Errorf("%s = %q, %v; want %q", path, got, err, want)
		}
	}
}
