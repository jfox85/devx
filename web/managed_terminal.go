package web

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/jfox85/devx/internal/managed"
	"github.com/jfox85/devx/session"
	"github.com/jfox85/devx/web/imagepolicy"
)

// A tab index can be reused. Pin the worker's tmux server, session and
// window at discovery, including across ticket renewals.
type terminalWindow struct {
	windowInfo
	Handle              string `json:"handle"`
	sessionID, windowID string
}

func terminalEligible(s *session.Session) bool {
	return s != nil && session.IsValidSessionName(s.Name) && !s.IsLocalOnly() && !s.IsContainerized() && s.ManagedAgent == ""
}

func terminalWindows(ctx context.Context, name string) ([]terminalWindow, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	// Only match the registered session. Never guess based on a -web suffix.
	data, err := exec.CommandContext(ctx, "tmux", "list-windows", "-t", "="+name, "-F", "#{pid}\t#{session_created}\t#{session_id}\t#{window_id}\t#{window_index}\t#{window_active}\t#{window_name}").Output()
	if err != nil {
		return nil, err
	}
	var result []terminalWindow
	for _, line := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
		p := strings.SplitN(line, "\t", 7)
		if len(p) != 7 || !strings.HasPrefix(p[2], "$") || !piChatWindowID.MatchString(p[3]) {
			return nil, errors.New("invalid tmux window")
		}
		index, err := strconv.Atoi(p[4])
		if err != nil {
			return nil, err
		}
		result = append(result, terminalWindow{windowInfo: windowInfo{Index: index, Active: p[5] == "1", Name: p[6]}, Handle: strings.Join(p[:4], ":"), sessionID: p[2], windowID: p[3]})
	}
	return result, nil
}

func checkWindow(ctx context.Context, handle string) (terminalWindow, bool) {
	g := ctx.Value(managedKey{}).(managed.Grant)
	store, err := session.LoadSessions()
	if err != nil {
		return terminalWindow{}, false
	}
	s := store.Sessions[g.Name]
	if !terminalEligible(s) || s.Name != g.Name || !permitted(ctx, s) {
		return terminalWindow{}, false
	}
	windows, err := terminalWindows(ctx, g.Name)
	if err == nil {
		for _, win := range windows {
			if win.Handle == handle {
				return win, true
			}
		}
	}
	return terminalWindow{}, false
}

func (a *accessServer) terminalRequest(w http.ResponseWriter, r *http.Request, g managed.Grant) {
	if r.Method != "POST" || (r.URL.Path != "/api/terminal/ticket" && r.URL.Path != "/api/terminal/image") {
		http.Error(w, "unsupported operation", 403)
		return
	}
	win, ok := checkWindow(r.Context(), r.URL.Query().Get("window"))
	if !ok {
		http.Error(w, "window changed", 410)
		return
	}
	if r.URL.Path == "/api/terminal/ticket" {
		a.mintTicket(w, g, win)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, imagepolicy.MaxUploadBytes)
	file, _, err := r.FormFile("image")
	if err != nil {
		http.Error(w, "image required", 400)
		return
	}
	defer file.Close()
	// Never take a destination path or session name from the form.
	if path, ok := saveUploadedImage(w, file, g.Name); ok {
		writeJSON(w, 200, map[string]string{"path": path})
	}
}

// One private ttyd 1.7.x per authenticated connection. No TCP listener,
// command parameters from the browser, or unfiltered ttyd control frames.
func privateTTY(ctx context.Context, command ...string) (*websocket.Conn, func(), error) {
	dir, err := os.MkdirTemp("/tmp", "devx-tty-")
	if err != nil {
		return nil, nil, err
	}
	path := filepath.Join(dir, "tty.sock")
	cmd := exec.CommandContext(ctx, "ttyd", append([]string{"-i", path, "-W", "-o", "-m", "1"}, command...)...)
	if err = cmd.Start(); err != nil {
		_ = os.RemoveAll(dir)
		return nil, nil, err
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	cleanup := func() { _ = cmd.Process.Kill(); <-done; _ = os.RemoveAll(dir) }
	startup, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	dialer := websocket.Dialer{Subprotocols: []string{"tty"}, NetDialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", path)
	}}
	for {
		select {
		case <-startup.Done():
			cleanup()
			return nil, nil, startup.Err()
		case <-done:
			cleanup()
			return nil, nil, errors.New("ttyd stopped")
		case <-time.After(25 * time.Millisecond):
			if _, err := os.Stat(path); err != nil {
				continue
			}
			ws, res, err := dialer.DialContext(startup, "ws://localhost/ws", nil)
			if res != nil {
				_ = res.Body.Close()
			}
			if err != nil {
				continue
			}
			if ws.Subprotocol() != "tty" {
				_ = ws.Close()
				cleanup()
				return nil, nil, errors.New("unsupported ttyd protocol")
			}
			return ws, func() { _ = ws.Close(); cleanup() }, nil
		}
	}
}

type terminalSize struct {
	Columns int `json:"columns"`
	Rows    int `json:"rows"`
}

func parseSize(data []byte) (terminalSize, bool) {
	var size terminalSize
	err := json.Unmarshal(data, &size)
	return size, err == nil && size.Columns >= 2 && size.Columns <= 600 && size.Rows > 0 && size.Rows <= 300
}

func serveTerminal(ctx context.Context, ws *websocket.Conn, win terminalWindow) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	_ = ws.SetReadDeadline(time.Now().Add(5 * time.Second))
	kind, data, err := ws.ReadMessage()
	size, ok := parseSize(data)
	if err != nil || kind != websocket.TextMessage || !ok {
		return
	}
	if _, ok := checkWindow(ctx, win.Handle); !ok {
		return
	}

	// Grouped sessions share the real windows but keep selection independent.
	// Always clean up only our unique view, even if attach fails.
	view := "devx-view-" + managed.Random()[:20]
	target := "=" + view
	setup, stop := context.WithTimeout(ctx, 4*time.Second)
	defer stop()
	defer func() {
		finish, release := context.WithTimeout(context.Background(), 3*time.Second)
		defer release()
		_ = exec.CommandContext(finish, "tmux", "kill-session", "-t", target).Run()
	}()
	if exec.CommandContext(setup, "tmux", "new-session", "-d", "-E", "-s", view, "-t", win.sessionID).Run() != nil {
		return
	}
	if exec.CommandContext(setup, "tmux", "select-window", "-t", target+":"+win.windowID).Run() != nil {
		return
	}
	if _, ok := checkWindow(ctx, win.Handle); !ok {
		return
	}
	tty, cleanup, err := privateTTY(ctx, "tmux", "attach-session", "-E", "-t", target)
	if err != nil {
		return
	}
	defer cleanup()
	_ = tty.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if tty.WriteJSON(size) != nil {
		return
	}
	// Wait for tmux to enter raw mode. Otherwise the PTY line discipline
	// can echo and swallow the first keystrokes before attach completes.
	tty.SetReadLimit(1 << 20)
	_ = tty.SetReadDeadline(time.Now().Add(5 * time.Second))
	for {
		_, frame, err := tty.ReadMessage()
		if err != nil || len(frame) == 0 {
			return
		}
		if frame[0] != '0' {
			continue
		}
		data, err := exec.CommandContext(setup, "tmux", "display-message", "-p", "-t", target+":", "#{session_name} #{window_id} #{session_attached}").Output()
		if err != nil || strings.TrimSpace(string(data)) != view+" "+win.windowID+" 1" {
			return
		}
		if exec.CommandContext(setup, "tmux", "set-option", "-t", target+":", "destroy-unattached", "on").Run() != nil {
			return
		}
		_ = tty.SetReadDeadline(time.Time{})
		bridgeTerminal(ctx, ws, tty, win, frame[1:])
		return
	}
}

// Browser protocol v1: text sizes and ping, binary keystrokes. Never buffer
// input across connections. ttyd prefixes data with '0' and resizes with '1'.
func bridgeTerminal(ctx context.Context, ws, tty *websocket.Conn, win terminalWindow, initial []byte) {
	var writer sync.Mutex
	send := func(kind int, data []byte) error {
		writer.Lock()
		defer writer.Unlock()
		ws.EnableWriteCompression(len(data) >= 64)
		_ = ws.SetWriteDeadline(time.Now().Add(5 * time.Second))
		return ws.WriteMessage(kind, data)
	}
	tty.SetReadLimit(1 << 20)
	ws.SetReadLimit(256 << 10)
	if send(websocket.TextMessage, []byte("ready")) != nil || send(websocket.BinaryMessage, initial) != nil {
		return
	}
	go func() {
		defer ws.Close()
		for {
			_, data, err := tty.ReadMessage()
			if err != nil || len(data) == 0 {
				return
			}
			if data[0] == '0' && send(websocket.BinaryMessage, data[1:]) != nil {
				return
			}
		}
	}()
	last := time.Now()
	for ctx.Err() == nil {
		_ = ws.SetReadDeadline(time.Now().Add(40 * time.Second))
		kind, data, err := ws.ReadMessage()
		if err != nil || ctx.Err() != nil {
			return
		}
		if time.Since(last) > 10*time.Second {
			if _, ok := checkWindow(ctx, win.Handle); !ok {
				return
			}
			last = time.Now()
		}
		var frame []byte
		if kind == websocket.BinaryMessage {
			frame = append([]byte{'0'}, data...)
		} else if string(data) == "ping" {
			if send(websocket.TextMessage, []byte("pong")) != nil {
				return
			}
			continue
		} else {
			size, ok := parseSize(data)
			if !ok {
				return
			}
			payload, _ := json.Marshal(size)
			frame = append([]byte{'1'}, payload...)
		}
		_ = tty.SetWriteDeadline(time.Now().Add(5 * time.Second))
		if tty.WriteMessage(websocket.BinaryMessage, frame) != nil {
			return
		}
	}
}
