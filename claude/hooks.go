package claude

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type ClaudeSettings struct {
	Permissions *Permissions `json:"permissions,omitempty"`
	Hooks       *Hooks       `json:"hooks,omitempty"`
}

type Permissions struct {
	Allow []string `json:"allow,omitempty"`
	Deny  []string `json:"deny,omitempty"`
	Ask   []string `json:"ask,omitempty"`
}

type Hooks struct {
	Stop             []HookGroup `json:"Stop,omitempty"`
	Notification     []HookGroup `json:"Notification,omitempty"`
	UserPromptSubmit []HookGroup `json:"UserPromptSubmit,omitempty"`
}

type HookGroup struct {
	Hooks []Hook `json:"hooks"`
}

type Hook struct {
	Type    string `json:"type"`
	Command string `json:"command"`
}

type InstallResult struct {
	Created       bool
	Updated       bool
	AlreadyExists bool
	BackupCreated bool
	BackupPath    string
	Message       string
}

// The session name is quoted and passed after "--", so a name with spaces or
// a leading dash can never be read as extra words or flags.
const (
	stopHookCommand         = `devx session flag --force -- "$SESSION_NAME" 'Claude Done'`
	notificationHookCommand = `devx session flag --force -- "$SESSION_NAME" 'Claude is waiting for your input'`
	// promptHookCommand reports the start of a turn, so the session shows as
	// working and the flag from the previous turn is cleared.
	promptHookCommand = `devx session flag --working -- "$SESSION_NAME"`
)

// devxHookCommands are the hook commands DevX installs or has installed.
// Only an exact match is DevX's: a command the owner wrote that merely starts
// the same way (say, with "&& afplay ding.aiff" on the end) is theirs.
var devxHookCommands = map[string]bool{
	stopHookCommand:         true,
	notificationHookCommand: true,
	promptHookCommand:       true,
	// Earlier forms, before the session name was quoted.
	"devx session flag --force $SESSION_NAME 'Claude Done'":                      true,
	"devx session flag --force $SESSION_NAME 'Claude is waiting for your input'": true,
	"devx session flag $SESSION_NAME --working":                                  true,
}

func commandHook(command string) []HookGroup {
	return []HookGroup{{Hooks: []Hook{{Type: "command", Command: command}}}}
}

// hasDevxHook reports whether groups contain exactly this DevX command and no
// other DevX hook, whatever else the owner has there.
func hasDevxHook(groups []HookGroup, command string) bool {
	found := 0
	for _, group := range groups {
		for _, hook := range group.Hooks {
			switch {
			case hook.Type == "command" && hook.Command == command:
				found++
			case devxHookCommands[hook.Command]:
				return false
			}
		}
	}
	return found == 1
}

// jsonObject is a JSON object that keeps its keys in order and its values as
// written. The settings file belongs to the owner and holds far more than
// DevX's hooks (other hook events, matchers, timeouts, env, permissions and
// whatever Claude Code adds next), so it is edited in this form: everything
// DevX does not set is written back as it was read.
type jsonObject struct {
	keys   []string
	values map[string]json.RawMessage
}

func parseJSONObject(data []byte) (*jsonObject, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	if tok, err := dec.Token(); err != nil {
		return nil, err
	} else if tok != json.Delim('{') {
		return nil, fmt.Errorf("expected a JSON object")
	}
	obj := &jsonObject{values: map[string]json.RawMessage{}}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, _ := tok.(string)
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return nil, err
		}
		obj.set(key, value)
	}
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	if dec.More() {
		return nil, fmt.Errorf("unexpected text after the JSON object")
	}
	return obj, nil
}

func (o *jsonObject) set(key string, value json.RawMessage) {
	if _, exists := o.values[key]; !exists {
		o.keys = append(o.keys, key)
	}
	o.values[key] = value
}

func (o *jsonObject) MarshalJSON() ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, key := range o.keys {
		if i > 0 {
			buf.WriteByte(',')
		}
		name, err := marshalJSON(key)
		if err != nil {
			return nil, err
		}
		buf.Write(name)
		buf.WriteByte(':')
		buf.Write(o.values[key])
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

// marshalJSON encodes without rewriting <, > and & as \u escapes, so shell
// commands in the file stay readable.
func marshalJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

// withDevxHook returns the groups of one hook event with DevX's hook set to
// command. Hooks the owner added are kept as written, in place; a DevX hook
// already there, in any form, is replaced rather than duplicated. DevX's hook
// gets a group of its own, so it never ends up behind an owner's matcher.
func withDevxHook(event string, raw json.RawMessage, command string) (json.RawMessage, error) {
	var groups []json.RawMessage
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &groups); err != nil {
			return nil, fmt.Errorf("hooks.%s is not a list", event)
		}
	}
	kept := make([]json.RawMessage, 0, len(groups)+1)
	for _, rawGroup := range groups {
		group, err := parseJSONObject(rawGroup)
		if err != nil {
			return nil, fmt.Errorf("a hooks.%s entry is not an object", event)
		}
		rawHooks, ok := group.values["hooks"]
		if !ok {
			kept = append(kept, rawGroup)
			continue
		}
		var hooks []json.RawMessage
		if err := json.Unmarshal(rawHooks, &hooks); err != nil {
			return nil, fmt.Errorf("a hooks.%s entry has hooks that are not a list", event)
		}
		remaining := make([]json.RawMessage, 0, len(hooks))
		for _, rawHook := range hooks {
			var hook Hook
			if err := json.Unmarshal(rawHook, &hook); err == nil && devxHookCommands[hook.Command] {
				continue
			}
			remaining = append(remaining, rawHook)
		}
		switch {
		case len(remaining) == len(hooks):
			kept = append(kept, rawGroup)
		case len(remaining) > 0:
			encoded, err := marshalJSON(remaining)
			if err != nil {
				return nil, err
			}
			group.set("hooks", encoded)
			encoded, err = marshalJSON(group)
			if err != nil {
				return nil, err
			}
			kept = append(kept, encoded)
		}
	}
	own, err := marshalJSON(commandHook(command)[0])
	if err != nil {
		return nil, err
	}
	return marshalJSON(append(kept, own))
}

// settingsWithHooks returns the settings file's contents with DevX's three
// hooks installed and everything else as it was. existing may be empty.
func settingsWithHooks(existing []byte) ([]byte, error) {
	settings := &jsonObject{values: map[string]json.RawMessage{}}
	if len(bytes.TrimSpace(existing)) > 0 {
		var err error
		if settings, err = parseJSONObject(existing); err != nil {
			return nil, fmt.Errorf("failed to parse existing settings: %w", err)
		}
	}
	hooks := &jsonObject{values: map[string]json.RawMessage{}}
	if raw, ok := settings.values["hooks"]; ok && string(raw) != "null" {
		var err error
		if hooks, err = parseJSONObject(raw); err != nil {
			return nil, fmt.Errorf("failed to parse existing settings: hooks is not an object")
		}
	}
	for _, hook := range []struct{ event, command string }{
		{"Stop", stopHookCommand},
		{"Notification", notificationHookCommand},
		{"UserPromptSubmit", promptHookCommand},
	} {
		groups, err := withDevxHook(hook.event, hooks.values[hook.event], hook.command)
		if err != nil {
			return nil, fmt.Errorf("failed to parse existing settings: %w", err)
		}
		hooks.set(hook.event, groups)
	}
	encoded, err := marshalJSON(hooks)
	if err != nil {
		return nil, err
	}
	settings.set("hooks", encoded)
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(settings); err != nil {
		return nil, fmt.Errorf("failed to marshal settings: %w", err)
	}
	return out.Bytes(), nil
}

func InstallHooks(projectPath string, force bool, createBackup bool) (*InstallResult, error) {
	claudeDir := filepath.Join(projectPath, ".claude")
	settingsPath := filepath.Join(claudeDir, "settings.local.json")

	result := &InstallResult{}

	// Check if .claude directory exists
	if _, err := os.Stat(claudeDir); os.IsNotExist(err) {
		// Create .claude directory
		if err := os.MkdirAll(claudeDir, 0755); err != nil {
			return nil, fmt.Errorf("failed to create .claude directory: %w", err)
		}
		result.Created = true
	}

	// Read the settings file, if there is one.
	var existing []byte
	if _, err := os.Stat(settingsPath); err == nil {
		existing, err = os.ReadFile(settingsPath)
		if err != nil {
			return nil, fmt.Errorf("failed to read existing settings: %w", err)
		}
		var current ClaudeSettings
		if err := json.Unmarshal(existing, &current); err != nil {
			return nil, fmt.Errorf("failed to parse existing settings: %w", err)
		}
		// Check if hooks already exist and match our expected commands
		if current.Hooks != nil && hooksMatch(current.Hooks) && !force {
			result.AlreadyExists = true
			result.Message = "Claude hooks are already installed and match expected configuration"
			return result, nil
		}
	} else {
		result.Created = true
	}

	// Work out the new contents before touching anything, so settings in a
	// shape DevX does not understand are refused rather than overwritten.
	data, err := settingsWithHooks(existing)
	if err != nil {
		return nil, err
	}

	if existing != nil {
		// Create backup if requested
		if createBackup {
			backupPath := fmt.Sprintf("%s.backup.%d", settingsPath, time.Now().Unix())
			if err := copyFile(settingsPath, backupPath); err != nil {
				return nil, fmt.Errorf("failed to create backup: %w", err)
			}
			result.BackupCreated = true
			result.BackupPath = backupPath
		}
		result.Updated = true
	}

	// Write atomically
	tempPath := settingsPath + ".tmp"
	if err := os.WriteFile(tempPath, data, 0644); err != nil {
		return nil, fmt.Errorf("failed to write temp file: %w", err)
	}

	if err := os.Rename(tempPath, settingsPath); err != nil {
		os.Remove(tempPath) // Clean up temp file
		return nil, fmt.Errorf("failed to rename temp file: %w", err)
	}

	if result.Created {
		result.Message = "Claude hooks installed successfully"
	} else if result.Updated {
		result.Message = "Claude hooks updated successfully"
	}

	return result, nil
}

func CheckHooksStatus(projectPath string) (bool, error) {
	settingsPath := filepath.Join(projectPath, ".claude", "settings.local.json")

	// Check if settings file exists
	if _, err := os.Stat(settingsPath); os.IsNotExist(err) {
		return false, nil
	}

	// Read and parse the settings
	data, err := os.ReadFile(settingsPath)
	if err != nil {
		return false, fmt.Errorf("failed to read settings file: %w", err)
	}

	var settings ClaudeSettings
	if err := json.Unmarshal(data, &settings); err != nil {
		return false, fmt.Errorf("failed to parse settings file: %w", err)
	}

	// Check if hooks match our expected configuration
	return settings.Hooks != nil && hooksMatch(settings.Hooks), nil
}

// hooksMatch reports whether all three DevX hooks are installed in their
// current form. Settings written by an older devx (no turn-start hook, or the
// session name unquoted) do not match, so init-hooks offers to update them.
func hooksMatch(hooks *Hooks) bool {
	return hasDevxHook(hooks.Stop, stopHookCommand) &&
		hasDevxHook(hooks.Notification, notificationHookCommand) &&
		hasDevxHook(hooks.UserPromptSubmit, promptHookCommand)
}

func copyFile(src, dst string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, data, 0644)
}

func PreviewChanges(projectPath string) (string, error) {
	claudeDir := filepath.Join(projectPath, ".claude")
	settingsPath := filepath.Join(claudeDir, "settings.local.json")

	var result strings.Builder

	// Check current state
	if _, err := os.Stat(claudeDir); os.IsNotExist(err) {
		result.WriteString("Will create: .claude/\n")
		result.WriteString("Will create: .claude/settings.local.json\n\n")
		result.WriteString("New file contents:\n")
	} else if _, err := os.Stat(settingsPath); os.IsNotExist(err) {
		result.WriteString("Will create: .claude/settings.local.json\n\n")
		result.WriteString("New file contents:\n")
	} else {
		result.WriteString("Will update: .claude/settings.local.json\n")
		result.WriteString("Will create: backup file\n\n")
		result.WriteString("Updated file contents:\n")
	}

	// Show exactly what the file will contain: the owner's settings with
	// DevX's hooks added.
	var existing []byte
	if current, err := os.ReadFile(settingsPath); err == nil {
		existing = current
	}
	data, err := settingsWithHooks(existing)
	if err != nil {
		return "", err
	}

	result.WriteString("```json\n")
	result.WriteString(strings.TrimRight(string(data), "\n"))
	result.WriteString("\n```\n")

	return result.String(), nil
}
