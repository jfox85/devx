package session

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"text/template"
	"time"

	"github.com/jfox85/devx/config"
	"github.com/jfox85/devx/deps"
	"gopkg.in/yaml.v3"
)

const DefaultTmuxMouse = "off"
const DefaultTmuxHistoryLimit = 50000

const tmuxpTemplate = `session_name: {{.Name}}
start_directory: {{.Path}}
options:
  mouse: {{defaultTmuxMouse}}
  history-limit: {{defaultTmuxHistoryLimit}}
windows:
  - window_name: editor
    layout: tiled
    shell_command_before:
      - cd {{.Path}}
    panes:
      - echo "Editor window - Session: {{.Name}}"
      - echo "Use your preferred editor here"

  - window_name: backend
    layout: tiled
    shell_command_before:
      - cd {{.Path}}{{range $serviceName, $port := .Ports}}
      - export {{toPortVar $serviceName}}={{$port}}{{end}}{{if .Routes}}{{range $serviceName, $hostname := .Routes}}
      - export {{toHostVar $serviceName}}=https://{{$hostname}}{{end}}{{end}}
      - export SESSION_NAME={{.Name}}
    panes:
      - echo "Backend window - Session: {{.Name}}"
      - echo "Start your backend server here"

  - window_name: frontend
    layout: tiled
    shell_command_before:
      - cd {{.Path}}{{range $serviceName, $port := .Ports}}
      - export {{toPortVar $serviceName}}={{$port}}{{end}}{{if .Routes}}{{range $serviceName, $hostname := .Routes}}
      - export {{toHostVar $serviceName}}=https://{{$hostname}}{{end}}{{end}}
      - export SESSION_NAME={{.Name}}
    panes:
      - echo "Frontend window - Session: {{.Name}}"
      - echo "Start your frontend server here"
`

type TmuxpData struct {
	Name           string
	Path           string
	Ports          map[string]int    // service name -> port number
	Routes         map[string]string // service name -> local hostname (*.localhost)
	ExternalRoutes map[string]string // service name -> external hostname (*.domain.com), if CF configured
	// AgentName and AgentCommand describe the coding agent chosen for the
	// session (see config.Agents). Templates put {{.AgentCommand}} (or
	// {{yamlQuote .AgentCommand}}) in their agent pane instead of a fixed
	// command such as "devx pi -c".
	AgentName    string
	AgentLabel   string
	AgentCommand string
}

// yamlQuote renders s as a single-quoted YAML scalar, safe for any command.
func yamlQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

// GenerateTmuxpConfig creates a .tmuxp.yaml file in the worktree directory.
// projectPath is the root of the project (containing .devx/) and is used to
// find the project-level template. It must be passed explicitly so that config
// lookup is project-path-based rather than relying on os.Getwd(), which is
// unreliable when creating sessions via --project flag or the web UI.
func GenerateTmuxpConfig(worktreePath string, data TmuxpData, projectPath string) error {
	templateContent, err := loadTmuxpTemplate(projectPath)
	if err != nil {
		return fmt.Errorf("failed to load tmuxp template: %w", err)
	}

	// Create template with helper functions
	funcMap := template.FuncMap{
		"toPortVar": func(serviceName string) string {
			// Convert service name to PORT variable name
			// e.g., "ui" -> "UI_PORT", "auth-service" -> "AUTH_SERVICE_PORT"
			upper := strings.ToUpper(serviceName)
			return strings.ReplaceAll(upper, "-", "_") + "_PORT"
		},
		"toHostVar": func(serviceName string) string {
			// Convert service name to HOST variable name
			// e.g., "ui" -> "UI_HOST", "auth-service" -> "AUTH_SERVICE_HOST"
			upper := strings.ToUpper(serviceName)
			return strings.ReplaceAll(upper, "-", "_") + "_HOST"
		},
		"toExternalHostVar": func(serviceName string) string {
			// Convert service name to EXTERNAL_HOST variable name
			// e.g., "frontend" -> "FRONTEND_EXTERNAL_HOST"
			upper := strings.ToUpper(serviceName)
			return strings.ReplaceAll(upper, "-", "_") + "_EXTERNAL_HOST"
		},
		"yamlQuote": yamlQuote,
		"defaultTmuxMouse": func() string {
			return DefaultTmuxMouse
		},
		"defaultTmuxHistoryLimit": func() int {
			return DefaultTmuxHistoryLimit
		},
	}

	if data.AgentCommand == "" {
		data.AgentCommand = config.Agents()[config.DefaultAgentName].Command
		data.AgentName = config.DefaultAgentName
	}

	if data.AgentName != config.DefaultAgentName && !strings.Contains(templateContent, "AgentCommand") {
		fmt.Printf("Warning: the session template has no {{.AgentCommand}} pane, so agent %q is recorded but not started. Add {{yamlQuote .AgentCommand}} to your session.yaml.tmpl (see scripts/migrate-agent-template.py).\n", data.AgentName)
	}

	tmpl, err := template.New("tmuxp").Funcs(funcMap).Parse(templateContent)
	if err != nil {
		return fmt.Errorf("failed to parse tmuxp template: %w", err)
	}

	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return fmt.Errorf("failed to execute tmuxp template: %w", err)
	}

	tmuxpPath := filepath.Join(worktreePath, ".tmuxp.yaml")
	if err := os.WriteFile(tmuxpPath, buf.Bytes(), 0644); err != nil {
		return fmt.Errorf("failed to write .tmuxp.yaml file: %w", err)
	}

	return nil
}

// loadTmuxpTemplate loads the tmuxp template from file, with fallback to embedded template.
// projectPath is used to locate the project-level .devx/session.yaml.tmpl directly,
// avoiding the CWD-based discovery that config.GetTmuxTemplatePath() uses.
func loadTmuxpTemplate(projectPath string) (string, error) {
	// 1. Project-level template: <projectPath>/.devx/session.yaml.tmpl
	if projectPath != "" {
		projectTemplate := filepath.Join(projectPath, ".devx", "session.yaml.tmpl")
		if content, err := os.ReadFile(projectTemplate); err == nil {
			return string(content), nil
		}
	}

	// 2. Global template: ~/.config/devx/session.yaml.tmpl (or configured path)
	globalTemplatePath := config.GetGlobalTmuxTemplatePath()
	if globalTemplatePath != "" {
		if content, err := os.ReadFile(globalTemplatePath); err == nil {
			return string(content), nil
		}
	}

	// 3. Fall back to embedded template
	return tmuxpTemplate, nil
}

// launchTmuxDetached is the shared core of EnsureTmuxSession and
// LaunchTmuxSession. It checks for tmuxp, loads the .tmuxp.yaml in detached
// mode, waits for panes to initialise, and removes a stray index-0 window if
// tmuxp left one behind in addition to the template windows.
//
// tmux -t targets use the "=name" exact-match prefix (tmux 2.6+) so that
// session names containing "/" are not misinterpreted as pane separators.
func launchTmuxDetached(worktreePath, sessionName string) error {
	if _, err := exec.LookPath("tmuxp"); err != nil {
		return fmt.Errorf("tmuxp not found in PATH. %s", deps.TmuxpInstallHint())
	}

	tmuxpConfigPath := filepath.Join(worktreePath, ".tmuxp.yaml")
	if _, err := os.Stat(tmuxpConfigPath); os.IsNotExist(err) {
		return fmt.Errorf("tmuxp config not found at %s", tmuxpConfigPath)
	}

	_ = exec.Command("tmux", "set-option", "-g", "default-size", "120x40").Run()

	cmd := exec.Command("tmuxp", "load", "-d", tmuxpConfigPath, "-s", sessionName)
	cmd.Dir = worktreePath
	if output, err := cmd.CombinedOutput(); err != nil {
		err = tmuxpLoadError(err, output)
		if errors.Is(err, ErrOutOfTerminals) && addedToOwnSession.Match(output) {
			// tmuxp made some of the windows. Left running, that session would
			// pass for a working one. If tmuxp could not make the session at
			// all, one there now belongs to another process: leave it alone.
			_ = exec.Command("tmux", "kill-session", "-t", "="+sessionName).Run()
		}
		return err
	}

	// Give tmuxp time to finish initialising all panes.
	time.Sleep(500 * time.Millisecond)

	removeStrayInitialWindow(sessionName, tmuxpConfigPath)

	return nil
}

// removeStrayInitialWindow kills window 0 only when it is an extra window that
// tmuxp created alongside the template windows. Recent tmuxp versions place the
// template's first window at index 0 when base-index is unset, so killing
// window 0 unconditionally would delete a real window — and the whole session
// when the template declares a single window.
func removeStrayInitialWindow(sessionName, tmuxpConfigPath string) {
	templateWindows, err := countTemplateWindows(tmuxpConfigPath)
	if err != nil {
		return // Can't tell which window is stray; leave the session intact.
	}
	// "=name" forces exact session-name matching so "/" in names is literal.
	out, err := exec.Command("tmux", "list-windows", "-t", "="+sessionName, "-F", "#{window_index}").Output()
	if err != nil {
		return
	}
	indexes := strings.Fields(string(out))
	if shouldKillInitialWindow(indexes, templateWindows) {
		_ = exec.Command("tmux", "kill-window", "-t", "="+sessionName+":0").Run()
	}
}

// shouldKillInitialWindow reports whether window 0 is a stray extra window:
// it must exist and the session must hold more windows than the template
// declares.
func shouldKillInitialWindow(windowIndexes []string, templateWindows int) bool {
	if templateWindows <= 0 || len(windowIndexes) <= templateWindows {
		return false
	}
	for _, idx := range windowIndexes {
		if idx == "0" {
			return true
		}
	}
	return false
}

// countTemplateWindows returns the number of windows declared in a tmuxp config.
func countTemplateWindows(tmuxpConfigPath string) (int, error) {
	content, err := os.ReadFile(tmuxpConfigPath)
	if err != nil {
		return 0, err
	}
	var cfg struct {
		Windows []yaml.Node `yaml:"windows"`
	}
	if err := yaml.Unmarshal(content, &cfg); err != nil {
		return 0, fmt.Errorf("failed to parse tmuxp config: %w", err)
	}
	return len(cfg.Windows), nil
}

// EnsureTmuxSession checks whether the named tmux session is alive and, if
// not, recreates it via tmuxp so the full pane layout and startup commands are
// restored. Called by the web server before attaching ttyd, so sessions
// survive a machine reboot without any manual steps.
func EnsureTmuxSession(sessionName, worktreePath string) error {
	// "=name" forces exact matching so "/" in session names is not treated as a
	// pane separator in tmux target syntax.
	if exec.Command("tmux", "has-session", "-t", "="+sessionName).Run() == nil {
		return nil // already alive
	}
	if err := launchTmuxDetached(worktreePath, sessionName); err != nil {
		return err
	}
	// Verify the session was actually created — tmuxp can exit 0 but fail to
	// create the session if e.g. the template has errors.
	if exec.Command("tmux", "has-session", "-t", "="+sessionName).Run() != nil {
		return fmt.Errorf("tmuxp exited successfully but session %q was not created", sessionName)
	}
	return nil
}

// LaunchTmuxSession launches a tmux session using tmuxp
func LaunchTmuxSession(worktreePath, sessionName string) error {
	// Check if tmux is available (tmuxp check is inside launchTmuxDetached)
	if _, err := exec.LookPath("tmux"); err != nil {
		return fmt.Errorf("tmux not found in PATH")
	}

	// Kill any existing session first
	// "=name" forces exact matching so "/" in session names is not treated as a
	// pane separator in tmux target syntax.
	_ = exec.Command("tmux", "kill-session", "-t", "="+sessionName).Run()

	if err := launchTmuxDetached(worktreePath, sessionName); err != nil {
		return err
	}

	// Attach to the session (switch-client when already inside tmux, attach otherwise)
	cmd := attachOrSwitchCmd(sessionName)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	// Run in the current terminal
	if err := cmd.Run(); err != nil {
		// If attach fails, it might be because we're not in a terminal
		// or the session doesn't exist. Don't treat this as fatal.
		fmt.Printf("Note: Could not attach to tmux session '%s': %v\n", sessionName, err)
		fmt.Printf("You can manually attach with: tmux attach -t %s\n", sessionName)
	}

	return nil
}

// IsTmuxRunning checks if we're already inside a tmux session
func IsTmuxRunning() bool {
	return os.Getenv("TMUX") != ""
}

// attachOrSwitchCmd returns the appropriate tmux command for attaching to a session.
// When already inside tmux, switch-client is used instead of attach to avoid the
// "sessions should be nested with care" error.
func attachOrSwitchCmd(sessionName string) *exec.Cmd {
	if IsTmuxRunning() {
		return exec.Command("tmux", "switch-client", "-t", sessionName)
	}
	return exec.Command("tmux", "attach", "-t", sessionName)
}

// AttachTmuxSession attaches to an existing tmux session
func AttachTmuxSession(sessionName string) error {
	// Check if tmux is available
	if _, err := exec.LookPath("tmux"); err != nil {
		return fmt.Errorf("tmux not found in PATH")
	}

	// Check if session exists ("=name" forces exact matching)
	cmd := exec.Command("tmux", "has-session", "-t", "="+sessionName)
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("tmux session '%s' does not exist", sessionName)
	}

	return AttachReadyTmuxSession(sessionName)
}

// StartReadyTmuxSession starts the terminal handoff and returns a waiter. Callers
// can safely persist open-side effects after this function succeeds.
func StartReadyTmuxSession(sessionName string) (func() error, error) {
	cmd := attachOrSwitchCmd(sessionName)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start tmux attach for session %q: %w", sessionName, err)
	}
	return func() error {
		if err := cmd.Wait(); err != nil {
			return fmt.Errorf("wait for tmux attach to session %q: %w", sessionName, err)
		}
		return nil
	}, nil
}

// AttachReadyTmuxSession performs a complete already-ensured handoff.
func AttachReadyTmuxSession(sessionName string) error {
	wait, err := StartReadyTmuxSession(sessionName)
	if err != nil {
		return err
	}
	return wait()
}
