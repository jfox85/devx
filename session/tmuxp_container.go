package session

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// EnsureTmuxSessionInContainer ensures the named tmux session is alive on the
// host tmux server, with every pane running inside the container via docker exec.
//
// The approach:
// 1. Read the project's .tmuxp.yaml to discover window/pane structure and commands
// 2. Create the tmux session directly (no tmuxp) with guard scripts that:
//   - Verify the container is running before each exec
//   - Auto-reconnect when docker exec exits (Ctrl-C, crash, etc.)
//   - Never drop to a host shell — show error + wait instead
//
// 3. Verify post-launch that panes are actually inside the container
//
// The project's .tmuxp.yaml is never modified — we read it as a declarative
// spec and build the tmux session ourselves.
func EnsureTmuxSessionInContainer(sessionName, containerName string, sess *Session) error {
	// Pre-flight: verify the container is running.
	if err := verifyContainerRunning(containerName); err != nil {
		return fmt.Errorf("container %q not running: %w", containerName, err)
	}

	if exec.Command("tmux", "has-session", "-t", "="+sessionName).Run() == nil {
		// Session exists — verify panes are running inside the container.
		if err := verifyPanesInContainer(sessionName, containerName, sess); err == nil {
			return nil // all good
		}
		// Panes are not in the container (host-mode leftover or stale).
		// Kill and recreate.
		_ = exec.Command("tmux", "kill-session", "-t", "="+sessionName).Run()
	}

	if err := createContainerTmuxSession(sessionName, containerName, sess); err != nil {
		return fmt.Errorf("create tmux session: %w", err)
	}

	// Post-launch verification: confirm panes are actually in the container.
	// docker exec takes a moment to start; 3s is enough for the container
	// state check + exec handshake.
	time.Sleep(3 * time.Second)
	if err := verifyPanesInContainer(sessionName, containerName, sess); err != nil {
		// Kill the broken session — do not leave host-mode panes alive.
		_ = exec.Command("tmux", "kill-session", "-t", "="+sessionName).Run()
		return fmt.Errorf("tmux session launched but panes are not inside container: %w", err)
	}

	return nil
}

// verifyContainerRunning checks that the named container exists and is running.
func verifyContainerRunning(containerName string) error {
	out, err := exec.Command("docker", "inspect", "--format", "{{.State.Running}}", containerName).Output()
	if err != nil {
		return fmt.Errorf("docker inspect: %w", err)
	}
	if strings.TrimSpace(string(out)) != "true" {
		return fmt.Errorf("container is not running (state: %s)", strings.TrimSpace(string(out)))
	}
	return nil
}

// verifyPanesInContainer checks that every pane in the tmux session is
// running in a safe state: either actively running docker exec into the
// expected container, or running the guard script (waiting at reconnect
// prompt after a service exit). A pane running an unguarded host shell
// is the security-critical failure case.
func verifyPanesInContainer(sessionName, containerName string, sessions ...*Session) error {
	var sess *Session
	if len(sessions) > 0 {
		sess = sessions[0]
	}
	out, err := exec.Command("tmux", "list-panes", "-s", "-t", "="+sessionName,
		"-F", "#{pane_pid}\t#{pane_id}").Output()
	if err != nil {
		return fmt.Errorf("list panes: %w", err)
	}

	pids := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(pids) == 0 || pids[0] == "" {
		return fmt.Errorf("no panes found")
	}

	guardDir := hostTmuxDir(sessionName)

	// Every pane must be in a safe state:
	// 1. Running docker exec targeting our container, OR
	// 2. Running the guard script (e.g., service exited, waiting at prompt)
	//
	// Unsafe state: a pane shell that's NOT our guard script and NOT running
	// docker exec — this would be a host shell with arbitrary access.
	var dockerExecCount int
	for i, pid := range pids {
		fields := strings.Split(strings.TrimSpace(pid), "\t")
		pid = fields[0]
		pane := ""
		if len(fields) > 1 {
			pane = fields[1]
		}
		if pid == "" {
			continue
		}

		// Check if the pane's command is our guard script.
		psOut, _ := exec.Command("ps", "-o", "command=", "-p", pid).Output()
		cmdLine := strings.TrimSpace(string(psOut))

		isGuardScript := isContainerGuard(cmdLine, guardDir)
		hasDockerExec := paneContainerProcess(pid, containerName, sess, pane, readContainerProcess)

		if hasDockerExec {
			dockerExecCount++
		} else if !isGuardScript {
			// Neither running docker exec nor our guard script — unsafe.
			return fmt.Errorf("pane %d (pid %s, cmd %q) is not running docker exec or guard script for %q",
				i, pid, cmdLine, containerName)
		}
		// Guard script without docker exec child is OK — service may have
		// exited and the pane is at the reconnect prompt.
	}

	// At least one pane must be actively exec'd into the container.
	// This catches the case where ALL panes failed but are at reconnect prompts.
	if dockerExecCount == 0 {
		return fmt.Errorf("no pane is actively running docker exec for %q (all at reconnect prompt)", containerName)
	}

	return nil
}

// Process command lines come from ps, not a shell. Match the executable and
// complete pinned launch prefix rather than substrings in shell/echo arguments.
func isPinnedPiDockerExec(command string, sess *Session, pane string) bool {
	if sess == nil || !regexp.MustCompile(`^[a-f0-9]{64}$`).MatchString(sess.Target.ContainerID) || sess.InstanceID == "" || !regexp.MustCompile(`^%[0-9]+$`).MatchString(pane) || sess.CreatedAt.IsZero() {
		return false
	}
	program, rest, ok := strings.Cut(strings.TrimSpace(command), " ")
	if !ok || filepath.Base(program) != "docker" {
		return false
	}
	prefix := "exec -it --workdir /workspace"
	for _, value := range []string{"TMUX_PANE=" + pane, "DEVX_PI_CHAT_DIR=/tmp/devx-pi-chat-registry", "DEVX_PI_CHAT_WORKTREE=" + sess.Path, "DEVX_PI_CHAT_CONTAINER_ID=" + sess.Target.ContainerID, "DEVX_PI_CHAT_SESSION_INSTANCE=" + sess.InstanceID, "DEVX_PI_CHAT_SESSION_CREATED_AT=" + sess.CreatedAt.Format(time.RFC3339Nano)} {
		prefix += " --env " + value
	}
	prefix += " " + sess.Target.ContainerID + " "
	if !strings.HasPrefix(rest, prefix) {
		return false
	}
	args := strings.Fields(strings.TrimPrefix(rest, prefix))
	return len(args) >= 3 && args[1] == "-e" && args[2] == "/workspace/.devx/pi-chat/bridge-container.mjs"
}
func isContainerGuard(command, dir string) bool {
	program, script, ok := strings.Cut(command, " ")
	if !ok || (filepath.Base(program) != "bash" && filepath.Base(program) != "sh") {
		return false
	}
	return filepath.Dir(script) == dir && strings.HasSuffix(script, ".sh")
}
func readContainerProcess(pid string) (string, []string) {
	out, _ := exec.Command("ps", "-o", "command=", "-p", pid).Output()
	children, _ := exec.Command("pgrep", "-P", pid).Output()
	return strings.TrimSpace(string(out)), strings.Fields(string(children))
}
func paneContainerProcess(pid, containerName string, sess *Session, pane string, read func(string) (string, []string)) bool {
	seen := map[string]bool{}
	count := 0
	var visit func(string, int) bool
	visit = func(current string, depth int) bool {
		if depth > 4 || count >= 64 || seen[current] {
			return false
		}
		seen[current] = true
		count++
		command, children := read(current)
		fields := strings.Fields(command)
		if len(fields) > 0 && filepath.Base(fields[0]) == "docker" && strings.HasPrefix(strings.Join(fields[1:], " "), "exec -it "+containerName+" ") {
			return true
		}
		if isPinnedPiDockerExec(command, sess, pane) {
			return true
		}
		// The pane's shell/guard may parent the wrapper. Further descent is only
		// through an actual devx pi process, never arbitrary host shell commands.
		if depth > 0 && !(len(fields) >= 2 && filepath.Base(fields[0]) == "devx" && fields[1] == "pi") {
			return false
		}
		for _, child := range children {
			if visit(child, depth+1) {
				return true
			}
		}
		return false
	}
	return visit(pid, 0)
}

// tmuxpWindow represents a window parsed from .tmuxp.yaml.
type tmuxpWindow struct {
	Name   string
	Before []string // shell_command_before entries
	Panes  []string // pane commands
}

// parseTmuxpWindows reads the project's .tmuxp.yaml and extracts the window/pane
// structure. Commands are expected to be container-internal (e.g. /workspace paths).
// Any existing docker-exec wrapping is detected and stripped.
func parseTmuxpWindows(worktreePath string) ([]tmuxpWindow, error) {
	tmuxpPath := filepath.Join(worktreePath, ".tmuxp.yaml")
	data, err := os.ReadFile(tmuxpPath)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", tmuxpPath, err)
	}

	var cfg map[string]interface{}
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parse %s: %w", tmuxpPath, err)
	}

	windows, _ := cfg["windows"].([]interface{})
	var result []tmuxpWindow
	for _, w := range windows {
		win, ok := w.(map[string]interface{})
		if !ok {
			continue
		}

		tw := tmuxpWindow{
			Name: stringVal(win, "window_name"),
		}
		if b, ok := win["shell_command_before"]; ok {
			tw.Before = collectStrings(b)
		}

		panes, _ := win["panes"].([]interface{})
		for _, p := range panes {
			switch pane := p.(type) {
			case string:
				tw.Panes = append(tw.Panes, stripDockerWrap(pane))
			case map[string]interface{}:
				if sc, ok := pane["shell_command"].(string); ok {
					tw.Panes = append(tw.Panes, stripDockerWrap(sc))
				} else {
					tw.Panes = append(tw.Panes, "bash -l")
				}
			}
		}
		if len(tw.Panes) == 0 {
			tw.Panes = []string{"bash -l"}
		}
		result = append(result, tw)
	}
	return result, nil
}

// stripDockerWrap removes any docker exec wrapping from a pane command,
// returning the inner command that should run inside the container.
// This handles the corrupted case where .tmuxp.yaml was rewritten in-place
// with single, double, or triple docker exec wrapping.
func stripDockerWrap(cmd string) string {
	// Keep stripping layers of docker exec wrapping until we reach the inner command.
	for i := 0; i < 10; i++ { // safety limit
		inner, ok := extractDockerExecInner(cmd)
		if !ok {
			return cmd
		}
		cmd = inner
	}
	return cmd
}

// extractDockerExecInner tries to extract the inner command from a docker exec wrapper.
// Returns (inner, true) if wrapping was found, (original, false) otherwise.
func extractDockerExecInner(cmd string) (string, bool) {
	// Match patterns like:
	//   docker exec -it <name> bash -lc '<inner>'
	//   bash -c 'while true; do ... docker exec -it <name> bash -lc '<inner>'; ...'
	idx := strings.Index(cmd, "docker exec")
	if idx < 0 {
		return cmd, false
	}

	// Find "bash -lc '" after "docker exec"
	bashIdx := strings.Index(cmd[idx:], "bash -lc '")
	if bashIdx < 0 {
		return cmd, false
	}
	innerStart := idx + bashIdx + len("bash -lc '")

	// Find the matching closing quote, handling ''"'"'' escaping
	inner := unescapeBashSingleQuote(cmd[innerStart:])
	if inner == "" {
		return cmd, false
	}
	return strings.TrimSpace(inner), true
}

// unescapeBashSingleQuote extracts content from a single-quoted bash string,
// handling the '\"'\"' escape pattern for embedded single quotes.
func unescapeBashSingleQuote(s string) string {
	var result strings.Builder
	i := 0
	for i < len(s) {
		if s[i] == '\'' {
			// Check for ''"'"'' pattern (escaped single quote)
			if strings.HasPrefix(s[i:], "'\"'\"'") {
				result.WriteByte('\'')
				i += 5
				continue
			}
			// End of single-quoted string
			return result.String()
		}
		result.WriteByte(s[i])
		i++
	}
	return result.String()
}

func stringVal(m map[string]interface{}, key string) string {
	if v, ok := m[key].(string); ok {
		return v
	}
	return ""
}

// createContainerTmuxSession creates a tmux session on the host where every
// pane runs a guarded docker exec into the container. Uses tmux commands
// directly (not tmuxp) to avoid YAML quoting issues.
func createContainerTmuxSession(sessionName, containerName string, sess *Session) (err error) {
	// Find the worktree path from the container's /workspace mount.
	out, err := exec.Command("docker", "inspect", containerName,
		"--format", `{{range .Mounts}}{{if eq .Destination "/workspace"}}{{.Source}}{{end}}{{end}}`).Output()
	if err != nil {
		return fmt.Errorf("docker inspect %q: %w", containerName, err)
	}
	worktreePath := strings.TrimSpace(string(out))
	if worktreePath == "" {
		return fmt.Errorf("could not find /workspace mount for container %q", containerName)
	}

	windows, err := parseTmuxpWindows(worktreePath)
	if err != nil {
		return fmt.Errorf("parse tmuxp config: %w", err)
	}
	if len(windows) == 0 {
		return fmt.Errorf("no windows found in .tmuxp.yaml")
	}

	// Write guard scripts to a host-side directory. Using script files avoids
	// all the nested quoting issues of passing commands through tmux send-keys.
	guardDir := hostTmuxDir(sessionName)
	if err := os.MkdirAll(guardDir, 0o755); err != nil {
		return err
	}

	// Create the tmux session with the first window.
	firstWin := windows[0]
	firstScript, err := writeGuardScript(guardDir, containerName, "w0-p0", firstWin.Before, firstWin.Panes[0], sess)
	if err != nil {
		return err
	}

	createCmd := exec.Command("tmux", "new-session", "-d",
		"-s", sessionName,
		"-n", firstWin.Name,
		"-c", guardDir,
		"-x", "120", "-y", "40",
		firstScript)
	if output, err := createCmd.CombinedOutput(); err != nil {
		return tmuxError("new-session", err, output)
	}
	// From here the session is this call's own. A half-made one must not stay:
	// the next open could take it for a working one.
	defer func() {
		if err != nil {
			_ = exec.Command("tmux", "kill-session", "-t", "="+sessionName).Run()
		}
	}()

	// Add remaining panes to the first window.
	for j := 1; j < len(firstWin.Panes); j++ {
		script, err := writeGuardScript(guardDir, containerName,
			fmt.Sprintf("w0-p%d", j), firstWin.Before, firstWin.Panes[j], sess)
		if err != nil {
			return err
		}
		splitCmd := exec.Command("tmux", "split-window", "-c", guardDir, "-t", "="+sessionName+":"+firstWin.Name, script)
		if output, err := splitCmd.CombinedOutput(); err != nil {
			return tmuxError("split-window", err, output)
		}
	}
	// Apply tiled layout for the first window.
	_ = exec.Command("tmux", "select-layout", "-t", "="+sessionName+":"+firstWin.Name, "tiled").Run()

	// Add subsequent windows.
	for i := 1; i < len(windows); i++ {
		w := windows[i]
		script, err := writeGuardScript(guardDir, containerName,
			fmt.Sprintf("w%d-p0", i), w.Before, w.Panes[0], sess)
		if err != nil {
			return err
		}
		newWinCmd := exec.Command("tmux", "new-window", "-c", guardDir, "-t", "="+sessionName, "-n", w.Name, script)
		if output, err := newWinCmd.CombinedOutput(); err != nil {
			return tmuxError(fmt.Sprintf("new-window %q", w.Name), err, output)
		}

		for j := 1; j < len(w.Panes); j++ {
			script, err := writeGuardScript(guardDir, containerName,
				fmt.Sprintf("w%d-p%d", i, j), w.Before, w.Panes[j], sess)
			if err != nil {
				return err
			}
			splitCmd := exec.Command("tmux", "split-window", "-c", guardDir, "-t", "="+sessionName+":"+w.Name, script)
			if output, err := splitCmd.CombinedOutput(); err != nil {
				return tmuxError("split-window", err, output)
			}
		}
		_ = exec.Command("tmux", "select-layout", "-t", "="+sessionName+":"+w.Name, "tiled").Run()
	}

	// Select the first window.
	_ = exec.Command("tmux", "select-window", "-t", "="+sessionName+":"+windows[0].Name).Run()

	return nil
}

// writeGuardScript writes a bash script that:
// 1. Checks the container is running before exec'ing
// 2. Runs docker exec with the pane command
// 3. On exit, shows a reconnect prompt instead of dropping to host
//
// Using a script file avoids all nested quoting issues with tmux + bash + docker.
func writeGuardScript(dir, containerName, id string, before []string, cmd string, sessions ...*Session) (string, error) {
	if cmd == "devx pi" || strings.HasPrefix(cmd, "devx pi ") {
		if len(sessions) == 0 || sessions[0] == nil {
			return "", fmt.Errorf("native Pi container pane requires DevX session metadata")
		}
		return writeNativePiGuard(dir, containerName, id, before, cmd, sessions[0])
	}
	// Other agents run inside the container. DevX itself is not installed in
	// session images, so the agy wrapper becomes plain agy there (no DevX
	// session-status hooks or worktree trust inside containers).
	// agy Chat (devx agy chat) is host-only, so containers get the agy TUI
	// with the same options.
	if cmd == "devx agy chat" || strings.HasPrefix(cmd, "devx agy chat ") {
		cmd = "agy" + strings.TrimPrefix(cmd, "devx agy chat")
	} else if cmd == "devx agy" || strings.HasPrefix(cmd, "devx agy ") {
		cmd = strings.TrimPrefix(cmd, "devx ")
	}
	// Group the pane command so its own || or ; (e.g. "codex resume --last ||
	// codex") cannot run when the shell_command_before chain fails.
	parts := append(before, "( "+cmd+" )")
	inner := strings.Join(parts, " && ")

	script := fmt.Sprintf(`#!/bin/bash
# Guard script for container pane — DO NOT run commands outside docker exec.
# If this script exits, the pane shows a reconnect prompt.
set -e
CONTAINER=%q
while true; do
    state=$(docker inspect --format '{{.State.Running}}' "$CONTAINER" 2>/dev/null || echo "missing")
    if [ "$state" != "true" ]; then
        echo ""
        echo "ERROR: Container $CONTAINER is not running (state: $state)"
        echo "Start the container or press Ctrl-C to close this pane."
        echo "Press Enter to retry..."
        read -r
        continue
    fi
    docker exec -it "$CONTAINER" bash -lc %q || true
    echo ""
    echo "=== Container session exited. Press Enter to reconnect, Ctrl-C to close ==="
    read -r
done
`, containerName, inner)

	path := filepath.Join(dir, id+".sh")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		return "", err
	}
	return path, nil
}

// Resolve only the running CLI or its regular sibling when hosted by the
// desktop app. Never execute the desktop GUI with CLI arguments.
var resolveContainerDevx = func() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	candidates := []string{}
	if filepath.Base(exe) == "devx" {
		candidates = append(candidates, exe)
	}
	if filepath.Base(exe) == "devx-desktop" {
		candidates = append(candidates, filepath.Join(filepath.Dir(exe), "devx"))
	}
	if strings.HasSuffix(exe, ".test") {
		if path, err := exec.LookPath("devx"); err == nil {
			candidates = append(candidates, path)
		}
	}
	for _, candidate := range candidates {
		info, err := os.Stat(candidate)
		if err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0 {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("trusted DevX CLI executable unavailable for native Pi container pane")
}

func containerShellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
}
func writeNativePiGuard(dir, containerName, id string, before []string, command string, sess *Session) (string, error) {
	// Prelude commands belong inside the container. Only generated no-op
	// workspace/session setup has an equivalent host wrapper interpretation.
	for _, entry := range before {
		switch strings.TrimSpace(entry) {
		case "cd /workspace", "cd '/workspace'", `cd "/workspace"`, "export SESSION_NAME=" + sess.Name:
		default:
			return "", fmt.Errorf("native Pi container pane cannot preserve shell_command_before %q; use a dedicated devx pi pane with the generated workspace setup", entry)
		}
	}
	if !regexp.MustCompile(`^devx pi(?: [a-zA-Z0-9_./:=,@%+\-]+)*$`).MatchString(command) {
		return "", fmt.Errorf("native Pi container pane requires simple Pi options; shell expressions are unsupported")
	}
	exe, err := resolveContainerDevx()
	if err != nil {
		return "", err
	}
	args := strings.Fields(command)[2:]
	launch := containerShellQuote(exe) + " pi"
	for _, arg := range args {
		launch += " " + containerShellQuote(arg)
	}
	script := fmt.Sprintf(`#!/bin/bash
# Native Pi remains a host wrapper; it verifies and enters the pinned container.
set -e
cd %s
export SESSION_NAME=%s
while true; do
    %s || true
    echo "=== Container Pi exited. Press Enter to reconnect, Ctrl-C to close ==="
    read -r
done
`, containerShellQuote(sess.Path), containerShellQuote(sess.Name), launch)
	path := filepath.Join(dir, id+".sh")
	if err := os.WriteFile(path, []byte(script), 0755); err != nil {
		return "", err
	}
	return path, nil
}

// hostTmuxDir returns the host-side directory for a session's guard scripts.
func hostTmuxDir(sessionName string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		home = os.TempDir()
	}
	// Sanitize session name for use as directory name.
	safe := strings.ReplaceAll(sessionName, "/", "--")
	return filepath.Join(home, ".devx", "tmux", safe)
}

func collectStrings(v interface{}) []string {
	switch val := v.(type) {
	case string:
		return []string{val}
	case []interface{}:
		var out []string
		for _, item := range val {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}
