// Package pichat installs the optional web conversation extension into Pi.
package pichat

import (
	"embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

//go:embed bridge.mjs loader.mjs subagents.mjs
var source embed.FS

// WriteExtension installs the bridge outside the worktree so repository files
// cannot replace the code loaded by `devx pi`.
func WriteExtension(dir string) (string, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	loader, err := installRuntime(dir)
	if err != nil {
		return "", err
	}
	if err = atomicRuntimeFile(filepath.Join(dir, "current.json"), runtimeManifest(), true); err != nil {
		return "", err
	}
	encoded, _ := json.Marshal(dir)
	data := []byte(fmt.Sprintf("import loadBridge from './%s';\nexport default pi => loadBridge(pi,{directory:%s});\n", loader, encoded))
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
