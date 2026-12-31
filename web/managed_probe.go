package web

import (
	"context"
	"fmt"
	"github.com/gorilla/websocket"
	"github.com/jfox85/devx/internal/managed"
	"net/http"
	"time"
)

type socketTicket struct {
	Grant  managed.Grant
	Window terminalWindow
	End    time.Time
}

func (a *accessServer) probe(w http.ResponseWriter, r *http.Request, g managed.Grant) {
	switch r.Method + " " + r.URL.Path {
	case "GET /probe/events":
		w.Header().Set("Content-Type", "text/event-stream")
		for i := 1; i <= 3; i++ {
			_, _ = fmt.Fprintf(w, "event: snapshot\ndata: %d\n\n", i)
			w.(http.Flusher).Flush()
			if i < 3 {
				time.Sleep(350 * time.Millisecond)
			}
		}
	case "GET /probe/file":
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("DevX worker attachment\n"))
	case "POST /probe/ticket":
		a.mintTicket(w, g, terminalWindow{})
	default:
		http.NotFound(w, r)
	}
}
func (a *accessServer) mintTicket(w http.ResponseWriter, g managed.Grant, win terminalWindow) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for k, t := range a.tickets {
		if time.Now().After(t.End) {
			delete(a.tickets, k)
		}
	}
	if len(a.tickets) >= 64 {
		http.Error(w, "busy", 429)
		return
	}
	key := managed.Random()
	a.tickets[key] = socketTicket{Grant: g, Window: win, End: time.Now().Add(30 * time.Second)}
	writeJSON(w, 200, map[string]string{"ticket": key})
}
func (a *accessServer) socket(w http.ResponseWriter, r *http.Request) {
	if r.URL.RawQuery != "" {
		http.Error(w, "no query", 400)
		return
	}
	select {
	case a.slots <- struct{}{}:
		defer func() { <-a.slots }()
	default:
		http.Error(w, "busy", 429)
		return
	}
	up := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return r.Header.Get("Origin") == a.Manager }, EnableCompression: true}
	ws, err := up.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer func() { _ = ws.Close() }()
	ws.SetReadLimit(4096)
	_ = ws.SetReadDeadline(time.Now().Add(5 * time.Second))
	kind, key, err := ws.ReadMessage()
	if err != nil || kind != websocket.TextMessage {
		return
	}
	a.mu.Lock()
	ticket, ok := a.tickets[string(key)]
	delete(a.tickets, string(key))
	a.mu.Unlock()
	terminal := r.URL.Path == "/api/terminal/socket"
	if !ok || time.Now().After(ticket.End) || (terminal && ticket.Grant.Scope != managed.Terminal) || (!terminal && ticket.Grant.Scope != managed.Probe) {
		return
	}
	req, done, ok := a.attach(r, ticket.Grant)
	if !ok {
		return
	}
	defer done()
	stop := context.AfterFunc(req.Context(), func() { _ = ws.Close() })
	defer stop()
	_ = ws.SetReadDeadline(ticket.Grant.ExpiresAt.Time)
	if terminal {
		serveTerminal(req.Context(), ws, ticket.Window)
		return
	}
	scratch(req.Context(), ws)
}
