package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// repoBehindOrigin returns a clone on branch main whose origin has one newer
// commit, which changes README.md and adds new.txt.
func repoBehindOrigin(t *testing.T) (clone string, git func(string, ...string)) {
	t.Helper()
	bare, clone, git := initGitRepoWithRemote(t)
	git(clone, "checkout", "-B", "main")
	git(clone, "push", "-u", "origin", "main")
	git(bare, "symbolic-ref", "HEAD", "refs/heads/main")

	other := t.TempDir()
	git(other, "clone", bare, ".")
	git(other, "config", "user.email", "test@test.com")
	git(other, "config", "user.name", "Test")
	writeFile(t, other, "README.md", "newer")
	writeFile(t, other, "new.txt", "from origin")
	git(other, "add", ".")
	git(other, "commit", "-m", "newer")
	git(other, "push", "origin", "main")
	return clone, git
}

func writeFile(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func wantFile(t *testing.T, dir, name, want string) {
	t.Helper()
	got, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil || string(got) != want {
		t.Errorf("%s = %q, %v; want %q", name, got, err, want)
	}
}

func TestSessionsStartFromOriginWhateverStateTheFolderIsIn(t *testing.T) {
	for _, tc := range []struct {
		name       string
		mess       func(t *testing.T, clone string, git func(string, ...string))
		wantReadme string // in the project folder afterwards
		wantWarn   string // empty: no warnings at all
	}{
		{"clean", func(*testing.T, string, func(string, ...string)) {}, "newer", ""},
		{"stray file", func(t *testing.T, clone string, _ func(string, ...string)) {
			writeFile(t, clone, "debug.log", "noise")
		}, "newer", ""},
		{"stray file origin also has", func(t *testing.T, clone string, _ func(string, ...string)) {
			writeFile(t, clone, "new.txt", "mine")
		}, "init", "was not updated"},
		{"edited tracked file", func(t *testing.T, clone string, _ func(string, ...string)) {
			writeFile(t, clone, "README.md", "edited")
		}, "edited", "uncommitted changes to 1 tracked"},
		{"other branch", func(_ *testing.T, clone string, git func(string, ...string)) {
			git(clone, "checkout", "-b", "feature")
		}, "init", "it is on feature"},
		{"unpushed commit", func(_ *testing.T, clone string, git func(string, ...string)) {
			git(clone, "commit", "--allow-empty", "-m", "unpushed")
		}, "init", "1 commit(s) that are not on origin/main"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clone, git := repoBehindOrigin(t)
			tc.mess(t, clone, git)

			base, warnings := PrepareSessionBase(clone, "main")
			all := strings.Join(warnings, "\n")
			if (tc.wantWarn == "" && all != "") || !strings.Contains(all, tc.wantWarn) {
				t.Errorf("warnings = %q; want %q", all, tc.wantWarn)
			}
			wantFile(t, clone, "README.md", tc.wantReadme)

			first, err := CreateWorktree(clone, "one", false, base)
			if err != nil {
				t.Fatal(err)
			}
			second, err := CreateNewWorktree(clone, "two", base)
			if err != nil {
				t.Fatal(err)
			}
			for _, wt := range []string{first, second} {
				wantFile(t, wt, "README.md", "newer")
				wantFile(t, wt, "new.txt", "from origin")
				if up, err := runBaseGit(wt, "rev-parse", "--abbrev-ref", "@{upstream}"); err == nil {
					t.Errorf("session branch tracks %s", up)
				}
			}
		})
	}
}

func TestPrepareSessionBaseFallsBack(t *testing.T) {
	clone, git := repoBehindOrigin(t)

	if base, warnings := PrepareSessionBase(clone, "no-such-branch"); base != "" || len(warnings) != 1 {
		t.Errorf("missing branch: base = %q, warnings = %q", base, warnings)
	}
	if base, _ := PrepareSessionBase(clone, ""); base != "refs/remotes/origin/main" {
		t.Errorf("no configured branch: base = %q", base)
	}
	git(clone, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "gone"))
	if base, warnings := PrepareSessionBase(clone, "main"); base != "refs/remotes/origin/main" || !strings.Contains(strings.Join(warnings, "\n"), "could not fetch") {
		t.Errorf("unreachable origin: base = %q, warnings = %q", base, warnings)
	}
	git(clone, "remote", "remove", "origin")
	if base, warnings := PrepareSessionBase(clone, "main"); base != "" || len(warnings) != 0 {
		t.Errorf("no origin: base = %q, warnings = %q", base, warnings)
	}
}
