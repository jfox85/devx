//go:build !windows

package web

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"github.com/jfox85/devx/internal/tmuxfixture"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/gorilla/websocket"
	"github.com/jfox85/devx/internal/managed"
	"github.com/jfox85/devx/session"
)

func TestManagedTerminal(t *testing.T) {
	for _, bin := range []string{"tmux", "ttyd"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skip(bin + " required")
		}
	}
	s := setupArtifactAPITest(t)
	s.InstanceID = session.NewInstanceID()
	store := &session.SessionStore{Sessions: map[string]*session.Session{s.Name: s}}
	if err := store.Overwrite(); err != nil {
		t.Fatal(err)
	}
	if w := tmuxfixture.ActiveWrapper(); w == nil || w.RealTmux == "" {
		t.Skip("requires tmux fixture")
	}
	tmux := func(args ...string) string {
		t.Helper()
		data, err := exec.Command("tmux", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("tmux %v: %s %v", args, data, err)
		}
		return strings.TrimSpace(string(data))
	}
	tmux("new-session", "-d", "-s", s.Name, "/bin/cat")
	defer func() { _ = exec.Command("tmux", "kill-session", "-t", "="+s.Name).Run() }()
	tmux("new-window", "-d", "-t", "="+s.Name+":", "/bin/cat")
	wins, err := terminalWindows(t.Context(), s.Name)
	if err != nil || len(wins) != 2 {
		t.Fatalf("windows: %v %v", wins, err)
	}
	pub, key, _ := ed25519.GenerateKey(nil)
	a := &accessServer{Config: managed.Config{Manager: "https://owner.invalid", Worker: "mac", Endpoint: managed.Endpoint{Origin: "https://mac.invalid", Enrollment: "one"}, PublicKeys: []ed25519.PublicKey{pub}, AllowTerminal: true}, status: managed.Status{Epoch: "e"}, streams: map[*http.Request]context.CancelFunc{}, tickets: map[string]socketTicket{}, slots: make(chan struct{}, 8)}
	now := time.Now()
	g := managed.Grant{RegisteredClaims: jwt.RegisteredClaims{Issuer: a.Manager, Audience: jwt.ClaimStrings{a.Worker}, Subject: s.InstanceID, IssuedAt: jwt.NewNumericDate(now), ExpiresAt: jwt.NewNumericDate(now.Add(time.Minute)), ID: managed.Random()}, WorkerOrigin: a.Endpoint.Origin, Enrollment: "one", Epoch: "e", Login: "login", Scope: managed.Terminal, Name: s.Name}
	ticket := func(grant managed.Grant, handle string, want int) string {
		t.Helper()
		signed, _ := grant.Sign(key)
		req := httptest.NewRequest("POST", "/api/terminal/ticket?window="+url.QueryEscape(handle), nil)
		req.Header.Set("Origin", a.Manager)
		req.Header.Set("Authorization", "Bearer "+signed)
		w := httptest.NewRecorder()
		a.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("got %d want %d", w.Code, want)
		}
		var result struct{ Ticket string }
		if want == 200 && json.Unmarshal(w.Body.Bytes(), &result) != nil {
			t.Fatal("invalid ticket")
		}
		return result.Ticket
	}
	handle := wins[1].Handle
	bad := g
	bad.Scope = "chat"
	ticket(bad, handle, 403)
	bad = g
	bad.Subject = "si_other"
	ticket(bad, handle, 410)
	ticket(g, "unknown", 410)
	a.AllowTerminal = false
	ticket(g, handle, 401)
	a.AllowTerminal = true
	server := httptest.NewServer(a)
	defer server.Close()
	socket := "ws" + strings.TrimPrefix(server.URL, "http") + "/api/terminal/socket"
	if c, r, err := websocket.DefaultDialer.Dial(socket, http.Header{"Origin": {"https://other.invalid"}}); err == nil || r == nil || r.StatusCode != 403 {
		if c != nil {
			c.Close()
		}
		t.Fatal("missing origin check")
	}
	open := func(token string, success bool) *websocket.Conn {
		t.Helper()
		ws, _, err := websocket.DefaultDialer.Dial(socket, http.Header{"Origin": {a.Manager}})
		if err != nil {
			t.Fatal(err)
		}
		_ = ws.SetReadDeadline(time.Now().Add(7 * time.Second))
		_ = ws.WriteMessage(websocket.TextMessage, []byte(token))
		_ = ws.WriteJSON(terminalSize{80, 24})
		_, data, err := ws.ReadMessage()
		if !success {
			ws.Close()
			if err == nil {
				t.Fatal("socket accepted")
			}
			return nil
		}
		if string(data) != "ready" {
			t.Fatalf("not ready: %v %s", err, data)
		}
		return ws
	}
	expired := ticket(g, handle, 200)
	a.mu.Lock()
	v := a.tickets[expired]
	v.End = now
	a.tickets[expired] = v
	a.mu.Unlock()
	open(expired, false)
	token := ticket(g, handle, 200)
	ws := open(token, true)
	defer ws.Close()
	open(token, false)
	_ = ws.WriteJSON(terminalSize{72, 18})
	_ = ws.WriteMessage(websocket.BinaryMessage, []byte("devx-contract\r"))
	_ = ws.WriteMessage(websocket.TextMessage, []byte("ping"))
	pong := false
	var output bytes.Buffer
	for !pong || !strings.Contains(output.String(), "devx-contract") {
		kind, data, err := ws.ReadMessage()
		if err != nil {
			t.Fatalf("echo: %v %q", err, output.String())
		}
		if kind == websocket.TextMessage {
			pong = string(data) == "pong"
		} else {
			output.Write(data)
		}
	}
	if tmux("display-message", "-p", "-t", "="+s.Name+":", "#{window_id}") != wins[0].windowID {
		t.Fatal("changed host window")
	}
	if !strings.Contains(tmux("capture-pane", "-p", "-t", "="+s.Name+":"+wins[1].windowID), "devx-contract") {
		t.Fatalf("wrong window %q %q", output.String(), tmux("list-panes", "-a", "-F", "#{session_name} #{window_id} #{window_active} #{pane_id}"))
	}
	stale := ticket(g, handle, 200)
	a.update(managed.Status{Epoch: "e", Revoked: []string{"login"}})
	for {
		if _, _, err := ws.ReadMessage(); err != nil {
			break
		}
	}
	a.update(managed.Status{Epoch: "e"})
	tmux("kill-window", "-t", "="+s.Name+":"+wins[1].windowID)
	open(stale, false)
}
