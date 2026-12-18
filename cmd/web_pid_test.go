//go:build !windows

package cmd

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func TestIsDevxWebCommand(t *testing.T) {
	for cmd, want := range map[string]bool{
		"/Users/me/go/bin/devx web":           true,
		"devx web --daemon":                   true,
		"devx --config /tmp/c.yaml web":       true,
		"devx --config=/tmp/c.yaml web":       true,
		"devx --config /tmp/c.yaml web stop":  false,
		"/Applications/DevX.app/x/devx web":   true,
		"devx web stop":                       false,
		"devx web status":                     false,
		"devx session list":                   false,
		"/usr/bin/python3 web":                false,
		"/opt/homebrew/bin/node devx-web.mjs": false,
	} {
		if got := isDevxWebCommand(cmd); got != want {
			t.Errorf("isDevxWebCommand(%q) = %v, want %v", cmd, got, want)
		}
	}
}

func TestWebPIDFileOwnedByWriter(t *testing.T) {
	path := filepath.Join(t.TempDir(), "web.pid")
	if err := writeWebPIDFile(path, 111); err != nil {
		t.Fatal(err)
	}
	if pid, err := readWebPID(path); err != nil || pid != 111 {
		t.Fatalf("read = %d, %v", pid, err)
	}
	// Another process exiting must not remove a PID file it does not own.
	removeWebPIDFile(path, 222)
	if _, err := os.Stat(path); err != nil {
		t.Fatal("PID file removed by a non-owner")
	}
	removeWebPIDFile(path, 111)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("owner did not remove its PID file")
	}
}

func TestFindWebServerFallsBackToPortListener(t *testing.T) {
	path := filepath.Join(t.TempDir(), "web.pid")
	oldPorts, oldArgs := webPortListeners, webProcessArgs
	t.Cleanup(func() { webPortListeners, webProcessArgs = oldPorts, oldArgs })
	self := os.Getpid()
	webPortListeners = func(int) []int { return []int{self} }
	webProcessArgs = func(pid int) string {
		if pid == self {
			return "/usr/local/bin/devx web"
		}
		return "/bin/bash -l web.sh"
	}

	// No PID file: found through the port, not stale.
	if pid, stale := findWebServer(path, 7777); pid != self || stale {
		t.Fatalf("no file: %d %v", pid, stale)
	}
	// A PID file naming a dead process (or a wrapper script) is stale; the
	// port listener is still found.
	dead := exec.Command("true")
	if err := dead.Run(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strconv.Itoa(dead.Process.Pid)), 0o600); err != nil {
		t.Fatal(err)
	}
	if pid, stale := findWebServer(path, 7777); pid != self || !stale {
		t.Fatalf("stale file: %d %v", pid, stale)
	}
	// A correct PID file wins.
	if err := writeWebPIDFile(path, self); err != nil {
		t.Fatal(err)
	}
	if pid, stale := findWebServer(path, 7777); pid != self || stale {
		t.Fatalf("good file: %d %v", pid, stale)
	}
	// A live devx web recorded in the file but listening on another port is
	// not this port's server: the real listener is found instead.
	other := exec.Command("sleep", "5")
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Process.Kill() }()
	webProcessArgs = func(int) string { return "devx web" }
	if err := writeWebPIDFile(path, other.Process.Pid); err != nil {
		t.Fatal(err)
	}
	if pid, stale := findWebServer(path, 7777); pid != self || !stale {
		t.Fatalf("other-port server accepted: %d %v", pid, stale)
	}
	// Nothing listening and no file.
	webPortListeners = func(int) []int { return nil }
	os.Remove(path)
	if pid, _ := findWebServer(path, 7777); pid != 0 {
		t.Fatalf("found %d with nothing running", pid)
	}
}

func TestStopWebServerKillsStuckProcess(t *testing.T) {
	// A process that ignores SIGTERM stands in for a server whose graceful
	// shutdown never finishes.
	cmd := exec.Command("sh", "-c", "trap '' TERM; sleep 30")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { _ = cmd.Wait() }()
	time.Sleep(100 * time.Millisecond)
	start := time.Now()
	if err := stopWebServer(cmd.Process.Pid, 300*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if processAlive(cmd.Process.Pid) {
		t.Fatal("process still alive")
	}
	if time.Since(start) > 3*time.Second {
		t.Fatalf("stop took %v", time.Since(start))
	}
}
