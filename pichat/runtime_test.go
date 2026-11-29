package pichat

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRuntimeLauncherSeedsButNeverReplacesSelectedVersion(t *testing.T) {
	dir := t.TempDir()
	bootstrap, err := WriteExtension(dir)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(bootstrap)
	if !strings.Contains(string(data), "loadBridge") || !strings.Contains(string(data), "directory") {
		t.Fatalf("not stable bootstrap: %s", data)
	}
	current := filepath.Join(dir, "current.json")
	old, _ := os.ReadFile(current)
	if len(old) == 0 {
		t.Fatal("manifest missing")
	}
	selected := []byte(`{"protocol":1,"version":"established-selection","file":"unchanged.mjs"}`)
	if err = os.WriteFile(current, selected, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = WriteExtension(dir); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(current)
	if string(after) != string(selected) {
		t.Fatalf("launcher replaced established selection: %s", after)
	}
}
func TestRuntimePublisherLeasePreventsConcurrentDowngrade(t *testing.T) {
	dir := t.TempDir()
	release, err := ActivateRuntime(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	path := filepath.Join(dir, "current.json")
	selected := []byte(`{"protocol":1,"version":"pinned"}`)
	if err := os.WriteFile(path, selected, 0600); err != nil {
		t.Fatal(err)
	}
	other, err := ActivateRuntime(dir)
	if err != nil {
		t.Fatal(err)
	}
	other()
	data, _ := os.ReadFile(path)
	if string(data) != string(selected) {
		t.Fatal("second publisher overwrote selection")
	}
	release()
	last, err := ActivateRuntime(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer last()
	data, _ = os.ReadFile(path)
	var manifest struct {
		Version, File string
		Protocol      int
	}
	if json.Unmarshal(data, &manifest) != nil || manifest.Version != RuntimeVersion() || manifest.File != RuntimeVersion()+".mjs" || manifest.Protocol != 1 {
		t.Fatalf("wrong manifest %s", data)
	}
	source, err := os.ReadFile(filepath.Join(dir, "versions", manifest.File))
	if err != nil || len(source) == 0 {
		t.Fatalf("runtime missing: %v", err)
	}
}
func TestRuntimeInstallerRejectsUntrustedPathsAndTampering(t *testing.T) {
	root := t.TempDir()
	real := filepath.Join(root, "real")
	if err := os.Mkdir(real, 0700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skip(err)
	}
	if _, err := WriteExtension(link); err == nil {
		t.Fatal("accepted symlink runtime directory")
	}
	dir := filepath.Join(root, "private")
	if _, err := WriteExtension(dir); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "versions", RuntimeVersion()+".mjs")
	if err := os.WriteFile(path, []byte("tampered"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteExtension(dir); err == nil {
		t.Fatal("accepted tampered content-addressed source")
	}
}

func TestRuntimeBundlesSubagentObserver(t *testing.T) {
	data, err := RuntimeSource()
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if strings.Contains(text, "from './subagents.mjs'") || !strings.Contains(text, "class SubagentObserver") {
		t.Fatal("published runtime must contain its observer without relative dependencies")
	}
	dir := t.TempDir()
	if _, err := WriteExtension(dir); err != nil {
		t.Fatal(err)
	}
	published, err := os.ReadFile(filepath.Join(dir, "versions", RuntimeVersion()+".mjs"))
	if err != nil {
		t.Fatal(err)
	}
	if string(published) != text {
		t.Fatal("published runtime differs from bundled source")
	}
}
