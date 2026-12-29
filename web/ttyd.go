package web

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/jfox85/devx/session"
	getport "github.com/jsumners/go-getport"
)

type ttydInstance struct {
	port           int
	cmd            *exec.Cmd
	conns          int
	timer          *time.Timer
	startedAt      time.Time
	lastUsedAt     time.Time
	prewarmed      bool
	lastError      string
	activeAttempt  map[string]int
	stopGeneration uint64
}

type ttydManager struct {
	mu               sync.Mutex
	sessions         map[string]*ttydInstance
	activityReceipts map[string]terminalActivityReceipt
}

type terminalActivityReceipt struct {
	session string
	attempt string
	expires time.Time
}

const terminalActivityReceiptTTL = 15 * time.Second

func newTtydManager() *ttydManager {
	return &ttydManager{
		sessions:         make(map[string]*ttydInstance),
		activityReceipts: make(map[string]terminalActivityReceipt),
	}
}

const ttydIdleTimeout = 10 * time.Minute
const ttydHandshakeTimeout = 10 * time.Second
const ttydScrollbackLines = 5000

// ttydAttachScript runs the tmux command in "$@" only while the session ($1)
// or its web twin ($2) exists. ttyd runs its command again on every reconnect,
// and "tmux new-session -t" with a missing target makes a new, empty shell, so
// a browser left on a removed session would land in one. It exits 0 because
// ttyd's page keeps reconnecting by itself after a failure.
const ttydAttachScript = `tmux has-session -t "$1" 2>/dev/null || tmux has-session -t "$2" 2>/dev/null || { echo "This session was closed."; exit 0; }
shift 2
exec "$@"`

func ttydArgs(sessionName string, port int) []string {
	webSession := sessionName + "-web"
	return []string{
		"-p", fmt.Sprintf("%d", port),
		"-i", "127.0.0.1", // bind to loopback only — not reachable from the network
		"-W",
		"--base-path", "/terminal/" + sessionName,
		"-t", fmt.Sprintf("scrollback=%d", ttydScrollbackLines),
		"-t", "fontFamily=Menlo, HackNerdFontMono, monospace",
		"-t", "macOptionClickForcesSelection=true",
		"sh", "-c", ttydAttachScript, "devx-attach", "=" + sessionName, "=" + webSession,
		"tmux", "new-session", "-A", "-s", webSession, "-t", "=" + sessionName,
	}
}

// startForSession returns the local port of the ttyd instance for the session,
// starting one if not already running. cmdAndArgs overrides the default
// "ttyd -p <port> -W --base-path ... tmux attach -t <session>" (used for testing).
func (m *ttydManager) startForSession(sessionName string, cmdAndArgs ...string) (int, error) {
	m.mu.Lock()

	if inst, ok := m.sessions[sessionName]; ok {
		if inst.timer != nil {
			inst.timer.Stop()
			inst.timer = nil
		}
		inst.stopGeneration++
		port := inst.port
		m.mu.Unlock()
		return port, nil
	}

	portResult, err := getport.GetPort(getport.TCP, "")
	if err != nil {
		m.mu.Unlock()
		return 0, fmt.Errorf("failed to allocate port: %w", err)
	}
	port := portResult.Port

	var cmd *exec.Cmd
	if len(cmdAndArgs) > 0 {
		// Testing mode: use provided command directly (first arg is binary)
		cmd = exec.Command(cmdAndArgs[0], cmdAndArgs[1:]...)
	} else {
		// Verify the base tmux session exists before launching ttyd. Without this
		// check, "tmux new-session -A -s <name>-web -t <name>" silently creates a
		// standalone session (bare shell) when the target doesn't exist.
		if exec.Command("tmux", "has-session", "-t", "="+sessionName).Run() != nil {
			m.mu.Unlock()
			return 0, fmt.Errorf("tmux session %q does not exist", sessionName)
		}

		// Production mode: launch ttyd with --base-path so all asset URLs are absolute,
		// allowing devx web to proxy the full /terminal/{session}/* path space.
		//
		// Use "tmux new-session -A -s <name>-web -t <name>" instead of plain
		// "tmux attach" so the web client gets its own grouped session with
		// independent sizing. This prevents the browser window dimensions from
		// constraining the terminal session used by the real terminal client.
		cmd = exec.Command("ttyd", ttydArgs(sessionName, port)...)
	}

	if err := cmd.Start(); err != nil {
		m.mu.Unlock()
		return 0, fmt.Errorf("failed to start ttyd: %w", err)
	}

	now := time.Now()
	m.sessions[sessionName] = &ttydInstance{port: port, cmd: cmd, startedAt: now, lastUsedAt: now}

	// Clean up map entry when process exits. Pass cmd as parameter to avoid
	// deleting a newly-started replacement instance if the session is restarted
	// before this goroutine runs.
	go func(trackedCmd *exec.Cmd) {
		trackedCmd.Wait() //nolint:errcheck
		m.mu.Lock()
		if inst, ok := m.sessions[sessionName]; ok && inst.cmd == trackedCmd {
			delete(m.sessions, sessionName)
		}
		m.mu.Unlock()
	}(cmd)

	// Release the lock before waiting — ttyd needs time to bind its port and
	// we must not hold the mutex during a blocking operation.
	m.mu.Unlock()

	// Only wait for the port in production mode. In testing mode (cmdAndArgs provided)
	// the stub command (e.g. "sleep") never binds to a port, so we skip the check.
	if len(cmdAndArgs) == 0 {
		if err := waitForPort(port, 5*time.Second); err != nil {
			// ttyd failed to start; clean up
			m.mu.Lock()
			if inst, ok := m.sessions[sessionName]; ok && inst.cmd == cmd {
				delete(m.sessions, sessionName)
			}
			m.mu.Unlock()
			_ = cmd.Process.Kill()
			return 0, fmt.Errorf("ttyd did not start on port %d: %w", port, err)
		}
		go applyMobileTmuxOptions(sessionName)
	}

	return port, nil
}

func applyMobileTmuxOptions(sessionName string) {
	baseTarget := "=" + sessionName
	_ = exec.Command("tmux", "set-option", "-t", baseTarget, "mouse", session.DefaultTmuxMouse).Run()
	_ = exec.Command("tmux", "set-option", "-t", baseTarget, "history-limit", fmt.Sprintf("%d", session.DefaultTmuxHistoryLimit)).Run()

	webTarget := "=" + sessionName + "-web"
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if exec.Command("tmux", "has-session", "-t", webTarget).Run() == nil {
			mouseErr := exec.Command("tmux", "set-option", "-t", webTarget, "mouse", session.DefaultTmuxMouse).Run()
			historyErr := exec.Command("tmux", "set-option", "-t", webTarget, "history-limit", fmt.Sprintf("%d", session.DefaultTmuxHistoryLimit)).Run()
			if mouseErr != nil || historyErr != nil {
				logWebError("applyMobileTmuxOptions(%q): web target update incomplete: mouse=%v history=%v", sessionName, mouseErr, historyErr)
			}
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	logWebError("applyMobileTmuxOptions(%q): web target %q not available before timeout; history-limit is not retroactive for existing windows", sessionName, webTarget)
}

// waitForPort polls addr until it accepts a TCP connection or the timeout elapses.
func waitForPort(port int, timeout time.Duration) error {
	// 127.0.0.1, not "localhost": ttyd binds IPv4 loopback only, and "localhost"
	// may resolve to ::1 first, so a localhost dial can report ready (or not) on
	// the wrong stack relative to where the proxy later connects.
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		conn, err := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if err == nil {
			conn.Close()
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	return fmt.Errorf("timeout after %s", timeout)
}

// clientConnected records a successfully-established frame-specific terminal
// websocket. The opaque attempt is generated by the parent UI and never exposed
// through the general status API.
func (m *ttydManager) clientConnected(sessionName, attempt string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	inst, ok := m.sessions[sessionName]
	if !ok {
		return
	}
	if attempt != "" {
		if inst.activeAttempt == nil {
			inst.activeAttempt = make(map[string]int)
		}
		inst.activeAttempt[attempt]++
	}
	inst.conns++
	inst.prewarmed = false
	inst.lastUsedAt = time.Now()
	if inst.timer != nil {
		inst.timer.Stop()
		inst.timer = nil
	}
	inst.stopGeneration++
}

func (m *ttydManager) clientDisconnected(sessionName, attempt string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	inst, ok := m.sessions[sessionName]
	if !ok {
		return
	}
	if attempt != "" {
		if inst.activeAttempt[attempt] > 1 {
			inst.activeAttempt[attempt]--
		} else {
			delete(inst.activeAttempt, attempt)
			for receipt, issued := range m.activityReceipts {
				if issued.session == sessionName && issued.attempt == attempt {
					delete(m.activityReceipts, receipt)
				}
			}
		}
	}
	if inst.conns > 0 {
		inst.conns--
	}
	if inst.conns == 0 {
		m.scheduleStopLocked(sessionName, inst, ttydIdleTimeout)
	}
}

func (m *ttydManager) hasActiveAttempt(sessionName, attempt string) bool {
	if attempt == "" {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	inst, ok := m.sessions[sessionName]
	if !ok {
		return false
	}
	return inst.activeAttempt[attempt] > 0
}

func (m *ttydManager) issueActivityReceipt(sessionName, attempt string, now time.Time) (string, bool) {
	var random [24]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for receipt, issued := range m.activityReceipts {
		if now.After(issued.expires) {
			delete(m.activityReceipts, receipt)
		}
	}
	inst, ok := m.sessions[sessionName]
	if !ok || attempt == "" {
		return "", false
	}
	if _, ok := inst.activeAttempt[attempt]; !ok {
		return "", false
	}
	receipt := hex.EncodeToString(random[:])
	m.activityReceipts[receipt] = terminalActivityReceipt{session: sessionName, attempt: attempt, expires: now.Add(terminalActivityReceiptTTL)}
	return receipt, true
}

func (m *ttydManager) reserveActivityReceipt(sessionName, receipt string, now time.Time) (terminalActivityReceipt, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for token, issued := range m.activityReceipts {
		if now.After(issued.expires) {
			delete(m.activityReceipts, token)
		}
	}
	issued, ok := m.activityReceipts[receipt]
	if !ok {
		return terminalActivityReceipt{}, false
	}
	if issued.session != sessionName || now.After(issued.expires) {
		return terminalActivityReceipt{}, false
	}
	inst, ok := m.sessions[sessionName]
	if !ok {
		return terminalActivityReceipt{}, false
	}
	if _, active := inst.activeAttempt[issued.attempt]; !active {
		return terminalActivityReceipt{}, false
	}
	delete(m.activityReceipts, receipt)
	return issued, true
}

func (m *ttydManager) restoreActivityReceipt(receipt string, issued terminalActivityReceipt, now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if now.After(issued.expires) {
		return
	}
	inst, ok := m.sessions[issued.session]
	if !ok {
		return
	}
	if _, active := inst.activeAttempt[issued.attempt]; active {
		m.activityReceipts[receipt] = issued
	}
}

func (m *ttydManager) consumeActivityReceipt(sessionName, receipt string, now time.Time) bool {
	_, ok := m.reserveActivityReceipt(sessionName, receipt, now)
	return ok
}

// portForSession returns the port of a running ttyd instance, if one exists.
// It also cancels any pending idle timer so the instance is not killed while
// a new HTTP or WebSocket connection is being established.
func (m *ttydManager) portForSession(name string) (int, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if inst, ok := m.sessions[name]; ok {
		inst.lastUsedAt = time.Now()
		if inst.conns == 0 {
			m.scheduleStopLocked(name, inst, ttydHandshakeTimeout)
		} else {
			if inst.timer != nil {
				inst.timer.Stop()
				inst.timer = nil
			}
			inst.stopGeneration++
		}
		return inst.port, true
	}
	return 0, false
}

func (m *ttydManager) statusForSession(name string) (terminalStatus, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	inst, ok := m.sessions[name]
	if !ok {
		return terminalStatus{}, false
	}
	state := terminalStateReady
	ready := true
	if inst.lastError != "" {
		state = terminalStateError
		ready = false
	}
	return terminalStatus{
		Session: name,
		Ready:   ready,
		Running: true,
		State:   state,
		Error:   inst.lastError,
	}, true
}

func (m *ttydManager) prewarmedCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	count := 0
	for _, inst := range m.sessions {
		if inst.prewarmed && inst.conns == 0 {
			count++
		}
	}
	return count
}

func (m *ttydManager) markPrewarmed(name string, idleTimeout time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	inst, ok := m.sessions[name]
	if !ok {
		return
	}
	inst.prewarmed = true
	inst.lastUsedAt = time.Now()
	m.scheduleStopLocked(name, inst, idleTimeout)
}

// findSessionByPathPrefix finds the running session whose name is the longest prefix
// of path. Used to route asset requests from ttyd's HTML where slashes are unencoded.
func (m *ttydManager) findSessionByPathPrefix(path string) (name string, port int, found bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for n, inst := range m.sessions {
		if (strings.HasPrefix(path, n+"/") || path == n) && len(n) > len(name) {
			inst.lastUsedAt = time.Now()
			if inst.conns == 0 {
				m.scheduleStopLocked(n, inst, ttydHandshakeTimeout)
			} else {
				if inst.timer != nil {
					inst.timer.Stop()
					inst.timer = nil
				}
				inst.stopGeneration++
			}
			name = n
			port = inst.port
			found = true
		}
	}
	return
}

func (m *ttydManager) scheduleStopLocked(sessionName string, inst *ttydInstance, delay time.Duration) {
	if inst.timer != nil {
		inst.timer.Stop()
	}
	inst.stopGeneration++
	generation := inst.stopGeneration
	inst.timer = time.AfterFunc(delay, func() {
		m.stopSessionGeneration(sessionName, inst, generation)
	})
}

func (m *ttydManager) stopSessionGeneration(sessionName string, expected *ttydInstance, generation uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	inst, ok := m.sessions[sessionName]
	if !ok || inst != expected || inst.stopGeneration != generation || inst.conns > 0 {
		return
	}
	m.stopSessionLocked(sessionName, inst)
}

// stopSession kills the ttyd process for a session and cleans up the grouped
// tmux session that was created for the web client.
func (m *ttydManager) stopSession(sessionName string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	inst, ok := m.sessions[sessionName]
	if !ok {
		return
	}
	// A client may have reconnected between when the idle timer was started and
	// when this callback fired. Re-check under the lock so we don't kill an
	// instance that is actively in use.
	if inst.conns > 0 {
		return
	}
	m.stopSessionLocked(sessionName, inst)
}

func (m *ttydManager) stopSessionLocked(sessionName string, inst *ttydInstance) {
	inst.stopGeneration++
	if inst.timer != nil {
		inst.timer.Stop()
		inst.timer = nil
	}
	if inst.cmd != nil && inst.cmd.Process != nil {
		inst.cmd.Process.Kill() //nolint:errcheck
	}
	delete(m.sessions, sessionName)
	// Kill the grouped tmux session that was created for the web client so it
	// doesn't linger after the web view is closed.
	go exec.Command("tmux", "kill-session", "-t", "="+sessionName+"-web").Run() //nolint:errcheck
}
