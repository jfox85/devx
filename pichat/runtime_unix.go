//go:build !windows

package pichat

import (
	"errors"
	"golang.org/x/sys/unix"
	"os"
	"path/filepath"
	"sync"
	"syscall"
)

func runtimeOwned(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Uid == uint32(os.Getuid())
}
func tryRuntimePublisher(dir string) (func(), bool, error) {
	fd, err := unix.Open(filepath.Join(dir, ".publisher.lock"), unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_CREAT|unix.O_RDWR, 0600)
	if err != nil {
		return nil, false, err
	}
	f := os.NewFile(uintptr(fd), "Pi runtime publisher")
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || !runtimeOwned(info) || info.Mode().Perm()&0022 != 0 {
		f.Close()
		return nil, false, errors.New("untrusted runtime publisher lock")
	}
	if err = unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN) {
			return func() {}, false, nil
		}
		return nil, false, err
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			// Best-effort release: closing the descriptor also releases its lock.
			_ = unix.Flock(fd, unix.LOCK_UN)
			_ = f.Close()
		})
	}, true, nil
}
