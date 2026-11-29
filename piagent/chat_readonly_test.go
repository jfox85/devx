package piagent

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/jfox85/devx/pichat"
)

func TestManagedReadOnlyChatLaunchIsOptIn(t *testing.T) {
	m, _ := newTestManager(t)
	agent := &Agent{ID: "pa_123456789abc", DevxSession: "work", Worktree: "/tmp/work", PiSessionID: "pi-session", SessionInstanceID: "session-instance", SessionCreatedAt: time.Date(2026, 11, 27, 1, 2, 3, 0, time.UTC)}
	baseline := m.launchScript(agent, "nonce", "/private/managed.ts", "/private/chat.mjs")
	if strings.Contains(baseline, "chat.mjs") || strings.Contains(baseline, "DEVX_PI_CHAT_READ_ONLY") {
		t.Fatal("chat enabled without opt-in")
	}
	m.Config.ChatReadOnly = true
	script := m.launchScript(agent, "nonce", "/private/managed.ts", "/private/chat.mjs")
	for _, want := range []string{"DEVX_PI_CHAT_READ_ONLY='1'", "DEVX_PI_CHAT_SESSION_INSTANCE='session-instance'", "DEVX_PI_CHAT_SESSION_CREATED_AT='2026-11-27T01:02:03Z'", "DEVX_PI_AGENT_ID='pa_123456789abc'", "'-e' '/private/chat.mjs'"} {
		if !strings.Contains(script, want) {
			t.Fatalf("missing %s\n%s", want, script)
		}
	}
	if strings.Index(script, "managed.ts") > strings.Index(script, "chat.mjs") {
		t.Fatal("chat must load after managed broker")
	}
}
func TestManagedReadOnlyChatBroker(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node unavailable")
	}
	output, err := exec.Command(node, "--experimental-strip-types", "--no-warnings", "--test", "testdata/chat-readonly.test.mjs").CombinedOutput()
	if err != nil {
		t.Fatalf("broker suite: %v\n%s", err, output)
	}
}

// The managed runtime has no public web publisher. A software upgrade must
// choose the new compiled bridge for new launches without changing the private
// selection still used by an existing read-only observer.
func TestManagedReadOnlyChatLaunchIgnoresPreviousRuntimeSelection(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("managed observer upgrade fixture requires a POSIX-private runtime publisher")
	}
	m, _ := newTestManager(t)
	m.Config.ChatReadOnly = true
	m.Creator = chatLaunchCreator{SessionCreator: m.Creator}
	windows := 0
	m.Tmux = Tmux{Exec: func(args ...string) (string, error) {
		switch args[0] {
		case "new-window":
			windows++
			return fmt.Sprintf("@%d %%%d", windows, windows), nil
		case "display-message":
			return "", fmt.Errorf("can't find pane")
		default:
			t.Fatalf("unexpected tmux operation: %v", args)
			return "", nil
		}
	}}
	agent := seedAgent(t, m)
	legacyDir := filepath.Join(m.Store.Root, "chat")
	legacyBootstrap, err := pichat.WriteExtension(legacyDir)
	if err != nil {
		t.Fatal(err)
	}
	legacySource, err := os.ReadFile(legacyBootstrap)
	if err != nil {
		t.Fatal(err)
	}
	oldSource := []byte("export default function oldBridge() {}\n")
	oldHash := fmt.Sprintf("%x", sha256.Sum256(oldSource))
	oldManifest := []byte(fmt.Sprintf(`{"protocol":1,"version":%q,"file":%q}`, oldHash, oldHash+".mjs"))
	if err := os.WriteFile(filepath.Join(legacyDir, "versions", oldHash+".mjs"), oldSource, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacyDir, "current.json"), oldManifest, 0600); err != nil {
		t.Fatal(err)
	}
	for _, relaunch := range []bool{false, true} {
		if err := m.launchLocked(agent.ID, relaunch); err != nil {
			t.Fatal(err)
		}
		script, err := os.ReadFile(filepath.Join(m.Store.AgentDir(agent.ID), "launch.sh"))
		if err != nil {
			t.Fatal(err)
		}
		versionDir := filepath.Join(legacyDir, pichat.RuntimeVersion())
		bootstraps, err := filepath.Glob(filepath.Join(versionDir, "bridge-*.mjs"))
		if err != nil || len(bootstraps) == 0 {
			t.Fatalf("new managed launch did not install its compiled runtime in %s: %v", versionDir, err)
		}
		selected := false
		for _, bootstrap := range bootstraps {
			if strings.Contains(string(script), shellQuote(bootstrap)) {
				selected = true
				bootstrapSource, err := os.ReadFile(bootstrap)
				if err != nil {
					t.Fatal(err)
				}
				loader := regexp.MustCompile(`import loadBridge from './([^']+)'`).FindSubmatch(bootstrapSource)
				if len(loader) != 2 {
					t.Fatalf("bootstrap has no pinned loader: %s", bootstrapSource)
				}
				if _, err := os.Stat(filepath.Join(versionDir, string(loader[1]))); err != nil {
					t.Fatalf("bootstrap loader dependency missing: %v", err)
				}
			}
		}
		if !selected {
			t.Fatalf("managed launch did not select a current-version bootstrap: %s", script)
		}
		data, err := os.ReadFile(filepath.Join(versionDir, "current.json"))
		if err != nil {
			t.Fatal(err)
		}
		var manifest struct{ Version, File string }
		if err := json.Unmarshal(data, &manifest); err != nil || manifest.Version != pichat.RuntimeVersion() || manifest.File != pichat.RuntimeVersion()+".mjs" {
			t.Fatalf("wrong runtime selection: %s (%v)", data, err)
		}
		runtime, err := os.ReadFile(filepath.Join(versionDir, "versions", manifest.File))
		if err != nil || fmt.Sprintf("%x", sha256.Sum256(runtime)) != manifest.Version {
			t.Fatalf("current runtime dependency missing or changed: %v", err)
		}
		data, err = os.ReadFile(filepath.Join(legacyDir, "current.json"))
		if err != nil || !bytes.Equal(data, oldManifest) {
			t.Fatalf("existing observer selection changed: %s (%v)", data, err)
		}
		data, err = os.ReadFile(legacyBootstrap)
		if err != nil || !bytes.Equal(data, legacySource) {
			t.Fatalf("existing observer bootstrap changed: %v", err)
		}
	}
}

type chatLaunchCreator struct{ SessionCreator }

func (chatLaunchCreator) EnsureTmux(string, *Agent) error { return nil }
