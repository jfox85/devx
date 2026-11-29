package pichat

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestRuntimeLauncherSeedsButNeverReplacesSelectedVersion(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("runtime publication requires POSIX private ownership, permissions and publisher locking")
	}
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
	if runtime.GOOS == "windows" {
		t.Skip("runtime publication requires POSIX private ownership, permissions and publisher locking")
	}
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
	if runtime.GOOS == "windows" {
		t.Skip("runtime publication requires POSIX private ownership, permissions and publisher locking")
	}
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
	t.Run("published source", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("private runtime publication requires POSIX ownership and permissions")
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
	})
}

// Windows cannot establish the POSIX privacy contract; it must refuse instead
// of publishing a runtime that looks private only through Unix mode bits.
func TestRuntimeWindowsRefusesPrivatePublication(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows-only fail-closed runtime contract")
	}
	dir := filepath.Join(t.TempDir(), "runtime")
	if _, err := WriteExtension(dir); err == nil {
		t.Fatal("Windows unexpectedly installed a POSIX-private runtime")
	}
	if release, err := ActivateRuntime(dir); err == nil {
		if release != nil {
			release()
		}
		t.Fatal("Windows unexpectedly activated a POSIX-private runtime")
	}
	if _, err := os.Stat(filepath.Join(dir, "current.json")); !os.IsNotExist(err) {
		t.Fatalf("refused runtime must not publish a selection: %v", err)
	}
}
