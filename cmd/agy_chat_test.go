package cmd

import (
	"strings"
	"testing"

	"github.com/jfox85/devx/session"
)

func TestAgyChatArgs(t *testing.T) {
	if _, err := parseAgyChatArgs([]string{"--model", "x"}); err == nil {
		t.Fatal("unknown options must be rejected, not passed to agy acp")
	}
	o, err := parseAgyChatArgs([]string{"-c", "--dangerously-skip-permissions"})
	if err != nil || !o.continueLatest || !o.yolo {
		t.Fatalf("parse = %+v, %v", o, err)
	}
	got := strings.Join(agyChatBridgeArgs("/b.mjs", "agy", "", "/h", "", o), " ")
	if got != "/b.mjs --agy agy --handoff-file /h --devx "+devxExecutable()+" --agy-arg --dangerously-skip-permissions --continue" {
		t.Fatalf("args = %s", got)
	}
	// After a terminal hand-off the chat resumes that exact conversation.
	got = strings.Join(agyChatBridgeArgs("/b.mjs", "agy", "conv-1", "/h", "claude-opus-5-5-low", o), " ")
	if !strings.HasSuffix(got, "--model claude-opus-5-5-low --conversation conv-1") || strings.Contains(got, "--continue") {
		t.Fatalf("args = %s", got)
	}
}

func TestStartModelGoesOnlyToItsOwnAgent(t *testing.T) {
	args := []string{"-c"}
	agySess, piSess := &session.Session{StartModel: "agy/claude-opus-5-5-low"}, &session.Session{StartModel: "anthropic/opus"}
	if got := strings.Join(withAgyStartModel(agySess, args), " "); got != "--model claude-opus-5-5-low -c" {
		t.Errorf("agy args = %q", got)
	}
	if got := withAgyStartModel(piSess, args); len(got) != 1 {
		t.Errorf("agy was given Pi's model: %v", got)
	}
	if got := withStartModel(agySess, args); len(got) != 1 {
		t.Errorf("Pi was given agy's model: %v", got)
	}
}
