package web

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jfox85/devx/internal/tmuxfixture"
	"github.com/jfox85/devx/pichat"
	"github.com/jfox85/devx/session"
)

// TestPiChatRealPiE2E runs the shipped extension in a real interactive Pi TUI,
// backed by a deterministic local provider. Every tmux operation is fenced to
// a fixture-owned socket; the user's sessions, settings and credentials are
// never read or changed. The Go handlers are served through real HTTP + auth.
func TestPiChatRealPiE2E(t *testing.T) {
	subagentsFixture := os.Getenv("DEVX_PI_CHAT_SUBAGENTS_E2E") == "1" || os.Getenv("DEVX_PI_CHAT_NOTICE_E2E") == "1"
	if os.Getenv("DEVX_PI_E2E") == "0" {
		t.Skip("DEVX_PI_E2E=0")
	}
	piBin := os.Getenv("DEVX_PI_BIN")
	if piBin == "" {
		// Gatepost's shim resolves itself relative to HOME, which is deliberately
		// fake here. Find the real CLI rather than recursively executing that shim.
		for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
			candidate := filepath.Join(dir, "pi")
			if strings.Contains(candidate, "/.gatepost/") {
				continue
			}
			if st, err := os.Stat(candidate); err == nil && !st.IsDir() && st.Mode()&0111 != 0 {
				piBin = candidate
				break
			}
		}
		if piBin == "" {
			t.Skip("real Pi CLI not installed (set DEVX_PI_BIN)")
		}
	}
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	opts := tmuxfixture.Options{}
	// This package's TestMain already installs a default-socket-denying wrapper.
	// A nested fixture must execute the real tmux binary with the *validated*
	// argv supplied by its own guard, rather than feed -S to that wrapper.
	if wrapper := tmuxfixture.ActiveWrapper(); wrapper != nil {
		if wrapper.RealTmux == "" {
			t.Skip("real tmux unavailable")
		}
		opts.Exec = func(argv, env []string) (string, error) {
			c := exec.Command(wrapper.RealTmux, argv...)
			c.Env = env
			out, err := c.CombinedOutput()
			if err != nil {
				return "", fmt.Errorf("fixture tmux: %w: %s", err, out)
			}
			return strings.TrimSpace(string(out)), nil
		}
	}
	fx, err := tmuxfixture.New(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := fx.Cleanup(); err != nil {
			t.Errorf("tmux cleanup: %v", err)
		}
		os.RemoveAll(fx.Dir())
	})
	root, err := os.MkdirTemp("/tmp", "dxpc-e2e-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("Pi fixture retained at %s", root)
		} else {
			os.RemoveAll(root)
		}
	})
	home := filepath.Join(root, "home")
	worktree := filepath.Join(root, "worktree")
	piDir := filepath.Join(root, "pi-config")
	for _, dir := range []string{home, worktree, piDir} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if os.Getenv("DEVX_PI_CHAT_EXPANDED_E2E") == "1" {
		// Keep the fixture compactable without emitting a huge browser transcript.
		if err := os.WriteFile(filepath.Join(piDir, "settings.json"), []byte(`{"compaction":{"enabled":false,"keepRecentTokens":1000,"reserveTokens":1024}}`), 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	created := time.Now().UTC()
	sess := &session.Session{Name: "pi-chat-e2e", Path: worktree, InstanceID: "pi-chat-fixture", CreatedAt: created}
	if err := (&session.SessionStore{Sessions: map[string]*session.Session{sess.Name: sess}}).Overwrite(); err != nil {
		t.Fatal(err)
	}
	bridge, _ := filepath.Abs("../pichat/bridge.mjs")
	if os.Getenv("DEVX_PI_CHAT_HOTUPDATE_E2E") == "1" || subagentsFixture {
		var err error
		bridge, err = pichat.WriteExtension(filepath.Join(home, ".config", "devx", "pi-chat"))
		if err != nil {
			t.Fatal(err)
		}
		t.Setenv("DEVX_PI_CHAT_TEST_UPDATE_ROOT", root)
	}
	faux, _ := filepath.Abs("testdata/pi-chat-activity.ts")
	earlyTransform := filepath.Join(root, "early-input.mjs")
	lateTransform := filepath.Join(root, "late-input.mjs")
	if err := os.WriteFile(earlyTransform, []byte(`export default function(pi){pi.on("input",async e=>{if(e.text==="EARLY_TRANSFORM"){await new Promise(r=>setTimeout(r,20));return {action:"transform",text:"early transformed input"}}return {action:"continue"}})}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lateTransform, []byte(`export default function(pi){pi.on("input",async (e,ctx)=>{if(e.text==="UI_DIALOG"){await ctx.ui.confirm("Live e2e confirmation","Approve this test action?");return {action:"handled"}}if(e.text==="LATE_TRANSFORM"){await new Promise(r=>setTimeout(r,20));return {action:"transform",text:"late transformed input"}}if(e.text==="HANDLED_WITHOUT_TURN")return {action:"handled"};return {action:"continue"}})}`), 0600); err != nil {
		t.Fatal(err)
	}

	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }
	argv := []string{"/usr/bin/env", "-u", "DEVX_PI_AGENT_ID", "PI_CODING_AGENT_DIR=" + piDir, "GATEPOST_HOST_DISABLE=1", "DEVX_PI_CHAT_DIR=" + filepath.Join(worktree, ".devx", "pi-chat"), "DEVX_PI_CHAT_WORKTREE=" + worktree, "DEVX_PI_CHAT_SESSION_INSTANCE=" + sess.InstanceID, "DEVX_PI_CHAT_SESSION_CREATED_AT=" + created.Format(time.RFC3339Nano), piBin, "--offline", "--no-extensions", "--no-skills", "--no-context-files", "--no-mcp", "--no-approve", "--no-prompt-templates", "-e", faux, "-e", earlyTransform, "-e", bridge, "-e", lateTransform, "--model", "devx-faux/faux-1", "--session-dir", filepath.Join(root, "sessions")}
	if subagentsFixture {
		module := os.Getenv("DEVX_PI_SUBAGENTS_RPC_MODULE")
		if module == "" {
			if account, err := user.Current(); err == nil {
				module = filepath.Join(account.HomeDir, ".pi", "agent", "npm", "node_modules", "pi-subagents", "src", "extension", "rpc.js")
			}
		}
		if _, err := os.Stat(module); err != nil {
			t.Skip("installed pi-subagents public RPC module required for optional observer E2E")
		}
		control := filepath.Join(root, "subagents-control.json")
		if err := os.WriteFile(control, []byte(`{"jobs":[],"foregroundStage":"pending","mode":"unavailable"}`), 0600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("DEVX_PI_SUBAGENTS_RPC_MODULE", module)
		t.Setenv("DEVX_PI_SUBAGENTS_CONTROL", control)
		t.Setenv("DEVX_PI_CHAT_SUBAGENTS_TEST_ROOT", root)
		extra, _ := filepath.Abs("testdata/pi-chat-subagents.ts")
		for index, arg := range argv {
			if arg == bridge {
				argv = append(argv[:index-1], append([]string{"-e", extra}, argv[index-1:]...)...)
				break
			}
		}
	}
	parts := make([]string, len(argv))
	for i, arg := range argv {
		parts[i] = quote(arg)
	}
	if err := fx.NewSession(sess.Name, worktree, strings.Join(parts, " ")); err != nil {
		t.Fatal(err)
	}
	oldOutput, oldRun := execTmuxOutput, execTmuxRun
	execTmuxOutput = func(args ...string) ([]byte, error) { out, err := fx.Run(args...); return []byte(out), err }
	execTmuxRun = func(args ...string) error { _, err := fx.Run(args...); return err }
	t.Cleanup(func() { execTmuxOutput, execTmuxRun = oldOutput, oldRun })
	server := httptest.NewServer(authMiddleware("e2e-private-token", piChatMux()))
	defer server.Close()
	target := func(path string) string {
		return server.URL + path + "?name=" + url.QueryEscape(sess.Name) + "&window=0"
	}
	request := func(method, path string, body any) (int, []byte) {
		t.Helper()
		var data []byte
		if body != nil {
			data, _ = json.Marshal(body)
		}
		req, _ := http.NewRequest(method, path, bytes.NewReader(data))
		req.Header.Set("Authorization", "Bearer e2e-private-token")
		req.Header.Set("Origin", server.URL)
		res, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		return res.StatusCode, b
	}
	type discovery struct {
		Available bool           `json:"available"`
		Binding   piChatBinding  `json:"binding"`
		Snapshot  piChatSnapshot `json:"snapshot"`
	}
	discover := func() discovery {
		_, b := request("GET", target("/api/pi-chat"), nil)
		var d discovery
		if err := json.Unmarshal(b, &d); err != nil {
			t.Fatalf("discovery: %v %s", err, b)
		}
		return d
	}
	var d discovery
	wait := func(timeout time.Duration, predicate func() bool, what string) {
		t.Helper()
		end := time.Now().Add(timeout)
		for time.Now().Before(end) {
			if predicate() {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		pane, _ := fx.Run("capture-pane", "-p", "-S", "-80", "-t", "="+sess.Name+":0")
		t.Fatalf("timed out: %s\npane:\n%s", what, pane)
	}
	wait(20*time.Second, func() bool { d = discover(); return d.Available }, "real Pi bridge ready")
	// Killing a test tmux session need not run Pi's graceful extension shutdown.
	// Remove only the socket advertised by this fixture's own private registry.
	registryPath := filepath.Join(worktree, ".devx", "pi-chat", strings.TrimPrefix(d.Binding.PaneID, "%")+".json")
	fixtureInstance := d.Binding.Instance
	fixturePID := 0
	if data, err := os.ReadFile(registryPath); err == nil {
		var registry piChatRegistry
		if json.Unmarshal(data, &registry) == nil {
			fixturePID = registry.PID
		}
	}
	t.Cleanup(func() {
		data, err := os.ReadFile(registryPath)
		if err != nil {
			return
		}
		var registry piChatRegistry
		if json.Unmarshal(data, &registry) == nil && (registry.Instance == fixtureInstance || (os.Getenv("DEVX_PI_CHAT_HOTUPDATE_E2E") == "1" && fixturePID > 0 && registry.PID == fixturePID)) && piChatSocket.MatchString(registry.Socket) {
			_ = os.Remove(registry.Socket)
		}
	})

	if d.Snapshot.Model != "devx-faux/faux-1" {
		t.Fatalf("unexpected model %q", d.Snapshot.Model)
	}
	// The non-Pi window must not acquire Chat just because its title says Pi.
	if _, err := fx.Run("new-window", "-d", "-t", "="+sess.Name, "-n", "pi", "sleep 86400"); err != nil {
		t.Fatal(err)
	}
	code, body := request("GET", strings.Replace(target("/api/pi-chat"), "window=0", "window=1", 1), nil)
	if code != 200 || !strings.Contains(string(body), `"available":false`) {
		t.Fatalf("other TUI got Chat: %d %s", code, body)
	}
	// Wait for the actual TUI to render, then submit a message as a terminal user.
	wait(10*time.Second, func() bool {
		out, _ := fx.Run("capture-pane", "-p", "-t", "="+sess.Name+":0")
		return strings.Contains(out, "faux")
	}, "Pi TUI render")
	if _, err := fx.Run("send-keys", "-t", "="+sess.Name+":0", "-l", "tui-first"); err != nil {
		t.Fatal(err)
	}
	if _, err := fx.Run("send-keys", "-t", "="+sess.Name+":0", "Enter"); err != nil {
		t.Fatal(err)
	}
	countText := func(s piChatSnapshot, text string, role string) int {
		n := 0
		for _, m := range s.Messages {
			if m.Role == role && m.Text == text {
				n++
			}
		}
		return n
	}
	wait(15*time.Second, func() bool {
		d = discover()
		return d.Snapshot.State == "idle" && countText(d.Snapshot, "tui-first", "user") == 1 && strings.Contains(fmt.Sprint(d.Snapshot.Messages), "ECHO: tui-first")
	}, "TUI turn shared with web history")
	if os.Getenv("DEVX_PI_CHAT_HOTUPDATE_E2E") == "1" || subagentsFixture {
		// This independent lifecycle scenario starts before the baseline's
		// intentionally unknown handled-input receipt, which must fence updates.
		runPiChatBrowserE2E(t, sess, fx)
		return
	}
	// Open actual streaming HTTP; an initial authoritative snapshot is required.
	connectStream := func() (*http.Response, *bufio.Scanner, context.CancelFunc) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		req, _ := http.NewRequestWithContext(ctx, "GET", target("/api/pi-chat/events")+"&instance="+d.Binding.Instance, nil)
		req.Header.Set("Authorization", "Bearer e2e-private-token")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		scanner := bufio.NewScanner(res.Body)
		scanner.Buffer(make([]byte, 4096), 4<<20)
		return res, scanner, cancel
	}
	nextSnapshot := func(scanner *bufio.Scanner) piChatSnapshot {
		t.Helper()
		for scanner.Scan() {
			line := scanner.Text()
			if strings.HasPrefix(line, "data: ") {
				var s piChatSnapshot
				if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &s); err != nil {
					t.Fatal(err)
				}
				return s
			}
		}
		t.Fatalf("SSE ended before snapshot: %v", scanner.Err())
		return piChatSnapshot{}
	}
	stream, scanner, cancel := connectStream()
	defer cancel()
	defer stream.Body.Close()
	initial := nextSnapshot(scanner)
	if countText(initial, "tui-first", "user") != 1 {
		t.Fatalf("initial history missing: %+v", initial)
	}
	send := piChatCommand{Instance: d.Binding.Instance, SessionID: d.Binding.SessionID, RequestID: "61bf5735-fbc4-4d99-b908-034afbf675b1", Action: "send", Text: "SLOW web-second"}
	code, body = request("POST", target("/api/pi-chat/commands"), send)
	if code != 200 {
		t.Fatalf("send: %d %s", code, body)
	}
	var running piChatSnapshot
	partial := ""
	for i := 0; i < 50; i++ {
		s := nextSnapshot(scanner)
		if s.State == "running" && s.RunID != "" {
			for _, m := range s.Messages {
				if m.Role == "assistant" && m.Streaming && strings.HasPrefix(m.Text, "ECHO: SLOW web-second") && len(m.Text) > 0 {
					running = s
					partial = m.Text
					break
				}
			}
		}
		if partial != "" {
			break
		}
	}
	if partial == "" {
		t.Fatal("never observed real streamed assistant text")
	}
	// Replay the same request after a simulated transport disconnect: no second
	// user message may be added and the receipt must resolve to accepted.
	stream.Body.Close()
	cancel()
	code, body = request("POST", target("/api/pi-chat/commands"), send)
	if code != 200 {
		t.Fatalf("idempotent replay: %d %s", code, body)
	}
	var receipt piChatReceipt
	if err := json.Unmarshal(body, &receipt); err != nil {
		t.Fatalf("decode replayed receipt: %v", err)
	}
	if receipt.State != "accepted" {
		t.Fatalf("replayed receipt: %+v", receipt)
	}
	code, body = request("GET", target("/api/pi-chat/commands")+"&instance="+send.Instance+"&request_id="+send.RequestID, nil)
	if code != 200 || !strings.Contains(string(body), `"accepted"`) {
		t.Fatalf("reconcile: %d %s", code, body)
	}
	// Stop must apply to the run observed before disconnect, then settle Pi.
	stop := piChatCommand{Instance: send.Instance, SessionID: send.SessionID, RequestID: "61bf5735-fbc4-4d99-b908-034afbf675b2", Action: "stop", RunID: running.RunID}
	code, body = request("POST", target("/api/pi-chat/commands"), stop)
	if code != 200 || !strings.Contains(string(body), `"accepted"`) {
		t.Fatalf("stop: %d %s", code, body)
	}
	wait(10*time.Second, func() bool { d = discover(); return d.Snapshot.State == "idle" }, "Stop settles Pi")
	reconnect, reScanner, reCancel := connectStream()
	defer reCancel()
	defer reconnect.Body.Close()
	full := nextSnapshot(reScanner)
	if full.Instance != initial.Instance || full.SessionID != initial.SessionID {
		t.Fatal("reconnect changed live Pi")
	}
	if countText(full, "tui-first", "user") != 1 || countText(full, "SLOW web-second", "user") != 1 {
		t.Fatalf("history lost or duplicated: %+v", full.Messages)
	}
	seen := map[string]bool{}
	for _, m := range full.Messages {
		if seen[m.ID] {
			t.Fatalf("duplicate message ID after reconnect: %s", m.ID)
		}
		seen[m.ID] = true
	}
	if full.Revision <= initial.Revision {
		t.Fatal("stream revision did not advance")
	}
	// A delayed Stop for this ended run must not touch the next turn.
	send.RequestID = "61bf5735-fbc4-4d99-b908-034afbf675b3"
	send.Text = "SLOW third-run"
	code, body = request("POST", target("/api/pi-chat/commands"), send)
	if code != 200 {
		t.Fatalf("next send: %d %s", code, body)
	}
	wait(5*time.Second, func() bool { d = discover(); return d.Snapshot.RunID != "" && d.Snapshot.RunID != running.RunID }, "next run starts")
	stop.RequestID = "61bf5735-fbc4-4d99-b908-034afbf675b4"
	code, body = request("POST", target("/api/pi-chat/commands"), stop)
	if code != 200 || !strings.Contains(string(body), `"rejected"`) {
		t.Fatalf("delayed Stop was not fenced: %d %s", code, body)
	}
	stop.RequestID = "61bf5735-fbc4-4d99-b908-034afbf675b5"
	stop.RunID = d.Snapshot.RunID
	request("POST", target("/api/pi-chat/commands"), stop)
	wait(10*time.Second, func() bool { d = discover(); return d.Snapshot.State == "idle" }, "third run stopped")
	// Pi input extensions on either side of the bridge may asynchronously
	// transform the original text; acceptance belongs to a request, not text.
	for i, tc := range []struct{ input, accepted string }{{"EARLY_TRANSFORM", "early transformed input"}, {"LATE_TRANSFORM", "late transformed input"}} {
		send.RequestID = fmt.Sprintf("61bf5735-fbc4-4d99-b908-034afbf676%02d", i)
		send.Text = tc.input
		code, body = request("POST", target("/api/pi-chat/commands"), send)
		if code != 200 {
			t.Fatalf("transform send: %d %s", code, body)
		}
		wait(10*time.Second, func() bool {
			d = discover()
			return d.Snapshot.State == "idle" && countText(d.Snapshot, tc.accepted, "user") == 1
		}, "transformed turn completes")
		code, body = request("GET", target("/api/pi-chat/commands")+"&instance="+send.Instance+"&request_id="+send.RequestID, nil)
		if code != 200 || !strings.Contains(string(body), `"accepted"`) {
			t.Fatalf("transformed receipt: %d %s", code, body)
		}
	}
	send.RequestID = "61bf5735-fbc4-4d99-b908-034afbf67602"
	send.Text = "HANDLED_WITHOUT_TURN"
	code, body = request("POST", target("/api/pi-chat/commands"), send)
	if code != 200 {
		t.Fatalf("handled send: %d %s", code, body)
	}
	wait(6*time.Second, func() bool { d = discover(); return d.Snapshot.State == "idle" }, "handled input must not leave Chat permanently busy")
	if countText(d.Snapshot, "HANDLED_WITHOUT_TURN", "user") != 0 {
		t.Fatal("handled input incorrectly appeared as accepted user turn")
	}
	code, body = request("GET", target("/api/pi-chat/commands")+"&instance="+send.Instance+"&request_id="+send.RequestID, nil)
	if code != 200 || !strings.Contains(string(body), `"unknown"`) {
		t.Fatalf("handled receipt must remain uncertain: %d %s", code, body)
	}
	send.RequestID = "61bf5735-fbc4-4d99-b908-034afbf67603"
	send.Text = "after-handled"
	code, body = request("POST", target("/api/pi-chat/commands"), send)
	if code != 200 {
		t.Fatalf("after handled send: %d %s", code, body)
	}
	wait(10*time.Second, func() bool {
		d = discover()
		return d.Snapshot.State == "idle" && countText(d.Snapshot, "after-handled", "user") == 1
	}, "new send after handled input")
	// Real tool-call boundaries must produce one structured card per call,
	// including after persistence rebuilds and an authoritative reconnect.
	send.RequestID = "61bf5735-fbc4-4d99-b908-034afbf67604"
	send.Text = "MULTITURN"
	code, body = request("POST", target("/api/pi-chat/commands"), send)
	if code != 200 {
		t.Fatalf("tool send: %d %s", code, body)
	}
	wait(10*time.Second, func() bool {
		d = discover()
		return d.Snapshot.State == "idle" && strings.Contains(fmt.Sprint(d.Snapshot.Messages), "done after 2 steps")
	}, "tool turns complete")
	tools := 0
	toolIDs := map[string]bool{}
	for _, m := range d.Snapshot.Messages {
		if m.Role == "tool" {
			if toolIDs[m.ID] {
				t.Fatalf("duplicated tool card %s", m.ID)
			}
			toolIDs[m.ID] = true
			tools++
		}
	}
	if tools != 2 {
		t.Fatalf("expected two real tool-result cards, got %d: %+v", tools, d.Snapshot.Messages)
	}
	// An extension's blocking TUI dialog must be discoverable as waiting for
	// the human; Escape in that same TUI resolves it without inventing a turn.
	send.RequestID = "61bf5735-fbc4-4d99-b908-034afbf67605"
	send.Text = "UI_DIALOG"
	code, body = request("POST", target("/api/pi-chat/commands"), send)
	if code != 200 {
		t.Fatalf("dialog send: %d %s", code, body)
	}
	wait(5*time.Second, func() bool {
		d = discover()
		return d.Snapshot.State == "waiting" && d.Snapshot.Waiting != nil && d.Snapshot.Waiting.Title == "Live e2e confirmation"
	}, "extension dialog waiting state")
	if _, err := fx.Run("send-keys", "-t", "="+sess.Name+":0", "Escape"); err != nil {
		t.Fatal(err)
	}
	wait(6*time.Second, func() bool { d = discover(); return d.Snapshot.State == "idle" && d.Snapshot.Waiting == nil }, "TUI resolves extension dialog")
	if os.Getenv("DEVX_PI_CHAT_BROWSER_E2E") == "1" {
		runPiChatBrowserE2E(t, sess, fx)
	}
	t.Logf("real Pi e2e passed: TUI history, web Send, streaming, request replay/receipt, Stop, reconnect, non-Pi tab; session=%s", initial.SessionID)
}

// runPiChatBrowserE2E serves the current embedded build and real conversation
// routes. It deliberately does not start ttyd; Terminal's display is a fixture,
// while its backing Pi process is the same live TUI throughout.
func runPiChatBrowserE2E(t *testing.T, sess *session.Session, fx *tmuxfixture.Fixture) {
	t.Helper()
	mux := http.NewServeMux()
	registerPiChatRoutes(mux)
	registerStaticRoutes(mux)
	mux.HandleFunc("GET /api/sessions", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"sessions": []map[string]any{{"name": sess.Name, "display_name": "Pi chat live e2e", "project_alias": "devx", "branch": "main", "target_type": "host", "ports": map[string]int{}, "routes": map[string]string{}, "stale": map[string]any{}, "status": map[string]any{"priority": 5, "color": "green", "badges": []string{}}}}, "stale_summary": map[string]int{"total": 1}})
	})
	mux.HandleFunc("GET /api/windows", func(w http.ResponseWriter, r *http.Request) {
		out, err := fx.Run("list-windows", "-t", "="+sess.Name, "-F", "#{window_index}\t#{window_name}\t#{window_active}")
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		windows := []map[string]any{}
		for _, line := range strings.Split(out, "\n") {
			f := strings.Split(line, "\t")
			if len(f) != 3 {
				continue
			}
			index, err := strconv.Atoi(f[0])
			if err != nil {
				t.Errorf("invalid fixture window index %q: %v", f[0], err)
				http.Error(w, "invalid fixture window index", http.StatusInternalServerError)
				return
			}
			windows = append(windows, map[string]any{"index": index, "name": f[1], "active": f[2] == "1"})
		}
		writeJSON(w, 200, map[string]any{"windows": windows})
	})
	mux.HandleFunc("POST /api/switch-window", func(w http.ResponseWriter, r *http.Request) {
		index := r.URL.Query().Get("window")
		if index != "0" && index != "1" {
			http.Error(w, "bad window", 400)
			return
		}
		_, err := fx.Run("select-window", "-t", "="+sess.Name+":"+index)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		writeJSON(w, 200, map[string]any{})
	})
	if os.Getenv("DEVX_PI_CHAT_HOTUPDATE_E2E") == "1" {
		mux.HandleFunc("POST /api/e2e/editor", func(w http.ResponseWriter, r *http.Request) {
			var body struct {
				State string `json:"state"`
			}
			if json.NewDecoder(r.Body).Decode(&body) != nil {
				http.Error(w, "bad fixture input", 400)
				return
			}
			var err error
			if body.State == "draft" {
				_, err = fx.Run("send-keys", "-t", "="+sess.Name+":0", "-l", "--", "unsent native editor input")
			} else if body.State == "clear" {
				_, err = fx.Run("send-keys", "-t", "="+sess.Name+":0", "C-u")
			} else {
				http.Error(w, "bad fixture state", 400)
				return
			}
			if err != nil {
				http.Error(w, err.Error(), 500)
				return
			}
			writeJSON(w, 200, map[string]any{"ok": true})
		})
	}
	mux.HandleFunc("GET /api/settings", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"artifact_trigger_key": "Ctrl+Space", "usage_enabled": false})
	})
	mux.HandleFunc("GET /api/asks/pending", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, map[string]any{"requests": []any{}}) })
	mux.HandleFunc("GET /api/artifacts", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, map[string]any{"artifacts": []any{}}) })
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, map[string]any{}) })
	mux.HandleFunc("/terminal/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		if _, err := io.WriteString(w, "<html><body style='background:#090d16;color:#b1bac8'>Terminal display fixture. Live Pi remains in tmux.</body></html>"); err != nil {
			t.Errorf("write terminal fixture: %v", err)
		}
	})
	server := httptest.NewServer(authMiddleware("e2e-private-token", mux))
	defer server.Close()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal("node required for opted-in browser e2e")
	}
	output, _ := filepath.Abs("../.artifacts/pi-chat/live-browser")
	script := "pi_chat_browser_e2e.mjs"
	if os.Getenv("DEVX_PI_CHAT_EXPANDED_E2E") == "1" {
		script = "pi_chat_expanded_browser_e2e.mjs"
		output, _ = filepath.Abs("../.artifacts/pi-chat/expanded-chat/e2e")
	}
	if os.Getenv("DEVX_PI_CHAT_HOTUPDATE_E2E") == "1" {
		script = "pi_chat_hotupdate_browser_e2e.mjs"
		output, _ = filepath.Abs("../.artifacts/pi-chat/hot-update/e2e")
	}
	if os.Getenv("DEVX_PI_CHAT_SUBAGENTS_E2E") == "1" {
		script = "pi_chat_subagents_browser_e2e.mjs"
		output, _ = filepath.Abs("../.artifacts/pi-chat/subagents/e2e")
	}
	if os.Getenv("DEVX_PI_CHAT_NOTICE_E2E") == "1" {
		script = "pi_chat_notices_browser_e2e.mjs"
		output, _ = filepath.Abs("../.artifacts/pi-chat/subagent-notices/e2e")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, node, script, server.URL, output)
	// The test's HOME is isolated, but browser executables were installed in
	// the account's normal cache. Only locate those binaries; Chromium still
	// creates its own disposable profile and never opens the user's profile.
	if os.Getenv("PLAYWRIGHT_BROWSERS_PATH") == "" {
		if account, err := user.Current(); err == nil {
			cache := filepath.Join(account.HomeDir, ".cache", "ms-playwright")
			if runtime.GOOS == "darwin" {
				cache = filepath.Join(account.HomeDir, "Library", "Caches", "ms-playwright")
			}
			cmd.Env = append(os.Environ(), "PLAYWRIGHT_BROWSERS_PATH="+cache)
		}
	}

	out, err := cmd.CombinedOutput()
	if err != nil {
		pane, _ := fx.Run("capture-pane", "-p", "-t", "="+sess.Name+":0", "-S", "-50")
		t.Fatalf("real browser e2e: %v\n%s\nPi TUI tail:\n%s", err, out, pane)
	}
	t.Log(string(out))
}
