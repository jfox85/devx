package pichat

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestIgnoreRuntimeFilesKeepsCredentialsOutOfGitWithoutHidingProjectConfig(t *testing.T) {
	root := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return string(out)
	}
	git("init", "-q")
	dir := filepath.Join(root, ".devx", "pi-chat")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "registry.json"), []byte("fixture credentials"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".devx", "config.yaml"), []byte("project config"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := IgnoreRuntimeFiles(root); err != nil {
		t.Fatal(err)
	}
	if err := IgnoreRuntimeFiles(root); err != nil {
		t.Fatal(err)
	}
	if out := git("status", "--porcelain", "--untracked-files=all"); strings.Contains(out, "registry.json") || !strings.Contains(out, "config.yaml") {
		t.Fatalf("unexpected git visibility: %s", out)
	}
	exclude, err := os.ReadFile(filepath.Join(root, ".git", "info", "exclude"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(exclude), "/.devx/pi-chat/") != 1 {
		t.Fatal("runtime exclude not idempotent")
	}
}
