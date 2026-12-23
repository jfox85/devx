package session

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func mustGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := runBaseGit(dir, args...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func tidyOK(t *testing.T, clone string, opts TidyOptions) *TidyResult {
	t.Helper()
	opts.InUseOK = true
	res, err := Tidy(clone, "main", nil, opts)
	if err != nil {
		t.Fatal(err)
	}
	if got := mustGit(t, clone, "branch", "--show-current"); got != "main" {
		t.Errorf("folder is on %q", got)
	}
	if mustGit(t, clone, "rev-parse", "HEAD") != mustGit(t, clone, "rev-parse", "origin/main") {
		t.Error("folder is not at origin/main")
	}
	return res
}

func TestTidySavesLeftoversAndUpdatesTheFolder(t *testing.T) {
	clone, git := repoBehindOrigin(t)
	writeFile(t, clone, "gone.txt", "x")
	git(clone, "add", ".")
	git(clone, "commit", "-m", "unpushed")
	if err := os.Remove(filepath.Join(clone, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, clone, "README.md", "staged")
	git(clone, "add", "README.md")
	writeFile(t, clone, "README.md", "edited")
	if err := os.MkdirAll(filepath.Join(clone, "deep", "er"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, clone, "deep/er/new [x].go", "work")
	writeFile(t, clone, "new.txt", "mine, though origin has one too")
	if err := os.Symlink("README.md", filepath.Join(clone, "link")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, clone, ".env.bak-1", "KEY=1")
	if err := os.MkdirAll(filepath.Join(clone, ".worktrees", "s"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, clone, ".worktrees/s/f", "session file")

	plan, err := PlanTidy(clone, "main", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !plan.Needed() || plan.Unpushed != 1 || len(plan.Save) != 5 || len(plan.Kept) != 1 {
		t.Fatalf("plan = %+v", plan)
	}
	res := tidyOK(t, clone, TidyOptions{Token: plan.Token, IgnoreKept: true})
	if len(res.Branches) != 1 {
		t.Fatalf("branches = %v", res.Branches)
	}
	rescue := res.Branches[0]
	for path, want := range map[string]string{
		"README.md": "edited", "deep/er/new [x].go": "work", "new.txt": "mine, though origin has one too", "link": "README.md",
	} {
		if got := mustGit(t, clone, "show", rescue+":"+path); got != want {
			t.Errorf("saved %s = %q", path, got)
		}
	}
	if got := mustGit(t, clone, "show", rescue+"~1:README.md"); got != "staged" {
		t.Errorf("staged version = %q", got)
	}
	if got := mustGit(t, clone, "log", "-1", "--format=%s", rescue+"~2"); got != "unpushed" {
		t.Errorf("rescue branch lost the unpushed commit: %q", got)
	}
	if files := mustGit(t, clone, "ls-tree", "-r", "--name-only", rescue); strings.Contains(files, "gone.txt") || strings.Contains(files, ".env") || strings.Contains(files, ".worktrees") {
		t.Errorf("rescue branch files: %s", files)
	}
	wantFile(t, clone, "README.md", "newer")
	wantFile(t, clone, "new.txt", "from origin")
	wantFile(t, clone, ".env.bak-1", "KEY=1")
	wantFile(t, clone, ".worktrees/s/f", "session file")
	if _, err := os.Stat(filepath.Join(clone, "deep")); !os.IsNotExist(err) {
		t.Error("emptied folder left behind")
	}
	if status := mustGit(t, clone, "status", "--porcelain"); status != "" {
		t.Errorf("still dirty: %s", status)
	}
	if !strings.Contains(res.ReviewPrompt, rescue) || !strings.Contains(res.ReviewPrompt, "/.env.bak-1") || res.ReviewName != rescue {
		t.Errorf("review = %q %q", res.ReviewName, res.ReviewPrompt)
	}
	// The rescue branch can be opened as a session.
	if _, err := CreateWorktree(clone, rescue, false, ""); err != nil {
		t.Error(err)
	}
	if plan, err := PlanTidy(clone, "main", nil); err != nil || plan.Needed() || len(plan.Kept) != 0 {
		t.Errorf("a tidy folder should need nothing: %+v %v", plan, err)
	}
}

func TestTidyReturnsFromOtherBranchesWithoutLosingCommits(t *testing.T) {
	clone, git := repoBehindOrigin(t)
	git(clone, "commit", "--allow-empty", "-m", "on main")
	git(clone, "checkout", "-b", "feature")
	git(clone, "commit", "--allow-empty", "-m", "on feature")
	writeFile(t, clone, "notes.txt", "n")
	res := tidyOK(t, clone, TidyOptions{})
	if len(res.Branches) != 2 {
		t.Fatalf("branches = %v", res.Branches)
	}
	if got := mustGit(t, clone, "log", "-1", "--format=%s", res.Branches[0]+"~1"); got != "on feature" {
		t.Errorf("files saved on top of %q", got)
	}
	if got := mustGit(t, clone, "log", "-1", "--format=%s", res.Branches[1]); got != "on main" {
		t.Errorf("main saved as %q", got)
	}
	if got := mustGit(t, clone, "log", "-1", "--format=%s", "feature"); got != "on feature" {
		t.Errorf("feature moved to %q", got)
	}

	git(clone, "checkout", "--detach")
	git(clone, "commit", "--allow-empty", "-m", "detached")
	res = tidyOK(t, clone, TidyOptions{})
	if len(res.Branches) != 1 || mustGit(t, clone, "log", "-1", "--format=%s", res.Branches[0]) != "detached" {
		t.Errorf("detached commit not saved: %v", res.Branches)
	}
}

func TestTidyRefusesWithoutTouchingAnything(t *testing.T) {
	for name, tc := range map[string]struct {
		mess func(t *testing.T, clone string, git func(string, ...string))
		want string
	}{
		"tracked secret": {func(t *testing.T, clone string, git func(string, ...string)) {
			writeFile(t, clone, ".env", "A=1")
			git(clone, "add", "-f", ".env")
		}, "looks like it holds secrets"},
		"git filter rewrites the file": {func(t *testing.T, clone string, git func(string, ...string)) {
			git(clone, "config", "filter.drop.clean", "head -c 1")
			writeFile(t, clone, ".git/info/attributes", "*.nb filter=drop\n")
			writeFile(t, clone, "a.nb", "whole notebook")
		}, "would not be saved exactly"},
		"file replaced by a folder": {func(t *testing.T, clone string, _ func(string, ...string)) {
			if err := os.Remove(filepath.Join(clone, "README.md")); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(filepath.Join(clone, "README.md"), 0o755); err != nil {
				t.Fatal(err)
			}
			writeFile(t, clone, "README.md/.env", "A=1")
		}, "another kind"},
		"assume-unchanged edit": {func(t *testing.T, clone string, git func(string, ...string)) {
			git(clone, "update-index", "--assume-unchanged", "README.md")
			writeFile(t, clone, "README.md", "hidden")
		}, "assume-unchanged"},
		"merge in progress": {func(t *testing.T, clone string, git func(string, ...string)) {
			writeFile(t, clone, ".git/MERGE_HEAD", mustGit(t, clone, "rev-parse", "HEAD")+"\n")
		}, "a merge is in progress"},
		"executable bit git does not record": {func(t *testing.T, clone string, git func(string, ...string)) {
			if runtime.GOOS == "windows" {
				t.Skip("no executable bit")
			}
			git(clone, "config", "core.filemode", "false")
			writeFile(t, clone, "run.sh", "true")
			if err := os.Chmod(filepath.Join(clone, "run.sh"), 0o755); err != nil {
				t.Fatal(err)
			}
		}, "is executable"},
	} {
		t.Run(name, func(t *testing.T) {
			clone, git := repoBehindOrigin(t)
			writeFile(t, clone, "stray.txt", "stray")
			tc.mess(t, clone, git)
			before := mustGit(t, clone, "status", "--porcelain")
			_, err := Tidy(clone, "main", nil, TidyOptions{InUseOK: true})
			if !errors.Is(err, ErrTidyRefused) || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v; want %q", err, tc.want)
			}
			if after := mustGit(t, clone, "status", "--porcelain"); after != before {
				t.Errorf("status changed from %q to %q", before, after)
			}
			wantFile(t, clone, "stray.txt", "stray")
			if refs := mustGit(t, clone, "for-each-ref", "refs/heads/rescue"); refs != "" {
				t.Errorf("left branches: %s", refs)
			}
		})
	}
}

func TestTidyFollowsRenamesInOriginThatOnlyChangeCase(t *testing.T) {
	clone, git := repoBehindOrigin(t)
	git(clone, "pull", "origin", "main")
	git(clone, "mv", "README.md", "readme.tmp")
	git(clone, "mv", "readme.tmp", "Readme.md")
	git(clone, "commit", "-m", "rename")
	git(clone, "push", "origin", "main")
	git(clone, "reset", "--hard", "HEAD~1")
	writeFile(t, clone, "a.log", "x")
	tidyOK(t, clone, TidyOptions{})
	if status := mustGit(t, clone, "status", "--porcelain"); status != "" {
		t.Errorf("status = %s", status)
	}
}

func TestTidyKeepsTheOriginals(t *testing.T) {
	clone, _ := repoBehindOrigin(t)
	writeFile(t, clone, "README.md", "edited")
	writeFile(t, clone, "a.log", "one")
	log, err := os.OpenFile(filepath.Join(clone, "a.log"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	if runtime.GOOS == "windows" {
		_ = log.Close() // an open file cannot be moved there
	}
	tidyOK(t, clone, TidyOptions{})
	want := "one"
	if runtime.GOOS != "windows" {
		if _, err := log.WriteString(" two"); err != nil {
			t.Fatal(err)
		}
		want = "one two"
	}
	aside, err := filepath.Glob(filepath.Join(clone, ".git", "devx-tidied", "*"))
	if err != nil || len(aside) != 1 {
		t.Fatalf("aside = %v %v", aside, err)
	}
	wantFile(t, aside[0], "a.log", want)
	wantFile(t, aside[0], "README.md", "edited")
}

func TestTidyUpdatesACleanFolderThatIsBehind(t *testing.T) {
	clone, _ := repoBehindOrigin(t)
	if err := RefreshOrigin(clone, "main", time.Minute); err != nil {
		t.Fatal(err)
	}
	plan, err := PlanTidy(clone, "main", nil)
	if err != nil || !plan.Needed() || plan.Behind != 1 {
		t.Fatalf("plan = %+v %v", plan, err)
	}
	if res := tidyOK(t, clone, TidyOptions{}); len(res.Branches) != 0 {
		t.Errorf("branches = %v", res.Branches)
	}
}

func TestRescueNamesFitASessionName(t *testing.T) {
	clone, git := repoBehindOrigin(t)
	long := filepath.Join(t.TempDir(), strings.Repeat("a", 90))
	git(clone, "clone", "-c", "core.longpaths=true", clone, long) // Windows stops at 260 characters
	name, err := newRescueBranch(long, "HEAD")
	if err != nil || !IsValidSessionName(name) {
		t.Errorf("name = %q %v", name, err)
	}
}

func TestTidyRefusesAStalePreview(t *testing.T) {
	clone, _ := repoBehindOrigin(t)
	writeFile(t, clone, "a.txt", "one")
	plan, err := PlanTidy(clone, "main", nil)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, clone, "a.txt", "longer now")
	if _, err := Tidy(clone, "main", nil, TidyOptions{Token: plan.Token, InUseOK: true}); !errors.Is(err, ErrTidyRefused) {
		t.Errorf("err = %v", err)
	}
	wantFile(t, clone, "a.txt", "longer now")
}

func TestTidyKeepsNestedRepositoriesAndNeverOverwritesIgnoredFiles(t *testing.T) {
	clone, git := repoBehindOrigin(t)
	nested := filepath.Join(clone, "nested")
	git(clone, "init", nested)
	git(clone, "clone", "--bare", clone, filepath.Join(clone, "mirror.git"))
	writeFile(t, nested, "f", "inner")
	// origin/main has new.txt; here it is an ignored local file.
	writeFile(t, clone, ".git/info/exclude", "new.txt\n")
	writeFile(t, clone, "new.txt", "precious")

	if _, warnings := PrepareSessionBase(clone, "main"); !strings.Contains(strings.Join(warnings, "\n"), "was not updated") {
		t.Errorf("warnings = %q", warnings)
	}
	wantFile(t, clone, "new.txt", "precious")
	if _, err := Tidy(clone, "main", nil, TidyOptions{InUseOK: true}); !errors.Is(err, ErrTidyRefused) || !strings.Contains(err.Error(), "new.txt stays") {
		t.Errorf("err = %v", err)
	}
	wantFile(t, clone, "new.txt", "precious")
	wantFile(t, nested, "f", "inner")
	mustGit(t, filepath.Join(clone, "mirror.git"), "rev-parse", "HEAD")
}

func TestTidyNoticesProgramsInTheFolder(t *testing.T) {
	if _, err := exec.LookPath("lsof"); err != nil {
		t.Skip("lsof not installed")
	}
	clone, _ := repoBehindOrigin(t)
	writeFile(t, clone, "a.txt", "a")
	cmd := exec.Command("sleep", "60")
	cmd.Dir = clone
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	if _, err := Tidy(clone, "main", nil, TidyOptions{}); !errors.Is(err, ErrTidyRefused) || !strings.Contains(err.Error(), "sleep") {
		t.Errorf("err = %v", err)
	}
	wantFile(t, clone, "a.txt", "a")
}

func TestWhichFilesStay(t *testing.T) {
	root := t.TempDir()
	for path, stays := range map[string]bool{
		".env": true, "backend/.env.bak-20261214": true, ".brave-env": true, "certs/dev.pem": true,
		"credentials.json": true, "ribo.toml": true, "setup.sh": true, ".devx/config.yaml": true, ".pi/x/report.html": true,
		"settings.local.json": true, ".env.example": false, "src/env.ts": false, "debug.log": false,
		"k8s/app.yaml": false, "spike.local.mts": false, "secret_test.go": false, "environment.go": false,
	} {
		full := filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		writeFile(t, root, path, "x")
		if kept := keepInPlace(root, path, []string{"./setup.sh"}); (kept != nil) != stays {
			t.Errorf("%s: kept = %+v, want %v", path, kept, stays)
		}
	}
}
