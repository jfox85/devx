// Package pichat installs the optional web conversation extension into Pi.
package pichat

import (
	"embed"
	"fmt"
	"os"
	"path/filepath"
)

//go:embed bridge.mjs
var source embed.FS

// WriteExtension installs the bridge outside the worktree so repository files
// cannot replace the code loaded by `devx pi`.
func WriteExtension(dir string) (string, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	data, err := source.ReadFile("bridge.mjs")
	if err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, "bridge-*.mjs")
	if err != nil {
		return "", err
	}
	path := f.Name()
	if _, err = f.Write(data); err == nil {
		err = f.Close()
	} else {
		_ = f.Close()
	}
	if err != nil {
		_ = os.Remove(path)
		return "", fmt.Errorf("write Pi chat extension: %w", err)
	}
	return filepath.Abs(path)
}
