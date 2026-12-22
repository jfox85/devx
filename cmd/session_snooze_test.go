package cmd

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/jfox85/devx/session"
	"github.com/spf13/viper"
)

func seedSnoozeSession(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	// No web server to notify.
	oldToken := viper.GetString("web_secret_token")
	viper.Set("web_secret_token", "")
	t.Cleanup(func() {
		viper.Set("web_secret_token", oldToken)
		snoozeForFlag, snoozeUntilFlag, snoozeWakeFlag = 0, "", false
	})
	store, err := session.LoadSessions()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AddSession("s1", "main", t.TempDir(), nil); err != nil {
		t.Fatal(err)
	}
}

func runSnooze(t *testing.T, args ...string) (string, error) {
	t.Helper()
	snoozeForFlag, snoozeUntilFlag, snoozeWakeFlag = 0, "", false
	var out bytes.Buffer
	sessionSnoozeCmd.SetOut(&out)
	if err := sessionSnoozeCmd.ParseFlags(args); err != nil {
		return "", err
	}
	err := sessionSnoozeCmd.RunE(sessionSnoozeCmd, sessionSnoozeCmd.Flags().Args())
	return out.String(), err
}

func snoozedUntil(t *testing.T) time.Time {
	t.Helper()
	store, err := session.LoadSessions()
	if err != nil {
		t.Fatal(err)
	}
	return store.Sessions["s1"].SnoozedUntil
}

func TestSnoozeCommandSnoozesForADurationOrUntilATime(t *testing.T) {
	seedSnoozeSession(t)
	out, err := runSnooze(t, "s1", "--for", "2h")
	if err != nil || !strings.Contains(out, "Snoozed session 's1' until") {
		t.Fatalf("out=%q err=%v", out, err)
	}
	if got := time.Until(snoozedUntil(t)); got < 119*time.Minute || got > 121*time.Minute {
		t.Fatalf("snoozed for %v, want about 2h", got)
	}

	at := time.Now().Add(72 * time.Hour).UTC().Truncate(time.Second)
	if _, err := runSnooze(t, "s1", "--until", at.Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	if !snoozedUntil(t).Equal(at) {
		t.Fatalf("until = %v, want %v", snoozedUntil(t), at)
	}

	out, err = runSnooze(t, "s1", "--wake")
	if err != nil || !strings.Contains(out, "Woke session 's1'") || !snoozedUntil(t).IsZero() {
		t.Fatalf("out=%q err=%v until=%v", out, err, snoozedUntil(t))
	}
}

func TestSnoozeCommandRefusesUnclearRequests(t *testing.T) {
	seedSnoozeSession(t)
	for name, args := range map[string][]string{
		"no time":          {"s1"},
		"both":             {"s1", "--for", "1h", "--until", time.Now().Add(time.Hour).Format(time.RFC3339)},
		"bad time":         {"s1", "--until", "tomorrow"},
		"past":             {"s1", "--until", time.Now().Add(-time.Hour).Format(time.RFC3339)},
		"negative":         {"s1", "--for", "-1h"},
		"wake with a time": {"s1", "--wake", "--for", "1h"},
		"unknown session":  {"nope", "--for", "1h"},
	} {
		if out, err := runSnooze(t, args...); err == nil {
			t.Errorf("%s: expected an error, got %q", name, out)
		}
	}
	if !snoozedUntil(t).IsZero() {
		t.Fatal("a refused request must not snooze the session")
	}
}
