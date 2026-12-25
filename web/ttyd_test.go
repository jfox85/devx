package web

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestTtydArgsIncludeClientOptions(t *testing.T) {
	args := ttydArgs("demo/session", 7681)
	for _, want := range []string{
		fmt.Sprintf("scrollback=%d", ttydScrollbackLines),
		"macOptionClickForcesSelection=true",
	} {
		found := false
		for i := 0; i < len(args)-1; i++ {
			if args[i] == "-t" && args[i+1] == want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("expected ttyd args to include %q, got %v", want, args)
		}
	}
}

func TestTtydArgsUseExactMatchTarget(t *testing.T) {
	args := ttydArgs("demo/session", 7681)
	joined := fmt.Sprint(args)
	if !containsSequence(args, []string{"tmux", "new-session", "-A", "-s", "demo/session-web", "-t", "=demo/session"}) {
		t.Fatalf("expected exact-match tmux target in args, got %s", joined)
	}
}

// ttyd runs its command again when the browser reconnects. Once the session is
// gone that must not make a new tmux session in its place.
func TestTtydReconnectDoesNotRecreateARemovedSession(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("tmux and sh are Unix-only")
	}
	args := ttydArgs("demo/session", 7681)
	start := 0
	for i, arg := range args {
		if arg == "sh" {
			start = i
		}
	}
	if start == 0 {
		t.Fatalf("no attach command in %v", args)
	}
	for name, c := range map[string]struct {
		exists string // the target has-session finds
		attach bool
	}{
		"session running":       {"=demo/session", true},
		"only the web twin":     {"=demo/session-web", true},
		"session and twin gone": {"none", false},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			logPath := filepath.Join(dir, "tmux.log")
			script := fmt.Sprintf("#!/bin/sh\nif [ \"$1\" = has-session ]; then [ \"$3\" = '%s' ]; exit; fi\necho \"$@\" >> '%s'\n", c.exists, logPath)
			if err := os.WriteFile(filepath.Join(dir, "tmux"), []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			if out, err := exec.Command(args[start], args[start+1:]...).CombinedOutput(); err != nil {
				t.Fatalf("attach command failed: %v\n%s", err, out)
			}
			ran, _ := os.ReadFile(logPath)
			want := ""
			if c.attach {
				want = "new-session -A -s demo/session-web -t =demo/session\n"
			}
			if string(ran) != want {
				t.Fatalf("tmux ran %q, want %q", ran, want)
			}
		})
	}
}

func TestApplyMobileTmuxOptionsAttemptsBaseAndWebTargets(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("tmux (and this #!/bin/sh tmux stub) is Unix-only; mobile tmux options do not apply on Windows")
	}
	tmpDir := t.TempDir()
	logPath := filepath.Join(tmpDir, "tmux.log")
	scriptPath := filepath.Join(tmpDir, "tmux")
	script := fmt.Sprintf(`#!/bin/sh
if [ "$1" = "has-session" ] && [ "$2" = "-t" ] && [ "$3" = "=demo-web" ]; then
  exit 0
fi
echo "$@" >> %s
exit 0
`, logPath)
	if err := os.WriteFile(scriptPath, []byte(script), 0o755); err != nil {
		t.Fatalf("failed to write tmux stub: %v", err)
	}
	oldPath := os.Getenv("PATH")
	t.Setenv("PATH", tmpDir+string(os.PathListSeparator)+oldPath)

	applyMobileTmuxOptions("demo")

	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("failed to read tmux log: %v", err)
	}
	log := string(data)
	for _, want := range []string{
		"set-option -t =demo mouse off",
		"set-option -t =demo history-limit 50000",
		"set-option -t =demo-web mouse off",
		"set-option -t =demo-web history-limit 50000",
	} {
		if !strings.Contains(log, want) {
			t.Fatalf("expected tmux log to contain %q, got %s", want, log)
		}
	}
}

func TestAttemptlessWebsocketStillCountsAsActiveConnection(t *testing.T) {
	m := newTtydManager()
	if _, err := m.startForSession("legacy", testSleepCommand(t, time.Second)...); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.stopSession("legacy") })
	m.clientConnected("legacy", "")
	if got := m.sessions["legacy"].conns; got != 1 {
		t.Fatalf("connections = %d, want 1", got)
	}
	m.clientDisconnected("legacy", "")
	if got := m.sessions["legacy"].conns; got != 0 {
		t.Fatalf("connections after disconnect = %d, want 0", got)
	}
}

func TestPortForSessionCancelsPendingIdleStopDuringReconnect(t *testing.T) {
	m := newTtydManager()
	if _, err := m.startForSession("reconnect", testSleepCommand(t, time.Second)...); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.stopSession("reconnect") })
	m.clientConnected("reconnect", "attempt-reconnect-1234")
	m.clientDisconnected("reconnect", "attempt-reconnect-1234")
	oldTimer := m.sessions["reconnect"].timer
	if oldTimer == nil {
		t.Fatal("expected pending idle timer")
	}
	if _, ok := m.portForSession("reconnect"); !ok {
		t.Fatal("expected running ttyd")
	}
	newTimer := m.sessions["reconnect"].timer
	if newTimer == nil || newTimer == oldTimer {
		t.Fatal("reconnect lookup did not replace idle timer with handshake lease")
	}
}

func TestStaleStopGenerationCannotKillRenewedLease(t *testing.T) {
	m := newTtydManager()
	if _, err := m.startForSession("generation", testSleepCommand(t, time.Second)...); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.stopSession("generation") })
	inst := m.sessions["generation"]
	m.scheduleStopLocked("generation", inst, time.Hour)
	staleGeneration := inst.stopGeneration
	m.scheduleStopLocked("generation", inst, time.Hour)
	m.stopSessionGeneration("generation", inst, staleGeneration)
	if _, ok := m.sessions["generation"]; !ok {
		t.Fatal("stale stop callback killed renewed ttyd lease")
	}
}

func TestStartForSessionInvalidatesQueuedStop(t *testing.T) {
	m := newTtydManager()
	command := testSleepCommand(t, time.Second)
	if _, err := m.startForSession("reuse", command...); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.stopSession("reuse") })
	inst := m.sessions["reuse"]
	m.scheduleStopLocked("reuse", inst, time.Hour)
	staleGeneration := inst.stopGeneration
	if _, err := m.startForSession("reuse", command...); err != nil {
		t.Fatal(err)
	}
	m.stopSessionGeneration("reuse", inst, staleGeneration)
	if _, ok := m.sessions["reuse"]; !ok {
		t.Fatal("queued stop killed reused ttyd instance")
	}
}

func TestTtydManagerStartStop(t *testing.T) {
	m := newTtydManager()

	// Use a stub command that stays alive briefly instead of real ttyd
	command := testSleepCommand(t, 100*time.Millisecond)
	port, err := m.startForSession("test-session", command...)
	if err != nil {
		t.Fatalf("startForSession returned error: %v", err)
	}
	if port <= 0 {
		t.Errorf("expected valid port, got %d", port)
	}

	// Should return same port on second call (already running)
	port2, err := m.startForSession("test-session", command...)
	if err != nil {
		t.Fatalf("second startForSession returned error: %v", err)
	}
	if port2 != port {
		t.Errorf("expected same port %d on second call, got %d", port, port2)
	}

	// Wait for process to exit naturally
	time.Sleep(200 * time.Millisecond)

	m.stopSession("test-session")
	// Verify entry cleaned up (no panic, no port reuse issue)
}

func containsSequence(haystack, needle []string) bool {
	for i := 0; i+len(needle) <= len(haystack); i++ {
		match := true
		for j := range needle {
			if haystack[i+j] != needle[j] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}
