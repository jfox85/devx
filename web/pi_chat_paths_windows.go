//go:build windows

package web

import "fmt"

func readPiChatRegistry(worktree, name string) ([]byte, error) {
	return nil, fmt.Errorf("Pi chat requires a Unix host")
}
func validPiChatSocket(path string) bool { return false }
