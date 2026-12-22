// Package agy integrates the Antigravity CLI (agy) with DevX sessions: it
// installs lifecycle hooks that report turn state as session attention flags
// and builds the launch options DevX uses for agy panes.
package agy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// HookName is the named entry DevX owns in an agy hooks.json file.
const HookName = "devx-session-status"

// Attention reasons DevX sets for agy sessions. Clearing only removes a flag
// whose reason is one of these, so agy never clears another tool's flag.
const (
	ReasonWaiting  = "agy is waiting for your input"
	ReasonQuestion = "agy has a question for you"
	ReasonError    = "agy stopped with an error"
	// ReasonPermission is set by the agy Chat bridge, not an agy hook: agy has
	// no hook for permission prompts, but the bridge receives them over ACP.
	ReasonPermission = "agy needs your permission"
)

// Synthetic events the agy Chat bridge sends through devx agy hook while a
// permission request waits in the DevX Chat. agy itself never sends them.
const (
	EventPermissionWaiting = "DevxPermissionWaiting"
	EventPermissionSettled = "DevxPermissionSettled"
)

// HookEvent is the subset of agy's hook stdin payload DevX reads. agy sends
// camelCase protojson; unknown fields are ignored.
type HookEvent struct {
	HookEventName      string `json:"hookEventName"`
	ConversationID     string `json:"conversationId"`
	RootConversationID string `json:"rootConversationId"`
	InvocationNum      *int   `json:"invocationNum"`
	TerminationReason  string `json:"terminationReason"`
	FullyIdle          *bool  `json:"fullyIdle"`
	Error              string `json:"error"`
	ToolCall           *struct {
		Name string `json:"name"`
	} `json:"toolCall"`
}

// Action is what a hook event means for the session's attention flag and its
// working state. Working means agy started or resumed a turn; Idle means it
// stopped without needing the user.
type Action struct {
	Set     bool
	Clear   bool
	Working bool
	Idle    bool
	Reason  string
}

// Decide maps an agy hook event to a session attention change. It returns a
// zero Action when the flag should be left alone.
func Decide(ev HookEvent) Action {
	// Subagents run their own execution loops and fire Stop as they finish.
	// Only the root conversation reflects whether the user is needed.
	if ev.RootConversationID != "" && ev.ConversationID != "" && ev.RootConversationID != ev.ConversationID {
		return Action{}
	}
	switch ev.HookEventName {
	case EventPermissionWaiting:
		return Action{Set: true, Reason: ReasonPermission}
	case EventPermissionSettled:
		// The prompt was answered and agy carries on with the turn.
		return Action{Clear: true, Working: true}
	case "SessionStart":
		return Action{Clear: true, Idle: true}
	case "PreInvocation":
		// Fires before every model call; invocation 0 starts a user turn.
		if ev.InvocationNum == nil || *ev.InvocationNum == 0 {
			return Action{Clear: true, Working: true}
		}
	case "PreToolUse":
		if ev.ToolCall != nil && ev.ToolCall.Name == "ask_question" {
			return Action{Set: true, Reason: ReasonQuestion}
		}
	case "PostToolUse":
		if ev.ToolCall != nil && ev.ToolCall.Name == "ask_question" {
			return Action{Clear: true, Working: true}
		}
	case "Stop":
		if ev.FullyIdle != nil && !*ev.FullyIdle {
			// Background tasks or subagents are still running; agy keeps going.
			return Action{}
		}
		switch ev.TerminationReason {
		case "USER_CANCELED":
			// The user is at the terminal; no need to call them back.
			return Action{Idle: true}
		case "ERROR", "MAX_INVOCATIONS", "MAX_FORCED_INVOCATIONS", "MAX_TOKEN_BUDGET_EXCEEDED":
			return Action{Set: true, Reason: ReasonError}
		default:
			return Action{Set: true, Reason: ReasonWaiting}
		}
	}
	return Action{}
}

// OwnsReason reports whether reason is a flag set by the agy integration.
func OwnsReason(reason string) bool {
	switch reason {
	case ReasonWaiting, ReasonQuestion, ReasonError, ReasonPermission:
		return true
	}
	return false
}

type hookHandler struct {
	Type    string `json:"type,omitempty"`
	Command string `json:"command"`
	Timeout int    `json:"timeout,omitempty"`
}

type hookGroup struct {
	Matcher string        `json:"matcher"`
	Hooks   []hookHandler `json:"hooks"`
}

type hookSpec struct {
	SessionStart  []hookHandler `json:"SessionStart"`
	PreInvocation []hookHandler `json:"PreInvocation"`
	Stop          []hookHandler `json:"Stop"`
	PreToolUse    []hookGroup   `json:"PreToolUse"`
	PostToolUse   []hookGroup   `json:"PostToolUse"`
}

// HookSpec returns DevX's hooks.json entry, running devxBin for each event.
func HookSpec(devxBin string) any {
	command := shellQuote(devxBin) + " agy hook"
	handler := []hookHandler{{Type: "command", Command: command, Timeout: 10}}
	return hookSpec{
		SessionStart:  handler,
		PreInvocation: handler,
		Stop:          handler,
		PreToolUse:    []hookGroup{{Matcher: "ask_question", Hooks: handler}},
		PostToolUse:   []hookGroup{{Matcher: "ask_question", Hooks: handler}},
	}
}

// GlobalHooksPath is agy's shared user hooks file.
func GlobalHooksPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".gemini", "config", "hooks.json"), nil
}

// InstallResult describes what InstallHooks changed.
type InstallResult struct {
	Path       string
	Changed    bool
	BackupPath string
}

// InstallHooks writes DevX's named entry into the agy hooks.json at path,
// preserving every other entry. It is idempotent.
func InstallHooks(path, devxBin string, backup bool) (InstallResult, error) {
	res := InstallResult{Path: path}
	existing := map[string]json.RawMessage{}
	data, err := os.ReadFile(path)
	switch {
	case err == nil:
		trimmed := bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
		if len(bytes.TrimSpace(trimmed)) > 0 {
			if err := json.Unmarshal(trimmed, &existing); err != nil {
				return res, fmt.Errorf("parse %s: %w", path, err)
			}
			if existing == nil {
				return res, fmt.Errorf("parse %s: expected a JSON object", path)
			}
		}
	case os.IsNotExist(err):
	default:
		return res, err
	}
	want, err := json.Marshal(HookSpec(devxBin))
	if err != nil {
		return res, err
	}
	if cur, ok := existing[HookName]; ok && jsonEqual(cur, want) {
		return res, nil
	}
	existing[HookName] = want
	out, err := json.MarshalIndent(existing, "", "  ")
	if err != nil {
		return res, err
	}
	out = append(out, '\n')
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return res, err
	}
	if backup && len(data) > 0 {
		// Keep the first backup: it is the user's file before DevX touched it.
		backupPath := path + ".devx-backup"
		f, err := os.OpenFile(backupPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		switch {
		case err == nil:
			_, werr := f.Write(data)
			cerr := f.Close()
			if werr != nil || cerr != nil {
				os.Remove(backupPath)
				return res, fmt.Errorf("backup %s: %v", path, errors.Join(werr, cerr))
			}
			res.BackupPath = backupPath
		case os.IsExist(err):
		default:
			return res, fmt.Errorf("backup %s: %w", path, err)
		}
	}
	mode := os.FileMode(0o600)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}
	if err := writeFileAtomic(path, out, mode); err != nil {
		return res, err
	}
	res.Changed = true
	return res, nil
}

// HooksInstalled reports whether path already has DevX's current entry.
func HooksInstalled(path, devxBin string) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	existing := map[string]json.RawMessage{}
	if json.Unmarshal(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")), &existing) != nil {
		return false
	}
	want, err := json.Marshal(HookSpec(devxBin))
	if err != nil {
		return false
	}
	cur, ok := existing[HookName]
	return ok && jsonEqual(cur, want)
}

func jsonEqual(a, b []byte) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	ax, _ := json.Marshal(x)
	by, _ := json.Marshal(y)
	return bytes.Equal(ax, by)
}

func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	// Write through a symlinked config file rather than replacing the link.
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".hooks-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func shellQuote(s string) string {
	if s != "" && strings.IndexFunc(s, func(r rune) bool {
		return !(r == '/' || r == '.' || r == '-' || r == '_' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9'))
	}) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'"
}
