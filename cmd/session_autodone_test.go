package cmd

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jfox85/devx/session"
	"github.com/spf13/viper"
)

func runAutoDoneCmd(t *testing.T, args ...string) (string, error) {
	t.Helper()
	autoDoneDryRunFlag, autoDoneIdleDaysFlag, autoDoneNoPRsFlag, autoDoneJSONFlag = false, 7, false, false
	t.Cleanup(func() {
		autoDoneDryRunFlag, autoDoneIdleDaysFlag, autoDoneNoPRsFlag, autoDoneJSONFlag = false, 7, false, false
	})
	var out bytes.Buffer
	sessionAutoDoneCmd.SetOut(&out)
	if err := sessionAutoDoneCmd.ParseFlags(args); err != nil {
		return "", err
	}
	err := sessionAutoDoneCmd.RunE(sessionAutoDoneCmd, sessionAutoDoneCmd.Flags().Args())
	return out.String(), err
}

func TestAutoDoneCommandFilesIdleSessionsAndPreviewsWithDryRun(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	oldToken := viper.GetString("web_secret_token")
	viper.Set("web_secret_token", "")
	t.Cleanup(func() { viper.Set("web_secret_token", oldToken) })
	// No gh in tests: PR lookups are off unless asked.
	oldLookup := autoDonePRLookup
	autoDonePRLookup = func(context.Context, string) (map[string]session.PRInfo, error) {
		return map[string]session.PRInfo{"shipped": {State: session.PRMerged, At: time.Now()}}, nil
	}
	t.Cleanup(func() { autoDonePRLookup = oldLookup })

	store, err := session.LoadSessions()
	if err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-10 * 24 * time.Hour)
	for _, name := range []string{"idle", "recent", "shipped", "keep"} {
		if err := store.AddSession(name, name, t.TempDir(), nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.Mutate(func(fresh *session.SessionStore) error {
		for _, name := range []string{"idle", "keep"} {
			fresh.Sessions[name].CreatedAt, fresh.Sessions[name].UpdatedAt = old, old
		}
		for _, s := range fresh.Sessions {
			s.ProjectPath = "/repo"
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// The owner keeps one out of automatic filing.
	sessionDoneCmd.SetOut(&bytes.Buffer{})
	if err := sessionDoneCmd.ParseFlags([]string{"--auto", "never"}); err != nil {
		t.Fatal(err)
	}
	if err := sessionDoneCmd.RunE(sessionDoneCmd, []string{"keep"}); err != nil {
		t.Fatal(err)
	}
	autoFlag, reopenDoneFlag = "", false
	if got, _ := session.LoadSessions(); got.Sessions["keep"].AutoDone != session.AutoDoneNever || !got.Sessions["keep"].DoneAt.IsZero() {
		t.Fatalf("--auto never must only set the switch: %+v", got.Sessions["keep"])
	}

	out, err := runAutoDoneCmd(t, "--dry-run")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Would file idle: No activity for 10 days") || !strings.Contains(out, "Would file shipped: PR merged") || strings.Contains(out, "keep") || strings.Contains(out, "recent") {
		t.Fatalf("dry run output %q", out)
	}
	if got, _ := session.LoadSessions(); !got.Sessions["idle"].DoneAt.IsZero() {
		t.Fatal("a dry run filed a session")
	}

	// Without PR lookups only idle sessions are filed.
	out, err = runAutoDoneCmd(t, "--no-prs")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Filed idle: No activity for 10 days") || strings.Contains(out, "shipped") {
		t.Fatalf("output %q", out)
	}
	out, err = runAutoDoneCmd(t)
	if err != nil || !strings.Contains(out, "Filed shipped: PR merged") {
		t.Fatalf("output %q err %v", out, err)
	}
	out, err = runAutoDoneCmd(t)
	if err != nil || !strings.Contains(out, "Nothing to file") {
		t.Fatalf("a second run: %q err %v", out, err)
	}
	if _, err := runAutoDoneCmd(t, "--idle-days", "-1"); err == nil {
		t.Fatal("negative --idle-days must be refused")
	}
}

func TestAutoDoneCommandSaysWhenPullRequestsCouldNotBeChecked(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	oldLookup := autoDonePRLookup
	autoDonePRLookup = func(context.Context, string) (map[string]session.PRInfo, error) {
		return nil, errors.New("gh: not logged in")
	}
	t.Cleanup(func() { autoDonePRLookup = oldLookup })
	store, err := session.LoadSessions()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AddSession("s1", "s1", t.TempDir(), nil); err != nil {
		t.Fatal(err)
	}
	_ = store.Mutate(func(fresh *session.SessionStore) error { fresh.Sessions["s1"].ProjectPath = "/repo"; return nil })
	var errOut bytes.Buffer
	sessionAutoDoneCmd.SetErr(&errOut)
	t.Cleanup(func() { sessionAutoDoneCmd.SetErr(nil) })
	if _, err := runAutoDoneCmd(t, "--dry-run"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(errOut.String(), "could not check pull requests in /repo") {
		t.Fatalf("stderr = %q", errOut.String())
	}
}
