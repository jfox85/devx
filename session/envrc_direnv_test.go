package session

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestRunDirenvAllowMissingDirenvSaysHowToRecover(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	worktree := t.TempDir()

	err := runDirenvAllow(worktree)
	if err != errDirenvMissing {
		t.Fatalf("runDirenvAllow() = %v, want errDirenvMissing", err)
	}

	got := direnvAllowWarning(worktree, err)
	for _, want := range []string{
		"direnv was not found in PATH",
		"will not load into its shells",
		"brew install direnv",
		"'direnv allow' in " + worktree,
		"'source .envrc'",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("warning is missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "failed") {
		t.Errorf("a missing direnv should not read as a failed command:\n%s", got)
	}
}

func TestRunDirenvAllowFailureKeepsDirenvOutputAndRecovery(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script as a stand-in for direnv")
	}
	bin := t.TempDir()
	script := "#!/bin/sh\necho 'direnv: error .envrc is blocked' >&2\nexit 3\n"
	if err := os.WriteFile(filepath.Join(bin, "direnv"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	worktree := t.TempDir()

	err := runDirenvAllow(worktree)
	if err == nil || err == errDirenvMissing {
		t.Fatalf("runDirenvAllow() = %v, want the command's failure", err)
	}

	got := direnvAllowWarning(worktree, err)
	for _, want := range []string{
		"'direnv allow' failed in " + worktree,
		"exit status 3",
		"direnv: error .envrc is blocked",
		"will not load into its shells",
		"run 'direnv allow' in that directory",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("warning is missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "brew install") {
		t.Errorf("an installed direnv should not be told to install:\n%s", got)
	}
}

func TestGenerateEnvrcSucceedsWithoutDirenv(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	worktree := t.TempDir()

	if err := GenerateEnvrc(worktree, EnvrcData{Name: "demo", Ports: map[string]int{"ui": 3000}}); err != nil {
		t.Fatalf("GenerateEnvrc() = %v, want nil when direnv is missing", err)
	}
	if _, err := os.Stat(filepath.Join(worktree, ".envrc")); err != nil {
		t.Fatalf(".envrc was not written: %v", err)
	}
}
