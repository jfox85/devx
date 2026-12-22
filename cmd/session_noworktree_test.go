package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jfox85/devx/config"
	"github.com/jfox85/devx/session"
	"github.com/spf13/viper"
)

func TestNoWorktreeSessionLifecycle(t *testing.T) {
	requireIsolatedTestEnv(t)
	// Cobra keeps flag values between Execute calls in one process.
	t.Cleanup(func() { projectFlag, noTmuxFlag, reuseFlag = "", false, false })
	work := t.TempDir() // deliberately not a git repository
	keep := filepath.Join(work, "existing-project", "file.txt")
	if err := os.MkdirAll(filepath.Dir(keep), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keep, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}

	registry, err := config.LoadProjectRegistry()
	if err != nil {
		t.Fatal(err)
	}
	_ = registry.RemoveProject("nowt-test")
	t.Cleanup(func() {
		if r, err := config.LoadProjectRegistry(); err == nil {
			_ = r.RemoveProject("nowt-test")
		}
	})
	rootCmd.SetArgs([]string{"project", "add", work, "--alias", "nowt-test", "--no-worktree"})
	if err := rootCmd.Execute(); err != nil {
		t.Fatalf("project add: %v", err)
	}
	projectNoWorktree = false // reset cobra-bound flag for later tests

	t.Cleanup(func() {
		rootCmd.SetArgs([]string{"session", "rm", "nowt-one", "-f"})
		_ = rootCmd.Execute()
		rootCmd.SetArgs([]string{"session", "rm", "nowt-two", "-f"})
		_ = rootCmd.Execute()
	})
	for _, name := range []string{"nowt-one", "nowt-two"} {
		rootCmd.SetArgs([]string{"session", "create", name, "--project", "nowt-test", "--no-tmux"})
		if err := rootCmd.Execute(); err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
	}

	store, err := session.LoadSessions()
	if err != nil {
		t.Fatal(err)
	}
	one, ok := store.GetSession("nowt-one")
	if !ok {
		t.Fatal("session not recorded")
	}
	two, _ := store.GetSession("nowt-two")
	if one.WorkDir != work || two.WorkDir != work {
		t.Fatalf("work dirs = %q, %q; want %q", one.WorkDir, two.WorkDir, work)
	}
	if one.Path == two.Path || strings.HasPrefix(one.Path, work) {
		t.Fatalf("state dirs must be private and outside the work dir: %q, %q", one.Path, two.Path)
	}
	if len(one.Ports) != 0 || len(one.Routes) != 0 || one.Branch != "" {
		t.Fatalf("no-worktree session got ports/routes/branch: %+v", one)
	}
	if _, err := os.Stat(filepath.Join(one.Path, ".tmuxp.yaml")); err != nil {
		t.Fatalf("tmuxp config missing: %v", err)
	}
	for _, f := range []string{".worktrees", ".envrc", ".tmuxp.yaml"} {
		if _, err := os.Stat(filepath.Join(work, f)); !os.IsNotExist(err) {
			t.Fatalf("%s created in the shared work dir", f)
		}
	}

	// A second create of the same name is refused; --reuse accepts it.
	rootCmd.SetArgs([]string{"session", "create", "nowt-one", "--project", "nowt-test", "--no-tmux"})
	if err := rootCmd.Execute(); err == nil {
		t.Fatal("duplicate create allowed")
	}

	rootCmd.SetArgs([]string{"session", "rm", "nowt-one", "-f"})
	if err := rootCmd.Execute(); err != nil {
		t.Fatalf("rm: %v", err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("rm deleted a file in the work dir: %v", err)
	}
	if _, err := os.Stat(one.Path); !os.IsNotExist(err) {
		t.Fatalf("state dir not removed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(two.Path, ".tmuxp.yaml")); err != nil {
		t.Fatalf("removing one session touched the other: %v", err)
	}
}

func TestNoWorktreeProjectRejectsContainerTarget(t *testing.T) {
	requireIsolatedTestEnv(t)
	work := t.TempDir()
	registry, err := config.LoadProjectRegistry()
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.AddProject("nowt-docker", &config.Project{Name: "x", Path: work, NoWorktree: true}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if r, err := config.LoadProjectRegistry(); err == nil {
			_ = r.RemoveProject("nowt-docker")
		}
	})
	err = createNoWorktreeSession("nowt-d", "nowt-docker", registry.Projects["nowt-docker"], &session.SessionStore{Sessions: map[string]*session.Session{}}, "docker", "")
	if err == nil || !strings.Contains(err.Error(), "only the host target") {
		t.Fatalf("err = %v", err)
	}
}

func TestNoWorktreeProjectRefusesAnAgentItWouldNotStart(t *testing.T) {
	requireIsolatedTestEnv(t)
	old := agentFlag
	t.Cleanup(func() { agentFlag = old })
	agentFlag = "claude"
	err := createNoWorktreeSession("nowt-a", "nowt", &config.Project{Name: "x", Path: t.TempDir(), NoWorktree: true}, &session.SessionStore{Sessions: map[string]*session.Session{}}, "", "")
	if err == nil || !strings.Contains(err.Error(), "only Pi") {
		t.Fatalf("err = %v", err)
	}
}

func TestCreateInAFolderThatIsNotARepositorySaysWhatToDo(t *testing.T) {
	requireIsolatedTestEnv(t)
	registry, err := config.LoadProjectRegistry()
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.AddProject("plain-folder", &config.Project{Name: "x", Path: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		projectFlag, noTmuxFlag = "", false
		if r, err := config.LoadProjectRegistry(); err == nil {
			_ = r.RemoveProject("plain-folder")
		}
	})
	rootCmd.SetArgs([]string{"session", "create", "plain-one", "--project", "plain-folder", "--no-tmux"})
	if err := rootCmd.Execute(); err == nil || !strings.Contains(err.Error(), "no-worktree true") {
		t.Fatalf("err = %v", err)
	}
}

func TestAProjectMayBeAFolderInsideARepositoryOrABareOne(t *testing.T) {
	repo, bare := t.TempDir(), t.TempDir()
	git(t, repo, "init", "-q")
	git(t, bare, "init", "-q", "--bare")
	sub := filepath.Join(repo, "packages", "web")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{repo, sub, bare} {
		if !insideGitRepo(dir) {
			t.Errorf("%s belongs to a repository", dir)
		}
	}
	if insideGitRepo(t.TempDir()) {
		t.Error("a plain folder does not")
	}
}

func TestNoWorktreeSessionNeedsNoDockerWhenDockerIsTheDefaultTarget(t *testing.T) {
	requireIsolatedTestEnv(t)
	registry, err := config.LoadProjectRegistry()
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.AddProject("nowt-nodocker", &config.Project{Name: "x", Path: t.TempDir(), NoWorktree: true}); err != nil {
		t.Fatal(err)
	}
	oldTarget := viper.Get("target")
	t.Cleanup(func() {
		viper.Set("target", oldTarget)
		projectFlag, noTmuxFlag = "", false
		rootCmd.SetArgs([]string{"session", "rm", "nowt-nd", "-f"})
		_ = rootCmd.Execute()
		if r, err := config.LoadProjectRegistry(); err == nil {
			_ = r.RemoveProject("nowt-nodocker")
		}
	})
	viper.Set("target", "docker")
	t.Setenv("PATH", t.TempDir()) // no docker to be found
	rootCmd.SetArgs([]string{"session", "create", "nowt-nd", "--project", "nowt-nodocker", "--no-tmux"})
	if err := rootCmd.Execute(); err != nil {
		t.Fatalf("a session that runs on the host asked for Docker: %v", err)
	}
}
