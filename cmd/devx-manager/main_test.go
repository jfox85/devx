package main

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestStandaloneManager(t *testing.T) {
	// Empty home, no installed DevX or tmux, no registered workers.
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("PATH", "")
	dir := filepath.Join(home, "private")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "access.json")
	if _, err := loadAccess(dir); err == nil {
		t.Fatal("accepted missing config")
	}
	for _, raw := range []string{`{}` + " {}", `{"extra":true}`, `null invalid`} {
		if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := loadAccess(dir); err == nil {
			t.Fatal("accepted malformed config")
		}
	}
	if err := os.WriteFile(path, []byte(`{"owner_token":"owner_test_0123456789_0123456789_0123456789"}`), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := run(ctx, dir, 0, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "registry.db")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, ".config", "devx")); !os.IsNotExist(err) {
		t.Fatal("unexpected DevX home")
	}
	if runtime.GOOS != "windows" {
		for _, item := range []string{path, dir} {
			if err := os.Chmod(item, 0755); err != nil {
				t.Fatal(err)
			}
			if _, err := loadAccess(dir); err == nil {
				t.Error("accepted public config", item)
			}
			if err := os.Chmod(item, 0700); err != nil {
				t.Fatal(err)
			}
		}
	}
}
