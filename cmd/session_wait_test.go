package cmd

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jfox85/devx/session"
)

// seedWaitSessions makes sessions a, b and c in a throwaway home.
func seedWaitSessions(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	oldPoll := waitPoll
	waitPoll = 5 * time.Millisecond
	t.Cleanup(func() { waitPoll = oldPoll })
	store, err := session.LoadSessions()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a", "b", "c"} {
		if err := store.AddSession(name, "main", t.TempDir(), nil); err != nil {
			t.Fatal(err)
		}
	}
}

// runWait runs `devx session wait` and returns its output and exit code.
func runWait(t *testing.T, args ...string) (string, int) {
	t.Helper()
	waitTimeoutFlag, waitStartWithinFlag, waitAnyFlag, waitJSONFlag = 30*time.Minute, 0, false, false
	t.Cleanup(func() {
		waitTimeoutFlag, waitStartWithinFlag, waitAnyFlag, waitJSONFlag = 30*time.Minute, 0, false, false
	})
	var out bytes.Buffer
	sessionWaitCmd.SetOut(&out)
	sessionWaitCmd.SetErr(&out)
	if err := sessionWaitCmd.ParseFlags(args); err != nil {
		t.Fatal(err)
	}
	code, err := runSessionWait(sessionWaitCmd, sessionWaitCmd.Flags().Args())
	if err != nil {
		out.WriteString("error: " + err.Error() + "\n")
	}
	return out.String(), code
}

func TestWaitCommandExitCodeSaysHowTheTurnEnded(t *testing.T) {
	seedWaitSessions(t)
	if out, code := runWait(t, "a"); code != 0 || !strings.Contains(out, "a: idle") {
		t.Fatalf("idle: code %d, out %q", code, out)
	}
	if err := session.SetAttention("a", "Pi finished a turn", "manual", session.AttentionKindTurnFinished); err != nil {
		t.Fatal(err)
	}
	if out, code := runWait(t, "a"); code != 0 || !strings.Contains(out, "a: finished") {
		t.Fatalf("finished: code %d, out %q", code, out)
	}
	if err := session.SetAttention("a", "Should I commit it?", "manual", session.AttentionKindQuestion); err != nil {
		t.Fatal(err)
	}
	if out, code := runWait(t, "a"); code != waitExitBlocked || !strings.Contains(out, "a: blocked (question): Should I commit it?") {
		t.Fatalf("blocked: code %d, out %q", code, out)
	}
	if err := session.SetAttention("a", "Pi stopped with an error", "manual", session.AttentionKindError); err != nil {
		t.Fatal(err)
	}
	if out, code := runWait(t, "a"); code != waitExitFailed || !strings.Contains(out, "a: failed") {
		t.Fatalf("failed: code %d, out %q", code, out)
	}
	if out, code := runWait(t, "nope"); code != 1 || !strings.Contains(out, "not found") {
		t.Fatalf("unknown session: code %d, out %q", code, out)
	}
}

func TestWaitCommandTimesOutWhileAnAgentIsStillWorking(t *testing.T) {
	seedWaitSessions(t)
	if err := session.SetAgentWorking("a", true); err != nil {
		t.Fatal(err)
	}
	out, code := runWait(t, "a", "--timeout", "40ms")
	if code != waitExitTimeout || !strings.Contains(out, "a: working") {
		t.Fatalf("code %d, out %q", code, out)
	}
}

func TestWaitCommandWaitsForEverySessionUnlessAskedForAny(t *testing.T) {
	seedWaitSessions(t)
	for _, name := range []string{"a", "b"} {
		if err := session.SetAgentWorking(name, true); err != nil {
			t.Fatal(err)
		}
	}
	// b fails shortly; a keeps working.
	go func() {
		time.Sleep(30 * time.Millisecond)
		_ = session.SetAttention("b", "Pi stopped with an error", "manual", session.AttentionKindError)
	}()
	out, code := runWait(t, "a", "b", "--any", "--timeout", "5s")
	if code != waitExitFailed || !strings.Contains(out, "b: failed") || !strings.Contains(out, "a: working") {
		t.Fatalf("--any: code %d, out %q", code, out)
	}

	// Without --any the wait lasts until a stops too; the worst result wins.
	go func() {
		time.Sleep(30 * time.Millisecond)
		_ = session.SetAttention("a", "Pi finished a turn", "manual", session.AttentionKindTurnFinished)
	}()
	out, code = runWait(t, "a", "b", "c", "--json", "--timeout", "5s")
	if code != waitExitFailed {
		t.Fatalf("all: code %d, out %q", code, out)
	}
	var results []session.WaitResult
	if err := json.Unmarshal([]byte(out), &results); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out)
	}
	got := map[string]string{}
	for _, r := range results {
		got[r.Name] = r.State
	}
	if len(results) != 3 || got["a"] != session.AgentFinished || got["b"] != session.AgentFailed || got["c"] != session.AgentIdle {
		t.Fatalf("results = %+v", results)
	}
}

func TestWaitCommandPrintsUsageErrors(t *testing.T) {
	seedWaitSessions(t)
	var out bytes.Buffer
	rootCmd.SetOut(&out)
	rootCmd.SetErr(&out)
	t.Cleanup(func() { rootCmd.SetOut(nil); rootCmd.SetErr(nil); rootCmd.SetArgs(nil) })
	rootCmd.SetArgs([]string{"session", "wait"})
	if err := rootCmd.Execute(); err == nil || !strings.Contains(out.String(), "requires at least 1 arg") {
		t.Fatalf("err=%v out=%q; a wait with no session must say what is wrong", err, out.String())
	}
	out.Reset()
	rootCmd.SetArgs([]string{"session", "wait", "a", "--timeout", "soon"})
	if err := rootCmd.Execute(); err == nil || !strings.Contains(out.String(), "invalid argument") {
		t.Fatalf("err=%v out=%q; a bad --timeout must say what is wrong", err, out.String())
	}
}

func TestWaitCommandSaysWhichSessionsDidNotEndATurn(t *testing.T) {
	seedWaitSessions(t)
	if err := session.SetAgentWorking("a", true); err != nil {
		t.Fatal(err)
	}
	// b was sent a prompt but has not started; a ends the wait first.
	go func() {
		time.Sleep(30 * time.Millisecond)
		_ = session.SetAttention("a", "Pi finished a turn", "manual", session.AttentionKindTurnFinished)
	}()
	out, code := runWait(t, "a", "b", "--any", "--start-within", "5s", "--json", "--timeout", "5s")
	var results []session.WaitResult
	if err := json.Unmarshal([]byte(out), &results); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out)
	}
	if code != 0 || len(results) != 2 || !results[0].Ended || results[1].Ended || results[1].State != session.AgentIdle {
		t.Fatalf("code %d results %+v; b never started and must not read as a finished wait", code, results)
	}
	if !strings.Contains(out, `"ended": false`) {
		t.Fatalf("the JSON must carry ended=false explicitly: %s", out)
	}

	// In text, the same case is spelled out.
	if err := session.SetAgentWorking("a", true); err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(30 * time.Millisecond)
		_ = session.SetAttention("a", "Pi finished a turn", "manual", session.AttentionKindTurnFinished)
	}()
	out, _ = runWait(t, "a", "b", "--any", "--start-within", "5s", "--timeout", "5s")
	if !strings.Contains(out, "a: finished") || !strings.Contains(out, "b: idle (no turn started)") {
		t.Fatalf("out = %q", out)
	}
}

func TestWaitCommandDoesNotCallAStartThatNeverHappenedFinished(t *testing.T) {
	seedWaitSessions(t)
	// The agent failed before the wait began; no new turn follows.
	if err := session.SetAttention("a", "Pi stopped with an error", "manual", session.AttentionKindError); err != nil {
		t.Fatal(err)
	}
	out, code := runWait(t, "a", "--start-within", "40ms")
	if code != waitExitNotStarted || !strings.Contains(out, "a: failed (no turn started)") {
		t.Fatalf("code %d, out %q; a wait whose turn never started must not exit 0", code, out)
	}
	// Nothing at all happened: the same.
	if out, code := runWait(t, "b", "--start-within", "40ms"); code != waitExitNotStarted {
		t.Fatalf("idle: code %d, out %q", code, out)
	}
	// A real failure still wins over a session that never started.
	go func() {
		time.Sleep(30 * time.Millisecond)
		_ = session.SetAttention("c", "Pi stopped with an error", "manual", session.AttentionKindError)
	}()
	if out, code := runWait(t, "b", "c", "--start-within", "2s"); code != waitExitFailed {
		t.Fatalf("mixed: code %d, out %q", code, out)
	}
}
