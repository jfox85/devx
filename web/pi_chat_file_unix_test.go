//go:build !windows

package web

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestPiChatFileConfinedOpen(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "a"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "a", "f.md"), []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	file, err := openConfinedFile(root, "a/f.md")
	if err != nil {
		t.Fatal(err)
	}
	file.Close()
	// A directory swapped for a symlink after the path check is refused.
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "f.md"), []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(root, "a")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "a")); err != nil {
		t.Fatal(err)
	}
	if _, err := openConfinedFile(root, "a/f.md"); err == nil {
		t.Fatal("followed a swapped-in symlink")
	}
	// A FIFO never blocks or serves.
	fifo := filepath.Join(root, "pipe.md")
	if err := syscall.Mkfifo(fifo, 0o644); err != nil {
		t.Skip("mkfifo unavailable")
	}
	if _, err := openConfinedFile(root, "pipe.md"); err == nil {
		t.Fatal("opened a FIFO")
	}
	for _, bad := range []string{"../x", "a/../f.md", ""} {
		if _, err := openConfinedFile(root, bad); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
}
