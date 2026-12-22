package session

import (
	"strings"
	"testing"
)

func TestNameFromPromptUsesTheFirstMeaningfulWords(t *testing.T) {
	cases := []struct{ prompt, prefix, want string }{
		{"Fix the login redirect loop on the settings page", "", "fix-login-redirect-loop-settings"},
		{"Can you please add a dark mode toggle?", "jf-", "jf-add-dark-mode-toggle"},
		{"   \n\tRefactor: auth/session.go (v2)!", "", "refactor-auth-session-go-v2"},
		{"the", "", "the"},
		{"¿¡…!?", "", "session"},
		{"", "jf-", "jf-session"},
		{strings.Repeat("x", 90), "", strings.Repeat("x", 40)},
		{"Investigate flaky test", "../bad prefix ", "investigate-flaky-test"},
	}
	for _, tc := range cases {
		got := NameFromPrompt(tc.prompt, tc.prefix)
		if got != tc.want {
			t.Errorf("NameFromPrompt(%q, %q) = %q, want %q", tc.prompt, tc.prefix, got, tc.want)
		}
		if !IsValidSessionName(got) {
			t.Errorf("NameFromPrompt(%q, %q) = %q is not a valid session name", tc.prompt, tc.prefix, got)
		}
	}
}

func TestUniqueNameAddsTheLowestFreeSuffix(t *testing.T) {
	taken := map[string]bool{"fix-login": true, "fix-login-2": true}
	if got := UniqueName("fix-login", func(n string) bool { return taken[n] }); got != "fix-login-3" {
		t.Fatalf("got %q", got)
	}
	if got := UniqueName("new-one", func(n string) bool { return taken[n] }); got != "new-one" {
		t.Fatalf("got %q", got)
	}
}

func TestTitleFromPromptIsTheStartOfTheFirstLine(t *testing.T) {
	if got := TitleFromPrompt("\n  Fix the   login redirect\nmore detail here"); got != "Fix the login redirect" {
		t.Fatalf("got %q", got)
	}
	long := "The settings page redirects twice after sign in and then loses the query string on Safari"
	got := TitleFromPrompt(long)
	if got != "The settings page redirects twice after sign in and then…" {
		t.Fatalf("got %q", got)
	}
	if !IsValidDisplayName(TitleFromPrompt("tab\there \x1b[31mred")) || strings.ContainsRune(TitleFromPrompt("a\x1b[31mb"), '\x1b') {
		t.Fatal("control characters must not reach the display name")
	}
}

func TestCleanModelTitle(t *testing.T) {
	for raw, want := range map[string]string{
		"Login redirect loop fix\n":                "Login redirect loop fix",
		"\n\"Fix Double Redirect After Sign-In.\"": "Fix Double Redirect After Sign-In",
		"Title: **Dark mode toggle**":              "Dark mode toggle",
	} {
		if got, ok := CleanModelTitle(raw); !ok || got != want {
			t.Errorf("CleanModelTitle(%q) = %q, %v; want %q", raw, got, ok, want)
		}
	}
	for _, raw := range []string{"", "  \n ", strings.Repeat("word ", 30)} {
		if got, ok := CleanModelTitle(raw); ok {
			t.Errorf("CleanModelTitle(%q) accepted %q", raw, got)
		}
	}
}

func TestReplaceDisplayNameNeverOverwritesARename(t *testing.T) {
	seedSession(t, "s1")
	store, err := LoadSessions()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateSession("s1", func(s *Session) { s.DisplayName = "Fix the login" }); err != nil {
		t.Fatal(err)
	}
	changed, err := ReplaceDisplayName("s1", "Fix the login", "Login redirect loop fix")
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	// The owner has renamed it since the title was requested: leave it alone.
	changed, err = ReplaceDisplayName("s1", "Fix the login", "Another title")
	if err != nil || changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	if got := reload(t, "s1").DisplayName; got != "Login redirect loop fix" {
		t.Fatalf("display name = %q", got)
	}
}
