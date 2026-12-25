//go:build !windows

package web

import (
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

// openConfinedFile opens rel beneath root one component at a time with
// O_NOFOLLOW, so the descriptor it returns is inside root even if the tree
// changes concurrently (a symlink or rename after the path checks cannot
// redirect it). The leaf is opened non-blocking so a FIFO cannot hang the
// request, and must be a regular file.
func openConfinedFile(root, rel string) (*os.File, error) {
	parts := strings.Split(rel, "/")
	if len(parts) == 0 {
		return nil, errPiChatFileDenied
	}
	fd, err := unix.Open(root, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, errPiChatFileDenied
	}
	for _, part := range parts[:len(parts)-1] {
		if part == "" || part == "." || part == ".." {
			unix.Close(fd)
			return nil, errPiChatFileDenied
		}
		child, err := unix.Openat(fd, part, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		unix.Close(fd)
		if err != nil {
			return nil, errPiChatFileDenied
		}
		fd = child
	}
	leaf := parts[len(parts)-1]
	if leaf == "" || leaf == "." || leaf == ".." {
		unix.Close(fd)
		return nil, errPiChatFileDenied
	}
	file, err := unix.Openat(fd, leaf, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	unix.Close(fd)
	if err != nil {
		return nil, errPiChatFileDenied
	}
	var stat unix.Stat_t
	if unix.Fstat(file, &stat) != nil || stat.Mode&unix.S_IFMT != unix.S_IFREG {
		unix.Close(file)
		return nil, errPiChatFileDenied
	}
	return os.NewFile(uintptr(file), leaf), nil
}
