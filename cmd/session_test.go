package cmd

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jfox85/devx/session"
)

func initTempRepo(t *testing.T) string {
	// Create temporary directory
	tmpDir, err := os.MkdirTemp("", "devx-test-*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}

	// Initialize git repo
	cmd := exec.Command("git", "init")
	cmd.Dir = tmpDir
	if err := cmd.Run(); err != nil {
		os.RemoveAll(tmpDir)
		t.Fatalf("failed to init git repo: %v", err)
	}

	// Create initial commit
	cmd = exec.Command("git", "config", "user.email", "test@example.com")
	cmd.Dir = tmpDir
	_ = cmd.Run()

	cmd = exec.Command("git", "config", "user.name", "Test User")
	cmd.Dir = tmpDir
	_ = cmd.Run()

	// Create a file and commit
	testFile := filepath.Join(tmpDir, "README.md")
	if err := os.WriteFile(testFile, []byte("# Test"), 0644); err != nil {
		os.RemoveAll(tmpDir)
		t.Fatalf("failed to create test file: %v", err)
	}

	cmd = exec.Command("git", "add", ".")
	cmd.Dir = tmpDir
	_ = cmd.Run()

	cmd = exec.Command("git", "commit", "-m", "Initial commit")
	cmd.Dir = tmpDir
	_ = cmd.Run()

	t.Cleanup(func() {
		os.RemoveAll(tmpDir)
	})

	return tmpDir
}

func TestCreateSession(t *testing.T) {
	repo := initTempRepo(t)

	// Change to the repo directory for the test
	oldDir, _ := os.Getwd()
	_ = os.Chdir(repo)
	defer func() {
		_ = os.Chdir(oldDir)
	}()

	// Clean up any existing session first
	rootCmd.SetArgs([]string{"session", "rm", "feat-foo", "-f"})
	_ = rootCmd.Execute()

	// Cleanup session after test
	t.Cleanup(func() {
		rootCmd.SetArgs([]string{"session", "rm", "feat-foo", "-f"})
		_ = rootCmd.Execute()
	})

	// Run devx session create with --no-tmux to avoid launching tmux
	rootCmd.SetArgs([]string{"session", "create", "feat-foo", "--no-tmux", "--target", "host"})
	if err := rootCmd.Execute(); err != nil {
		t.Fatalf("failed to execute command: %v", err)
	}

	// Assert worktree path exists
	worktreePath := filepath.Join(repo, ".worktrees", "feat-foo")
	if _, err := os.Stat(worktreePath); err != nil {
		t.Errorf("expected worktree path to exist: %v", err)
	}

	// Verify branch name in worktree
	cmd := exec.Command("git", "rev-parse", "--abbrev-ref", "HEAD")
	cmd.Dir = worktreePath
	output, err := cmd.Output()
	if err != nil {
		t.Fatalf("failed to get branch name: %v", err)
	}

	branchName := string(output)
	branchName = branchName[:len(branchName)-1] // Remove newline
	if branchName != "feat-foo" {
		t.Errorf("expected branch name 'feat-foo', got '%s'", branchName)
	}
}

func TestCreateSessionTwice(t *testing.T) {
	repo := initTempRepo(t)

	// Change to the repo directory for the test
	oldDir, _ := os.Getwd()
	_ = os.Chdir(repo)
	defer func() {
		_ = os.Chdir(oldDir)
	}()

	// Clean up any existing session first
	rootCmd.SetArgs([]string{"session", "rm", "feat-bar", "-f"})
	_ = rootCmd.Execute()

	// Cleanup session after test
	t.Cleanup(func() {
		rootCmd.SetArgs([]string{"session", "rm", "feat-bar", "-f"})
		_ = rootCmd.Execute()
	})

	// Create session first time with --no-tmux
	rootCmd.SetArgs([]string{"session", "create", "feat-bar", "--no-tmux", "--target", "host"})
	if err := rootCmd.Execute(); err != nil {
		t.Fatalf("failed to execute command: %v", err)
	}

	// Try to create same session again
	rootCmd.SetArgs([]string{"session", "create", "feat-bar", "--no-tmux", "--target", "host"})
	err := rootCmd.Execute()
	if err == nil {
		t.Fatal("expected error when creating duplicate session")
	}

	if err.Error() != "session 'feat-bar' already exists in metadata. Use --reuse to reuse it or --detach to recreate" {
		t.Errorf("unexpected error message: %v", err)
	}
}

func TestTmuxpConfigGeneration(t *testing.T) {
	repo := initTempRepo(t)

	// Change to the repo directory for the test
	oldDir, _ := os.Getwd()
	_ = os.Chdir(repo)
	defer func() {
		_ = os.Chdir(oldDir)
	}()

	// Clean up any existing session first
	rootCmd.SetArgs([]string{"session", "rm", "feat-tmuxp", "-f"})
	_ = rootCmd.Execute()

	// Cleanup session after test
	t.Cleanup(func() {
		rootCmd.SetArgs([]string{"session", "rm", "feat-tmuxp", "-f"})
		_ = rootCmd.Execute()
	})

	// Run devx session create with --no-tmux to avoid tmux launching
	rootCmd.SetArgs([]string{"session", "create", "feat-tmuxp", "--no-tmux", "--target", "host"})
	if err := rootCmd.Execute(); err != nil {
		t.Fatalf("failed to execute command: %v", err)
	}

	// Check that .tmuxp.yaml was created
	tmuxpPath := filepath.Join(repo, ".worktrees", "feat-tmuxp", ".tmuxp.yaml")
	if _, err := os.Stat(tmuxpPath); err != nil {
		t.Errorf("expected .tmuxp.yaml to exist: %v", err)
	}

	// Read and verify content
	content, err := os.ReadFile(tmuxpPath)
	if err != nil {
		t.Fatalf("failed to read .tmuxp.yaml: %v", err)
	}

	configStr := string(content)
	if !strings.Contains(configStr, "session_name: feat-tmuxp") {
		t.Error("tmuxp config should contain session name")
	}

	// Verify at least editor window exists (common to all templates)
	if !strings.Contains(configStr, "window_name: editor") {
		t.Error("tmuxp config should contain editor window")
	}

	// Verify windows section exists
	if !strings.Contains(configStr, "windows:") {
		t.Error("tmuxp config should contain windows section")
	}
}

func TestCreateSessionNewBranchOnlyRefusesANameAlreadyInUse(t *testing.T) {
	requireIsolatedTestEnv(t)
	repo := initTempRepo(t)
	oldDir, _ := os.Getwd()
	_ = os.Chdir(repo)
	t.Cleanup(func() {
		_ = os.Chdir(oldDir)
		newBranchOnlyFlag, reuseFlag, noTmuxFlag, targetFlag = false, false, false, ""
		for _, name := range []string{"already-here", "brand-new"} {
			rootCmd.SetArgs([]string{"session", "rm", name, "-f"})
			_ = rootCmd.Execute()
		}
	})
	branch := exec.Command("git", "branch", "already-here")
	branch.Dir = repo
	if out, err := branch.CombinedOutput(); err != nil {
		t.Fatalf("git branch: %v\n%s", err, out)
	}

	rootCmd.SetArgs([]string{"session", "create", "already-here", "--no-tmux", "--target", "host", "--new-branch-only"})
	err := rootCmd.Execute()
	if err == nil || !strings.Contains(err.Error(), session.NameInUseMessage) {
		t.Fatalf("expected a refusal for an existing branch, got %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(repo, ".worktrees", "already-here")); statErr == nil {
		t.Fatal("a refused create must not leave a worktree")
	}

	rootCmd.SetArgs([]string{"session", "create", "brand-new", "--no-tmux", "--target", "host", "--new-branch-only"})
	if err := rootCmd.Execute(); err != nil {
		t.Fatalf("a free name should be created: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(repo, ".worktrees", "brand-new")); statErr != nil {
		t.Fatalf("worktree missing: %v", statErr)
	}

	// The session now exists. Asking for a new branch and for reuse at once
	// is a contradiction, not a quiet reuse.
	rootCmd.SetArgs([]string{"session", "create", "brand-new", "--no-tmux", "--target", "host", "--new-branch-only", "--reuse"})
	if err := rootCmd.Execute(); err == nil || !strings.Contains(err.Error(), "cannot be combined") {
		t.Fatalf("--new-branch-only --reuse on an existing session: %v", err)
	}
}
