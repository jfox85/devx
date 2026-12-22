package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jfox85/devx/session"
	"github.com/spf13/viper"
)

// seedFlagSession makes session s1 whose worktree is the current directory,
// which is how a hook running inside the session sees it.
func seedFlagSession(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("TMUX", "")
	oldToken := viper.GetString("web_secret_token")
	viper.Set("web_secret_token", "")
	worktree, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(worktree); err != nil {
		t.Fatal(err)
	}
	resetFlagFlags := func() { clearFlag, forceFlagFlag, flagKind, flagWorking, flagIdle = false, false, "", false, false }
	t.Cleanup(func() {
		_ = os.Chdir(wd)
		viper.Set("web_secret_token", oldToken)
		resetFlagFlags()
	})
	resetFlagFlags()
	store, err := session.LoadSessions()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AddSession("s1", "main", worktree, nil); err != nil {
		t.Fatal(err)
	}
}

func runFlag(t *testing.T, args ...string) error {
	t.Helper()
	_, err := runFlagOutput(t, args...)
	return err
}

// runFlagOutput runs `devx session flag` and returns what it printed.
func runFlagOutput(t *testing.T, args ...string) (string, error) {
	t.Helper()
	clearFlag, forceFlagFlag, flagKind, flagWorking, flagIdle = false, false, "", false, false
	var out bytes.Buffer
	sessionFlagCmd.SetOut(&out)
	t.Cleanup(func() { sessionFlagCmd.SetOut(nil) })
	if err := sessionFlagCmd.ParseFlags(args); err != nil {
		return "", err
	}
	err := runSessionFlag(sessionFlagCmd, sessionFlagCmd.Flags().Args())
	return out.String(), err
}

func TestFlagSaysWhenAnOpenQuestionWasKeptInstead(t *testing.T) {
	seedFlagSession(t)
	if err := runFlag(t, "s1", "Rebase first?", "--kind", "question"); err != nil {
		t.Fatal(err)
	}
	out, err := runFlagOutput(t, "s1", "look at the migration", "--force")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "Flagged session") || !strings.Contains(out, "not recorded") || !strings.Contains(out, "Rebase first?") {
		t.Fatalf("output = %q; a note that was not stored must not be reported as set", out)
	}
	if got := flaggedSession(t); got.AttentionReason != "Rebase first?" {
		t.Fatalf("reason = %q", got.AttentionReason)
	}
}

func TestTheHookCommandsParseAsWritten(t *testing.T) {
	// The exact word order the Claude hooks use: flags, "--", then the name.
	seedFlagSession(t)
	if err := runFlag(t, "--working", "--", "s1"); err != nil {
		t.Fatal(err)
	}
	if flaggedSession(t).AgentState() != session.AgentWorking {
		t.Fatal("`flag --working -- s1` did not mark the session working")
	}
	if err := runFlag(t, "--force", "--", "s1", "Claude Done"); err != nil {
		t.Fatal(err)
	}
	if got := flaggedSession(t); got.AgentState() != session.AgentFinished || got.AttentionReason != "Claude Done" {
		t.Fatalf("state=%q reason=%q", got.AgentState(), got.AttentionReason)
	}
}

func flaggedSession(t *testing.T) *session.Session {
	t.Helper()
	store, err := session.LoadSessions()
	if err != nil {
		t.Fatal(err)
	}
	return store.Sessions["s1"]
}

func TestFlagFromInsideTheSessionRecordsWhatAnAgentReports(t *testing.T) {
	seedFlagSession(t)
	if err := runFlag(t, "s1", "--working"); err != nil {
		t.Fatal(err)
	}
	// A hook reporting how the turn ended must not be dropped just because it
	// runs in the session's own worktree.
	if err := runFlag(t, "s1", "Rebase first?", "--kind", "question"); err != nil {
		t.Fatal(err)
	}
	got := flaggedSession(t)
	if got.EffectiveAttentionKind() != session.AttentionKindQuestion || got.AgentState() != session.AgentBlocked {
		t.Fatalf("kind=%q state=%q", got.EffectiveAttentionKind(), got.AgentState())
	}
}

func TestAPlainFlagFromInsideTheSessionStillNeedsForce(t *testing.T) {
	seedFlagSession(t)
	if err := runFlag(t, "s1", "look at this"); err != nil {
		t.Fatal(err)
	}
	if flaggedSession(t).AttentionFlag {
		t.Fatal("a plain flag from the active session should be skipped without --force")
	}
	if err := runFlag(t, "s1", "look at this", "--force"); err != nil {
		t.Fatal(err)
	}
	if !flaggedSession(t).AttentionFlag {
		t.Fatal("--force should flag the active session")
	}
}

func TestFlagRefusesContradictoryOptions(t *testing.T) {
	seedFlagSession(t)
	for name, args := range map[string][]string{
		"working and idle":    {"s1", "--working", "--idle"},
		"working with a kind": {"s1", "--working", "--kind", "question"},
		"idle with a reason":  {"s1", "why", "--idle"},
		"clear with a kind":   {"s1", "--clear", "--kind", "question"},
		"clear with a reason": {"s1", "why", "--clear"},
		"unknown kind":        {"s1", "why", "--kind", "urgent", "--force"},
	} {
		if err := runFlag(t, args...); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
	if flaggedSession(t).AttentionFlag {
		t.Fatal("a refused request must not flag the session")
	}
}
