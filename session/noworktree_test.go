package session

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

func noWorktreeTestHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	return home
}

func TestNoWorktreeStateDirIsFlatPerName(t *testing.T) {
	home := noWorktreeTestHome(t)
	a, err := NoWorktreeStateDir("a")
	if err != nil {
		t.Fatal(err)
	}
	ab, err := NoWorktreeStateDir("a/b")
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(home, ".local", "share", "devx", "sessions")
	if filepath.Dir(a) != root || filepath.Dir(ab) != root {
		t.Fatalf("state dirs must be direct children of %s: %s, %s", root, a, ab)
	}
	if strings.HasPrefix(ab, a+string(filepath.Separator)) {
		t.Fatalf("state dir of a/b is nested in a's: %s", ab)
	}
	if _, err := NoWorktreeStateDir("../x"); err == nil {
		t.Fatal("invalid name accepted")
	}
}

func TestRemoveNoWorktreeStateKeepsWorkDir(t *testing.T) {
	noWorktreeTestHome(t)
	work := t.TempDir()
	keep := filepath.Join(work, "keep.txt")
	if err := os.WriteFile(keep, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir, err := PrepareNoWorktreeStateDir("scratch-1", false)
	if err != nil {
		t.Fatal(err)
	}
	sess := &Session{Name: "scratch-1", Path: dir, WorkDir: work}
	if err := RemoveNoWorktreeState(sess); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("state dir still present: %v", err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("work dir file removed: %v", err)
	}
}

func TestRemoveNoWorktreeStateRefusesForeignPaths(t *testing.T) {
	noWorktreeTestHome(t)
	work := t.TempDir()
	keep := filepath.Join(work, "keep.txt")
	if err := os.WriteFile(keep, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A tampered record pointing Path at the shared work dir.
	if err := RemoveNoWorktreeState(&Session{Name: "s", Path: work, WorkDir: work}); err == nil {
		t.Fatal("removal of work dir allowed")
	}
	// Another session's state dir.
	other, err := PrepareNoWorktreeStateDir("other", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := RemoveNoWorktreeState(&Session{Name: "s", Path: other, WorkDir: work}); err == nil {
		t.Fatal("removal of another session's state allowed")
	}
	// A symlinked state dir.
	root, _ := NoWorktreeStateRoot()
	link := filepath.Join(root, "linked")
	if err := os.Symlink(work, link); err != nil {
		t.Fatal(err)
	}
	if err := RemoveNoWorktreeState(&Session{Name: "linked", Path: link, WorkDir: t.TempDir()}); err == nil {
		t.Fatal("removal through symlink allowed")
	}
	for _, p := range []string{keep, other} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("%s removed: %v", p, err)
		}
	}
}

func TestRemoveSessionNoWorktreeKeepsWorkDir(t *testing.T) {
	noWorktreeTestHome(t)
	work := t.TempDir()
	dir, err := PrepareNoWorktreeStateDir("scratch-2", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := RemoveSession("scratch-2", &Session{Name: "scratch-2", Path: dir, WorkDir: work}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(work); err != nil {
		t.Fatalf("work dir removed: %v", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("state dir still present: %v", err)
	}
}

func TestGenerateNoWorktreeTmuxpConfig(t *testing.T) {
	noWorktreeTestHome(t)
	// This is a template-escaping fixture, not a directory to create.
	// Windows disallows double quotes in filenames; rendering must still
	// round-trip the literal path without depending on host filesystem rules.
	work := filepath.Join(t.TempDir(), `it's "odd"`)
	dir, err := PrepareNoWorktreeStateDir("scratch-3", false)
	if err != nil {
		t.Fatal(err)
	}
	sess := &Session{Name: "scratch-3", Path: dir, WorkDir: work, InstanceID: "si_0123456789abcdef01234567"}
	if err := GenerateNoWorktreeTmuxpConfig(sess); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, ".tmuxp.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		SessionName    string `yaml:"session_name"`
		StartDirectory string `yaml:"start_directory"`
		Windows        []struct {
			Name   string   `yaml:"window_name"`
			Before []string `yaml:"shell_command_before"`
			Panes  []string `yaml:"panes"`
		} `yaml:"windows"`
	}
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		t.Fatalf("invalid yaml: %v\n%s", err, data)
	}
	if cfg.SessionName != "scratch-3" || cfg.StartDirectory != work {
		t.Fatalf("unexpected header: %+v", cfg)
	}
	if len(cfg.Windows) != 2 || cfg.Windows[0].Name != "pi" {
		t.Fatalf("unexpected windows: %+v", cfg.Windows)
	}
	if got := cfg.Windows[0].Panes[0]; got != "devx pi --session-id 'devx-si_0123456789abcdef01234567'" {
		t.Fatalf("pi pane = %q", got)
	}
	if got, want := cfg.Windows[0].Before[0], "cd '"+strings.ReplaceAll(work, "'", `'\''`)+"'"; got != want {
		t.Fatalf("cd = %q", got)
	}
	if n, err := countTemplateWindows(filepath.Join(dir, ".tmuxp.yaml")); err != nil || n != 2 {
		t.Fatalf("countTemplateWindows = %d, %v", n, err)
	}
}

func TestPrepareNoWorktreeStateDirRefusesLeftovers(t *testing.T) {
	noWorktreeTestHome(t)
	dir, err := PrepareNoWorktreeStateDir("left", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "old"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := PrepareNoWorktreeStateDir("left", false); err == nil {
		t.Fatal("leftover state dir reused on fresh create")
	}
	if _, err := PrepareNoWorktreeStateDir("left", true); err != nil {
		t.Fatalf("reuse refused: %v", err)
	}
}

func TestNoWorktreeSessionsAreNeverAutoCleaned(t *testing.T) {
	noWorktreeTestHome(t)
	dir, err := PrepareNoWorktreeStateDir("old-scratch", false)
	if err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-90 * 24 * time.Hour)
	sess := &Session{Name: "old-scratch", Path: dir, WorkDir: t.TempDir(), CreatedAt: old, UpdatedAt: old}
	opts := CleanupStaleAnalysisOptions(time.Hour)
	opts.tmuxStatuses = map[string]string{}
	status := AnalyzeStaleSessionWithOptions(sess, opts)
	if status.CleanupCandidate || status.Category == StaleCategoryClean {
		t.Fatalf("no-worktree session offered for automatic cleanup: %+v", status)
	}
	sess.Review = &SessionReview{Classification: ReviewClassificationSafe}
	if ReviewIsStale(sess) {
		t.Fatal("review of a no-worktree session reported stale")
	}
}

func TestAdoptRefusesNoWorktreeSession(t *testing.T) {
	noWorktreeTestHome(t)
	store := &SessionStore{}
	if err := store.AddNoWorktreeSession("nw", "/state", "/work", "p", "/work"); err != nil {
		t.Fatal(err)
	}
	if _, err := AdoptManagedAgent("nw", "pa_000000000001"); !errors.Is(err, ErrAdoptNotAllowed) {
		t.Fatalf("adopt err = %v", err)
	}
}

func TestNoWorktreeWorkingDir(t *testing.T) {
	if got := (&Session{Path: "/w"}).WorkingDir(); got != "/w" {
		t.Fatalf("worktree session: %s", got)
	}
	if got := (&Session{Path: "/state", WorkDir: "/projects"}).WorkingDir(); got != "/projects" {
		t.Fatalf("no-worktree session: %s", got)
	}
}
