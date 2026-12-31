//go:build !windows

package web

import (
	"os"

	"github.com/creack/pty"
)

// tmuxp can get halfway through a layout before discovering the host's
// PTY pool is exhausted. Probe only on explicit launch and release every
// pair before spawning. Other processes can still race us.
func terminalCapacity(n int) bool {
	files := []*os.File{}
	defer func() {
		for _, f := range files {
			_ = f.Close()
		}
	}()
	for i := 0; i < n; i++ {
		pt, tty, err := pty.Open()
		if err != nil {
			return false
		}
		files = append(files, tty, pt)
	}
	return true
}
