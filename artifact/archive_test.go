package artifact

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jfox85/devx/session"
)

func TestArchiveSessionArtifactsUsesUniqueDirectory(t *testing.T) {
	project := t.TempDir()
	worktree := filepath.Join(project, ".worktrees", "feature-unique")
	if err := os.MkdirAll(worktree, 0o755); err != nil {
		t.Fatal(err)
	}
	sess := &session.Session{Name: "feature-unique", Path: worktree, ProjectPath: project}
	source := filepath.Join(t.TempDir(), "plan.html")
	if err := os.WriteFile(source, []byte("one"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Add(sess, AddOptions{Source: source, Type: "plan", Title: "Plan", Retention: ArchiveRetention}); err != nil {
		t.Fatal(err)
	}
	first, _, err := ArchiveSessionArtifacts(sess)
	if err != nil {
		t.Fatal(err)
	}
	second, _, err := ArchiveSessionArtifacts(sess)
	if err != nil {
		t.Fatal(err)
	}
	if first == second {
		t.Fatalf("expected unique archive dirs, both were %q", first)
	}
	for _, dir := range []string{first, second} {
		if _, err := os.Stat(filepath.Join(dir, ManifestName)); err != nil {
			t.Fatalf("expected manifest in %s: %v", dir, err)
		}
	}
}

func TestArchiveNoWorktreeSessionStaysOutOfProjectDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	work := t.TempDir()
	state, err := session.PrepareNoWorktreeStateDir("scratch-a", false)
	if err != nil {
		t.Fatal(err)
	}
	sess := &session.Session{Name: "scratch-a", Path: state, WorkDir: work, ProjectPath: work, ProjectAlias: "scratch"}
	source := filepath.Join(t.TempDir(), "plan.html")
	if err := os.WriteFile(source, []byte("one"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Add(sess, AddOptions{Source: source, Type: "plan", Title: "Plan", Retention: ArchiveRetention}); err != nil {
		t.Fatal(err)
	}
	dir, _, err := ArchiveSessionArtifacts(sess)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(home, ".local", "share", "devx", "archive", "scratch"); filepath.Dir(dir) != want {
		t.Fatalf("archive dir = %s, want under %s", dir, want)
	}
	if _, err := os.Stat(filepath.Join(work, ".devx")); !os.IsNotExist(err) {
		t.Fatalf(".devx created in shared project dir: %v", err)
	}
}

func TestArchiveSessionArtifactsCopiesArchivedFilesAndReferencedAssets(t *testing.T) {
	project := t.TempDir()
	worktree := filepath.Join(project, ".worktrees", "feature-auth")
	if err := os.MkdirAll(filepath.Join(worktree, "input"), 0o755); err != nil {
		t.Fatal(err)
	}
	sess := &session.Session{Name: "feature-auth", Path: worktree, ProjectPath: project}
	plan := filepath.Join(t.TempDir(), "plan.html")
	if err := os.WriteFile(plan, []byte(`<link rel="stylesheet" href="./theme.css"><img src="./screenshots/login.png">`), 0o644); err != nil {
		t.Fatal(err)
	}
	shot := filepath.Join(t.TempDir(), "login.png")
	if err := os.WriteFile(shot, []byte("png"), 0o644); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(t.TempDir(), "test.log")
	if err := os.WriteFile(log, []byte("log"), 0o644); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 4, 25, 10, 0, 0, 0, time.UTC)
	if _, err := Add(sess, AddOptions{Source: plan, Type: "plan", Title: "Plan", Retention: ArchiveRetention, Now: now}); err != nil {
		t.Fatal(err)
	}
	if _, err := Add(sess, AddOptions{Source: shot, Type: "screenshot", Title: "Login", Destination: "screenshots/login.png", Now: now}); err != nil {
		t.Fatal(err)
	}
	if _, err := Add(sess, AddOptions{Source: log, Type: "log", Title: "Log", Now: now}); err != nil {
		t.Fatal(err)
	}
	archiveDir, count, err := ArchiveSessionArtifacts(sess)
	if err != nil {
		t.Fatalf("ArchiveSessionArtifacts: %v", err)
	}
	if count != 1 {
		t.Fatalf("archived count = %d", count)
	}
	for _, rel := range []string{"plan.html", "screenshots/login.png", "theme.css", ManifestName} {
		if _, err := os.Stat(filepath.Join(archiveDir, rel)); err != nil {
			t.Fatalf("expected archived %s: %v", rel, err)
		}
	}
	if _, err := os.Stat(filepath.Join(archiveDir, "logs", "test.log")); !os.IsNotExist(err) {
		t.Fatalf("session-retained unreferenced log should not be archived: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(archiveDir, ManifestName))
	if err != nil {
		t.Fatal(err)
	}
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	if len(m.Artifacts) != 1 || m.Artifacts[0].Retention != ArchiveRetention {
		t.Fatalf("unexpected archive manifest: %#v", m.Artifacts)
	}
}

func TestArchiveSessionArtifactsSkipsReferencesThatDoNotExist(t *testing.T) {
	project := t.TempDir()
	sess := &session.Session{Name: "notes", Path: filepath.Join(project, ".worktrees", "notes"), ProjectPath: project}
	if err := os.MkdirAll(sess.Path, 0o755); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	// Links to source files are ordinary in a Markdown report, and they do not
	// name files in the artifact directory.
	report := filepath.Join(dir, "report.md")
	body := "See [the code](session/worktree.go) and ![shot](shot.png).\n"
	if err := os.WriteFile(report, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	shot := filepath.Join(dir, "shot.png")
	if err := os.WriteFile(shot, []byte("png"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Add(sess, AddOptions{Source: shot, Title: "Shot", Destination: "shot.png"}); err != nil {
		t.Fatal(err)
	}
	if _, err := Add(sess, AddOptions{Source: report, Title: "Report", Retention: ArchiveRetention}); err != nil {
		t.Fatal(err)
	}

	archiveDir, count, err := ArchiveSessionArtifacts(sess)
	if err != nil {
		t.Fatalf("a link to a missing file blocked the archive: %v", err)
	}
	if count != 1 {
		t.Fatalf("archived count = %d, want 1", count)
	}
	for rel, want := range map[string]string{"report.md": body, "shot.png": "png"} {
		got, err := os.ReadFile(filepath.Join(archiveDir, rel))
		if err != nil || string(got) != want {
			t.Errorf("archived %s = %q, %v; want %q", rel, got, err, want)
		}
	}
}

// A retained artifact whose own file is gone must still stop the archive, even
// when another retained document also links to it.
func TestArchiveSessionArtifactsFailsWhenRetainedFileIsMissing(t *testing.T) {
	project := t.TempDir()
	sess := &session.Session{Name: "notes", Path: filepath.Join(project, ".worktrees", "notes"), ProjectPath: project}
	if err := os.MkdirAll(sess.Path, 0o755); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for name, body := range map[string]string{"data.md": "data", "index.md": "[data](data.md)"} {
		src := filepath.Join(dir, name)
		if err := os.WriteFile(src, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := Add(sess, AddOptions{Source: src, Title: name, Retention: ArchiveRetention}); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(filepath.Join(DirForSession(sess), "data.md")); err != nil {
		t.Fatal(err)
	}
	if archiveDir, _, err := ArchiveSessionArtifacts(sess); err == nil || archiveDir != "" {
		t.Fatalf("archive = %q, %v; want an error and no archive", archiveDir, err)
	}
}
