//go:build !windows

package web

import (
	"context"
	"encoding/json"
	"github.com/creack/pty"
	"github.com/gorilla/websocket"
	"os/exec"
	"time"
)

// The fixture only runs cat on an isolated PTY. No shell or session can
// receive input. Return canonical tty echo and accept explicit resize events.
func scratch(ctx context.Context, ws *websocket.Conn) {
	cmd := exec.CommandContext(ctx, "/bin/cat")
	cmd.Env = []string{"TERM=dumb"}
	f, err := pty.Start(cmd)
	if err != nil {
		return
	}
	defer func() { _ = f.Close(); _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	if ws.WriteMessage(websocket.TextMessage, []byte("Ready\r\n")) != nil {
		return
	}
	go func() {
		defer func() { _ = ws.Close() }()
		buf := make([]byte, 4096)
		for {
			n, err := f.Read(buf)
			if err != nil {
				return
			}
			_ = ws.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if ws.WriteMessage(websocket.BinaryMessage, buf[:n]) != nil {
				return
			}
		}
	}()
	for {
		var msg struct {
			Text       string
			Rows, Cols uint16
		}
		_, data, err := ws.ReadMessage()
		if err != nil || json.Unmarshal(data, &msg) != nil {
			return
		}
		if msg.Rows > 0 && msg.Cols > 0 {
			_ = pty.Setsize(f, &pty.Winsize{Rows: msg.Rows, Cols: msg.Cols})
		}
		if msg.Text != "" {
			if _, err = f.Write([]byte(msg.Text)); err != nil {
				return
			}
		}
	}
}
