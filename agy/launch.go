package agy

import (
	"encoding/json"
	"strings"
)

// LaunchArgs returns the agy arguments for a DevX session worktree. Because
// agy asks before it trusts each new folder (a trusted parent folder does not
// count), DevX trusts the session worktree for this run only through
// --settings, which agy never saves. An inline --settings object the user
// passed is merged; a --settings file path is left alone.
func LaunchArgs(args []string, worktree string) []string {
	if worktree == "" {
		return args
	}
	out := make([]string, 0, len(args)+2)
	merged := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			out = append(out, args[i:]...)
			break
		}
		var value string
		var hasValue bool
		switch {
		case a == "--settings" && i+1 < len(args):
			value, hasValue = args[i+1], true
			i++
		case strings.HasPrefix(a, "--settings="):
			value, hasValue = strings.TrimPrefix(a, "--settings="), true
		}
		if !hasValue {
			out = append(out, a)
			continue
		}
		merged = true
		out = append(out, "--settings", trustSettings(value, worktree))
	}
	if !merged {
		out = append([]string{"--settings", trustSettings("", worktree)}, out...)
	}
	return out
}

func trustSettings(existing, worktree string) string {
	settings := map[string]any{}
	trimmed := strings.TrimSpace(existing)
	if trimmed != "" {
		if !strings.HasPrefix(trimmed, "{") || json.Unmarshal([]byte(trimmed), &settings) != nil {
			// A settings file path or malformed JSON: pass it through unchanged.
			return existing
		}
	}
	var trusted []any
	if list, ok := settings["trustedWorkspaces"].([]any); ok {
		trusted = list
	}
	for _, entry := range trusted {
		if entry == worktree {
			out, _ := json.Marshal(settings)
			return string(out)
		}
	}
	settings["trustedWorkspaces"] = append(trusted, worktree)
	out, _ := json.Marshal(settings)
	return string(out)
}
