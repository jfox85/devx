package session

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestParseNativeTmuxLayout_SupportedAndFallback(t *testing.T) {
	dir := t.TempDir()

	// Standard DevX template (like ~/.config/devx/session.yaml.tmpl)
	standard := filepath.Join(dir, "standard.yaml")
	content := `session_name: my-sess
start_directory: /tmp/worktree
suppress_history: false
options:
  base-index: 1
  automatic-rename: "off"
  history-limit: 50000
window_options:
  window-status-format: ' #I:#W '
windows:
  - window_name: pi
    layout: tiled
    shell_command_before:
      - cd /tmp/worktree
      - export SESSION_NAME=my-sess
    panes:
      - 'devx pi -c'
  - window_name: services
    shell_command_before:
      - cd /tmp/worktree
      - export WEB=4001
    panes:
      - echo hi
      - shell_command:
          - echo second
`
	if err := os.WriteFile(standard, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	layout, supported, err := parseNativeTmuxLayout(standard)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !supported || layout == nil {
		t.Fatalf("expected standard template to be supported natively")
	}
	if layout.StartDirectory != "/tmp/worktree" {
		t.Errorf("StartDirectory = %q", layout.StartDirectory)
	}
	if layout.Options["base-index"] != "1" || layout.Options["history-limit"] != "50000" {
		t.Errorf("Options = %+v", layout.Options)
	}
	if len(layout.Windows) != 2 {
		t.Fatalf("Windows len = %d, want 2", len(layout.Windows))
	}
	if layout.Windows[0].Name != "pi" || len(layout.Windows[0].Panes) != 1 || layout.Windows[0].Panes[0].Commands[0] != "devx pi -c" {
		t.Errorf("window 0 = %+v", layout.Windows[0])
	}
	if len(layout.Windows[1].Panes) != 2 || layout.Windows[1].Panes[1].Commands[0] != "echo second" {
		t.Errorf("window 1 = %+v", layout.Windows[1])
	}

	// Unsupported tmuxp-only key (before_script) must trigger fallback.
	exotic := filepath.Join(dir, "exotic.yaml")
	if err := os.WriteFile(exotic, []byte("before_script: ./setup.sh\nwindows:\n  - window_name: a\n    panes:\n      - ls\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, supported, err = parseNativeTmuxLayout(exotic)
	if err != nil {
		t.Fatalf("unexpected error on exotic: %v", err)
	}
	if supported {
		t.Errorf("expected before_script template to fall back to tmuxp")
	}
}

func TestBuildPaneCommandSkipsRedundantCd(t *testing.T) {
	got := buildPaneCommand([]string{"cd /tmp/wt", "export SESSION_NAME=demo"}, []string{"devx pi -c"}, "/tmp/wt", false)
	want := "export SESSION_NAME=demo; devx pi -c"
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}

	// Different directory in cd must be kept.
	got2 := buildPaneCommand([]string{"cd /tmp/wt/frontend", "export PORT=3000"}, []string{"npm run dev"}, "/tmp/wt", true)
	want2 := " cd /tmp/wt/frontend && export PORT=3000; npm run dev"
	if got2 != want2 {
		t.Errorf("got %q, want %q", got2, want2)
	}
}

func TestLaunchNativeTmuxLayoutCleansUpHalfMadeSessionOnOutOfTerminals(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stubs need a POSIX shell")
	}
	bin, worktree := t.TempDir(), t.TempDir()
	alive := filepath.Join(bin, "alive")
	tmuxScript := `#!/bin/sh
case "$1" in
  new-session) touch "` + alive + `" ;;
  new-window) echo "create window failed: fork failed: Device not configured" >&2; exit 1 ;;
  kill-session) rm -f "` + alive + `" ;;
esac
exit 0
`
	if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte(tmuxScript), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+"/usr/bin"+string(os.PathListSeparator)+"/bin")

	cfgPath := filepath.Join(worktree, ".tmuxp.yaml")
	yaml := "windows:\n- window_name: a\n  panes:\n  - echo a\n- window_name: b\n  panes:\n  - echo b\n"
	if err := os.WriteFile(cfgPath, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	layout, ok, err := parseNativeTmuxLayout(cfgPath)
	if err != nil || !ok {
		t.Fatalf("parseNativeTmuxLayout: ok=%v err=%v", ok, err)
	}
	err = launchNativeTmuxLayout(context.Background(), layout, worktree, "demo")
	if !errors.Is(err, ErrOutOfTerminals) {
		t.Fatalf("err = %v, want ErrOutOfTerminals", err)
	}
	if _, statErr := os.Stat(alive); !os.IsNotExist(statErr) {
		t.Fatal("half-made session was not cleaned up")
	}
}

func TestLaunchNativeTmuxLayoutLeavesDuplicateSessionUntouched(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stubs need a POSIX shell")
	}
	bin, worktree := t.TempDir(), t.TempDir()
	alive := filepath.Join(bin, "alive")
	if err := os.WriteFile(alive, []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	tmuxScript := `#!/bin/sh
case "$1" in
  new-session) echo "duplicate session: demo" >&2; exit 1 ;;
  kill-session) rm -f "` + alive + `" ;;
esac
exit 0
`
	if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte(tmuxScript), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+"/usr/bin"+string(os.PathListSeparator)+"/bin")

	cfgPath := filepath.Join(worktree, ".tmuxp.yaml")
	yaml := "windows:\n- window_name: a\n  panes:\n  - echo a\n"
	if err := os.WriteFile(cfgPath, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	layout, ok, err := parseNativeTmuxLayout(cfgPath)
	if err != nil || !ok {
		t.Fatalf("parseNativeTmuxLayout: ok=%v err=%v", ok, err)
	}
	err = launchNativeTmuxLayout(context.Background(), layout, worktree, "demo")
	if err == nil || !strings.Contains(err.Error(), "duplicate session") {
		t.Fatalf("err = %v, want duplicate session error", err)
	}
	if _, statErr := os.Stat(alive); statErr != nil {
		t.Fatal("killed a session this load did not create")
	}
}

func TestLaunchNativeTmuxLayoutDiscoversGlobalBaseIndexWithoutTemplateOption(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stubs need a POSIX shell")
	}
	bin, worktree := t.TempDir(), t.TempDir()
	logFile := filepath.Join(bin, "tmux.log")
	// Simulate a user tmux.conf with global `base-index 1` even though the
	// template omits `options.base-index`: new-session prints "1".
	tmuxScript := `#!/bin/sh
echo "$*" >> "` + logFile + `"
case "$1" in
  new-session) echo "1" ;;
  display-message) echo "%1" ;;
  split-window) echo "%2" ;;
esac
exit 0
`
	if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte(tmuxScript), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+"/usr/bin"+string(os.PathListSeparator)+"/bin")

	cfgPath := filepath.Join(worktree, ".tmuxp.yaml")
	yaml := "windows:\n- window_name: editor\n  layout: tiled\n  panes:\n  - echo first\n  - echo second\n"
	if err := os.WriteFile(cfgPath, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	layout, ok, err := parseNativeTmuxLayout(cfgPath)
	if err != nil || !ok {
		t.Fatalf("parseNativeTmuxLayout: ok=%v err=%v", ok, err)
	}
	if err := launchNativeTmuxLayout(context.Background(), layout, worktree, "demo"); err != nil {
		t.Fatalf("launchNativeTmuxLayout: %v", err)
	}
	data, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatal(err)
	}
	log := string(data)
	if strings.Contains(log, "=demo:0") {
		t.Errorf("targeted nonexistent window 0 when global base-index was 1:\n%s", log)
	}
	if !strings.Contains(log, "split-window -d -t =demo:1") || !strings.Contains(log, "select-window -t =demo:1") {
		t.Errorf("expected window 1 to be targeted:\n%s", log)
	}
}
