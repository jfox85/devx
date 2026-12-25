package session

import (
	"testing"
	"time"
	"unicode/utf8"
)

func TestAFlagThatWaitsForAnAnswerIsNotReplacedByALesserOne(t *testing.T) {
	seedSession(t, "s1")
	if err := SetAttention("s1", "PR merged; 3 files were never committed", "manual", AttentionKindReview); err != nil {
		t.Fatal(err)
	}
	if _, err := AcknowledgeAttention("s1"); err != nil {
		t.Fatal(err)
	}
	// The owner sends a prompt and the turn ends: the review request is still open.
	if err := SetAgentWorking("s1", true); err != nil {
		t.Fatal(err)
	}
	if err := SetAttention("s1", "Pi is waiting for your input", "manual", ""); err != nil {
		t.Fatal(err)
	}
	got := reload(t, "s1")
	if got.EffectiveAttentionKind() != AttentionKindReview || !got.AttentionSeen() || got.AttentionReason != "PR merged; 3 files were never committed" {
		t.Fatalf("review was replaced: kind=%q reason=%q seen=%v", got.EffectiveAttentionKind(), got.AttentionReason, got.AttentionSeen())
	}
	if !got.EffectiveWorkingSince().IsZero() {
		t.Fatal("the finished turn must still end the working state")
	}

	seedSession(t, "s2")
	if err := SetAttention("s2", "Allow git push?", "manual", AttentionKindPermission); err != nil {
		t.Fatal(err)
	}
	for _, lesser := range []struct{ reason, source string }{{"New artifact: Plan", "artifact"}, {"look at this", "manual"}} {
		if err := SetAttention("s2", lesser.reason, lesser.source, ""); err != nil {
			t.Fatal(err)
		}
		if got := reload(t, "s2"); got.EffectiveAttentionKind() != AttentionKindPermission || got.AttentionReason != "Allow git push?" {
			t.Fatalf("%q replaced the permission request: %q %q", lesser.reason, got.EffectiveAttentionKind(), got.AttentionReason)
		}
	}
	// A failure, or another question, is newer news about the same thing.
	if err := SetAttention("s2", "Pi stopped with an error", "manual", AttentionKindError); err != nil {
		t.Fatal(err)
	}
	if got := reload(t, "s2"); got.EffectiveAttentionKind() != AttentionKindError {
		t.Fatalf("an error should replace a permission request, got %q", got.EffectiveAttentionKind())
	}
	if err := SetAttention("s2", "Rebase first?", "manual", AttentionKindQuestion); err != nil {
		t.Fatal(err)
	}
	if got := reload(t, "s2"); got.EffectiveAttentionKind() != AttentionKindQuestion {
		t.Fatalf("a question should replace an error, got %q", got.EffectiveAttentionKind())
	}
}

func TestSnoozingOverAQuestionHidesItButANewerOneWakesTheSession(t *testing.T) {
	seedSession(t, "s1")
	if err := SetAttention("s1", "Rebase first?", "manual", AttentionKindQuestion); err != nil {
		t.Fatal(err)
	}
	// The owner saw the question and chose to deal with it tomorrow.
	if err := Snooze("s1", time.Now().Add(24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if !reload(t, "s1").SnoozedAt(time.Now()) {
		t.Fatal("snoozing a session with an open question must hide it")
	}

	// A build that does not know about snoozing flags the session later and
	// leaves the snooze in place. The session must still come back.
	store, err := LoadSessions()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateSession("s1", func(s *Session) {
		s.AttentionFlag, s.AttentionReason, s.AttentionSource = true, "agy stopped with an error", "agy"
		s.AttentionKind, s.AttentionKindAt = "", time.Time{}
		s.AttentionTime = time.Now().Add(time.Second)
	}); err != nil {
		t.Fatal(err)
	}
	got := reload(t, "s1")
	if got.SnoozedUntil.IsZero() || got.SnoozedAt(time.Now()) {
		t.Fatalf("a failure after the snooze must wake the session (until=%v)", got.SnoozedUntil)
	}
}

func TestUndoLeavesASessionAloneOnceItsAgentHasActed(t *testing.T) {
	seedSession(t, "s1")
	if err := SetAgentWorking("s1", true); err != nil {
		t.Fatal(err)
	}
	undo, err := FileDone("s1")
	if err != nil {
		t.Fatal(err)
	}
	// The turn is cancelled while the session is filed.
	if err := SetAgentWorking("s1", false); err != nil {
		t.Fatal(err)
	}
	if restored, err := UndoDone("s1", undo); err != nil || !restored {
		t.Fatalf("restored=%v err=%v", restored, err)
	}
	if got := reload(t, "s1"); got.AgentState() != AgentIdle {
		t.Fatalf("undo brought back a turn that had ended: %q", got.AgentState())
	}

	// A pin set after filing is kept.
	seedSession(t, "s2")
	undo, _ = FileDone("s2")
	store, _ := LoadSessions()
	if err := store.SetPinned("s2", true); err != nil {
		t.Fatal(err)
	}
	if restored, err := UndoDone("s2", undo); err != nil || !restored || !reload(t, "s2").Pinned {
		t.Fatalf("restored=%v err=%v pinned=%v; undo must reopen and keep a pin set after filing", restored, err, reload(t, "s2").Pinned)
	}

	// A question that was dismissed and then answered stays answered, even
	// when the turn it started has already stopped.
	seedSession(t, "s3")
	if err := SetAttention("s3", "Rebase first?", "manual", AttentionKindQuestion); err != nil {
		t.Fatal(err)
	}
	undo, _ = DismissAttention("s3")
	if err := SetAgentWorking("s3", true); err != nil {
		t.Fatal(err)
	}
	if err := SetAgentWorking("s3", false); err != nil {
		t.Fatal(err)
	}
	if restored, _ := UndoDismiss("s3", undo); restored || reload(t, "s3").AttentionFlag {
		t.Fatal("undo put back a question that had been answered")
	}
}

func TestDoneDoesNotHideThatAnAgentIsStillWorking(t *testing.T) {
	seedSession(t, "s1")
	if err := SetAgentWorking("s1", true); err != nil {
		t.Fatal(err)
	}
	if err := SetDone("s1", true); err != nil {
		t.Fatal(err)
	}
	// Filing is about the list; `devx session wait` still needs the truth.
	if got := reload(t, "s1"); got.AgentState() != AgentWorking || got.DoneAt.IsZero() {
		t.Fatalf("state=%q done=%v", got.AgentState(), got.DoneAt)
	}
}

func TestOnlyKnownHookPhrasesAreReadAsAKind(t *testing.T) {
	for reason, want := range map[string]string{
		"check the unfinished migration":       AttentionKindManual,
		"Finished fixing the permission error": AttentionKindManual,
		"is this done?":                        AttentionKindManual,
		"question about the failed deploy":     AttentionKindManual,
		"Pi is waiting for your input":         AttentionKindTurnFinished,
		"Claude Done":                          AttentionKindTurnFinished,
		"agy has a question for you":           AttentionKindQuestion,
		"agy needs your permission":            AttentionKindPermission,
		"agy stopped with an error":            AttentionKindError,
	} {
		if got := InferAttentionKind(reason, "manual"); got != want {
			t.Errorf("InferAttentionKind(%q) = %q, want %q", reason, got, want)
		}
	}
}

func TestClearingAFlagIsNotActivity(t *testing.T) {
	seedSession(t, "s1")
	if err := SetAttention("s1", "Pi is waiting for your input", "manual", ""); err != nil {
		t.Fatal(err)
	}
	before := reload(t, "s1").UpdatedAt
	if err := ClearAttentionFlag("s1"); err != nil {
		t.Fatal(err)
	}
	if got := reload(t, "s1"); got.AttentionFlag || !got.UpdatedAt.Equal(before) {
		t.Fatalf("flag=%v updated=%v want cleared and %v", got.AttentionFlag, got.UpdatedAt, before)
	}
	if err := ClearAttentionFlag("missing"); err == nil {
		t.Fatal("expected an error for an unknown session")
	}
}

func TestModelTitlesWithOddCharactersAreCleanedSafely(t *testing.T) {
	// Lowercasing these changes their byte length; the prefix cut must not.
	for _, raw := range []string{"Title: ȺȺȺȺȺȺȺȺ", "TITLE: İstanbul trip", "title: Kelvin \u212A scale"} {
		got, ok := CleanModelTitle(raw)
		if !ok || !utf8.ValidString(got) || got == "" || got[0] == ':' {
			t.Errorf("CleanModelTitle(%q) = %q, %v", raw, got, ok)
		}
	}
	if got, _ := CleanModelTitle("Title: ȺȺȺȺȺȺȺȺ"); got != "ȺȺȺȺȺȺȺȺ" {
		t.Errorf("prefix not removed: %q", got)
	}
	// Direction overrides and zero-width characters cannot disguise a title.
	if got, ok := CleanModelTitle("Fix \u202Elogin\u200B redirect"); !ok || got != "Fix login redirect" {
		t.Errorf("format characters kept: %q %v", got, ok)
	}
	if got := TitleFromPrompt("Fix \u202Elogin\u200B redirect"); got != "Fix login redirect" {
		t.Errorf("TitleFromPrompt kept format characters: %q", got)
	}
}

func TestUndoSnoozePutsBackDoneAndAnEarlierSnooze(t *testing.T) {
	seedSession(t, "s1")
	if err := SetDone("s1", true); err != nil {
		t.Fatal(err)
	}
	filed := reload(t, "s1").DoneAt
	undo, err := SnoozeUndoable("s1", time.Now().Add(time.Hour))
	if err != nil || !reload(t, "s1").DoneAt.IsZero() {
		t.Fatalf("snooze should reopen a Done session: %v", err)
	}
	if restored, err := UndoSnooze("s1", undo); err != nil || !restored {
		t.Fatalf("restored=%v err=%v", restored, err)
	}
	if got := reload(t, "s1"); !got.DoneAt.Equal(filed) || !got.SnoozedUntil.IsZero() {
		t.Fatalf("undo should file it again: done=%v snoozed=%v", got.DoneAt, got.SnoozedUntil)
	}

	// Changing a snooze and undoing goes back to the earlier time.
	seedSession(t, "s2")
	first := time.Now().Add(48 * time.Hour).Truncate(time.Second)
	if err := Snooze("s2", first); err != nil {
		t.Fatal(err)
	}
	undo, _ = SnoozeUndoable("s2", time.Now().Add(time.Hour))
	if restored, _ := UndoSnooze("s2", undo); !restored || !reload(t, "s2").SnoozedUntil.Equal(first) {
		t.Fatalf("undo should restore the earlier snooze, got %v", reload(t, "s2").SnoozedUntil)
	}

	// Once the session was woken, or snoozed again, the undo is stale.
	undo, _ = SnoozeUndoable("s2", time.Now().Add(2*time.Hour))
	if err := Wake("s2"); err != nil {
		t.Fatal(err)
	}
	if restored, _ := UndoSnooze("s2", undo); restored || !reload(t, "s2").SnoozedUntil.IsZero() {
		t.Fatal("undo must not snooze a session that was woken since")
	}
}
