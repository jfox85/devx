package web

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jfox85/devx/session"
)

// startFixture serves the prompt-first routes over a fake Pi chat bridge. The
// stubbed create step records a session bound to that bridge, as the real
// `devx session create` followed by `devx pi` would.
type startFixture struct {
	chat     *piChatFixture
	srv      *Server
	mux      *http.ServeMux
	creates  atomic.Int32
	lastArgs atomic.Value
	tmux     atomic.Int32
}

// A new session's agent chat: idle, with nothing said yet.
const emptyChat = `{"instance":"launch-a","session_id":"pi-session-a","revision":1,"state":"idle","model":"faux","messages":[]}`

func setupStart(t *testing.T, createErr error) *startFixture {
	t.Helper()
	f := &startFixture{chat: setupPiChat(t)}
	f.chat.snapshot.Store(emptyChat)
	// Finished create jobs stay in this package-level map for a minute, and a
	// name with a job counts as taken. Start each test with none.
	clearJobs := func() {
		sessionCreateJobs.Range(func(key, _ any) bool { sessionCreateJobs.Delete(key); return true })
		firstPrompts.Range(func(key, _ any) bool { firstPrompts.Delete(key); return true })
		refusedNames.Range(func(key, _ any) bool { refusedNames.Delete(key); return true })
	}
	clearJobs()
	t.Cleanup(clearJobs)
	oldCreate, oldPoll, oldTimeout, oldTitle, oldTaken, oldOutput, oldSettle, oldRouteSync := runSessionCreate, firstPromptPoll, firstPromptTimeout, generateTitle, branchTaken, execTmuxOutput, firstPromptSettle, scheduleAsyncRouteSync
	scheduleAsyncRouteSync = func() {}
	firstPromptPoll, firstPromptTimeout, firstPromptSettle = 5*time.Millisecond, 2*time.Second, time.Second
	generateTitle = func(context.Context, string) (string, bool) { return "", false }
	branchTaken = func(string, string) bool { return false }
	paneInfo := execTmuxOutput
	execTmuxOutput = func(args ...string) ([]byte, error) {
		if len(args) > 0 && args[0] == "list-windows" {
			return []byte("1\n2\n"), nil
		}
		// Remember which window a connection is for ("=name:1").
		for i, arg := range args {
			if arg == "-t" && i+1 < len(args) {
				if at := strings.LastIndex(args[i+1], ":"); at >= 0 {
					f.chat.lastWindow.Store(args[i+1][at+1:])
				}
			}
		}
		return paneInfo(args...)
	}
	runSessionCreate = func(args []string, onLine func(string)) error {
		f.creates.Add(1)
		f.lastArgs.Store(append([]string(nil), args...))
		if createErr != nil {
			return createErr
		}
		created := *f.chat.sess
		created.Name = args[len(args)-1]
		for i, arg := range args {
			if arg == "--agent" {
				created.Agent = args[i+1]
			}
			if title, ok := strings.CutPrefix(arg, "--display-name="); ok {
				created.DisplayName = title
			}
		}
		store, err := session.LoadSessions()
		if err != nil {
			return err
		}
		return store.Mutate(func(fresh *session.SessionStore) error {
			fresh.Sessions[created.Name] = &created
			return nil
		})
	}
	t.Cleanup(func() {
		// Let background starts finish before the seams they read are restored.
		f.srv.starts.wait(context.Background())
		if n := activeStarts.Load(); n != 0 {
			t.Errorf("%d start slots were never given back", n)
			activeStarts.Store(0)
		}
		runSessionCreate, firstPromptPoll, firstPromptTimeout, generateTitle, branchTaken, execTmuxOutput, firstPromptSettle, scheduleAsyncRouteSync = oldCreate, oldPoll, oldTimeout, oldTitle, oldTaken, oldOutput, oldSettle, oldRouteSync
	})
	srv := &Server{hub: newSSEHub(), terminal: &terminalService{
		loadStore:  session.LoadSessions,
		ensureTmux: func(string, *session.Session) error { f.tmux.Add(1); return nil },
	}}
	f.srv = srv
	f.mux = http.NewServeMux()
	registerAPIRoutes(f.mux)
	f.mux.HandleFunc("POST /api/sessions/start", srv.handleStartSession)
	return f
}

func (f *startFixture) post(t *testing.T, body string) (int, map[string]string) {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/api/sessions/start", strings.NewReader(body))
	r.Header.Set("Origin", "http://example.com")
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, r)
	var out map[string]string
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

// waitFor polls until ok reports true.
func (f *startFixture) waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// settle waits for the first prompt to leave "starting" and returns its state.
func (f *startFixture) settle(t *testing.T, name string) map[string]string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		w := httptest.NewRecorder()
		f.mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/sessions/start-status?name="+name, nil))
		var out map[string]string
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		if w.Code == http.StatusOK && out["state"] != firstPromptStarting {
			return out
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("first prompt for %q never settled", name)
	return nil
}

func TestStartSessionNamesCreatesAndSendsThePrompt(t *testing.T) {
	f := setupStart(t, nil)
	generateTitle = func(_ context.Context, prompt string) (string, bool) { return "Login redirect loop fix", true }
	code, body := f.post(t, `{"prompt":"  Fix the login redirect loop on the settings page\nIt happens after sign in.","agent":"pi","project":"alpha"}`)
	if code != http.StatusAccepted || body["name"] != "fix-login-redirect-loop-settings" || body["display_name"] != "Fix the login redirect loop on the settings page" {
		t.Fatalf("%d %v", code, body)
	}
	if got := f.settle(t, body["name"]); got["state"] != firstPromptSent {
		t.Fatalf("state = %v", got)
	}
	args := strings.Join(f.lastArgs.Load().([]string), " ")
	for _, want := range []string{"session create --no-tmux", "--display-name=Fix the login redirect loop on the settings page", "--project alpha", "--agent pi", "-- fix-login-redirect-loop-settings"} {
		if !strings.Contains(args, want) {
			t.Errorf("create args %q missing %q", args, want)
		}
	}
	sent := f.chat.lastCommand.Load().(map[string]any)
	if f.chat.calls.Load() != 1 || sent["action"] != "send" || sent["text"] != "Fix the login redirect loop on the settings page\nIt happens after sign in." {
		t.Fatalf("calls=%d sent=%v", f.chat.calls.Load(), sent)
	}
	if f.tmux.Load() != 1 {
		t.Fatalf("tmux started %d times, want 1", f.tmux.Load())
	}
	// The model title replaces the prompt-derived one.
	deadline := time.Now().Add(2 * time.Second)
	for {
		store, err := session.LoadSessions()
		if err != nil {
			t.Fatal(err)
		}
		got := store.Sessions[body["name"]]
		if got != nil && got.DisplayName == "Login redirect loop fix" {
			// This agent has no hooks to say when it stops, so a working mark
			// from DevX would never be cleared.
			if !got.WorkingSince.IsZero() || !got.LastTurnAt.IsZero() {
				t.Fatalf("DevX marked a turn it cannot see the end of: %+v", got)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("session not updated: %+v", got)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestStartSessionSendsAttachmentsWithThePrompt(t *testing.T) {
	f := setupStart(t, nil)
	code, body := f.post(t, `{"prompt":"Fix this layout","agent":"pi","images":[{"type":"image","mimeType":"image/png","data":"`+testChatPNG+`"}],"attachments":[{"name":"notes.md","mimeType":"text/markdown","text":"see here"}]}`)
	if code != http.StatusAccepted {
		t.Fatalf("%d %v", code, body)
	}
	if got := f.settle(t, body["name"]); got["state"] != firstPromptSent {
		t.Fatalf("state = %v", got)
	}
	sent, _ := json.Marshal(f.chat.lastCommand.Load())
	for _, want := range []string{`"mimeType":"image/png"`, testChatPNG, `"name":"notes.md"`, `"text":"see here"`} {
		if !strings.Contains(string(sent), want) {
			t.Errorf("sent %s, missing %s", sent, want)
		}
	}
}

// An agent DevX cannot send to gets the files by path, in the prompt the owner
// is handed back.
func TestStartSessionKeepsFilesForAPromptItHandsBack(t *testing.T) {
	f := setupStart(t, nil)
	_, body := f.post(t, `{"prompt":"Fix this layout","agent":"codex","images":[{"type":"image","mimeType":"image/png","data":"`+testChatPNG+`"}],"attachments":[{"name":"..","mimeType":"text/plain","text":"dots"},{"name":"my page.html","mimeType":"text/plain","text":"<script>x</script>"}]}`)
	if got := f.settle(t, body["name"]); got["state"] != firstPromptManual {
		t.Fatalf("state = %v", got)
	}
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/sessions/start-status?name="+body["name"], nil))
	var status struct{ Files []string }
	if err := json.Unmarshal(w.Body.Bytes(), &status); err != nil || len(status.Files) != 3 {
		t.Fatalf("%v %s", err, w.Body)
	}
	home, _ := os.UserHomeDir()
	dir := filepath.Join(home, ".devx", "uploads", body["name"])
	png, _ := base64.StdEncoding.DecodeString(testChatPNG)
	for i, want := range []string{string(png), "dots", "<script>x</script>"} {
		got, err := os.ReadFile(status.Files[i])
		if err != nil || string(got) != want || filepath.Dir(status.Files[i]) != dir || strings.Contains(status.Files[i], " ") {
			t.Errorf("file %d at %q: %v", i, status.Files[i], err)
		}
	}
	// The saved page must not run as a DevX page.
	w = httptest.NewRecorder()
	handleServeUpload(w, httptest.NewRequest(http.MethodGet, "/uploads/"+body["name"]+"/"+filepath.Base(status.Files[2]), nil))
	if w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/plain") {
		t.Fatalf("%d %q", w.Code, w.Header().Get("Content-Type"))
	}
}

// Where the agent runs decides which path it can read a saved file at.
func TestSavedFilePathsAreOnesTheAgentCanRead(t *testing.T) {
	f := setupStart(t, nil)
	files := startFiles{Attachments: []piChatTextAttachment{{Name: "a.md", MIMEType: "text/markdown", Text: "x"}}}
	for target, wantPrefix := range map[string]string{"gatepost": "/root/.devx/uploads/", "docker": ""} {
		store, err := session.LoadSessions()
		if err != nil {
			t.Fatal(err)
		}
		if err := store.Mutate(func(fresh *session.SessionStore) error {
			sess := *f.chat.sess
			sess.Name, sess.Target.Type = target, target
			sess.Target.Gatepost.Enabled = target == "gatepost"
			fresh.Sessions[target] = &sess
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		paths, err := files.save(target)
		if err != nil {
			t.Fatal(err)
		}
		if wantPrefix == "" && len(paths) != 0 {
			t.Errorf("%s: %v is not mounted in the container", target, paths)
		}
		if wantPrefix != "" && (len(paths) != 1 || !strings.HasPrefix(paths[0], wantPrefix)) {
			t.Errorf("%s: %v", target, paths)
		}
	}
}

// Without the session record DevX cannot tell which path the agent can read.
func TestFilesAreNotSavedForASessionThatCannotBeRead(t *testing.T) {
	setupStart(t, nil)
	files := startFiles{Attachments: []piChatTextAttachment{{Name: "a.md", MIMEType: "text/markdown", Text: "x"}}}
	if paths, err := files.save("no-such-session"); err == nil || len(paths) != 0 {
		t.Fatalf("paths=%v err=%v", paths, err)
	}
}

func TestStartSessionRefusesBadAttachmentsBeforeCreating(t *testing.T) {
	f := setupStart(t, nil)
	for _, bad := range []string{
		`"images":[{"type":"image","mimeType":"image/jpeg","data":"` + testChatPNG + `"}]`,
		`"attachments":[{"name":"../x.md","mimeType":"text/markdown","text":"x"}]`,
	} {
		if code, body := f.post(t, `{"prompt":"Fix this layout",`+bad+`}`); code != http.StatusBadRequest || body["error"] == "" {
			t.Errorf("%s: %d %v", bad, code, body)
		}
	}
	if f.creates.Load() != 0 {
		t.Fatalf("created %d sessions", f.creates.Load())
	}
}

// The largest set of files the browser allows must fit in the request.
func TestStartSessionAcceptsTheLargestAllowedImages(t *testing.T) {
	f := setupStart(t, nil)
	png := make([]byte, 1<<20)
	copy(png, "\x89PNG\r\n\x1a\n")
	image := `{"type":"image","mimeType":"image/png","data":"` + base64.StdEncoding.EncodeToString(png) + `"}`
	code, body := f.post(t, `{"prompt":"Fix this layout","images":[`+image+`,`+image+`]}`)
	if code != http.StatusAccepted {
		t.Fatalf("%d %v", code, body)
	}
	if got := f.settle(t, body["name"]); got["state"] != firstPromptSent {
		t.Fatalf("state = %v", got)
	}
}

// A model that takes no images refuses for good: say why, do not wait it out.
func TestStartSessionReportsRefusedAttachmentsAtOnce(t *testing.T) {
	f := setupStart(t, nil)
	firstPromptTimeout = time.Minute
	f.chat.postState.Store("rejected")
	f.chat.postError.Store("The selected model does not accept images")
	_, body := f.post(t, `{"prompt":"Fix this layout","images":[{"type":"image","mimeType":"image/png","data":"`+testChatPNG+`"}]}`)
	got := f.settle(t, body["name"])
	if got["state"] != firstPromptFailed || !strings.Contains(got["message"], "does not accept images") {
		t.Fatalf("state = %v", got)
	}
}

func TestStartSessionWaitsForAnIdleAgent(t *testing.T) {
	f := setupStart(t, nil)
	busy := `{"instance":"launch-a","session_id":"pi-session-a","revision":1,"state":"running","model":"faux","messages":[]}`
	idle := f.chat.snapshot.Load().(string)
	f.chat.snapshot.Store(busy)
	_, body := f.post(t, `{"prompt":"Add a dark mode toggle"}`)
	// Wait until the busy agent has been looked at more than once, so the
	// check below cannot pass just because nothing has run yet.
	// The fixture has two windows, so one pass reads the agent twice.
	f.waitFor(t, "several passes over the busy agent", func() bool { return f.chat.snapshots.Load() >= 5 })
	if f.chat.calls.Load() != 0 {
		t.Fatal("sent a prompt to a busy agent")
	}
	f.chat.snapshot.Store(idle)
	if got := f.settle(t, body["name"]); got["state"] != firstPromptSent || f.chat.calls.Load() != 1 {
		t.Fatalf("state=%v calls=%d", got, f.chat.calls.Load())
	}
}

func TestStartSessionLeavesThePromptWithYouWhenItCannotSend(t *testing.T) {
	t.Run("agent without a chat bridge", func(t *testing.T) {
		f := setupStart(t, nil)
		_, body := f.post(t, `{"prompt":"Add a dark mode toggle","agent":"codex"}`)
		got := f.settle(t, body["name"])
		if got["state"] != firstPromptManual || f.chat.calls.Load() != 0 || f.tmux.Load() != 0 {
			t.Fatalf("state=%v calls=%d tmux=%d", got, f.chat.calls.Load(), f.tmux.Load())
		}
	})
	t.Run("slash command", func(t *testing.T) {
		f := setupStart(t, nil)
		_, body := f.post(t, `{"prompt":"/review the last commit"}`)
		if got := f.settle(t, body["name"]); got["state"] != firstPromptManual || f.chat.calls.Load() != 0 {
			t.Fatalf("state=%v calls=%d", got, f.chat.calls.Load())
		}
	})
	t.Run("agent never comes up", func(t *testing.T) {
		f := setupStart(t, nil)
		firstPromptTimeout = 40 * time.Millisecond
		f.chat.snapshot.Store(`{"instance":"launch-a","session_id":"pi-session-a","revision":1,"state":"waiting","model":"faux","messages":[]}`)
		_, body := f.post(t, `{"prompt":"Add a dark mode toggle"}`)
		if got := f.settle(t, body["name"]); got["state"] != firstPromptFailed || f.chat.calls.Load() != 0 {
			t.Fatalf("state=%v calls=%d", got, f.chat.calls.Load())
		}
	})
}

// The real bridge answers a send with "unknown" and settles it a moment later.
func TestStartSessionConfirmsAPromptTheAgentHasNotYetAcknowledged(t *testing.T) {
	t.Run("settles to accepted", func(t *testing.T) {
		f := setupStart(t, nil)
		f.chat.postState.Store("unknown")
		f.chat.getState.Store("accepted")
		_, body := f.post(t, `{"prompt":"Add a dark mode toggle"}`)
		if got := f.settle(t, body["name"]); got["state"] != firstPromptSent || f.chat.calls.Load() != 1 {
			t.Fatalf("state=%v calls=%d", got, f.chat.calls.Load())
		}
	})
	t.Run("never settles: reported, and not sent again", func(t *testing.T) {
		f := setupStart(t, nil)
		firstPromptSettle = 40 * time.Millisecond
		f.chat.postState.Store("unknown")
		f.chat.getState.Store("unknown")
		_, body := f.post(t, `{"prompt":"Add a dark mode toggle"}`)
		got := f.settle(t, body["name"])
		if got["state"] != firstPromptFailed || !strings.Contains(got["message"], "could not confirm") || f.chat.calls.Load() != 1 {
			t.Fatalf("state=%v calls=%d", got, f.chat.calls.Load())
		}
	})
	t.Run("rejected while starting is retried", func(t *testing.T) {
		f := setupStart(t, nil)
		f.chat.postState.Store("rejected")
		_, body := f.post(t, `{"prompt":"Add a dark mode toggle"}`)
		deadline := time.Now().Add(2 * time.Second)
		for f.chat.calls.Load() < 2 && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		// The second call is counted before it is answered, so it may already
		// get this answer; the first one was rejected either way.
		f.chat.postState.Store("accepted")
		if got := f.settle(t, body["name"]); got["state"] != firstPromptSent || f.chat.calls.Load() < 2 {
			t.Fatalf("state=%v calls=%d", got, f.chat.calls.Load())
		}
	})
}

func TestStartSessionPicksAFreeName(t *testing.T) {
	f := setupStart(t, nil)
	branchTaken = func(project, name string) bool { return name == "add-dark-mode-toggle-2" }
	_, first := f.post(t, `{"prompt":"Add a dark mode toggle"}`)
	f.settle(t, first["name"])
	_, second := f.post(t, `{"prompt":"Add a dark mode toggle"}`)
	if first["name"] != "add-dark-mode-toggle" || second["name"] != "add-dark-mode-toggle-3" {
		t.Fatalf("names = %q, %q", first["name"], second["name"])
	}
	f.settle(t, second["name"])
	// An explicit name is used as given and never silently changed.
	if code, body := f.post(t, `{"prompt":"again","name":"add-dark-mode-toggle"}`); code != http.StatusConflict {
		t.Fatalf("%d %v", code, body)
	}
	code, body := f.post(t, `{"prompt":"again","name":"jf/dark-mode"}`)
	if code != http.StatusAccepted || body["name"] != "jf/dark-mode" {
		t.Fatalf("%d %v", code, body)
	}
	f.settle(t, "jf/dark-mode")
}

func TestStartSessionRejectsBadRequests(t *testing.T) {
	f := setupStart(t, nil)
	for name, body := range map[string]string{
		"empty prompt":   `{"prompt":"   \n"}`,
		"bad target":     `{"prompt":"x","target":"moon"}`,
		"unknown agent":  `{"prompt":"x","agent":"nope"}`,
		"bad name":       `{"prompt":"x","name":"../etc"}`,
		"not JSON":       `prompt=x`,
		"oversized text": `{"prompt":"` + strings.Repeat("x", piChatMaxText+1) + `"}`,
	} {
		if code, out := f.post(t, body); code != http.StatusBadRequest {
			t.Errorf("%s: %d %v", name, code, out)
		}
	}
	r := httptest.NewRequest(http.MethodPost, "/api/sessions/start", strings.NewReader(`{"prompt":"x"}`))
	r.Header.Set("Origin", "http://evil.example")
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("cross-origin start = %d", w.Code)
	}
	if f.creates.Load() != 0 {
		t.Fatalf("created %d sessions from rejected requests", f.creates.Load())
	}
}

func TestStartSessionReportsACreateFailure(t *testing.T) {
	f := setupStart(t, errors.New("exit status 1: project 'alpha' not found"))
	_, body := f.post(t, `{"prompt":"Add a dark mode toggle","project":"alpha"}`)
	deadline := time.Now().Add(2 * time.Second)
	for {
		w := httptest.NewRecorder()
		f.mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/sessions/create-status?name="+body["name"], nil))
		if w.Code == http.StatusInternalServerError && strings.Contains(w.Body.String(), "project 'alpha' not found") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("create failure not reported: %d %s", w.Code, w.Body)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if f.chat.calls.Load() != 0 || f.tmux.Load() != 0 {
		t.Fatalf("calls=%d tmux=%d after a failed create", f.chat.calls.Load(), f.tmux.Load())
	}
}

func TestStartSessionDoesNotSendAPromptTheOwnerAlreadySent(t *testing.T) {
	f := setupStart(t, nil)
	// The agent is still coming up when the start is requested.
	f.chat.snapshot.Store(`{"instance":"launch-a","session_id":"pi-session-a","revision":1,"state":"running","model":"faux","messages":[]}`)
	_, body := f.post(t, `{"prompt":"Add a dark mode toggle"}`)
	f.waitFor(t, "the busy agent to be seen", func() bool { return f.chat.snapshots.Load() >= 3 })
	// Meanwhile the owner opened the session and sent the prompt themselves;
	// the agent has answered and is idle again.
	f.chat.snapshot.Store(`{"instance":"launch-a","session_id":"pi-session-a","revision":3,"state":"idle","model":"faux","messages":[{"id":"u1","role":"user","text":"Add a dark mode toggle"},{"id":"a1","role":"assistant","text":"Done."}]}`)
	got := f.settle(t, body["name"])
	if got["state"] != firstPromptSkipped || f.chat.calls.Load() != 0 {
		t.Fatalf("state=%v calls=%d; the owner's own send must not be repeated", got, f.chat.calls.Load())
	}
}

func TestStartSessionHandsBackThePromptWhenTheChatHasOlderHistory(t *testing.T) {
	// The agent reopened an earlier conversation (an existing branch, or an
	// agent started with "continue"). Those messages are not this prompt, so
	// "already sent" would be wrong, and sending into old context is not what
	// the owner asked for either: the prompt goes back to them.
	for name, history := range map[string]string{
		"an older exchange":   `[{"id":"u0","role":"user","text":"Rename the config loader"},{"id":"a0","role":"assistant","text":"Renamed."}]`,
		"only agent messages": `[{"id":"a0","role":"assistant","text":"Welcome back."}]`,
	} {
		t.Run(name, func(t *testing.T) {
			f := setupStart(t, nil)
			f.chat.snapshot.Store(`{"instance":"launch-a","session_id":"pi-session-a","revision":3,"state":"idle","model":"faux","messages":` + history + `}`)
			_, body := f.post(t, `{"prompt":"Add a dark mode toggle"}`)
			got := f.settle(t, body["name"])
			if name == "only agent messages" {
				// A greeting is not a conversation: the prompt is sent.
				if got["state"] != firstPromptSent || f.chat.calls.Load() != 1 {
					t.Fatalf("state=%v calls=%d", got, f.chat.calls.Load())
				}
				return
			}
			if got["state"] != firstPromptManual || f.chat.calls.Load() != 0 || !strings.Contains(got["message"], "earlier conversation") {
				t.Fatalf("state=%v calls=%d; the prompt must be handed back, not reported as already sent", got, f.chat.calls.Load())
			}
		})
	}
}

func TestStartSessionGivesUpOnAnAgentThatCannotTakeCommands(t *testing.T) {
	f := setupStart(t, nil)
	firstPromptTimeout = time.Minute
	f.chat.noCommands.Store(true)
	_, body := f.post(t, `{"prompt":"Add a dark mode toggle"}`)
	got := f.settle(t, body["name"])
	if got["state"] != firstPromptManual || !strings.Contains(got["message"], "cannot take a prompt") {
		t.Fatalf("state = %v; a bridge with no command route should hand the prompt back quickly", got)
	}
	if calls := f.chat.calls.Load(); calls > 6 {
		t.Fatalf("posted the prompt %d times to a bridge that cannot take it", calls)
	}
}

func TestStartSessionLimitsHowManyRunAtOnce(t *testing.T) {
	f := setupStart(t, nil)
	// Hold every create open so the starts stay in flight.
	release := make(chan struct{})
	create := runSessionCreate
	runSessionCreate = func(args []string, onLine func(string)) error {
		<-release
		return create(args, onLine)
	}
	var names []string
	for i := 0; i < int(maxConcurrentStarts); i++ {
		code, body := f.post(t, fmt.Sprintf(`{"prompt":"Task number %d"}`, i))
		if code != http.StatusAccepted {
			t.Fatalf("start %d refused with %d", i, code)
		}
		names = append(names, body["name"])
	}
	if code, body := f.post(t, `{"prompt":"One too many"}`); code != http.StatusTooManyRequests {
		t.Fatalf("start over the limit answered %d %v, want 429", code, body)
	}
	close(release)
	for _, name := range names {
		f.settle(t, name)
	}
	f.waitFor(t, "every slot to be given back", func() bool { return activeStarts.Load() == 0 })
	if code, body := f.post(t, `{"prompt":"Room again"}`); code != http.StatusAccepted {
		t.Fatalf("a start after the others finished answered %d %v", code, body)
	} else {
		f.settle(t, body["name"])
	}
}

func TestAStartThatPanicsEarlyGivesItsSlotBack(t *testing.T) {
	f := setupStart(t, nil)
	branchTaken = func(string, string) bool { panic("git exploded") }
	func() {
		defer func() { _ = recover() }() // net/http would swallow this
		f.post(t, `{"prompt":"Add a dark mode toggle"}`)
	}()
	if n := activeStarts.Load(); n != 0 {
		t.Fatalf("%d slots held after a start that never launched", n)
	}
}

func TestANameThatCreateRefusedIsNotPickedAgain(t *testing.T) {
	// The server's own check says the name is free, but create disagrees
	// (it fetched and found the branch on origin).
	f := setupStart(t, nil)
	create := runSessionCreate
	runSessionCreate = func(args []string, onLine func(string)) error {
		if args[len(args)-1] == "add-dark-mode-toggle" {
			return errors.New(`exit status 1: a branch or worktree named "add-dark-mode-toggle" already exists; pick another name`)
		}
		return create(args, onLine)
	}
	_, first := f.post(t, `{"prompt":"Add a dark mode toggle"}`)
	if got := f.settle(t, first["name"]); got["state"] != firstPromptFailed {
		t.Fatalf("first start = %v", got)
	}
	code, second := f.post(t, `{"prompt":"Add a dark mode toggle"}`)
	if code != http.StatusAccepted || second["name"] == first["name"] {
		t.Fatalf("retry got %d %q; a name create refused must not be picked again", code, second["name"])
	}
	if got := f.settle(t, second["name"]); got["state"] != firstPromptSent {
		t.Fatalf("retry = %v", got)
	}
}

func TestStartsWorkAgainAfterTheServerIsRestarted(t *testing.T) {
	f := setupStart(t, nil)
	if err := f.srv.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	// A start that arrives while the server is stopped is refused, not half-run.
	if code, body := f.post(t, `{"prompt":"While stopped"}`); code != http.StatusServiceUnavailable {
		t.Fatalf("start during shutdown answered %d %v, want 503", code, body)
	}
	if f.creates.Load() != 0 {
		t.Fatal("a refused start must not create a session")
	}
	// Desktop shuts a server down and starts it again later.
	f.srv.startBackground()
	code, body := f.post(t, `{"prompt":"Add a dark mode toggle"}`)
	if code != http.StatusAccepted {
		t.Fatalf("start after restart answered %d %v", code, body)
	}
	if got := f.settle(t, body["name"]); got["state"] != firstPromptSent {
		t.Fatalf("state after restart = %v", got)
	}
}

func TestShutdownDoesNotWaitForASessionThatIsStillBeingCreated(t *testing.T) {
	f := setupStart(t, nil)
	release := make(chan struct{})
	create := runSessionCreate
	runSessionCreate = func(args []string, onLine func(string)) error {
		<-release
		return create(args, onLine)
	}
	_, body := f.post(t, `{"prompt":"Add a dark mode toggle"}`)
	// Windows shuts down with no deadline at all; creating a worktree can
	// take minutes and must not hold the server open.
	stopped := make(chan struct{})
	go func() { _ = f.srv.Shutdown(context.Background()); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("Shutdown waited for a create that was still running")
	}
	// When the create does finish, the start ends at once: no prompt is sent.
	close(release)
	if got := f.settle(t, body["name"]); got["state"] != firstPromptFailed || f.chat.calls.Load() != 0 {
		t.Fatalf("state = %v, sends = %d", got, f.chat.calls.Load())
	}
}

func TestShutdownStopsStartsBeforeItsDeadlineIsSpent(t *testing.T) {
	f := setupStart(t, nil)
	f.chat.snapshot.Store(`{"instance":"launch-a","session_id":"pi-session-a","revision":1,"state":"running","model":"faux","messages":[]}`)
	firstPromptTimeout = time.Minute
	_, body := f.post(t, `{"prompt":"Add a dark mode toggle"}`)
	f.waitFor(t, "the agent to be polled", func() bool { return f.chat.snapshots.Load() >= 1 })
	// The deadline is already over, as when closing HTTP connections used it up.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_ = f.srv.Shutdown(ctx)
	// The start was still told to stop, and does so by itself.
	if got := f.settle(t, body["name"]); got["state"] != firstPromptFailed || !strings.Contains(got["message"], "stopped") {
		t.Fatalf("state = %v", got)
	}
}

func TestStartSessionKeepsThePromptWhenCreateFailsAfterTheSessionExists(t *testing.T) {
	f := setupStart(t, nil)
	create := runSessionCreate
	runSessionCreate = func(args []string, onLine func(string)) error {
		// The session record is written, then a later step fails.
		if err := create(args, onLine); err != nil {
			return err
		}
		return errors.New("exit status 1: failed to generate tmuxp config")
	}
	_, body := f.post(t, `{"prompt":"Add a dark mode toggle"}`)
	got := f.settle(t, body["name"])
	if got["state"] != firstPromptFailed || !strings.Contains(got["message"], "failed to generate tmuxp config") {
		t.Fatalf("start status = %v; the owner must be told the start failed", got)
	}
	if f.chat.calls.Load() != 0 {
		t.Fatal("nothing should be sent after a failed create")
	}
	// Create status reports the failure too, even though the session exists.
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/sessions/create-status?name="+body["name"], nil))
	if w.Code != http.StatusInternalServerError || !strings.Contains(w.Body.String(), "failed to generate tmuxp config") {
		t.Fatalf("create status = %d %s", w.Code, w.Body)
	}
}

func TestStartSessionCreatesOnlyOnABranchNobodyElseMade(t *testing.T) {
	f := setupStart(t, nil)
	_, body := f.post(t, `{"prompt":"Add a dark mode toggle"}`)
	f.settle(t, body["name"])
	args := strings.Join(f.lastArgs.Load().([]string), " ")
	if !strings.Contains(args, "--new-branch-only") {
		t.Fatalf("a name DevX picked must never reuse an existing branch; create args: %q", args)
	}
	// A name the owner typed keeps the old behaviour: they may mean that branch.
	_, body = f.post(t, `{"prompt":"again","name":"jf/existing-work"}`)
	f.settle(t, body["name"])
	if args := strings.Join(f.lastArgs.Load().([]string), " "); strings.Contains(args, "--new-branch-only") {
		t.Fatalf("an explicit name should not be restricted: %q", args)
	}
}

func TestStartSessionStopsWhenTheServerShutsDown(t *testing.T) {
	f := setupStart(t, nil)
	f.chat.snapshot.Store(`{"instance":"launch-a","session_id":"pi-session-a","revision":1,"state":"running","model":"faux","messages":[]}`)
	firstPromptTimeout = time.Minute
	_, body := f.post(t, `{"prompt":"Add a dark mode toggle"}`)
	f.waitFor(t, "the agent to be polled", func() bool { return f.chat.snapshots.Load() >= 1 })
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := f.srv.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	// Shutdown waited for the start to stop, well inside its deadline.
	if ctx.Err() != nil {
		t.Fatal("Shutdown did not stop the pending start in time")
	}
	// Shutdown returned only after the start had stopped: its state is final.
	if got := f.settle(t, body["name"]); got["state"] != firstPromptFailed || f.chat.calls.Load() != 0 {
		t.Fatalf("state = %v, sends = %d", got, f.chat.calls.Load())
	}
}

func TestConcurrentStartsOfTheSamePromptGetDifferentNames(t *testing.T) {
	f := setupStart(t, nil)
	const n = 6
	// Every request checks the base name before any of them launches, so all
	// six pick the same name and five must lose the reservation and pick again.
	var checking sync.WaitGroup
	checking.Add(n)
	var once sync.Map
	gate := make(chan struct{})
	go func() { checking.Wait(); close(gate) }()
	branchTaken = func(_, name string) bool {
		if name == "add-dark-mode-toggle" {
			if _, seen := once.LoadOrStore(goroutineKey(), true); !seen {
				checking.Done()
				<-gate
			}
		}
		return false
	}
	names := make(chan string, n)
	codes := make(chan int, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			code, body := f.post(t, `{"prompt":"Add a dark mode toggle"}`)
			codes <- code
			names <- body["name"]
		}()
	}
	wg.Wait()
	close(names)
	close(codes)
	for code := range codes {
		if code != http.StatusAccepted {
			t.Fatalf("a start was refused with %d; each should get its own name", code)
		}
	}
	seen := map[string]bool{}
	for name := range names {
		if seen[name] {
			t.Fatalf("two starts were given the name %q", name)
		}
		seen[name] = true
	}
	for name := range seen {
		f.settle(t, name)
	}
}

func TestARetryAfterAFailedCreateCanUseTheSameName(t *testing.T) {
	f := setupStart(t, errors.New("exit status 1: project 'alpha' not found"))
	_, first := f.post(t, `{"prompt":"Add a dark mode toggle","project":"alpha"}`)
	f.settle(t, first["name"])
	code, second := f.post(t, `{"prompt":"Add a dark mode toggle","project":"alpha"}`)
	if code != http.StatusAccepted || second["name"] != first["name"] {
		t.Fatalf("retry got %d %q, want the freed name %q", code, second["name"], first["name"])
	}
	f.settle(t, second["name"])
}

// goroutineKey identifies the calling goroutine, so a seam can act once per request.
func goroutineKey() string {
	buf := make([]byte, 64)
	return strings.Fields(string(buf[:runtime.Stack(buf, false)]))[1]
}

func TestStartSessionTriesTheNextWindowWhenOneBridgeCannotTakeCommands(t *testing.T) {
	f := setupStart(t, nil)
	f.chat.noCommandsInWindow.Store("1")
	_, body := f.post(t, `{"prompt":"Add a dark mode toggle"}`)
	if got := f.settle(t, body["name"]); got["state"] != firstPromptSent {
		t.Fatalf("state = %v; the second window could take the prompt", got)
	}
}

func TestStartSessionHandsBackAPromptThatWasInTheChatBeforeItLooked(t *testing.T) {
	// A name derived from a prompt repeats after the old session is removed.
	// An agent that reopens that old conversation shows the same prompt from
	// last time: that is history, not the owner sending it just now.
	f := setupStart(t, nil)
	f.chat.snapshot.Store(`{"instance":"launch-a","session_id":"pi-session-a","revision":3,"state":"idle","model":"faux","messages":[{"id":"u0","role":"user","text":"Add a dark mode toggle"},{"id":"a0","role":"assistant","text":"Done."}]}`)
	_, body := f.post(t, `{"prompt":"Add a dark mode toggle"}`)
	got := f.settle(t, body["name"])
	if got["state"] != firstPromptManual || f.chat.calls.Load() != 0 {
		t.Fatalf("state=%v calls=%d; the prompt must be handed back, not reported as already sent", got, f.chat.calls.Load())
	}
}

func TestANameCreateRefusedStaysTakenAfterItsJobIsGone(t *testing.T) {
	f := setupStart(t, nil)
	create := runSessionCreate
	runSessionCreate = func(args []string, onLine func(string)) error {
		if args[len(args)-1] == "add-dark-mode-toggle" {
			return errors.New(`exit status 1: a branch or worktree named "add-dark-mode-toggle" already exists; pick another name`)
		}
		return create(args, onLine)
	}
	_, first := f.post(t, `{"prompt":"Add a dark mode toggle"}`)
	f.settle(t, first["name"])
	// The finished job is dropped after a minute.
	sessionCreateJobs.Range(func(key, _ any) bool { sessionCreateJobs.Delete(key); return true })
	code, second := f.post(t, `{"prompt":"Add a dark mode toggle"}`)
	if code != http.StatusAccepted || second["name"] == "add-dark-mode-toggle" {
		t.Fatalf("retry got %d %q; a refused name must stay taken", code, second["name"])
	}
	f.settle(t, second["name"])
}

func TestStartSessionBroadcastsWindowsEventsForImmediateChatDiscovery(t *testing.T) {
	f := setupStart(t, nil)
	ch := f.srv.hub.subscribe()
	defer f.srv.hub.unsubscribe(ch)

	_, body := f.post(t, `{"prompt":"Verify windows SSE event"}`)
	name := body["name"]
	got := f.settle(t, name)
	if got["state"] != firstPromptSent {
		t.Fatalf("state = %v, want %s", got["state"], firstPromptSent)
	}

	windowsEvents := 0
	for {
		select {
		case msg := <-ch:
			if strings.Contains(msg, "event: windows\n") && strings.Contains(msg, `"session":"`+name+`"`) {
				windowsEvents++
			}
		default:
			if windowsEvents < 2 {
				t.Fatalf("expected at least 2 windows SSE events (after EnsureTmux and after prompt sent), got %d", windowsEvents)
			}
			return
		}
	}
}
