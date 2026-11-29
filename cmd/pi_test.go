package cmd

import (
	"github.com/jfox85/devx/session"
	"github.com/spf13/cobra"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestPiChatLaunchGuards(t *testing.T) {
	sess := &session.Session{Name: "work", Path: "/tmp/work"}
	for _, tc := range []struct{ name, pane, managed, target string }{
		{"not in tmux", "", "", ""}, {"malformed pane", "wrong", "", ""}, {"managed agent", "%1", "pa_owned", ""}, {"container", "%1", "", "docker"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sess.Target.Type = tc.target
			if err := validatePiChatLaunch(sess, tc.pane, tc.managed); err == nil {
				t.Fatal("expected refusal")
			}
		})
	}
	sess.Target.Type = ""
	if err := validatePiChatLaunch(sess, "%123", ""); err != nil {
		t.Fatal(err)
	}
}
func TestPiChatArgsPreservePiFlags(t *testing.T) {
	args := piChatArgs([]string{"--model", "default"}, []string{"--model", "chosen", "--no-extensions"}, "/tmp/bridge.mjs")
	if strings.Join(args, " ") != "-e /tmp/bridge.mjs --model default --model chosen --no-extensions" {
		t.Fatalf("%v", args)
	}
}

func TestPiChatOptionTerminator(t *testing.T) {
	args := piChatArgs(nil, []string{"--", "hello"}, "/tmp/bridge.mjs")
	if strings.Join(args, " ") != "-e /tmp/bridge.mjs -- hello" {
		t.Fatalf("bridge must load before option terminator: %v", args)
	}
}

func TestPiChatHelpOutsideSession(t *testing.T) {
	cmd := &cobra.Command{Use: "pi"}
	cmd.SetOut(io.Discard)
	if err := piCmd.RunE(cmd, []string{"--help"}); err != nil {
		t.Fatalf("help must not require a session: %v", err)
	}
}

func TestPiChatContainerSourcesConfineAndArgumentsPinIdentity(t *testing.T) {
	dir := t.TempDir()
	if runtime.GOOS == "windows" {
		if err := installContainerPiChat(dir); err == nil || !strings.Contains(err.Error(), "Unix host") {
			t.Fatalf("Windows container installation must fail closed: %v", err)
		}
	} else {
		if err := installContainerPiChat(dir); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"bridge-container.mjs", "container-proxy.mjs"} {
			data, err := os.ReadFile(filepath.Join(dir, ".devx", "pi-chat", name))
			if err != nil || len(data) == 0 {
				t.Fatalf("missing source %s: %v", name, err)
			}
		}
	}
	sess := &session.Session{Name: "work", Path: dir, InstanceID: "instance", CreatedAt: time.Now(), Target: session.TargetMeta{Type: "docker", ContainerID: strings.Repeat("a", 64)}}
	if err := validatePiChatLaunch(sess, "%123", ""); err != nil {
		t.Fatal(err)
	}
	args := containerPiChatArgs(sess, "%123", sess.Target.ContainerID, "pi", nil, []string{"--", "prompt"})
	joined := strings.Join(args, " ")
	for _, want := range []string{"TMUX_PANE=%123", "DEVX_PI_CHAT_DIR=/tmp/devx-pi-chat-registry", "DEVX_PI_CHAT_CONTAINER_ID=" + sess.Target.ContainerID, sess.Target.ContainerID + " pi -e /workspace/.devx/pi-chat/bridge-container.mjs -- prompt"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %s: %s", want, joined)
		}
	}
}
func TestPiChatContainerSourcesRejectSymlinkDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("descriptor-confined container installation requires a Unix host")
	}
	dir, outside := t.TempDir(), t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir, ".devx")); err != nil {
		t.Fatal(err)
	}
	if err := installContainerPiChat(dir); err == nil {
		t.Fatal("symlink installation allowed")
	}
	entries, _ := os.ReadDir(outside)
	if len(entries) != 0 {
		t.Fatal("wrote outside worktree")
	}
}
