package cmd

import (
	"bytes"
	"strconv"

	"github.com/jfox85/devx/config"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jfox85/devx/session"
	"github.com/spf13/viper"
)

func TestSessionDoneRunsTheDoneCommandAndAutoDoneToo(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	oldToken := viper.GetString("web_secret_token")
	viper.Set("web_secret_token", "")
	ownerDoneCommand(t, `echo "stopped $SESSION_NAME"; echo "$SESSION_NAME" >> "$HOME/ran.log"`)
	t.Cleanup(func() { viper.Set("web_secret_token", oldToken) })

	store, err := session.LoadSessions()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"hand", "quiet"} {
		if err := store.AddSession(name, name, t.TempDir(), nil); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-10 * 24 * time.Hour)
	_ = store.Mutate(func(fresh *session.SessionStore) error {
		fresh.Sessions["quiet"].CreatedAt, fresh.Sessions["quiet"].UpdatedAt = old, old
		return nil
	})

	var out bytes.Buffer
	sessionDoneCmd.SetOut(&out)
	t.Cleanup(func() { sessionDoneCmd.SetOut(nil) })
	reopenDoneFlag, autoFlag = false, ""
	if err := sessionDoneCmd.RunE(sessionDoneCmd, []string{"hand"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "stopped hand") {
		t.Fatalf("done output %q", out.String())
	}
	// Reopening runs nothing.
	reopenDoneFlag = true
	t.Cleanup(func() { reopenDoneFlag = false })
	if err := sessionDoneCmd.RunE(sessionDoneCmd, []string{"hand"}); err != nil {
		t.Fatal(err)
	}
	reopenDoneFlag = false

	if _, err := runAutoDoneCmd(t, "--no-prs", "--dry-run"); err != nil {
		t.Fatal(err)
	}
	out2, err := runAutoDoneCmd(t, "--no-prs")
	if err != nil || !strings.Contains(out2, "Filed quiet") || !strings.Contains(out2, "stopped quiet") {
		t.Fatalf("auto-done output %q err %v", out2, err)
	}
	got, _ := os.ReadFile(filepath.Join(home, "ran.log"))
	if string(got) != "hand\nquiet\n" {
		t.Fatalf("ran.log = %q (dry run and reopen must not run the command)", got)
	}
}

func TestAFailingDoneCommandDoesNotUndoTheFiling(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	oldToken := viper.GetString("web_secret_token")
	viper.Set("web_secret_token", "")
	ownerDoneCommand(t, "echo no luck >&2; exit 2")
	t.Cleanup(func() { viper.Set("web_secret_token", oldToken) })
	store, _ := session.LoadSessions()
	if err := store.AddSession("s", "s", t.TempDir(), nil); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	sessionDoneCmd.SetOut(&out)
	sessionDoneCmd.SetErr(&errOut)
	t.Cleanup(func() { sessionDoneCmd.SetOut(nil); sessionDoneCmd.SetErr(nil) })
	reopenDoneFlag, autoFlag = false, ""
	if err := sessionDoneCmd.RunE(sessionDoneCmd, []string{"s"}); err != nil {
		t.Fatalf("the filing succeeded; a failing command is a warning: %v", err)
	}
	if !strings.Contains(errOut.String(), "Warning: done_command failed") || !strings.Contains(errOut.String(), "no luck") {
		t.Fatalf("stderr %q", errOut.String())
	}
	if got, _ := session.LoadSessions(); got.Sessions["s"].DoneAt.IsZero() {
		t.Fatal("the session should still be filed")
	}
}

func TestAutoDoneWithJSONStillRunsTheDoneCommand(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	oldToken := viper.GetString("web_secret_token")
	viper.Set("web_secret_token", "")
	ownerDoneCommand(t, `echo chatter; echo "$SESSION_NAME" >> "$HOME/ran.log"`)
	t.Cleanup(func() { viper.Set("web_secret_token", oldToken) })
	store, _ := session.LoadSessions()
	if err := store.AddSession("quiet", "quiet", t.TempDir(), nil); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-10 * 24 * time.Hour)
	_ = store.Mutate(func(fresh *session.SessionStore) error {
		fresh.Sessions["quiet"].CreatedAt, fresh.Sessions["quiet"].UpdatedAt = old, old
		return nil
	})
	var errOut bytes.Buffer
	sessionAutoDoneCmd.SetErr(&errOut)
	t.Cleanup(func() { sessionAutoDoneCmd.SetErr(nil) })
	out, err := runAutoDoneCmd(t, "--no-prs", "--json")
	if err != nil {
		t.Fatal(err)
	}
	// stdout stays valid JSON; the command's chatter goes to stderr.
	if !strings.HasPrefix(strings.TrimSpace(out), "[") || strings.Contains(out, "chatter") || !strings.Contains(errOut.String(), "chatter") {
		t.Fatalf("stdout %q stderr %q", out, errOut.String())
	}
	if got, _ := os.ReadFile(filepath.Join(home, "ran.log")); string(got) != "quiet\n" {
		t.Fatalf("ran.log = %q", got)
	}
}

// ownerDoneCommand sets done_command in the owner's config file, the only
// place it is read from.
func ownerDoneCommand(t *testing.T, command string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("done_command: "+strconv.Quote(command)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	config.SetOwnerConfigPath(path)
	t.Cleanup(func() { config.SetOwnerConfigPath("") })
}

func TestSessionDoneRunsTheDoneCommandOnlyForANewFiling(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	oldToken := viper.GetString("web_secret_token")
	viper.Set("web_secret_token", "")
	t.Cleanup(func() { viper.Set("web_secret_token", oldToken) })
	ownerDoneCommand(t, `echo x >> "$HOME/ran.log"`)
	store, _ := session.LoadSessions()
	if err := store.AddSession("s", "s", t.TempDir(), nil); err != nil {
		t.Fatal(err)
	}
	sessionDoneCmd.SetOut(&bytes.Buffer{})
	t.Cleanup(func() { sessionDoneCmd.SetOut(nil) })
	reopenDoneFlag, autoFlag = false, ""
	for i := 0; i < 2; i++ {
		if err := sessionDoneCmd.RunE(sessionDoneCmd, []string{"s"}); err != nil {
			t.Fatal(err)
		}
	}
	if got, _ := os.ReadFile(filepath.Join(home, "ran.log")); string(got) != "x\n" {
		t.Fatalf("filing an already filed session ran the command again: %q", got)
	}
}
