//go:build !windows

package cmd

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// The web PID file always names the process that is serving HTTP. The server
// writes it itself once it is listening, however it was started (devx web,
// devx web --daemon, a launchd wrapper script), and removes it on exit only if
// it still names this process. A second devx web that fails to bind never
// touches it.

func writeWebPIDFile(path string, pid int) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.%d.tmp", path, pid)
	if err := os.WriteFile(tmp, []byte(strconv.Itoa(pid)+"\n"), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// removeWebPIDFile deletes the PID file if it still names pid.
func removeWebPIDFile(path string, pid int) {
	if got, err := readWebPID(path); err == nil && got == pid {
		_ = os.Remove(path)
	}
}

func readWebPID(path string) (int, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 0 {
		return 0, fmt.Errorf("invalid PID file")
	}
	return pid, nil
}

func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// Test seams.
var (
	webPortListeners = portListenerPIDs
	webProcessArgs   = processArgs
)

// portListenerPIDs lists processes listening on TCP port (via lsof).
func portListenerPIDs(port int) []int {
	out, err := exec.Command("lsof", "-nP", fmt.Sprintf("-iTCP:%d", port), "-sTCP:LISTEN", "-t").Output()
	if err != nil {
		return nil
	}
	var pids []int
	for _, field := range strings.Fields(string(out)) {
		if pid, err := strconv.Atoi(field); err == nil {
			pids = append(pids, pid)
		}
	}
	return pids
}

func processArgs(pid int) string {
	out, err := exec.Command("ps", "-o", "command=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// isDevxWebCommand reports whether a process command line is a devx web
// server (not `devx web stop`/`status`).
func isDevxWebCommand(command string) bool {
	self := ""
	if exe, err := os.Executable(); err == nil {
		self = filepath.Base(exe)
	}
	fields := strings.Fields(command)
	for i, f := range fields {
		if base := filepath.Base(f); base == "devx" || (self != "" && base == self) {
			// Skip global flags before the subcommand (devx --config X web).
			rest := fields[i+1:]
			for len(rest) > 0 && strings.HasPrefix(rest[0], "-") {
				takesValue := rest[0] == "--config"
				rest = rest[1:]
				if takesValue && len(rest) > 0 {
					rest = rest[1:]
				}
			}
			return len(rest) >= 1 && rest[0] == "web" && (len(rest) == 1 || strings.HasPrefix(rest[1], "-"))
		}
	}
	return false
}

// findWebServer returns the PID of the running devx web server: the PID file
// when it names a live devx web process, otherwise the devx web process
// listening on port. found reports whether the PID file was stale.
func findWebServer(pidPath string, port int) (pid int, stale bool) {
	listeners := webPortListeners(port)
	if p, err := readWebPID(pidPath); err == nil {
		// The recorded server must be the one on this port: a server started
		// on another port (DEVX_WEB_PORT) may have written the file since.
		if processAlive(p) && isDevxWebCommand(webProcessArgs(p)) && containsPID(listeners, p) {
			return p, false
		}
		stale = true
	} else if !os.IsNotExist(err) {
		stale = true
	}
	for _, p := range listeners {
		if isDevxWebCommand(webProcessArgs(p)) {
			return p, stale
		}
	}
	return 0, stale
}

func containsPID(pids []int, pid int) bool {
	for _, p := range pids {
		if p == pid {
			return true
		}
	}
	return false
}

// stopWebServer sends SIGTERM and waits up to wait for the process to exit,
// then SIGKILL as a last resort (a stuck shutdown must not keep the port).
func stopWebServer(pid int, wait time.Duration) error {
	if err := syscall.Kill(pid, syscall.SIGTERM); err != nil {
		return fmt.Errorf("failed to stop process %d: %w", pid, err)
	}
	if waitForExit(pid, wait) {
		return nil
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
	if waitForExit(pid, 2*time.Second) {
		return nil
	}
	return fmt.Errorf("process %d did not stop", pid)
}

func waitForExit(pid int, wait time.Duration) bool {
	deadline := time.Now().Add(wait)
	for time.Now().Before(deadline) {
		if !processAlive(pid) {
			return true
		}
		time.Sleep(100 * time.Millisecond)
	}
	return !processAlive(pid)
}
