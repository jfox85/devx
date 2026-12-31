package cmd

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/jfox85/devx/artifact"
	"github.com/jfox85/devx/config"
	"github.com/jfox85/devx/session"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

func clearFixture(t *testing.T, names ...string) *session.SessionStore {
	t.Helper()
	requireIsolatedTestEnv(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	for key, value := range map[string]any{"disable_caddy": true, "external_domain": "", "cleanup_command": ""} {
		prev := viper.Get(key)
		viper.Set(key, value)
		t.Cleanup(func() { viper.Set(key, prev) })
	}
	project := t.TempDir()
	store := &session.SessionStore{}
	for _, name := range names {
		path := filepath.Join(project, ".worktrees", name)
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
		if err := store.AddSessionWithProject(name, name, path, nil, "demo", project); err != nil {
			t.Fatal(err)
		}
	}
	return store
}

func TestSessionClearPartialFailure(t *testing.T) {
	store := clearFixture(t, "broken", "keep-artifact")
	broken, good := store.Sessions["broken"], store.Sessions["keep-artifact"]
	if err := os.MkdirAll(artifact.DirForSession(broken), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(artifact.ManifestPath(broken), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(t.TempDir(), "plan.md")
	if err := os.WriteFile(source, []byte("retained"), 0600); err != nil {
		t.Fatal(err)
	}
	a, err := artifact.Add(good, artifact.AddOptions{Type: "plan", Source: source, Title: "Plan", Retention: artifact.ArchiveRetention})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.AssignSlot(good.Name); err != nil {
		t.Fatal(err)
	}
	cmd := &cobra.Command{}
	cmd.Flags().Bool("force", true, "")
	if err := runSessionClear(cmd, nil); err == nil || !strings.Contains(err.Error(), "broken") {
		t.Errorf("missing failure: %v", err)
	}
	fresh, err := session.LoadSessions()
	if err != nil {
		t.Fatal(err)
	}
	if fresh.Sessions["broken"] == nil || fresh.Sessions[good.Name] != nil || fresh.GetSessionForSlot(1) != "" {
		t.Errorf("unexpected registry: %+v", fresh)
	}
	if _, err := os.Stat(artifact.ManifestPath(broken)); err != nil {
		t.Error("failed session was deleted", err)
	}
	copies, err := filepath.Glob(filepath.Join(good.ProjectPath, ".devx", "archive", "*", a.File))
	if err != nil || len(copies) != 1 {
		t.Errorf("expected one retained plan: %v %v", copies, err)
	}
}

func TestRemovalRetainsUnmanagedWorktree(t *testing.T) {
	store := clearFixture(t, "outside")
	outside := t.TempDir()
	if err := store.UpdateSession("outside", func(s *session.Session) { s.Path = outside }); err != nil {
		t.Fatal(err)
	}
	if err := removeSessionByName("outside", removeSessionOptions{SkipConfirm: true}); err == nil {
		t.Error("reported successful removal")
	}
	fresh, err := session.LoadSessions()
	if err != nil || fresh.Sessions["outside"] == nil {
		t.Errorf("lost retry record: %v", err)
	}
	if _, err := os.Stat(outside); err != nil {
		t.Error(err)
	}
}

func TestRemovalRejectsRecreatedSession(t *testing.T) {
	store := clearFixture(t, "demo")
	before := store.Sessions["demo"]
	if err := store.UpdateSession("demo", func(s *session.Session) { s.InstanceID = session.NewInstanceID() }); err != nil {
		t.Fatal(err)
	}
	if err := removeSessionByName("demo", removeSessionOptions{SkipConfirm: true, Expected: before}); err == nil {
		t.Fatal("removed replacement")
	}
	if _, err := os.Stat(before.Path); err != nil {
		t.Fatal(err)
	}
}

type onConfirm func()

func (f onConfirm) Read(p []byte) (int, error) {
	f()
	return copy(p, "yes\n"), nil
}

func TestSessionClearKeepsNewSessionsAndSkipsCallerHooks(t *testing.T) {
	store := clearFixture(t, "one", "two")
	marker := filepath.Join(t.TempDir(), "ran")
	viper.Set("cleanup_command", "echo wrong-project > \""+filepath.ToSlash(marker)+"\"")
	other := t.TempDir()
	path := filepath.Join(other, ".worktrees", "two")
	if err := os.MkdirAll(path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateSession("two", func(s *session.Session) { s.ProjectPath = other; s.Path = path }); err != nil {
		t.Fatal(err)
	}
	cmd := &cobra.Command{}
	cmd.SetIn(onConfirm(func() {
		if err := store.AddSession("new", "new", t.TempDir(), nil); err != nil {
			t.Fatal(err)
		}
	}))
	if err := runSessionClear(cmd, nil); err != nil {
		t.Fatal(err)
	}
	fresh, err := session.LoadSessions()
	if err != nil || len(fresh.Sessions) != 1 || fresh.Sessions["new"] == nil {
		t.Fatalf("concurrent update lost: %+v %v", fresh, err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("batch removal ran the caller's cleanup command")
	}
}

func TestRemovalKeepsReplacementDuringCleanup(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX cleanup hook")
	}
	store := clearFixture(t, "reused")
	path := store.Sessions["reused"].Path
	replacement := filepath.Join(t.TempDir(), "replacement.json")
	data, err := os.ReadFile(config.GetSessionsPath())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(replacement, []byte(strings.ReplaceAll(string(data), store.Sessions["reused"].InstanceID, session.NewInstanceID())), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("REPLACEMENT", replacement)
	t.Setenv("REGISTRY", config.GetSessionsPath())
	viper.Set("cleanup_command", `cp "$REPLACEMENT" "$REGISTRY"`)
	if err := removeSessionByName("reused", removeSessionOptions{SkipConfirm: true}); err == nil {
		t.Fatal("missed replacement")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("deleted replacement worktree: %v", err)
	}
}

func TestSessionClearPreservesLockedAndExternalWorktrees(t *testing.T) {
	store := clearFixture(t)
	project := t.TempDir()
	mustRun(t, "", "git", "init", "-q", "-b", "main", project)
	mustRun(t, project, "git", "-c", "user.email=t@t", "-c", "user.name=t", "commit", "-q", "--allow-empty", "-m", "init")
	paths := map[string]string{"locked": filepath.Join(project, ".worktrees", "locked"), "external": filepath.Join(t.TempDir(), "external")}
	for name, path := range paths {
		mustRun(t, project, "git", "worktree", "add", "-q", "-b", name, path)
		if err := store.AddSessionWithProject(name, name, path, nil, "demo", project); err != nil {
			t.Fatal(err)
		}
	}
	mustRun(t, project, "git", "worktree", "lock", paths["locked"])
	cmd := &cobra.Command{}
	cmd.SetIn(strings.NewReader("yes\n"))
	if err := runSessionClear(cmd, nil); err == nil {
		t.Error("reported successful clear")
	}
	fresh, err := session.LoadSessions()
	if err != nil {
		t.Fatal(err)
	}
	for name, path := range paths {
		if _, err := os.Stat(filepath.Join(path, ".git")); err != nil || fresh.Sessions[name] == nil {
			t.Errorf("lost %s: %v", name, err)
		}
	}
}

func TestRemovalDoesNotRecreateMissingPath(t *testing.T) {
	store := clearFixture(t, "gone")
	missing := filepath.Join(t.TempDir(), "missing")
	if err := store.UpdateSession("gone", func(s *session.Session) { s.Path = missing }); err != nil {
		t.Fatal(err)
	}
	if err := removeSessionByName("gone", removeSessionOptions{SkipConfirm: true}); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Fatal("removal created a directory")
	}
}

func TestSessionClearRetainsFailedTargets(t *testing.T) {
	store := clearFixture(t, "unknown", "docker", "gatepost")
	for _, name := range []string{"unknown", "docker", "gatepost"} {
		if err := store.UpdateSession(name, func(s *session.Session) { s.Target.Type = name; s.Target.ContainerName = "demo" }); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", t.TempDir())
	cmd := &cobra.Command{}
	cmd.SetIn(strings.NewReader("yes\n"))
	if err := runSessionClear(cmd, nil); err == nil {
		t.Error("expected teardown failure")
	}
	fresh, err := session.LoadSessions()
	if err != nil || len(fresh.Sessions) != 3 {
		t.Fatalf("lost records: %v %v", fresh, err)
	}
}

func TestSessionClearRejectsMalformedRegistryBeforeDeletion(t *testing.T) {
	store := clearFixture(t, "valid")
	store.Sessions["broken"] = nil
	if err := store.Overwrite(); err != nil {
		t.Fatal(err)
	}
	cmd := &cobra.Command{}
	cmd.SetIn(strings.NewReader("yes\n"))
	if err := runSessionClear(cmd, nil); err == nil {
		t.Error("expected invalid record error")
	}
	if _, err := os.Stat(store.Sessions["valid"].Path); err != nil {
		t.Error(err)
	}
}

func TestRemoveAdoptedMainCheckout(t *testing.T) {
	store := clearFixture(t)
	project := t.TempDir()
	mustRun(t, "", "git", "init", "-q", "-b", "main", project)
	mustRun(t, project, "git", "-c", "user.email=t@t", "-c", "user.name=t", "commit", "-q", "--allow-empty", "-m", "init")
	if err := store.AddSessionWithProject("main", "main", project, nil, "demo", project); err != nil {
		t.Fatal(err)
	}
	if err := removeSessionByName("main", removeSessionOptions{SkipConfirm: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(project, ".git")); err != nil {
		t.Fatal(err)
	}
	fresh, err := session.LoadSessions()
	if err != nil || fresh.Sessions["main"] != nil {
		t.Fatalf("main still registered: %v", err)
	}
}

func TestSessionClearPreservesSharedProject(t *testing.T) {
	store := clearFixture(t)
	work := t.TempDir()
	path, err := session.NoWorktreeStateDir("shared")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := store.AddNoWorktreeSession("shared", path, work, "demo", work); err != nil {
		t.Fatal(err)
	}
	cmd := &cobra.Command{}
	cmd.Flags().Bool("force", true, "")
	if err := runSessionClear(cmd, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(work); err != nil {
		t.Fatalf("lost shared project: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("expected private state to be removed: %v", err)
	}
}
