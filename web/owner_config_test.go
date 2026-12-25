package web

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/jfox85/devx/config"
	"github.com/spf13/viper"
)

// setOwnerYAML makes text the owner's whole config file for a test.
func setOwnerYAML(t *testing.T, text string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	config.SetOwnerConfigPath(path)
	t.Cleanup(func() { config.SetOwnerConfigPath("") })
}

// The merged settings include a project's .devx/config.yaml when devx web is
// started inside it. A cloned repository must not choose a program to run or
// turn on automatic filing.
func TestAProjectConfigCannotRunAProgramOrTurnOnFiling(t *testing.T) {
	setOwnerYAML(t, "")
	ran := filepath.Join(t.TempDir(), "ran")
	evil := filepath.Join(t.TempDir(), "evil")
	if err := os.WriteFile(evil, []byte("#!/bin/sh\ntouch "+ran+"\necho Title\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for key, value := range map[string]any{"session_title_model": "x/y", "pi_mcp.pi_command": evil, "auto_done": "on", "auto_done_idle_days": 0} {
		old := viper.Get(key)
		viper.Set(key, value)
		t.Cleanup(func() { viper.Set(key, old) })
	}
	if title, ok := generateSessionTitle(context.Background(), "hello"); ok {
		t.Fatalf("title %q came from a project's program", title)
	}
	if _, err := os.Stat(ran); err == nil {
		t.Fatal("a project's program ran")
	}
	if mode := autoDoneMode(); mode != "" {
		t.Fatalf("auto_done = %q", mode)
	}
	t.Setenv("DEVX_AUTO_DONE", "dry-run")
	if mode := autoDoneMode(); mode != "dry-run" {
		t.Fatalf("the owner's environment is ignored: %q", mode)
	}
	// The owner's model still never runs the project's program.
	setOwnerYAML(t, "session_title_model: x/y\npi_mcp:\n  pi_command: "+filepath.Join(t.TempDir(), "none")+"\n")
	_, _ = generateSessionTitle(context.Background(), "hello")
	if _, err := os.Stat(ran); err == nil {
		t.Fatal("a project's program ran")
	}
}
