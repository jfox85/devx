package web

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jfox85/devx/session"
)

type piChatFixture struct {
	sess        *session.Session
	registry    piChatRegistry
	calls       atomic.Int32
	snapshot    atomic.Value
	image       atomic.Value
	lastCommand atomic.Value
	// postState and getState override the receipt state the fixture answers
	// with for POST and GET /commands; unset means "accepted".
	postState atomic.Value
	getState  atomic.Value
	// postError is the reason given with the POST receipt, if set.
	postError atomic.Value
	// snapshots counts how often the conversation was read.
	snapshots atomic.Int32
	// noCommands makes POST /commands answer 404, like a bridge that cannot
	// take commands.
	noCommands atomic.Bool
	// noCommandsInWindow makes POST /commands answer 404 when the last
	// connection was made to this tmux window, like a bridge there that
	// cannot take commands while another window's can.
	noCommandsInWindow atomic.Value
	lastWindow         atomic.Value
}

func fixtureState(v *atomic.Value) string {
	if state, ok := v.Load().(string); ok {
		return state
	}
	return "accepted"
}

func setupPiChat(t *testing.T) *piChatFixture {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("private Pi bridge fixture requires Unix-domain sockets and POSIX registry ownership")
	}
	sess := setupArtifactAPITest(t)
	sess.InstanceID = "test-instance"
	sess.CreatedAt = time.Now().UTC()
	store := &session.SessionStore{Sessions: map[string]*session.Session{sess.Name: sess}}
	if err := store.Overwrite(); err != nil {
		t.Fatal(err)
	}
	f := &piChatFixture{sess: sess}
	// Unix-domain sockets must fit within Darwin's short sockaddr_un limit.
	file, err := os.CreateTemp("/tmp", "devx-pi-chat-*.sock")
	if err != nil {
		t.Fatal(err)
	}
	socket := file.Name()
	file.Close()
	os.Remove(socket)
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	f.registry = piChatRegistry{Protocol: 1, Instance: "launch-a", SessionID: "pi-session-a", PaneID: "%42", PID: os.Getpid(), Socket: socket, Token: "private-token-abcdefghijklmnopqrstuvwxyz", Worktree: sess.Path, SessionInstance: sess.InstanceID, SessionCreatedAt: sess.CreatedAt.Format(time.RFC3339Nano)}
	f.image.Store(`{"instance":"launch-a","session_id":"pi-session-a","history_generation":0,"message_id":"m1","index":0,"mime_type":"image/png","data":"` + testChatPNG + `"}`)
	f.snapshot.Store(`{"instance":"launch-a","session_id":"pi-session-a","revision":1,"state":"idle","model":"faux","messages":[{"id":"m1","role":"assistant","text":"hello"}]}`)
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+f.registry.Token {
			http.Error(w, "bad token", 401)
			return
		}
		switch r.URL.Path {
		case "/image":
			if _, err := io.WriteString(w, f.image.Load().(string)); err != nil {
				t.Errorf("write image fixture: %v", err)
			}
		case "/capabilities":
			if _, err := io.WriteString(w, `{"instance":"launch-a","session_id":"pi-session-a","commands":[{"name":"help","source":"builtin","native":true}],"models":[],"thinking_levels":["off","high"]}`); err != nil {
				t.Errorf("write Pi chat fixture: %v", err)
			}
		case "/history":
			if _, err := io.WriteString(w, `{"instance":"launch-a","session_id":"pi-session-a","revision":1,"messages":[{"id":"older","role":"user","text":"earlier question"}],"before":"older","has_more":false}`); err != nil {
				t.Errorf("write Pi chat fixture: %v", err)
			}
		case "/snapshot":
			f.snapshots.Add(1)
			if _, err := io.WriteString(w, f.snapshot.Load().(string)); err != nil {
				t.Errorf("write Pi chat fixture: %v", err)
			}
		case "/commands":
			if r.Method == http.MethodPost {
				f.calls.Add(1)
				if win, ok := f.noCommandsInWindow.Load().(string); f.noCommands.Load() || (ok && f.lastWindow.Load() == win) {
					http.NotFound(w, r)
					return
				}
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Errorf("decode command fixture: %v", err)
					http.Error(w, "invalid command fixture request", http.StatusBadRequest)
					return
				}
				f.lastCommand.Store(body)
				reason, _ := f.postError.Load().(string)
				if err := json.NewEncoder(w).Encode(map[string]any{"request_id": body["request_id"], "state": fixtureState(&f.postState), "error": reason}); err != nil {
					t.Errorf("encode receipt fixture: %v", err)
				}
			} else {
				if err := json.NewEncoder(w).Encode(map[string]any{"request_id": r.URL.Query().Get("request_id"), "state": fixtureState(&f.getState)}); err != nil {
					t.Errorf("encode receipt fixture: %v", err)
				}
			}
		default:
			http.NotFound(w, r)
		}
	})}
	go func() {
		if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			t.Errorf("serve Pi chat fixture: %v", err)
		}
	}()
	t.Cleanup(func() { server.Close(); os.Remove(socket) })
	f.writeRegistry(t)
	oldOutput, oldRun := execTmuxOutput, execTmuxRun
	execTmuxRun = func(args ...string) error { return fmt.Errorf("no web group") }
	execTmuxOutput = func(args ...string) ([]byte, error) { return []byte("%42\t@7\t0"), nil }
	t.Cleanup(func() { execTmuxOutput, execTmuxRun = oldOutput, oldRun })
	return f
}
func (f *piChatFixture) writeRegistry(t *testing.T) {
	t.Helper()
	dir := filepath.Join(f.sess.Path, ".devx", "pi-chat")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(f.registry)
	if err := os.WriteFile(filepath.Join(dir, "42.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
}
func (f *piChatFixture) target(path string) string {
	return path + "?name=" + url.QueryEscape(f.sess.Name) + "&window=0"
}
func piChatMux() *http.ServeMux { mux := http.NewServeMux(); registerAPIRoutes(mux); return mux }
func piChatRequest(t *testing.T, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	r.Header.Set("Origin", "http://example.com")
	w := httptest.NewRecorder()
	piChatMux().ServeHTTP(w, r)
	return w
}
func TestPiChatDiscovery(t *testing.T) {
	f := setupPiChat(t)
	w := piChatRequest(t, "GET", f.target("/api/pi-chat"), "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"available":true`) || !strings.Contains(w.Body.String(), `"hello"`) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	for _, secret := range []string{f.registry.Token, f.registry.Socket, "session_created_at"} {
		if strings.Contains(w.Body.String(), secret) {
			t.Fatalf("leaked metadata %q", secret)
		}
	}
}
func TestPiChatOtherTUIsUnavailable(t *testing.T) {
	f := setupPiChat(t)
	os.Remove(filepath.Join(f.sess.Path, ".devx", "pi-chat", "42.json"))
	w := piChatRequest(t, "GET", f.target("/api/pi-chat"), "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"available":false`) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}
func TestPiChatRejectsStaleRegistry(t *testing.T) {
	for _, field := range []string{"instance", "session", "worktree", "created", "socket", "protocol", "container", "symlink"} {
		t.Run(field, func(t *testing.T) {
			f := setupPiChat(t)
			switch field {
			case "instance":
				f.registry.SessionInstance = "old"
			case "session":
				f.registry.SessionID = "other"
			case "worktree":
				f.registry.Worktree = t.TempDir()
			case "created":
				f.registry.SessionCreatedAt = time.Now().Add(-time.Hour).Format(time.RFC3339Nano)
			case "socket":
				f.registry.Socket = "/tmp/arbitrary.sock"
			case "protocol":
				f.registry.Protocol = 2
			case "container":
				f.sess.Target.Type = "docker"
				store := &session.SessionStore{Sessions: map[string]*session.Session{f.sess.Name: f.sess}}
				if err := store.Overwrite(); err != nil {
					t.Fatal(err)
				}
			}
			f.writeRegistry(t)
			if field == "symlink" {
				p := filepath.Join(f.sess.Path, ".devx", "pi-chat", "42.json")
				data, _ := os.ReadFile(p)
				outside := filepath.Join(t.TempDir(), "outside.json")
				if err := os.WriteFile(outside, data, 0600); err != nil {
					t.Fatal(err)
				}
				os.Remove(p)
				if err := os.Symlink(outside, p); err != nil {
					t.Fatal(err)
				}
			}
			w := piChatRequest(t, "GET", f.target("/api/pi-chat"), "")
			if strings.Contains(w.Body.String(), `"available":true`) {
				t.Fatalf("accepted %s: %s", field, w.Body)
			}
		})
	}
}

const piChatSend = `{"instance":"launch-a","session_id":"pi-session-a","request_id":"f69f4af0-6193-4730-bfe6-d42fd58de221","action":"send","text":"hello"}`

func TestPiChatCommandAndReceipt(t *testing.T) {
	f := setupPiChat(t)
	w := piChatRequest(t, "POST", f.target("/api/pi-chat/commands"), piChatSend)
	if w.Code != 200 || f.calls.Load() != 1 {
		t.Fatalf("%d %s calls=%d", w.Code, w.Body, f.calls.Load())
	}
	w = piChatRequest(t, "GET", f.target("/api/pi-chat/commands")+"&instance=launch-a&request_id=f69f4af0-6193-4730-bfe6-d42fd58de221", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"accepted"`) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}
func TestPiChatCommandFailsClosed(t *testing.T) {
	for _, change := range []string{"launch", "session", "pane", "body", "stop", "size", "origin"} {
		t.Run(change, func(t *testing.T) {
			f := setupPiChat(t)
			body := piChatSend
			switch change {
			case "launch":
				body = strings.Replace(body, "launch-a", "old", 1)
			case "session":
				body = strings.Replace(body, "pi-session-a", "other", 1)
			case "pane":
				execTmuxOutput = func(args ...string) ([]byte, error) { return []byte("%99\t@8\t0"), nil }
			case "body":
				body += " {}"
			case "stop":
				body = strings.Replace(body, `"send"`, `"stop"`, 1)
			case "size":
				body = strings.Replace(body, `"hello"`, fmt.Sprintf("%q", strings.Repeat("x", 65537)), 1)
			}
			r := httptest.NewRequest("POST", f.target("/api/pi-chat/commands"), strings.NewReader(body))
			r.Header.Set("Origin", "http://example.com")
			if change == "origin" {
				r.Header.Set("Origin", "https://evil.example")
			}
			w := httptest.NewRecorder()
			piChatMux().ServeHTTP(w, r)
			if w.Code < 400 || f.calls.Load() != 0 {
				t.Fatalf("%s: %d %s calls=%d", change, w.Code, w.Body, f.calls.Load())
			}
		})
	}
}
func TestPiChatSnapshotSSE(t *testing.T) {
	f := setupPiChat(t)
	server := httptest.NewServer(piChatMux())
	defer server.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", server.URL+f.target("/api/pi-chat/events")+"&instance=launch-a", nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("%d", res.StatusCode)
	}
	buf := make([]byte, 4096)
	n, err := res.Body.Read(buf)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(buf[:n]), "event: snapshot") || !strings.Contains(string(buf[:n]), "hello") {
		t.Fatalf("unexpected SSE: %s", buf[:n])
	}
}
func TestPiChatRejectsMismatchedSnapshot(t *testing.T) {
	f := setupPiChat(t)
	f.snapshot.Store(`{"instance":"other","session_id":"pi-session-a","revision":1,"messages":[]}`)
	w := piChatRequest(t, "GET", f.target("/api/pi-chat"), "")
	if strings.Contains(w.Body.String(), `"available":true`) {
		t.Fatalf("accepted other launch: %s", w.Body)
	}
}

func TestPiChatRegistryParentSymlinkRejected(t *testing.T) {
	f := setupPiChat(t)
	original := filepath.Join(f.sess.Path, ".devx", "pi-chat")
	moved := filepath.Join(t.TempDir(), "registry")
	if err := os.Rename(original, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(moved, original); err != nil {
		t.Fatal(err)
	}
	w := piChatRequest(t, "GET", f.target("/api/pi-chat"), "")
	if w.Code != 200 || strings.Contains(w.Body.String(), `"available":true`) {
		t.Fatalf("accepted symlink registry: %d %s", w.Code, w.Body)
	}
}
func TestPiChatRecreatedSessionCannotReadOrCommand(t *testing.T) {
	f := setupPiChat(t)
	f.sess.InstanceID = "new-session-instance"
	store := &session.SessionStore{Sessions: map[string]*session.Session{f.sess.Name: f.sess}}
	if err := store.Overwrite(); err != nil {
		t.Fatal(err)
	}
	w := piChatRequest(t, "POST", f.target("/api/pi-chat/commands"), piChatSend)
	if w.Code != 409 || f.calls.Load() != 0 {
		t.Fatalf("%d %s calls=%d", w.Code, w.Body, f.calls.Load())
	}
}
func TestPiChatMalformedArgumentsDoNotRunTmux(t *testing.T) {
	f := setupPiChat(t)
	execTmuxOutput = func(args ...string) ([]byte, error) { t.Fatal("invalid input reached tmux"); return nil, nil }
	for _, query := range []string{"?name=" + url.QueryEscape(f.sess.Name), "?name=../bad&window=0", "?name=" + url.QueryEscape(f.sess.Name) + "&window=-1", "?name=" + url.QueryEscape(f.sess.Name) + "&window=0;kill-server"} {
		w := piChatRequest(t, "GET", "/api/pi-chat"+query, "")
		if w.Code != 400 {
			t.Fatalf("%s: %d %s", query, w.Code, w.Body)
		}
	}
}
func TestPiChatRejectsOversizedSnapshot(t *testing.T) {
	f := setupPiChat(t)
	f.snapshot.Store(`{"instance":"launch-a","session_id":"pi-session-a","state":"idle","revision":1,"messages":[{"text":"` + strings.Repeat("a", piChatMaxSnapshot) + `"}]}`)
	w := piChatRequest(t, "GET", f.target("/api/pi-chat"), "")
	if w.Code != 200 || strings.Contains(w.Body.String(), `"available":true`) {
		t.Fatalf("oversized snapshot accepted: %d", w.Code)
	}
}
func TestPiChatStreamsReplacementSnapshotAndOffline(t *testing.T) {
	f := setupPiChat(t)
	server := httptest.NewServer(piChatMux())
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", server.URL+f.target("/api/pi-chat/events")+"&instance=launch-a", nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	reader := bufio.NewReader(res.Body)
	next := func() string {
		t.Helper()
		var data strings.Builder
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				t.Fatal(err)
			}
			data.WriteString(line)
			if line == "\n" {
				return data.String()
			}
		}
	}
	if frame := next(); !strings.Contains(frame, "hello") {
		t.Fatalf("initial snapshot: %s", frame)
	}
	f.snapshot.Store(`{"instance":"launch-a","session_id":"pi-session-a","revision":2,"state":"running","model":"faux","messages":[{"id":"m1","role":"assistant","text":"hello streamed","streaming":true}]}`)
	if frame := next(); !strings.Contains(frame, "hello streamed") || !strings.Contains(frame, "launch-a:2") {
		t.Fatalf("stream update: %s", frame)
	}
	// Atomic registry replacement simulates a different Pi replacing this pane.
	file := filepath.Join(f.sess.Path, ".devx", "pi-chat", "42.json")
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if frame := next(); !strings.Contains(frame, "event: offline") {
		t.Fatalf("stale binding did not close: %s", frame)
	}
}

func TestPiChatSnapshotPreservesMessageTimestampAndTruncation(t *testing.T) {
	f := setupPiChat(t)
	f.snapshot.Store(`{"instance":"launch-a","session_id":"pi-session-a","revision":2,"state":"running","model":"faux","messages":[{"id":"answer","role":"assistant","text":"visible answer","timestamp":"2026-11-26T12:34:56.123Z","truncated":true,"streaming":true}]}`)
	w := piChatRequest(t, "GET", f.target("/api/pi-chat"), "")
	if w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	var result struct {
		Snapshot struct {
			Messages []map[string]any `json:"messages"`
		} `json:"snapshot"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Snapshot.Messages) != 1 {
		t.Fatalf("messages: %#v", result)
	}
	message := result.Snapshot.Messages[0]
	if message["timestamp"] != "2026-11-26T12:34:56.123Z" || message["truncated"] != true {
		t.Fatalf("lost message metadata: %#v", message)
	}
}

func TestPiChatAgyBridgeBinding(t *testing.T) {
	f := setupPiChat(t)
	f.registry.Agent = "agy"
	f.writeRegistry(t)
	f.snapshot.Store(`{"agent":"agy","instance":"launch-a","session_id":"pi-session-a","revision":1,"state":"idle","model":"agy/gemini-4-neon-high","messages":[]}`)
	w := piChatRequest(t, "GET", f.target("/api/pi-chat"), "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"available":true`) || !strings.Contains(w.Body.String(), `"agent":"agy"`) {
		t.Fatalf("agy chat not discovered: %d %s", w.Code, w.Body)
	}
	// A snapshot from a different bridge kind than the registry advertised is
	// another process and must fail closed.
	f.snapshot.Store(`{"instance":"launch-a","session_id":"pi-session-a","revision":2,"state":"idle","model":"x","messages":[]}`)
	if w := piChatRequest(t, "GET", f.target("/api/pi-chat"), ""); strings.Contains(w.Body.String(), `"available":true`) {
		t.Fatalf("accepted a Pi snapshot for an agy registry: %s", w.Body)
	}
	f.registry.Agent = "codex"
	f.writeRegistry(t)
	if w := piChatRequest(t, "GET", f.target("/api/pi-chat"), ""); strings.Contains(w.Body.String(), `"available":true`) {
		t.Fatalf("accepted an unknown chat agent: %s", w.Body)
	}
}

// The agy bridge switches conversations (/new) within one instance: it updates
// its snapshot and rewrites the registry. A stream that read the old registry
// must re-read it instead of going offline.
func TestPiChatAgyConversationSwitchKeepsStream(t *testing.T) {
	f := setupPiChat(t)
	f.registry.Agent = "agy"
	f.writeRegistry(t)
	f.snapshot.Store(`{"agent":"agy","instance":"launch-a","session_id":"pi-session-a","revision":1,"state":"idle","model":"agy/m","messages":[{"id":"m1","role":"assistant","text":"old conversation"}]}`)
	conn, err := connectPiChat(context.Background(), f.sess.Name, "0")
	if err != nil {
		t.Fatal(err)
	}
	// The bridge has switched conversations, but this connection still holds
	// the old registry: its snapshot no longer matches.
	f.snapshot.Store(`{"agent":"agy","instance":"launch-a","session_id":"conv-b","revision":2,"state":"idle","model":"agy/m","messages":[]}`)
	if _, err := conn.snapshot(context.Background()); err == nil {
		t.Fatal("a stale registry must not accept the new conversation's snapshot")
	}
	f.registry.SessionID = "conv-b"
	f.writeRegistry(t)
	server := httptest.NewServer(piChatMux())
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", server.URL+f.target("/api/pi-chat/events")+"&instance=launch-a", nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	frame, _ := bufio.NewReader(res.Body).ReadString('\n')
	if !strings.HasPrefix(frame, "event: snapshot") {
		t.Fatalf("expected the new conversation's snapshot, got %q", frame)
	}
}
