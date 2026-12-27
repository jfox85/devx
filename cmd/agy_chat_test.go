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
	got := strings.Join(agyChatBridgeArgs("/b.mjs", "agy", "", "/h", "/m", "/q", "", o), " ")
	if got != "/b.mjs --agy agy --handoff-file /h --model-dir /m --queue-dir /q --devx "+devxExecutable()+" --agy-arg --dangerously-skip-permissions --continue" {
		t.Fatalf("args = %s", got)
	}
	// After a terminal hand-off the chat resumes that exact conversation.
	got = strings.Join(agyChatBridgeArgs("/b.mjs", "agy", "conv-1", "/h", "/m", "/q", "claude-opus-5-5-low", o), " ")
	if !strings.HasSuffix(got, "--model claude-opus-5-5-low --conversation conv-1") || strings.Contains(got, "--continue") {
		t.Fatalf("args = %s", got)
	}
}

func TestAgyHandoffCarriesTheModel(t *testing.T) {
	for in, want := range map[string][2]string{"conv-1": {"conv-1", ""}, "conv-1\nclaude-opus-5-5-low\n": {"conv-1", "claude-opus-5-5-low"}, "": {}} {
		if c, m := parseAgyHandoff([]byte(in)); c != want[0] || m != want[1] {
			t.Errorf("%q: %q, %q", in, c, m)
		}
	}
}

func TestOnlyDevxWrappersTakeAModel(t *testing.T) {
	for command, ok := range map[string]bool{"devx agy -c": true, "devx agy chat -c": true, "agy -c": false, "devx pi -c": false} {
		if err := passesModelOn("agy", command); (err == nil) != ok {
			t.Errorf("%q: %v", command, err)
		}
	}
	if err := passesModelOn("pi", "devx pi -c"); err != nil {
		t.Error(err)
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
