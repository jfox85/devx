package session

import (
	"testing"
	"time"
)

func TestSnoozeHidesASessionUntilItsTime(t *testing.T) {
	seedSession(t, "s1")
	before := reload(t, "s1").UpdatedAt
	until := time.Now().Add(2 * time.Hour)
	if err := Snooze("s1", until); err != nil {
		t.Fatal(err)
	}
	got := reload(t, "s1")
	if !got.SnoozedAt(time.Now()) || !got.SnoozedUntil.Equal(until) || !got.UpdatedAt.Equal(before) {
		t.Fatalf("snoozed=%v until=%v updated=%v", got.SnoozedAt(time.Now()), got.SnoozedUntil, got.UpdatedAt)
	}
	// It comes back by itself when the time passes.
	if got.SnoozedAt(until.Add(time.Second)) {
		t.Fatal("a snooze must end at its time")
	}
	if err := Wake("s1"); err != nil {
		t.Fatal(err)
	}
	if got := reload(t, "s1"); got.SnoozedAt(time.Now()) || !got.UpdatedAt.Equal(before) {
		t.Fatalf("wake failed: %+v", got.SnoozedUntil)
	}
}

func TestSnoozeRejectsATimeThatIsNotAhead(t *testing.T) {
	seedSession(t, "s1")
	for _, until := range []time.Time{{}, time.Now().Add(-time.Minute), time.Now().Add(400 * 24 * time.Hour)} {
		if err := Snooze("s1", until); err == nil {
			t.Errorf("Snooze(%v) should be refused", until)
		}
	}
	if err := Snooze("missing", time.Now().Add(time.Hour)); err == nil {
		t.Fatal("expected an error for an unknown session")
	}
}

func TestASnoozedSessionWakesWhenItNeedsAnAnswer(t *testing.T) {
	for _, kind := range []string{AttentionKindQuestion, AttentionKindPermission, AttentionKindError} {
		seedSession(t, "s1")
		if err := Snooze("s1", time.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		if err := SetAttention("s1", "needs you", "manual", kind); err != nil {
			t.Fatal(err)
		}
		if reload(t, "s1").SnoozedAt(time.Now()) {
			t.Errorf("a %s must wake a snoozed session", kind)
		}
	}
}

func TestASnoozedSessionSleepsThroughEverythingElse(t *testing.T) {
	for _, kind := range []string{AttentionKindTurnFinished, AttentionKindArtifact, AttentionKindReview, AttentionKindManual} {
		seedSession(t, "s1")
		if err := Snooze("s1", time.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		if err := SetAttention("s1", "fyi", "manual", kind); err != nil {
			t.Fatal(err)
		}
		got := reload(t, "s1")
		if !got.SnoozedAt(time.Now()) || !got.AttentionFlag {
			t.Errorf("a %s flag should be kept for later without waking: snoozed=%v flag=%v", kind, got.SnoozedAt(time.Now()), got.AttentionFlag)
		}
	}
}

func TestSendingAPromptOrFilingDoneEndsASnooze(t *testing.T) {
	seedSession(t, "s1")
	if err := Snooze("s1", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := SetAgentWorking("s1", true); err != nil {
		t.Fatal(err)
	}
	if reload(t, "s1").SnoozedAt(time.Now()) {
		t.Fatal("a new turn means the owner is back in the session")
	}
	if err := Snooze("s1", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := SetDone("s1", true); err != nil {
		t.Fatal(err)
	}
	if got := reload(t, "s1"); got.SnoozedAt(time.Now()) || got.DoneAt.IsZero() {
		t.Fatal("filing Done replaces a snooze")
	}
	// Snoozing a Done session reopens it: it will come back.
	if err := Snooze("s1", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got := reload(t, "s1"); !got.DoneAt.IsZero() || !got.SnoozedAt(time.Now()) {
		t.Fatalf("done=%v snoozed=%v", got.DoneAt, got.SnoozedAt(time.Now()))
	}
}
