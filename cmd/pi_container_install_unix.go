//go:build !windows

package cmd

import (
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/jfox85/devx/pichat"
	"golang.org/x/sys/unix"
)

// installContainerPiChat walks source directories by descriptor, so a swapped
// symlink cannot redirect writes outside the selected worktree.
func installContainerPiChat(worktree string) error {
	fd, err := unix.Open(worktree, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer func() { unix.Close(fd) }()
	for _, name := range []string{".devx", "pi-chat"} {
		next, err := unix.Openat(fd, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if err == unix.ENOENT {
			if err = unix.Mkdirat(fd, name, 0755); err != nil && err != unix.EEXIST {
				return err
			}
			next, err = unix.Openat(fd, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		}
		if err != nil {
			return err
		}
		unix.Close(fd)
		fd = next
	}
	sources, err := pichat.ContainerSources()
	if err != nil {
		return err
	}
	for name, data := range sources {
		temp := fmt.Sprintf(".%s.%d.tmp", name, time.Now().UnixNano())
		descriptor, err := unix.Openat(fd, temp, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_CLOEXEC, 0644)
		if err != nil {
			return err
		}
		file := os.NewFile(uintptr(descriptor), temp)
		_, writeErr := file.Write(data)
		closeErr := file.Close()
		if writeErr != nil || closeErr != nil {
			return fmt.Errorf("write container Chat source: %w", errors.Join(writeErr, closeErr, unix.Unlinkat(fd, temp, 0)))
		}
		if err = unix.Renameat(fd, temp, fd, name); err != nil {
			return errors.Join(err, unix.Unlinkat(fd, temp, 0))
		}
	}
	return nil
}
