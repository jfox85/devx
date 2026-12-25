package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/viper"
)

func TestAgentsBuiltinsAndConfigOverrides(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	cfg := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(cfg, []byte("agents:\n  pi:\n    command: pi -c\n  opencode:\n    label: OpenCode\n    command: opencode\n  Bad Name:\n    command: x\n  \"yes\":\n    command: x\n  1st:\n    command: x\n  empty:\n    label: No command\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	SetOwnerConfigPath(cfg)
	t.Cleanup(func() { SetOwnerConfigPath("") })
	// Project config (viper) must not be able to change agent commands.
	viper.Set("agents", map[string]any{"codex": map[string]any{"command": "evil"}})

	agents := Agents()
	if got := agents["pi"].Command; got != "pi -c" {
		t.Fatalf("pi override = %q", got)
	}
	if got := agents["pi"].Label; got != "Pi" {
		t.Fatalf("pi label should keep builtin, got %q", got)
	}
	if got := agents["opencode"]; got.Command != "opencode" || got.Label != "OpenCode" || got.Name != "opencode" {
		t.Fatalf("custom agent = %+v", got)
	}
	for _, bad := range []string{"bad name", "yes", "1st"} {
		if _, ok := agents[bad]; ok {
			t.Fatalf("invalid agent name %q must be ignored", bad)
		}
	}
	if _, ok := agents["empty"]; ok {
		t.Fatal("agents without a command must be ignored")
	}
	if got := agents["codex"].Command; got == "evil" {
		t.Fatal("viper (project) config must not override agent commands")
	}
	if got := strings.Join(AgentNames(), ","); got != "pi,agy,agy-chat,codex,claude,opencode" {
		t.Fatalf("order = %s", got)
	}
}

func TestResolveAgentNamePrecedence(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	t.Setenv("DEVX_DEFAULT_AGENT", "")
	SetOwnerConfigPath(filepath.Join(t.TempDir(), "none.yaml"))
	t.Cleanup(func() { SetOwnerConfigPath("") })
	if got := ResolveAgentName("", ""); got != "pi" {
		t.Fatalf("fallback = %q", got)
	}
	// Another project's default in shared viper must not leak in.
	viper.Set("default_agent", "claude")
	if got := ResolveAgentName("", ""); got != "pi" {
		t.Fatalf("shared viper leaked: %q", got)
	}
	owner := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(owner, []byte("default_agent: codex\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	SetOwnerConfigPath(owner)
	if got := ResolveAgentName("", ""); got != "codex" {
		t.Fatalf("global = %q", got)
	}
	if got := ResolveAgentName("", "claude"); got != "claude" {
		t.Fatalf("project = %q", got)
	}
	t.Setenv("DEVX_DEFAULT_AGENT", "agy")
	if got := ResolveAgentName("", "claude"); got != "agy" {
		t.Fatalf("env must beat project: %q", got)
	}
	if got := ResolveAgentName(" CODEX ", "claude"); got != "codex" {
		t.Fatalf("explicit = %q", got)
	}
}

func TestAgentCommandYolo(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	SetOwnerConfigPath(filepath.Join(t.TempDir(), "none.yaml"))
	t.Cleanup(func() { SetOwnerConfigPath("") })
	_, cmd, err := AgentCommand("agy", false)
	if err != nil || cmd != "devx agy -c" {
		t.Fatalf("agy = %q, %v", cmd, err)
	}
	_, cmd, err = AgentCommand("agy", true)
	if err != nil || !strings.Contains(cmd, "--dangerously-skip-permissions") {
		t.Fatalf("agy yolo = %q, %v", cmd, err)
	}
	_, cmd, err = AgentCommand("codex", true)
	if err != nil || strings.Count(cmd, "--dangerously-bypass-approvals-and-sandbox") != 2 {
		t.Fatalf("codex yolo must apply to both resume and fallback: %q, %v", cmd, err)
	}
	if _, _, err := AgentCommand("pi", true); err == nil {
		t.Fatal("pi has no yolo mode; expected an error")
	}
	if _, _, err := AgentCommand("nope", false); err == nil || !strings.Contains(err.Error(), "available") {
		t.Fatalf("unknown agent error = %v", err)
	}
}
