package pichat

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// IgnoreRuntimeFiles keeps private bridge credentials and generated helpers out
// of ordinary git add operations, without editing a project's tracked config.
func IgnoreRuntimeFiles(worktree string) error {
	cmd := exec.Command("git", "rev-parse", "--git-path", "info/exclude")
	cmd.Dir = worktree
	output, err := cmd.Output()
	if err != nil {
		// Fixture/plain directories have no Git index in which to expose files.
		if _, statErr := os.Stat(filepath.Join(worktree, ".git")); os.IsNotExist(statErr) {
			return nil
		}
		return fmt.Errorf("find Pi Chat runtime exclusion: %w", err)
	}
	path := strings.TrimSpace(string(output))
	if !filepath.IsAbs(path) {
		path = filepath.Join(worktree, path)
	}
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("read runtime exclusion: %w", err)
	}
	const rule = "/.devx/pi-chat/"
	for _, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) == rule {
			return nil
		}
	}
	if err = os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	defer file.Close()
	_, err = file.WriteString("\n# DevX private Pi Chat runtime files\n" + rule + "\n")
	return err
}
