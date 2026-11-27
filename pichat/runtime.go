package pichat

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// RuntimeSource bundles trusted helper code into the exact immutable module.
// No relative imports can escape the content-addressed version boundary.
func RuntimeSource() ([]byte, error) {
	bridge, err := source.ReadFile("bridge.mjs")
	if err != nil {
		return nil, err
	}
	helper, err := source.ReadFile("subagents.mjs")
	if err != nil {
		return nil, err
	}
	const dependency = "import { SubagentObserver } from './subagents.mjs';"
	if !strings.Contains(string(bridge), dependency) {
		return nil, fmt.Errorf("Pi Chat helper import does not match the bundle contract")
	}
	helper = regexp.MustCompile(`(?m)^export (class|function|const|let) `).ReplaceAll(helper, []byte("$1 "))
	out := append([]byte("// DevX bundled runtime: private, immutable helper + bridge.\n"), helper...)
	out = append(out, '\n')
	out = append(out, []byte(strings.Replace(string(bridge), dependency, "", 1))...)
	return out, nil
}

// RuntimeVersion identifies the exact compiled chat bridge.
func RuntimeVersion() string {
	data, _ := RuntimeSource()
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
func DefaultRuntimeDir() (string, error) {
	home, err := os.UserHomeDir()
	return filepath.Join(home, ".config", "devx", "pi-chat"), err
}
func privateDirectory(path string) error {
	if err := os.MkdirAll(path, 0700); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm()&0022 != 0 || !runtimeOwned(info) {
		return fmt.Errorf("Pi chat runtime directory must be owned and private")
	}
	return nil
}
func checkRuntimeFile(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0022 != 0 || !runtimeOwned(info) || info.Size() > 4<<20 {
		return nil, fmt.Errorf("untrusted Pi chat runtime file")
	}
	return os.ReadFile(path)
}
func atomicRuntimeFile(path string, data []byte, seed bool) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".runtime-*.tmp")
	if err != nil {
		return err
	}
	temp := f.Name()
	defer os.Remove(temp)
	if _, err = f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err = f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if seed {
		err = os.Link(temp, path)
		if os.IsExist(err) {
			_, err = checkRuntimeFile(path)
		}
		return err
	}
	return os.Rename(temp, path)
}
func immutableRuntimeFile(path string, data []byte) error {
	existing, err := checkRuntimeFile(path)
	if err == nil {
		if !bytes.Equal(existing, data) {
			return fmt.Errorf("Pi chat runtime hash does not match installed file")
		}
		return nil
	}
	if !os.IsNotExist(err) {
		return err
	}
	if err = atomicRuntimeFile(path, data, true); err != nil {
		return err
	}
	installed, err := checkRuntimeFile(path)
	if err != nil {
		return err
	}
	if !bytes.Equal(installed, data) {
		return fmt.Errorf("Pi chat runtime changed during installation")
	}
	return nil
}
func installRuntime(dir string) (string, error) {
	if err := privateDirectory(dir); err != nil {
		return "", err
	}
	versions := filepath.Join(dir, "versions")
	if err := privateDirectory(versions); err != nil {
		return "", err
	}
	bridge, err := RuntimeSource()
	if err != nil {
		return "", err
	}
	if err = immutableRuntimeFile(filepath.Join(versions, RuntimeVersion()+".mjs"), bridge); err != nil {
		return "", err
	}
	loader, err := source.ReadFile("loader.mjs")
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(loader)
	name := "loader-" + hex.EncodeToString(sum[:]) + ".mjs"
	if err = immutableRuntimeFile(filepath.Join(dir, name), loader); err != nil {
		return "", err
	}
	return name, nil
}
func runtimeManifest() []byte {
	data, _ := json.Marshal(struct {
		Protocol int    `json:"protocol"`
		Version  string `json:"version"`
		File     string `json:"file"`
	}{1, RuntimeVersion(), RuntimeVersion() + ".mjs"})
	return append(data, '\n')
}

// ActivateRuntime selects this build while holding the publisher lease. Only
// the public web server calls it, after successfully binding its listener.
// Launchers and private desktop servers never replace an existing selection.
func ActivateRuntime(dir string) (func(), error) {
	if _, err := installRuntime(dir); err != nil {
		return nil, err
	}
	release, acquired, err := tryRuntimePublisher(dir)
	if err != nil {
		return nil, err
	}
	if !acquired {
		return func() {}, nil
	}
	if err = atomicRuntimeFile(filepath.Join(dir, "current.json"), runtimeManifest(), false); err != nil {
		release()
		return nil, err
	}
	return release, nil
}
