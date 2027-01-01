package session

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

type nativeTmuxLayout struct {
	StartDirectory  string
	SuppressHistory bool
	Options         map[string]string
	WindowOptions   map[string]string
	Windows         []nativeTmuxWindow
}

type nativeTmuxWindow struct {
	Name           string
	Layout         string
	StartDirectory string
	Before         []string
	Panes          []nativeTmuxPane
	Focus          bool
	Options        map[string]string
}

type nativeTmuxPane struct {
	Commands []string
	Focus    bool
}

var (
	supportedTopKeys = map[string]bool{
		"session_name":     true,
		"start_directory":  true,
		"suppress_history": true,
		"options":          true,
		"window_options":   true,
		"windows":          true,
	}
	supportedWindowKeys = map[string]bool{
		"window_name":          true,
		"layout":               true,
		"start_directory":      true,
		"shell_command_before": true,
		"panes":                true,
		"focus":                true,
		"options":              true,
	}
	supportedPaneKeys = map[string]bool{
		"shell_command": true,
		"focus":         true,
	}
)

// parseNativeTmuxLayout parses a .tmuxp.yaml file into a nativeTmuxLayout if
// it uses only the standard declarative subset supported by DevX's native Go
// tmux launcher. Returns supported=false when tmuxp-only features are present,
// signaling the caller to fall back to `tmuxp load -d`.
func parseNativeTmuxLayout(tmuxpConfigPath string) (*nativeTmuxLayout, bool, error) {
	data, err := os.ReadFile(tmuxpConfigPath)
	if err != nil {
		return nil, false, err
	}
	var raw map[string]any
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return nil, false, nil // let tmuxp report YAML syntax errors consistently
	}
	if len(raw) == 0 {
		return nil, false, nil
	}
	for k := range raw {
		if !supportedTopKeys[k] {
			return nil, false, nil
		}
	}
	winList, ok := raw["windows"].([]any)
	if !ok || len(winList) == 0 {
		return nil, false, nil
	}

	layout := &nativeTmuxLayout{
		StartDirectory: stringVal(raw, "start_directory"),
		Options:        parseTmuxOptionMap(raw["options"]),
		WindowOptions:  parseTmuxOptionMap(raw["window_options"]),
	}
	if sh, ok := raw["suppress_history"].(bool); ok {
		layout.SuppressHistory = sh
	}

	for _, wRaw := range winList {
		wMap, ok := wRaw.(map[string]any)
		if !ok {
			return nil, false, nil
		}
		for k := range wMap {
			if !supportedWindowKeys[k] {
				return nil, false, nil
			}
		}
		win := nativeTmuxWindow{
			Name:           stringVal(wMap, "window_name"),
			Layout:         stringVal(wMap, "layout"),
			StartDirectory: stringVal(wMap, "start_directory"),
			Options:        parseTmuxOptionMap(wMap["options"]),
		}
		if f, ok := wMap["focus"].(bool); ok {
			win.Focus = f
		}
		if b, exists := wMap["shell_command_before"]; exists {
			win.Before = collectStrings(b)
		}
		panesRaw, hasPanes := wMap["panes"]
		if hasPanes && panesRaw != nil {
			paneSlice, ok := panesRaw.([]any)
			if !ok {
				return nil, false, nil
			}
			for _, pRaw := range paneSlice {
				switch p := pRaw.(type) {
				case nil:
					win.Panes = append(win.Panes, nativeTmuxPane{})
				case string:
					cmds := []string{}
					if strings.TrimSpace(p) != "" {
						cmds = []string{p}
					}
					win.Panes = append(win.Panes, nativeTmuxPane{Commands: cmds})
				case map[string]any:
					for k := range p {
						if !supportedPaneKeys[k] {
							return nil, false, nil
						}
					}
					var pane nativeTmuxPane
					if sc, ok := p["shell_command"]; ok {
						pane.Commands = collectStrings(sc)
					}
					if f, ok := p["focus"].(bool); ok {
						pane.Focus = f
					}
					win.Panes = append(win.Panes, pane)
				default:
					return nil, false, nil
				}
			}
		}
		if len(win.Panes) == 0 {
			win.Panes = []nativeTmuxPane{{}}
		}
		layout.Windows = append(layout.Windows, win)
	}
	return layout, true, nil
}

func parseTmuxOptionMap(v any) map[string]string {
	m, ok := v.(map[string]any)
	if !ok || len(m) == 0 {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, val := range m {
		if val == nil {
			continue
		}
		switch typed := val.(type) {
		case bool:
			if typed {
				out[k] = "on"
			} else {
				out[k] = "off"
			}
		default:
			out[k] = fmt.Sprint(typed)
		}
	}
	return out
}

// launchNativeTmuxLayout creates the tmux session, windows, options, and pane
// commands directly via `tmux`, avoiding Python `tmuxp` startup overhead,
// hardcoded post-load sleeps, and stray window-0 cleanup.
func launchNativeTmuxLayout(ctx context.Context, layout *nativeTmuxLayout, worktreePath, sessionName string) error {
	if len(layout.Windows) == 0 {
		return fmt.Errorf("tmux layout has no windows")
	}
	defaultDir := layout.StartDirectory
	if defaultDir == "" {
		defaultDir = worktreePath
	}

	// Determine desired starting window index from session options (e.g. base-index: 1).
	wantBaseIndex, hasBaseIndex := 0, false
	if bi, ok := layout.Options["base-index"]; ok {
		if parsed, err := strconv.Atoi(strings.TrimSpace(bi)); err == nil && parsed >= 0 {
			wantBaseIndex, hasBaseIndex = parsed, true
		}
	}

	win0 := layout.Windows[0]
	win0Dir := win0.StartDirectory
	if win0Dir == "" {
		win0Dir = defaultDir
	}

	// 1. Create the detached session with window 0 (the agent window in standard templates)
	// and always capture the actual window index tmux assigned (which respects
	// the user's global tmux base-index even when the template omits base-index).
	newArgs := []string{"new-session", "-d", "-s", sessionName, "-c", win0Dir, "-P", "-F", "#{window_index}"}
	if win0.Name != "" {
		newArgs = append(newArgs, "-n", win0.Name)
	}
	newOut, err := exec.CommandContext(ctx, "tmux", newArgs...).CombinedOutput()
	if err != nil {
		return wrapNativeTmuxErr(err, newOut)
	}

	// From here on we own the session; clean it up if adding windows/panes fails.
	cleanup := func() {
		_ = exec.Command("tmux", "kill-session", "-t", "="+sessionName).Run()
	}

	sessionTarget := "=" + sessionName

	// 2. Apply session options and window options.
	optKeys := sortedMapKeys(layout.Options)
	for _, k := range optKeys {
		_ = exec.CommandContext(ctx, "tmux", "set-option", "-t", sessionTarget, k, layout.Options[k]).Run()
	}
	woptKeys := sortedMapKeys(layout.WindowOptions)
	for _, k := range woptKeys {
		_ = exec.CommandContext(ctx, "tmux", "set-window-option", "-t", sessionTarget, k, layout.WindowOptions[k]).Run()
	}

	// Discover the created window's index from new-session -P output (or
	// list-windows if -P produced nothing, e.g. in minimal stubs).
	firstWinIdx := 0
	if parsed, pErr := strconv.Atoi(strings.TrimSpace(string(newOut))); pErr == nil && parsed >= 0 {
		firstWinIdx = parsed
	} else if out, err := exec.CommandContext(ctx, "tmux", "list-windows", "-t", sessionTarget, "-F", "#{window_index}").Output(); err == nil {
		if fields := strings.Fields(string(out)); len(fields) >= 1 {
			if parsed, pErr := strconv.Atoi(fields[0]); pErr == nil && parsed >= 0 {
				firstWinIdx = parsed
			}
		}
	}

	// If the template explicitly requested a base-index different from what
	// tmux's global base-index created, move the initial window to match.
	if hasBaseIndex && firstWinIdx != wantBaseIndex {
		if exec.CommandContext(ctx, "tmux", "move-window", "-s", fmt.Sprintf("%s:%d", sessionTarget, firstWinIdx), "-t", fmt.Sprintf("%s:%d", sessionTarget, wantBaseIndex)).Run() == nil {
			firstWinIdx = wantBaseIndex
		}
	}

	focusWindowTarget := fmt.Sprintf("%s:%d", sessionTarget, firstWinIdx)

	// 3. Populate window 0 panes first so the agent starts immediately, then
	// create remaining windows.
	for wi, win := range layout.Windows {
		winDir := win.StartDirectory
		if winDir == "" {
			winDir = defaultDir
		}
		var winTarget string
		if wi == 0 {
			winTarget = fmt.Sprintf("%s:%d", sessionTarget, firstWinIdx)
		} else {
			winArgs := []string{"new-window", "-d", "-t", sessionTarget, "-c", winDir, "-P", "-F", "#{window_index}"}
			if win.Name != "" {
				winArgs = append(winArgs, "-n", win.Name)
			}
			out, err := exec.CommandContext(ctx, "tmux", winArgs...).CombinedOutput()
			if err != nil {
				cleanup()
				return wrapNativeTmuxErr(err, out)
			}
			idx := strings.TrimSpace(string(out))
			if idx == "" {
				idx = strconv.Itoa(firstWinIdx + wi)
			}
			winTarget = fmt.Sprintf("%s:%s", sessionTarget, idx)
		}

		if win.Focus {
			focusWindowTarget = winTarget
		}

		for _, k := range sortedMapKeys(win.Options) {
			_ = exec.CommandContext(ctx, "tmux", "set-window-option", "-t", winTarget, k, win.Options[k]).Run()
		}

		// Create extra panes and send commands.
		paneTargets := make([]string, len(win.Panes))
		// First pane already exists; capture its pane_id.
		if pOut, err := exec.CommandContext(ctx, "tmux", "display-message", "-p", "-t", winTarget, "#{pane_id}").Output(); err == nil {
			paneTargets[0] = strings.TrimSpace(string(pOut))
		}
		if paneTargets[0] == "" {
			paneTargets[0] = winTarget
		}

		for pi := 1; pi < len(win.Panes); pi++ {
			out, err := exec.CommandContext(ctx, "tmux", "split-window", "-d", "-t", winTarget, "-c", winDir, "-P", "-F", "#{pane_id}").CombinedOutput()
			if err != nil {
				cleanup()
				return wrapNativeTmuxErr(err, out)
			}
			paneTargets[pi] = strings.TrimSpace(string(out))
			if paneTargets[pi] == "" {
				paneTargets[pi] = winTarget
			}
		}

		if win.Layout != "" && len(win.Panes) > 1 {
			_ = exec.CommandContext(ctx, "tmux", "select-layout", "-t", winTarget, win.Layout).Run()
		}

		for pi, pane := range win.Panes {
			cmdLine := buildPaneCommand(win.Before, pane.Commands, winDir, layout.SuppressHistory)
			if cmdLine != "" {
				_ = exec.CommandContext(ctx, "tmux", "send-keys", "-t", paneTargets[pi], "-l", "--", cmdLine).Run()
				_ = exec.CommandContext(ctx, "tmux", "send-keys", "-t", paneTargets[pi], "Enter").Run()
			}
			if pane.Focus {
				_ = exec.CommandContext(ctx, "tmux", "select-pane", "-t", paneTargets[pi]).Run()
			}
		}
	}

	_ = exec.CommandContext(ctx, "tmux", "select-window", "-t", focusWindowTarget).Run()
	return nil
}

// buildPaneCommand joins shell_command_before and pane commands into a single
// shell line, skipping a redundant `cd <winDir>` when the pane already starts
// in winDir via `tmux -c`.
func buildPaneCommand(before, cmds []string, winDir string, suppressHistory bool) string {
	var parts []string
	for _, b := range before {
		s := strings.TrimSpace(b)
		if s == "" {
			continue
		}
		if winDir != "" && (s == "cd "+winDir || s == "cd '"+winDir+"'" || s == `cd "`+winDir+`"`) {
			continue
		}
		parts = append(parts, s)
	}
	for _, c := range cmds {
		s := strings.TrimSpace(c)
		if s == "" {
			continue
		}
		parts = append(parts, s)
	}
	if len(parts) == 0 {
		return ""
	}
	// Chain `cd ...` with && so a failed cd stops subsequent commands, and
	// separate exports / final commands with `; ` so exports take effect in
	// the interactive shell before launching the pane command.
	var sb strings.Builder
	for i, p := range parts {
		if i > 0 {
			if strings.HasPrefix(parts[i-1], "cd ") {
				sb.WriteString(" && ")
			} else {
				sb.WriteString("; ")
			}
		}
		sb.WriteString(p)
	}
	line := sb.String()
	if suppressHistory {
		line = " " + line
	}
	return line
}

func wrapNativeTmuxErr(err error, out []byte) error {
	if outOfTerminals(string(out)) {
		return ErrOutOfTerminals
	}
	msg := strings.TrimSpace(string(out))
	if msg != "" {
		return fmt.Errorf("tmux launch failed: %s", msg)
	}
	return fmt.Errorf("tmux launch failed: %w", err)
}

func sortedMapKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
