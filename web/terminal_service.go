package web

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/jfox85/devx/session"
	"github.com/jfox85/devx/target"
)

const (
	terminalPrewarmLimit       = 3
	terminalPrewarmIdleTimeout = 3 * time.Minute
	terminalSendInputMaxBytes  = 64 << 10 // 64 KiB
	// Terminal writes are rate limited to blunt abuse of a remote-reachable
	// endpoint. The budget must still cover a human typing: the desktop shell
	// forwards keystrokes over HTTP (see terminalWritesExempt), and the old
	// 30/minute budget was smaller than a single sentence, so typing stopped
	// dead after ~30 debounced batches with no visible error.
	terminalWriteRateLimit  = 600
	terminalWriteRateWindow = time.Minute
)

var terminalWrites = newSimpleRateLimiter(terminalWriteRateLimit, terminalWriteRateWindow)

type simpleRateLimiter struct {
	mu     sync.Mutex
	limit  int
	window time.Duration
	hits   map[string][]time.Time
}

func newSimpleRateLimiter(limit int, window time.Duration) *simpleRateLimiter {
	return &simpleRateLimiter{limit: limit, window: window, hits: make(map[string][]time.Time)}
}

func (l *simpleRateLimiter) allow(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	cutoff := now.Add(-l.window)
	recent := l.hits[key][:0]
	for _, hit := range l.hits[key] {
		if hit.After(cutoff) {
			recent = append(recent, hit)
		}
	}
	if len(recent) >= l.limit {
		l.hits[key] = recent
		return false
	}
	l.hits[key] = append(recent, now)
	return true
}

type terminalStartReason string

const (
	terminalStartOpen    terminalStartReason = "open"
	terminalStartPrewarm terminalStartReason = "prewarm"
)

type terminalState string

const (
	terminalStateNotStarted terminalState = "not_started"
	terminalStateStarting   terminalState = "starting"
	terminalStateReady      terminalState = "ready"
	terminalStateError      terminalState = "error"
	terminalStateCapped     terminalState = "capped"
)

type terminalStatus struct {
	Session string        `json:"session"`
	Ready   bool          `json:"ready"`
	Running bool          `json:"running"`
	State   terminalState `json:"state"`
	Error   string        `json:"error,omitempty"`
}

type terminalInput struct {
	Text   string `json:"text"`
	Submit bool   `json:"submit"`
	Mode   string `json:"mode"`
}

type terminalService struct {
	mu         sync.Mutex
	ttyd       *ttydManager
	loadStore  func() (*session.SessionStore, error)
	ensureTmux func(name string, sess *session.Session) error
	tmuxInput  func(bufferName, target, text string, submit bool) error
}

func newTerminalService(ttyd *ttydManager) *terminalService {
	return &terminalService{
		ttyd:       ttyd,
		loadStore:  session.LoadSessions,
		ensureTmux: target.EnsureTmuxSession,
		tmuxInput:  pasteTmuxBuffer,
	}
}

func (s *terminalService) Status(sessionName string) (terminalStatus, error) {
	if err := validateTerminalSessionName(sessionName); err != nil {
		return terminalStatus{}, err
	}
	if _, err := s.lookupSession(sessionName); err != nil {
		return terminalStatus{}, err
	}
	if st, ok := s.ttyd.statusForSession(sessionName); ok {
		st.Session = sessionName
		return st, nil
	}
	return terminalStatus{Session: sessionName, Ready: false, Running: false, State: terminalStateNotStarted}, nil
}

func (s *terminalService) EnsureReady(sessionName string, reason terminalStartReason) (terminalStatus, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := validateTerminalSessionName(sessionName); err != nil {
		return terminalStatus{}, err
	}
	sess, err := s.lookupSession(sessionName)
	if err != nil {
		return terminalStatus{}, err
	}
	if st, ok := s.ttyd.statusForSession(sessionName); ok {
		st.Session = sessionName
		return st, nil
	}
	if reason == terminalStartPrewarm && s.ttyd.prewarmedCount() >= terminalPrewarmLimit {
		return terminalStatus{Session: sessionName, Ready: false, Running: false, State: terminalStateCapped}, nil
	}
	// Cheap: a stat and a tmux check under the terminal lock; the git
	// diagnosis is left to GET /api/sessions/repair.
	if session.WorktreeGone(sess) {
		if reason == terminalStartPrewarm {
			return terminalStatus{Session: sessionName, Ready: false, Running: false, State: terminalStateNotStarted}, nil
		}
		return terminalStatus{}, terminalHTTPError{status: http.StatusConflict, message: "this session's worktree folder is gone", code: "worktree_missing", err: errWorktreeMissing}
	}
	if reason != terminalStartPrewarm {
		if err := s.ensureTmux(sessionName, sess); err != nil {
			return terminalStatus{}, terminalHTTPError{status: http.StatusInternalServerError, message: fmt.Sprintf("failed to restore tmux session %q: %v", sessionName, err)}
		}
	}
	_, err = s.ttyd.startForSession(sessionName)
	if err != nil {
		if reason == terminalStartPrewarm && strings.Contains(err.Error(), "does not exist") {
			return terminalStatus{Session: sessionName, Ready: false, Running: false, State: terminalStateNotStarted}, nil
		}
		return terminalStatus{}, terminalHTTPError{status: http.StatusInternalServerError, message: "failed to start terminal", err: err}
	}
	if reason == terminalStartPrewarm {
		s.ttyd.markPrewarmed(sessionName, terminalPrewarmIdleTimeout)
	}
	st, _ := s.ttyd.statusForSession(sessionName)
	st.Session = sessionName
	return st, nil
}

// EnsureTmux starts the session's tmux windows (and so its agent) without
// opening a terminal for it. It shares EnsureReady's lock, so starting a
// session in the background and opening it at the same moment cannot load the
// template twice.
func (s *terminalService) EnsureTmux(sessionName string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := validateTerminalSessionName(sessionName); err != nil {
		return err
	}
	sess, err := s.lookupSession(sessionName)
	if err != nil {
		return err
	}
	return s.ensureTmux(sessionName, sess)
}

// ProxyTarget determines the session and ttyd port for a /terminal/* request.
// It preserves the existing URL parsing semantics: initial iframe requests use
// an encoded first segment; ttyd asset requests can use decoded slashes and are
// resolved by prefix-matching active sessions.
func (s *terminalService) ProxyTarget(r *http.Request) (sessionName string, port int, err error) {
	rawPath := r.URL.RawPath
	if rawPath == "" {
		rawPath = r.URL.Path
	}
	encodedPart, _, _ := strings.Cut(strings.TrimPrefix(rawPath, "/terminal/"), "/")
	decoded, _ := url.PathUnescape(encodedPart)

	if decoded != "" {
		if p, ok := s.ttyd.portForSession(decoded); ok {
			return decoded, p, nil
		}
	}

	decodedPath := strings.TrimPrefix(r.URL.Path, "/terminal/")
	if name, p, ok := s.ttyd.findSessionByPathPrefix(decodedPath); ok {
		return name, p, nil
	}

	if decoded == "" {
		return "", 0, nil
	}
	if _, err := s.EnsureReady(decoded, terminalStartOpen); err != nil {
		return "", 0, err
	}
	p, ok := s.ttyd.portForSession(decoded)
	if !ok {
		return "", 0, terminalHTTPError{status: http.StatusInternalServerError, message: "terminal did not become ready"}
	}
	return decoded, p, nil
}

func (s *terminalService) SendInput(sessionName string, input terminalInput) error {
	if err := validateTerminalSessionName(sessionName); err != nil {
		return err
	}
	if _, err := s.lookupSession(sessionName); err != nil {
		return err
	}
	if input.Mode == "" {
		input.Mode = "paste-buffer"
	}
	if input.Mode != "paste-buffer" && input.Mode != "literal" {
		return terminalHTTPError{status: http.StatusBadRequest, message: "unsupported send mode"}
	}
	if input.Text == "" {
		return terminalHTTPError{status: http.StatusBadRequest, message: "text is required"}
	}
	if len(input.Text) > terminalSendInputMaxBytes {
		return terminalHTTPError{status: http.StatusRequestEntityTooLarge, message: "text is too large"}
	}
	target := exactTmuxSessionTarget(sessionName) + ":"
	if input.Mode == "literal" {
		if err := execTmuxRun("send-keys", "-t", target, "-l", "--", input.Text); err != nil {
			return terminalHTTPError{status: http.StatusInternalServerError, message: "failed to send input", err: err}
		}
		if input.Submit {
			if err := execTmuxRun("send-keys", "-t", target, "Enter"); err != nil {
				return terminalHTTPError{status: http.StatusInternalServerError, message: "failed to submit input", err: err}
			}
		}
		return nil
	}
	bufferName, err := randomTmuxBufferName()
	if err != nil {
		return terminalHTTPError{status: http.StatusInternalServerError, message: "failed to allocate input buffer", err: err}
	}
	if err := s.tmuxInput(bufferName, target, input.Text, input.Submit); err != nil {
		return terminalHTTPError{status: http.StatusInternalServerError, message: "failed to send input", err: err}
	}
	return nil
}

func (s *terminalService) lookupSession(name string) (*session.Session, error) {
	store, err := s.loadStore()
	if err != nil {
		return nil, terminalHTTPError{status: http.StatusInternalServerError, message: "could not load session store", err: err}
	}
	if store == nil || store.Sessions == nil {
		return nil, terminalHTTPError{status: http.StatusNotFound, message: "session not found"}
	}
	sess, ok := store.Sessions[name]
	if !ok {
		return nil, terminalHTTPError{status: http.StatusNotFound, message: "session not found"}
	}
	return sess, nil
}

func validateTerminalSessionName(name string) error {
	if name == "" {
		return terminalHTTPError{status: http.StatusBadRequest, message: "session is required"}
	}
	if !session.IsValidSessionName(name) {
		return terminalHTTPError{status: http.StatusBadRequest, message: "invalid session name"}
	}
	return nil
}

type terminalHTTPError struct {
	status  int
	message string
	// code is a stable name for the client to act on, e.g. worktree_missing.
	code string
	err  error
}

func (e terminalHTTPError) Error() string {
	if e.err == nil {
		return e.message
	}
	return e.message + ": " + e.err.Error()
}

func (e terminalHTTPError) Unwrap() error { return e.err }

func writeTerminalError(w http.ResponseWriter, err error) {
	var terminalErr terminalHTTPError
	if errors.As(err, &terminalErr) {
		body := map[string]string{"error": terminalErr.message}
		if terminalErr.code != "" {
			body["code"] = terminalErr.code
		}
		writeJSON(w, terminalErr.status, body)
		return
	}
	writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "terminal error"})
}

var terminalErrorPage = template.Must(template.New("terminal-error").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Terminal did not open</title>
<style>body{margin:0;min-height:100vh;display:grid;place-items:center;background:#0a0e1a;color:#c2d0e6;font:14px/1.6 system-ui,sans-serif}
main{max-width:32rem;max-height:100vh;box-sizing:border-box;overflow:auto;padding:20px}h1{font-size:16px;color:#e9eff9;margin:0 0 8px}p{overflow-wrap:anywhere;margin:0 0 16px}
a{display:inline-block;padding:10px 16px;border-radius:6px;background:#22d3ee;color:#06222b;font-weight:600;text-decoration:none}</style></head>
<body><main role="alert"><h1>This session's terminal did not open</h1><p>{{.}}</p><a href="">Try again</a></main></body></html>
`))

// writeTerminalPageError answers a failed /terminal/ request. The terminal
// frame shows whatever comes back, so a page load gets a readable page. An
// error with a code stays JSON: the app looks for the code in the frame.
func writeTerminalPageError(w http.ResponseWriter, r *http.Request, err error) {
	var terminalErr terminalHTTPError
	if !errors.As(err, &terminalErr) || terminalErr.code != "" || !strings.Contains(r.Header.Get("Accept"), "text/html") {
		writeTerminalError(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(terminalErr.status)
	_ = terminalErrorPage.Execute(w, terminalErr.message)
}

func rateLimitKey(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil || host == "" {
		host = r.RemoteAddr
	}
	if host == "" {
		host = "unknown"
	}
	return host + " " + r.URL.Path
}

func sameOriginRequest(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		// Non-browser CLI/API clients may use an explicit bearer token without an
		// Origin header. Cookie-authenticated browser writes must still show
		// same-origin provenance via Fetch Metadata or Referer.
		return strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") || requestProvenanceMatchesHost(r)
	}
	// originMatchesHost honors X-Forwarded-Host so requests arriving through the
	// trusted reverse proxy (Caddy / Cloudflare tunnel) pass when the browser's
	// Origin is the external hostname rather than the rewritten upstream Host.
	return originMatchesHost(r)
}

func handleDecodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return false
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return false
	}
	return true
}

func randomTmuxBufferName() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "devx-" + hex.EncodeToString(b[:]), nil
}

// pasteTmuxBuffer pastes text into target through a temporary tmux buffer,
// then sends Enter when submit is true.
func pasteTmuxBuffer(bufferName, target, text string, submit bool) error {
	load := exec.Command("tmux", "load-buffer", "-b", bufferName, "-")
	load.Stdin = strings.NewReader(text)
	if err := load.Run(); err != nil {
		return err
	}
	defer exec.Command("tmux", "delete-buffer", "-b", bufferName).Run() //nolint:errcheck
	// -p wraps the paste in bracketed-paste markers when the pane's program has
	// requested them (Pi, Claude Code, zsh, ...). Without it tmux replays the
	// buffer as keystrokes, turning every newline into an Enter, so a multi-line
	// paste gets submitted one line at a time. Programs that did not request
	// bracketed paste receive the text unchanged.
	if err := execTmuxRun("paste-buffer", "-p", "-b", bufferName, "-t", target); err != nil {
		return err
	}
	if submit {
		if err := execTmuxRun("send-keys", "-t", target, "Enter"); err != nil {
			return err
		}
	}
	return nil
}
