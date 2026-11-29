package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jfox85/devx/internal/tmuxfixture"
	"github.com/jfox85/devx/session"
)

// TestPiChatLauncherE2E builds the branch binary and invokes `devx pi` in an
// actual interactive pane. The existing TestMain wrapper pins every tmux
// subprocess, including the CLI's pane validation, to its owned socket.
// Pi uses an isolated config/session directory and a local faux model only.
func TestPiChatLauncherE2E(t *testing.T) {
	if os.Getenv("DEVX_CLI_E2E") == "0" || os.Getenv("DEVX_PI_E2E") == "0" {
		t.Skip("CLI/Pi e2e disabled")
	}
	wrapper := tmuxfixture.ActiveWrapper()
	if wrapper == nil || wrapper.RealTmux == "" || os.Getenv("HOME") != wrapper.Home {
		t.Skip("owned tmux wrapper / fake HOME not active")
	}
	piBin := os.Getenv("DEVX_PI_BIN")
	if piBin == "" {
		piBin = findRealPi()
	}
	if st, err := os.Stat(piBin); err != nil || st.IsDir() {
		t.Skip("real Pi not available")
	}
	home, err := os.MkdirTemp(wrapper.Home, "pi-chat-launcher-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("launcher fixture retained at %s", home)
		} else {
			os.RemoveAll(home)
		}
	})
	repoRoot, _ := filepath.Abs("..")
	bin := filepath.Join(home, "bin", "devx")
	build := exec.Command("go", "build", "-o", bin, ".")
	build.Dir = repoRoot
	build.Env = append(os.Environ(), "GOFLAGS=")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build branch devx: %v\n%s", err, out)
	}
	worktree := filepath.Join(home, "worktree")
	configDir := filepath.Join(home, ".config", "devx")
	piDir := filepath.Join(home, "pi-config")
	for _, dir := range []string{worktree, configDir, piDir} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	name := fmt.Sprintf("pi-chat-cli-%d", time.Now().UnixNano())
	created := time.Now().UTC()
	sess := &session.Session{Name: name, Path: worktree, InstanceID: "pi-chat-cli-instance", CreatedAt: created}
	data, _ := json.Marshal(&session.SessionStore{Sessions: map[string]*session.Session{name: sess}})
	if err := os.WriteFile(filepath.Join(configDir, "sessions.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	faux := filepath.Join(repoRoot, "piagent", "testdata", "faux-model.ts")
	args := []string{"--offline", "--no-extensions", "--no-skills", "--no-context-files", "--no-mcp", "--no-approve", "--no-prompt-templates", "-e", faux, "--model", "devx-faux/faux-1", "--session-dir", filepath.Join(home, "pi-sessions")}
	argsJSON, _ := json.Marshal(args)
	binJSON, _ := json.Marshal(piBin)
	config := fmt.Sprintf("disable_caddy: true\ntarget: host\nports: []\nauto_check_updates: false\nweb_autostart: false\nusage:\n  enabled: false\npi_mcp:\n  pi_command: %s\n  pi_args: %s\n", binJSON, argsJSON)
	if err := os.WriteFile(filepath.Join(configDir, "config.yaml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	// tmux deliberately scrubs wrapper-routing env when creating panes. Restore
	// our known owner record and nonce inside this fixture pane. Remove TMUX
	// (but keep its real TMUX_PANE): inherited socket routing is forbidden by
	// the guard, and the CLI probes its pane explicitly through our wrapper.
	launch := func(extra ...string) string {
		argv := []string{"/usr/bin/env", "-u", "TMUX", "-u", "DEVX_PI_AGENT_ID", "HOME=" + home, "USERPROFILE=" + home, "XDG_CONFIG_HOME=" + filepath.Join(home, ".config"), "XDG_STATE_HOME=" + filepath.Join(home, ".local", "state"), "XDG_CACHE_HOME=" + filepath.Join(home, ".cache"), "PI_CODING_AGENT_DIR=" + piDir, "GATEPOST_HOST_DISABLE=1", "PATH=" + wrapper.BinDir + string(os.PathListSeparator) + os.Getenv("PATH")}
		for _, key := range []string{"DEVX_TMUXWRAP_OWNER", "DEVX_TMUXWRAP_REAL", "DEVX_TMUXWRAP_NONCE"} {
			value := os.Getenv(key)
			if value == "" {
				t.Fatalf("missing owned wrapper env %s", key)
			}
			argv = append(argv, key+"="+value)
		}
		argv = append(argv, bin, "pi")
		argv = append(argv, extra...)
		quoted := make([]string, len(argv))
		for i, arg := range argv {
			quoted[i] = shellQ(arg)
		}
		return strings.Join(quoted, " ")
	}
	tmux := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("tmux", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("guarded tmux %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	tmux("new-session", "-d", "-s", name, "-x", "120", "-y", "40", "-c", worktree, launch())
	t.Cleanup(func() { _ = exec.Command("tmux", "kill-session", "-t", "="+name).Run() })
	pane := tmux("display-message", "-p", "-t", "="+name+":0", "#{pane_id}")
	if !regexp.MustCompile(`^%[0-9]+$`).MatchString(pane) {
		t.Fatalf("unexpected pane id %q", pane)
	}
	type registry struct {
		Protocol        int    `json:"protocol"`
		Instance        string `json:"instance"`
		SessionID       string `json:"session_id"`
		PaneID          string `json:"pane_id"`
		Worktree        string `json:"worktree"`
		SessionInstance string `json:"session_instance"`
		CreatedAt       string `json:"session_created_at"`
		Socket          string `json:"socket"`
		Token           string `json:"token"`
	}
	registryPath := filepath.Join(worktree, ".devx", "pi-chat", strings.TrimPrefix(pane, "%")+".json")
	sockets := map[string]bool{}
	t.Cleanup(func() {
		for socket := range sockets {
			if regexp.MustCompile(`^/tmp/devx-pi-chat-[a-zA-Z0-9_-]+\.sock$`).MatchString(socket) {
				_ = os.Remove(socket)
			}
		}
	})
	var current registry
	request := func(reg registry, method, path string, body any) (int, []byte, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		transport := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", reg.Socket)
		}}
		defer transport.CloseIdleConnections()
		var payload []byte
		if body != nil {
			payload, _ = json.Marshal(body)
		}
		req, _ := http.NewRequestWithContext(ctx, method, "http://pi-chat"+path, bytes.NewReader(payload))
		req.Header.Set("Authorization", "Bearer "+reg.Token)
		res, err := (&http.Client{Transport: transport}).Do(req)
		if err != nil {
			return 0, nil, err
		}
		defer res.Body.Close()
		data, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
		return res.StatusCode, data, err
	}
	wait := func(timeout time.Duration, predicate func() bool, what string) {
		t.Helper()
		deadline := time.Now().Add(timeout)
		for time.Now().Before(deadline) {
			if predicate() {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		out, _ := exec.Command("tmux", "capture-pane", "-p", "-S", "-80", "-t", pane).CombinedOutput()
		t.Fatalf("timed out: %s\npane:\n%s", what, out)
	}
	wait(20*time.Second, func() bool {
		data, err := os.ReadFile(registryPath)
		if err != nil || json.Unmarshal(data, &current) != nil {
			return false
		}
		if current.Socket != "" {
			sockets[current.Socket] = true
		}
		status, _, err := request(current, "GET", "/snapshot", nil)
		return err == nil && status == 200
	}, "actual devx pi advertises Chat")
	if current.Protocol != 1 || current.Worktree != worktree || current.SessionInstance != sess.InstanceID || current.PaneID != pane || current.CreatedAt != created.Format(time.RFC3339Nano) || current.SessionID == "" {
		t.Fatalf("launcher identity mismatch: protocol=%d worktree=%q session_instance=%q pane=%q session_id=%q", current.Protocol, current.Worktree, current.SessionInstance, current.PaneID, current.SessionID)
	}
	type message struct {
		Role string `json:"role"`
		Text string `json:"text"`
	}
	type snapshot struct {
		Instance  string    `json:"instance"`
		SessionID string    `json:"session_id"`
		State     string    `json:"state"`
		Messages  []message `json:"messages"`
	}
	readSnapshot := func(reg registry) snapshot {
		_, data, err := request(reg, "GET", "/snapshot", nil)
		if err != nil {
			return snapshot{}
		}
		var s snapshot
		_ = json.Unmarshal(data, &s)
		return s
	}
	send := func(reg registry, id, text string) {
		t.Helper()
		status, data, err := request(reg, "POST", "/commands", map[string]any{"instance": reg.Instance, "session_id": reg.SessionID, "request_id": id, "action": "send", "text": text})
		if err != nil || status != 200 {
			t.Fatalf("launcher bridge send: %d %v %s", status, err, data)
		}
	}
	count := func(s snapshot, text string) int {
		n := 0
		for _, m := range s.Messages {
			if m.Role == "user" && m.Text == text {
				n++
			}
		}
		return n
	}
	send(current, "d7d22022-7cb2-4146-8220-d8963941a101", "launcher-first")
	wait(10*time.Second, func() bool {
		s := readSnapshot(current)
		return s.State == "idle" && count(s, "launcher-first") == 1 && strings.Contains(fmt.Sprint(s.Messages), "ECHO: launcher-first")
	}, "launcher Pi accepts bridge prompt")
	wait(5*time.Second, func() bool {
		out, _ := exec.Command("tmux", "capture-pane", "-p", "-t", pane).CombinedOutput()
		return strings.Contains(string(out), "ECHO: launcher-first")
	}, "same interactive TUI displays web-origin reply")
	first := current
	// Relaunch only our exact pane through the same CLI, resuming Pi's selected
	// session. Registry generation must rotate while conversation ID/history stay.
	tmux("respawn-pane", "-k", "-t", pane, "-c", worktree, launch("--continue"))
	wait(20*time.Second, func() bool {
		data, err := os.ReadFile(registryPath)
		if err != nil || json.Unmarshal(data, &current) != nil || current.Instance == first.Instance {
			return false
		}
		sockets[current.Socket] = true
		s := readSnapshot(current)
		return s.SessionID == first.SessionID && count(s, "launcher-first") == 1
	}, "actual devx pi --continue restores the same conversation")
	if current.SessionID != first.SessionID {
		t.Fatal("--continue changed conversation")
	}
	send(current, "d7d22022-7cb2-4146-8220-d8963941a102", "launcher-resumed")
	wait(10*time.Second, func() bool {
		s := readSnapshot(current)
		return s.State == "idle" && count(s, "launcher-first") == 1 && count(s, "launcher-resumed") == 1 && strings.Contains(fmt.Sprint(s.Messages), "ECHO: launcher-resumed")
	}, "resumed launcher accepts another web prompt")
	t.Logf("actual devx pi launcher and --continue passed; pane=%s pi_session=%s", pane, current.SessionID)
}
