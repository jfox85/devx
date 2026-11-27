//go:build !windows

package web

import (
	"fmt"
	"io"
	"os"

	"golang.org/x/sys/unix"
)

// Walk the registry directory by descriptor so a symlink swapped concurrently
// cannot redirect reads outside the selected worktree. Registry credentials are
// private to the owner; never read a project-controlled symlink to a secret.
func readPiChatRegistry(worktree, name string) ([]byte, error) {
	fd, err := unix.Open(worktree, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	defer func() { unix.Close(fd) }()
	for _, component := range []string{".devx", "pi-chat"} {
		child, openErr := unix.Openat(fd, component, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if openErr != nil {
			return nil, openErr
		}
		unix.Close(fd)
		fd = child
	}
	leaf, err := unix.Openat(fd, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(leaf), name)
	defer file.Close()
	var stat unix.Stat_t
	if err := unix.Fstat(leaf, &stat); err != nil {
		return nil, err
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFREG || stat.Uid != uint32(os.Getuid()) || stat.Mode&0077 != 0 || stat.Size > 16384 {
		return nil, fmt.Errorf("invalid Pi registry permissions or size")
	}
	data, err := io.ReadAll(io.LimitReader(file, 16385))
	if len(data) > 16384 {
		return nil, fmt.Errorf("Pi registry too large")
	}
	return data, err
}
func validPiChatSocket(path string) bool {
	var stat unix.Stat_t
	return unix.Lstat(path, &stat) == nil && stat.Mode&unix.S_IFMT == unix.S_IFSOCK && stat.Uid == uint32(os.Getuid()) && stat.Mode&0022 == 0
}
