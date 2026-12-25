package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestShouldKillInitialWindow(t *testing.T) {
	tests := []struct {
		name            string
		indexes         []string
		templateWindows int
		want            bool
	}{
		{"single template window at index 0", []string{"0"}, 1, false},
		{"template windows start at 0", []string{"0", "1", "2"}, 3, false},
		{"template windows start at 1", []string{"1", "2"}, 2, false},
		{"stray window 0 before template windows", []string{"0", "1", "2"}, 2, true},
		{"extra window but none at index 0", []string{"1", "2", "3"}, 2, false},
		{"unknown template window count", []string{"0", "1"}, 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := shouldKillInitialWindow(tt.indexes, tt.templateWindows); got != tt.want {
				t.Errorf("shouldKillInitialWindow(%v, %d) = %v, want %v", tt.indexes, tt.templateWindows, got, tt.want)
			}
		})
	}
}

func TestCountTemplateWindows(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".tmuxp.yaml")
	config := "session_name: s\nwindows:\n  - window_name: a\n    panes: [bash]\n  - window_name: b\n    panes: [bash]\n"
	if err := os.WriteFile(path, []byte(config), 0644); err != nil {
		t.Fatal(err)
	}
	got, err := countTemplateWindows(path)
	if err != nil {
		t.Fatalf("countTemplateWindows: %v", err)
	}
	if got != 2 {
		t.Errorf("countTemplateWindows = %d, want 2", got)
	}
}

func TestGenerateTmuxpConfig(t *testing.T) {
	// Create temp directory
	tmpDir, err := os.MkdirTemp("", "devx-tmuxp-test-*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	// Ensure we use the default template by temporarily unsetting any custom template
	oldTemplate := os.Getenv("DEVX_TMUXP_TEMPLATE")
	os.Unsetenv("DEVX_TMUXP_TEMPLATE")
	defer func() {
		if oldTemplate != "" {
			os.Setenv("DEVX_TMUXP_TEMPLATE", oldTemplate)
		}
	}()
	// Prevent host-global templates from affecting this test.
	t.Setenv("HOME", tmpDir)
	t.Setenv("USERPROFILE", tmpDir) // os.UserHomeDir reads USERPROFILE on Windows

	// Test data
	data := TmuxpData{
		Name:  "test-session",
		Path:  tmpDir,
		Ports: map[string]int{"ui": 3000, "api": 3001},
	}

	// Generate config
	if err := GenerateTmuxpConfig(tmpDir, data, ""); err != nil {
		t.Fatalf("failed to generate tmuxp config: %v", err)
	}

	// Read generated file
	configPath := filepath.Join(tmpDir, ".tmuxp.yaml")
	content, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("failed to read generated config: %v", err)
	}

	configStr := string(content)

	// Debug: print the generated config
	t.Logf("Generated config:\n%s", configStr)

	// Verify session name (account for custom template that may prefix the name)
	if !strings.Contains(configStr, "session_name: DevX - test-session") && !strings.Contains(configStr, "session_name: test-session") {
		t.Error("config should contain session name")
	}

	// Verify start directory
	if !strings.Contains(configStr, "start_directory: "+tmpDir) {
		t.Error("config should contain start directory")
	}

	// Verify default mobile-friendly tmux options are present.
	if !strings.Contains(configStr, "mouse: off") {
		t.Error("config should disable tmux mouse mode by default")
	}
	if !strings.Contains(configStr, "history-limit: 50000") {
		t.Error("config should set a generous history limit")
	}

	// Verify at least one window exists
	if !strings.Contains(configStr, "windows:") {
		t.Error("config should contain windows section")
	}

	// Verify at least editor window exists (common to all templates)
	if !strings.Contains(configStr, "window_name: editor") {
		t.Error("config should contain editor window")
	}

	// Verify ports are referenced in some way (could be as env vars or inline)
	if !strings.Contains(configStr, "3000") {
		t.Error("config should reference UI port (3000)")
	}
	if !strings.Contains(configStr, "3001") {
		t.Error("config should reference API port (3001)")
	}

	// Verify session name env var
	if !strings.Contains(configStr, "SESSION_NAME=test-session") {
		t.Error("config should contain session name env var")
	}
}

func TestIsTmuxRunning(t *testing.T) {
	// Save original TMUX env var
	originalTmux := os.Getenv("TMUX")
	defer os.Setenv("TMUX", originalTmux)

	// Test when not in tmux
	os.Unsetenv("TMUX")
	if IsTmuxRunning() {
		t.Error("should return false when TMUX env var is not set")
	}

	// Test when in tmux
	os.Setenv("TMUX", "/tmp/tmux-123/default,456,0")
	if !IsTmuxRunning() {
		t.Error("should return true when TMUX env var is set")
	}
}

func TestLoadTmuxpTemplateFromFile(t *testing.T) {
	// Create temp directory for custom template and project
	tmpDir, err := os.MkdirTemp("", "devx-template-test-*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	// Create a project directory that will be used as the working directory
	projectDir := filepath.Join(tmpDir, "project")
	if err := os.MkdirAll(projectDir, 0755); err != nil {
		t.Fatalf("failed to create project dir: %v", err)
	}

	// Create .devx directory in the project to make it a devx project
	devxDir := filepath.Join(projectDir, ".devx")
	if err := os.MkdirAll(devxDir, 0755); err != nil {
		t.Fatalf("failed to create .devx dir: %v", err)
	}

	// Create custom template in the project's .devx directory
	customTemplate := `session_name: {{.Name}}
custom: true
windows:
  - window_name: custom_window
    panes:
      - echo "Custom template loaded for {{.Name}}"
`

	templatePath := filepath.Join(devxDir, "session.yaml.tmpl")
	if err := os.WriteFile(templatePath, []byte(customTemplate), 0644); err != nil {
		t.Fatalf("failed to write custom template: %v", err)
	}

	// Test data
	data := TmuxpData{
		Name:  "test-custom",
		Path:  projectDir,
		Ports: map[string]int{"ui": 3000, "api": 3001},
	}

	// Generate config — pass projectDir explicitly so template lookup doesn't depend on CWD
	if err := GenerateTmuxpConfig(projectDir, data, projectDir); err != nil {
		t.Fatalf("failed to generate tmuxp config: %v", err)
	}

	// Read generated file
	configPath := filepath.Join(projectDir, ".tmuxp.yaml")
	content, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("failed to read generated config: %v", err)
	}

	configStr := string(content)

	// Verify custom template was used
	if !strings.Contains(configStr, "custom: true") {
		t.Error("custom template should contain 'custom: true'")
	}

	if !strings.Contains(configStr, "custom_window") {
		t.Error("custom template should contain custom_window")
	}

	if !strings.Contains(configStr, "Custom template loaded for test-custom") {
		t.Error("custom template should contain rendered custom text")
	}
}

func TestGenerateTmuxpConfigAgentCommand(t *testing.T) {
	projectDir := t.TempDir()
	t.Setenv("HOME", projectDir)
	t.Setenv("USERPROFILE", projectDir)
	if err := os.MkdirAll(filepath.Join(projectDir, ".devx"), 0o755); err != nil {
		t.Fatal(err)
	}
	tmpl := "session_name: {{.Name}}\nwindows:\n  - window_name: {{.AgentName}}\n    panes:\n      - {{yamlQuote .AgentCommand}}\n      - {{.AgentCommand}}\n"
	if err := os.WriteFile(filepath.Join(projectDir, ".devx", "session.yaml.tmpl"), []byte(tmpl), 0o644); err != nil {
		t.Fatal(err)
	}

	render := func(data TmuxpData) string {
		t.Helper()
		if err := GenerateTmuxpConfig(projectDir, data, projectDir); err != nil {
			t.Fatal(err)
		}
		content, err := os.ReadFile(filepath.Join(projectDir, ".tmuxp.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		return string(content)
	}

	got := render(TmuxpData{Name: "s1", Path: projectDir, AgentName: "codex", AgentCommand: "codex resume --last || codex"})
	if !strings.Contains(got, "window_name: codex") || !strings.Contains(got, "- 'codex resume --last || codex'") {
		t.Fatalf("agent command not rendered:\n%s", got)
	}

	// An agent command with a quote must stay one valid YAML scalar.
	got = render(TmuxpData{Name: "s1", Path: projectDir, AgentName: "x", AgentCommand: "say 'hi'"})
	if !strings.Contains(got, "- 'say ''hi'''") {
		t.Fatalf("quote not escaped:\n%s", got)
	}

	// Callers that set no agent (older code paths) get the default agent.
	got = render(TmuxpData{Name: "s1", Path: projectDir})
	if !strings.Contains(got, "window_name: pi") || !strings.Contains(got, "- 'devx pi -c'") {
		t.Fatalf("default agent not applied:\n%s", got)
	}
}
