package piagent

import (
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestManagedReadOnlyChatLaunchIsOptIn(t *testing.T) {
	m, _ := newTestManager(t)
	agent := &Agent{ID: "pa_123456789abc", DevxSession: "work", Worktree: "/tmp/work", PiSessionID: "pi-session", SessionInstanceID: "session-instance", SessionCreatedAt: time.Date(2026, 11, 27, 1, 2, 3, 0, time.UTC)}
	baseline := m.launchScript(agent, "nonce", "/private/managed.ts", "/private/chat.mjs")
	if strings.Contains(baseline, "chat.mjs") || strings.Contains(baseline, "DEVX_PI_CHAT_READ_ONLY") {
		t.Fatal("chat enabled without opt-in")
	}
	m.Config.ChatReadOnly = true
	script := m.launchScript(agent, "nonce", "/private/managed.ts", "/private/chat.mjs")
	for _, want := range []string{"DEVX_PI_CHAT_READ_ONLY='1'", "DEVX_PI_CHAT_SESSION_INSTANCE='session-instance'", "DEVX_PI_CHAT_SESSION_CREATED_AT='2026-11-27T01:02:03Z'", "DEVX_PI_AGENT_ID='pa_123456789abc'", "'-e' '/private/chat.mjs'"} {
		if !strings.Contains(script, want) {
			t.Fatalf("missing %s\n%s", want, script)
		}
	}
	if strings.Index(script, "managed.ts") > strings.Index(script, "chat.mjs") {
		t.Fatal("chat must load after managed broker")
	}
}
func TestManagedReadOnlyChatBroker(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node unavailable")
	}
	output, err := exec.Command(node, "--experimental-strip-types", "--no-warnings", "--test", "testdata/chat-readonly.test.mjs").CombinedOutput()
	if err != nil {
		t.Fatalf("broker suite: %v\n%s", err, output)
	}
}
