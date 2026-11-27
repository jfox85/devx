package cmd

import (
	"github.com/jfox85/devx/session"
	"github.com/spf13/cobra"
	"io"
	"strings"
	"testing"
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
