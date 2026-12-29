package web

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jfox85/devx/session"
)

// openTerminal asks for a session's terminal page when its tmux session
// cannot be started because of cause.
func openTerminal(t *testing.T, cause error, accept string) *httptest.ResponseRecorder {
	t.Helper()
	sess := &session.Session{Name: "demo", Path: t.TempDir()}
	ttyd := newTtydManager()
	srv := &Server{ttyd: ttyd, terminal: &terminalService{
		ttyd: ttyd,
		loadStore: func() (*session.SessionStore, error) {
			return &session.SessionStore{Sessions: map[string]*session.Session{"demo": sess}}, nil
		},
		ensureTmux: func(string, *session.Session) error { return cause },
	}}
	r := httptest.NewRequest(http.MethodGet, "/terminal/demo/", nil)
	r.Header.Set("Accept", accept)
	w := httptest.NewRecorder()
	srv.handleTerminalProxy(w, r)
	return w
}

func TestTerminalThatCannotStartSaysWhy(t *testing.T) {
	w := openTerminal(t, session.ErrOutOfTerminals, "application/json")
	var body map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if w.Code != http.StatusInternalServerError || !strings.Contains(body["error"], "no free terminals left") {
		t.Fatalf("%d %v", w.Code, body)
	}
}

func TestTerminalErrorIsAPageInTheTerminalFrame(t *testing.T) {
	w := openTerminal(t, errors.New("bad <script>alert(1)</script>"), "text/html,application/xhtml+xml")
	page := w.Body.String()
	if w.Code != http.StatusInternalServerError || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("%d %q", w.Code, w.Header().Get("Content-Type"))
	}
	if !strings.Contains(page, "Try again") || !strings.Contains(page, "bad &lt;script&gt;") || strings.Contains(page, "<script>") {
		t.Fatalf("page = %s", page)
	}
}

// The app looks for this code in the frame to show its repair panel.
func TestMissingWorktreeStaysMachineReadableInTheFrame(t *testing.T) {
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/terminal/demo/", nil)
	r.Header.Set("Accept", "text/html")
	writeTerminalPageError(w, r, terminalHTTPError{status: http.StatusConflict, message: "gone", code: "worktree_missing"})
	if !strings.Contains(w.Body.String(), `"worktree_missing"`) || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("%q %s", w.Header().Get("Content-Type"), w.Body.String())
	}
}
