package cmd

import (
	"strings"
	"testing"
)

func TestAgyChatArgs(t *testing.T) {
	if _, err := parseAgyChatArgs([]string{"--model", "x"}); err == nil {
		t.Fatal("unknown options must be rejected, not passed to agy acp")
	}
	o, err := parseAgyChatArgs([]string{"-c", "--dangerously-skip-permissions"})
	if err != nil || !o.continueLatest || !o.yolo {
		t.Fatalf("parse = %+v, %v", o, err)
	}
	got := strings.Join(agyChatBridgeArgs("/b.mjs", "agy", "/w", "", "/h", o), " ")
	if got != "/b.mjs --agy agy --handoff-file /h --devx "+devxExecutable()+" --agy-arg --dangerously-skip-permissions --continue" {
		t.Fatalf("args = %s", got)
	}
	// After a terminal hand-off the chat resumes that exact conversation.
	got = strings.Join(agyChatBridgeArgs("/b.mjs", "agy", "/w", "conv-1", "/h", o), " ")
	if !strings.HasSuffix(got, "--conversation conv-1") || strings.Contains(got, "--continue") {
		t.Fatalf("args = %s", got)
	}
}
