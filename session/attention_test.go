package session

import (
	"testing"
	"time"
)

func seedSession(t *testing.T, name string) {
	t.Helper()
	setupTempHome(t)
	store, err := LoadSessions()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AddSession(name, "main", "/path", nil); err != nil {
		t.Fatal(err)
	}
}

func reload(t *testing.T, name string) *Session {
	t.Helper()
	store, err := LoadSessions()
	if err != nil {
		t.Fatal(err)
	}
	sess, ok := store.GetSession(name)
	if !ok {
		t.Fatalf("session %q missing", name)
	}
	return sess
}

func TestInferAttentionKindFromExistingHookReasons(t *testing.T) {
	for _, tc := range []struct{ reason, source, want string }{
		{"Pi is waiting for your input", "manual", AttentionKindTurnFinished},
		{"Claude Done", "manual", AttentionKindTurnFinished},
		{"Claude is waiting for your input", "manual", AttentionKindTurnFinished},
		{"agy is waiting for your input", "agy", AttentionKindTurnFinished},
		{"agy has a question for you", "agy", AttentionKindQuestion},
		{"agy needs your permission", "agy", AttentionKindPermission},
		{"agy stopped with an error", "agy", AttentionKindError},
		{"New artifact: Plan", "artifact", AttentionKindArtifact},
		{"anything at all", "artifact", AttentionKindArtifact},
		{"manual", "manual", AttentionKindManual},
		{"", "", AttentionKindManual},
		{"look at this when you can", "manual", AttentionKindManual},
	} {
		if got := InferAttentionKind(tc.reason, tc.source); got != tc.want {
			t.Errorf("InferAttentionKind(%q, %q) = %q, want %q", tc.reason, tc.source, got, tc.want)
		}
	}
}

func TestOpeningClearsAFinishedTurnButOnlyMarksAQuestionSeen(t *testing.T) {
	seedSession(t, "s1")

	if err := SetAttention("s1", "Pi is waiting for your input", "manual", ""); err != nil {
		t.Fatal(err)
	}
	still, err := AcknowledgeAttention("s1")
	if err != nil {
		t.Fatal(err)
	}
	if still || reload(t, "s1").AttentionFlag {
		t.Fatalf("a finished turn should clear when opened (still=%v)", still)
	}

	if err := SetAttention("s1", "Rebase onto main first?", "manual", AttentionKindQuestion); err != nil {
		t.Fatal(err)
	}
	still, err = AcknowledgeAttention("s1")
	if err != nil {
		t.Fatal(err)
	}
	got := reload(t, "s1")
	if !still || !got.AttentionFlag || !got.AttentionSeen() {
		t.Fatalf("a question should stay flagged and be marked seen: still=%v flag=%v seen=%v", still, got.AttentionFlag, got.AttentionSeenAt)
	}
	if got.AttentionReason != "Rebase onto main first?" || got.EffectiveAttentionKind() != AttentionKindQuestion {
		t.Fatalf("question lost its reason or kind: %q / %q", got.AttentionReason, got.EffectiveAttentionKind())
	}
	firstSeen := got.AttentionSeenAt
	if _, err := AcknowledgeAttention("s1"); err != nil {
		t.Fatal(err)
	}
	if !reload(t, "s1").AttentionSeenAt.Equal(firstSeen) {
		t.Fatal("opening again should keep the first seen time")
	}

	if still, err := AcknowledgeAttention("s1"); err != nil || !still {
		t.Fatalf("question should still be flagged: still=%v err=%v", still, err)
	}
	if err := ClearAttentionFlag("s1"); err != nil {
		t.Fatal(err)
	}
	got = reload(t, "s1")
	if got.AttentionFlag || got.AttentionKind != "" || !got.AttentionSeenAt.IsZero() {
		t.Fatalf("dismissing should clear the flag, kind and seen time: %+v", got)
	}
}

func TestAcknowledgeDoesNotCountAsActivity(t *testing.T) {
	seedSession(t, "s1")
	if err := SetAttention("s1", "agy has a question for you", "agy", ""); err != nil {
		t.Fatal(err)
	}
	before := reload(t, "s1").UpdatedAt
	if _, err := AcknowledgeAttention("s1"); err != nil {
		t.Fatal(err)
	}
	if after := reload(t, "s1").UpdatedAt; !after.Equal(before) {
		t.Fatalf("UpdatedAt changed from %v to %v", before, after)
	}
}

func TestWorkingStateFollowsTheAgentsTurn(t *testing.T) {
	seedSession(t, "s1")

	if err := SetAgentWorking("s1", true); err != nil {
		t.Fatal(err)
	}
	if reload(t, "s1").WorkingSince.IsZero() {
		t.Fatal("working should be recorded")
	}

	// A new artifact does not mean the agent stopped.
	if err := SetAttention("s1", "New artifact: Plan", "artifact", ""); err != nil {
		t.Fatal(err)
	}
	if reload(t, "s1").WorkingSince.IsZero() {
		t.Fatal("an artifact flag must not end the working state")
	}

	// Finishing the turn does.
	if err := SetAttention("s1", "Pi is waiting for your input", "manual", ""); err != nil {
		t.Fatal(err)
	}
	got := reload(t, "s1")
	if !got.WorkingSince.IsZero() || got.EffectiveAttentionKind() != AttentionKindTurnFinished {
		t.Fatalf("finishing a turn should end working: working=%v kind=%q", got.WorkingSince, got.EffectiveAttentionKind())
	}

	// The next prompt answers the agent, so its own flag clears.
	if err := SetAgentWorking("s1", true); err != nil {
		t.Fatal(err)
	}
	got = reload(t, "s1")
	if got.AttentionFlag || got.WorkingSince.IsZero() {
		t.Fatalf("starting a turn should clear the agent's flag: flag=%v working=%v", got.AttentionFlag, got.WorkingSince)
	}
}

func TestStartingATurnKeepsArtifactAndManualFlags(t *testing.T) {
	for _, tc := range []struct{ reason, source string }{
		{"New artifact: Plan", "artifact"},
		{"manual", "manual"},
	} {
		seedSession(t, "s1")
		if err := SetAttention("s1", tc.reason, tc.source, ""); err != nil {
			t.Fatal(err)
		}
		if err := SetAgentWorking("s1", true); err != nil {
			t.Fatal(err)
		}
		if !reload(t, "s1").AttentionFlag {
			t.Errorf("starting a turn cleared a %q flag", tc.reason)
		}
	}
}

func TestDoneKeepsTheSessionAndNewActivityReopensIt(t *testing.T) {
	seedSession(t, "s1")
	store, err := LoadSessions()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetPinned("s1", true); err != nil {
		t.Fatal(err)
	}
	if err := SetAttention("s1", "Pi is waiting for your input", "manual", ""); err != nil {
		t.Fatal(err)
	}
	before := reload(t, "s1")

	if err := SetDone("s1", true); err != nil {
		t.Fatal(err)
	}
	got := reload(t, "s1")
	if got.DoneAt.IsZero() || got.Pinned || got.AttentionFlag {
		t.Fatalf("Done should set done_at, unpin and clear a finished-turn flag: %+v", got)
	}
	if !got.UpdatedAt.Equal(before.UpdatedAt) || got.Path != before.Path || got.Branch != before.Branch {
		t.Fatal("Done must not count as activity or touch the worktree record")
	}
	doneAt := got.DoneAt
	if err := SetDone("s1", true); err != nil {
		t.Fatal(err)
	}
	if !reload(t, "s1").DoneAt.Equal(doneAt) {
		t.Fatal("marking Done twice should keep the first time")
	}

	if err := SetAgentWorking("s1", true); err != nil {
		t.Fatal(err)
	}
	if !reload(t, "s1").DoneAt.IsZero() {
		t.Fatal("a new turn should reopen a Done session")
	}

	if err := SetDone("s1", true); err != nil {
		t.Fatal(err)
	}
	if err := SetAttention("s1", "agy stopped with an error", "agy", ""); err != nil {
		t.Fatal(err)
	}
	if !reload(t, "s1").DoneAt.IsZero() {
		t.Fatal("a new flag should reopen a Done session")
	}

	if err := SetDone("s1", true); err != nil {
		t.Fatal(err)
	}
	if err := SetDone("s1", false); err != nil {
		t.Fatal(err)
	}
	if !reload(t, "s1").DoneAt.IsZero() {
		t.Fatal("reopening should clear done_at")
	}
}

func TestDoneClosesAnUnansweredQuestion(t *testing.T) {
	seedSession(t, "s1")
	if err := SetAttention("s1", "agy needs your permission", "agy", ""); err != nil {
		t.Fatal(err)
	}
	if err := SetDone("s1", true); err != nil {
		t.Fatal(err)
	}
	got := reload(t, "s1")
	if got.AttentionFlag || got.DoneAt.IsZero() {
		t.Fatalf("filing a session Done should close its open question: %+v", got)
	}
}

func TestAttentionStateRejectsUnknownSessionsAndKinds(t *testing.T) {
	seedSession(t, "s1")
	if err := SetAttention("s1", "x", "manual", "nonsense"); err == nil {
		t.Fatal("unknown kind should be rejected")
	}
	if reload(t, "s1").AttentionFlag {
		t.Fatal("a rejected kind must not flag the session")
	}
	if err := SetAttention("missing", "x", "manual", ""); err == nil {
		t.Fatal("flagging a missing session should fail")
	}
	if err := SetAgentWorking("missing", true); err == nil {
		t.Fatal("working on a missing session should fail")
	}
	if err := SetDone("missing", true); err == nil {
		t.Fatal("Done on a missing session should fail")
	}
	if _, err := AcknowledgeAttention("missing"); err == nil {
		t.Fatal("acknowledging a missing session should fail")
	}
}

func TestOlderFlagsWithoutAKindStillSort(t *testing.T) {
	sess := &Session{AttentionFlag: true, AttentionReason: "agy has a question for you", AttentionSource: "agy", AttentionTime: time.Now()}
	if got := sess.EffectiveAttentionKind(); got != AttentionKindQuestion {
		t.Fatalf("kind = %q, want question", got)
	}
	if got := (&Session{AttentionReason: "agy has a question for you"}).EffectiveAttentionKind(); got != "" {
		t.Fatalf("an unflagged session has no kind, got %q", got)
	}
}

// A build that predates kinds sets a flag by writing the fields it knows and
// keeping the rest as unknown fields. Its flag must not inherit the previous
// flag's kind or seen state, and must still end the working state.
func TestFlagsSetByAnOlderBuildAreNotMisread(t *testing.T) {
	seedSession(t, "s1")
	if err := SetAttention("s1", "Rebase onto main first?", "manual", AttentionKindQuestion); err != nil {
		t.Fatal(err)
	}
	if _, err := AcknowledgeAttention("s1"); err != nil {
		t.Fatal(err)
	}
	if err := SetAgentWorking("s1", true); err != nil {
		t.Fatal(err)
	}
	// SetAgentWorking cleared the question; put the leftovers back the way an
	// older build would have left them.
	store, err := LoadSessions()
	if err != nil {
		t.Fatal(err)
	}
	stale := time.Now().Add(-time.Hour)
	later := time.Now().Add(time.Second)
	if err := store.UpdateSession("s1", func(s *Session) {
		s.AttentionKind, s.AttentionKindAt, s.AttentionSeenAt = AttentionKindQuestion, stale, stale
		s.AttentionFlag, s.AttentionReason, s.AttentionSource, s.AttentionTime = true, "Pi is waiting for your input", "manual", later
	}); err != nil {
		t.Fatal(err)
	}

	got := reload(t, "s1")
	if kind := got.EffectiveAttentionKind(); kind != AttentionKindTurnFinished {
		t.Fatalf("kind = %q, want the kind inferred from the newer reason", kind)
	}
	if got.AttentionSeen() {
		t.Fatal("a seen mark from an earlier flag must not carry over")
	}
	if !got.EffectiveWorkingSince().IsZero() {
		t.Fatal("a newer turn-ending flag should end the working state")
	}
	if still, err := AcknowledgeAttention("s1"); err != nil || still {
		t.Fatalf("opening should clear this finished turn: still=%v err=%v", still, err)
	}
}

func TestWorkingSurvivesAnOlderFlagAndANewerArtifact(t *testing.T) {
	now := time.Now()
	sess := &Session{WorkingSince: now, AttentionFlag: true, AttentionReason: "Pi is waiting for your input", AttentionTime: now.Add(-time.Minute)}
	if sess.EffectiveWorkingSince().IsZero() {
		t.Fatal("a flag older than the working mark must not end it")
	}
	sess = &Session{WorkingSince: now, AttentionFlag: true, AttentionReason: "New artifact: Plan", AttentionSource: "artifact", AttentionTime: now.Add(time.Minute)}
	if sess.EffectiveWorkingSince().IsZero() {
		t.Fatal("a new artifact must not end the working state")
	}
}

func TestAReviewRequestStaysAndIsNotActivity(t *testing.T) {
	seedSession(t, "s1")
	before := reload(t, "s1").UpdatedAt
	if err := SetAttention("s1", "PR merged; 3 files were never committed", "manual", AttentionKindReview); err != nil {
		t.Fatal(err)
	}
	got := reload(t, "s1")
	if got.EffectiveAttentionKind() != AttentionKindReview || !got.UpdatedAt.Equal(before) {
		t.Fatalf("kind=%q updated=%v want review and an unchanged UpdatedAt %v", got.EffectiveAttentionKind(), got.UpdatedAt, before)
	}
	// Opening it only marks it seen.
	still, err := AcknowledgeAttention("s1")
	if err != nil || !still || !reload(t, "s1").AttentionSeen() {
		t.Fatalf("still=%v err=%v", still, err)
	}
	// It is about the session, not the agent's turn: a new turn leaves it.
	if err := SetAgentWorking("s1", true); err != nil {
		t.Fatal(err)
	}
	if got := reload(t, "s1"); !got.AttentionFlag || got.WorkingSince.IsZero() {
		t.Fatalf("flag=%v working=%v", got.AttentionFlag, got.WorkingSince)
	}
	// Filing the session Done answers it.
	if err := SetDone("s1", true); err != nil {
		t.Fatal(err)
	}
	if reload(t, "s1").AttentionFlag {
		t.Fatal("Done must close a review request")
	}
}

func TestIdleStopsWorkingAndKeepsAnUnansweredQuestion(t *testing.T) {
	seedSession(t, "s1")
	if err := SetAgentWorking("s1", true); err != nil {
		t.Fatal(err)
	}
	if err := SetAttention("s1", "Rebase first?", "manual", AttentionKindQuestion); err != nil {
		t.Fatal(err)
	}
	// The agent restarts or the turn is cancelled: not working, still asking.
	if err := SetAgentWorking("s1", false); err != nil {
		t.Fatal(err)
	}
	got := reload(t, "s1")
	if !got.EffectiveWorkingSince().IsZero() || !got.AttentionFlag || got.AttentionReason != "Rebase first?" {
		t.Fatalf("working=%v flag=%v reason=%q", got.EffectiveWorkingSince(), got.AttentionFlag, got.AttentionReason)
	}
}

func TestWorkingKeepingFlagNeverClearsAnotherToolsFlag(t *testing.T) {
	seedSession(t, "s1")
	if err := SetAttention("s1", "Pi is waiting for your input", "manual", ""); err != nil {
		t.Fatal(err)
	}
	if err := SetDone("s1", true); err != nil {
		t.Fatal(err)
	}
	if err := SetAttention("s1", "Pi is waiting for your input", "manual", ""); err != nil {
		t.Fatal(err)
	}
	if err := SetAgentWorkingKeepingFlag("s1", true); err != nil {
		t.Fatal(err)
	}
	got := reload(t, "s1")
	if !got.AttentionFlag || got.WorkingSince.IsZero() || !got.DoneAt.IsZero() {
		t.Fatalf("flag=%v working=%v done=%v", got.AttentionFlag, got.WorkingSince, got.DoneAt)
	}
	if err := SetAgentWorkingKeepingFlag("missing", true); err == nil {
		t.Fatal("expected an error for an unknown session")
	}
}

func TestOpeningAFlagFromAnOlderBuildDoesNotBringWorkingBack(t *testing.T) {
	seedSession(t, "s1")
	if err := SetAgentWorking("s1", true); err != nil {
		t.Fatal(err)
	}
	// An older devx ends the turn: it sets the flag but leaves working_since.
	store, err := LoadSessions()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateSession("s1", func(s *Session) {
		s.AttentionFlag = true
		s.AttentionReason = "Pi is waiting for your input"
		s.AttentionTime = time.Now().Add(time.Second)
	}); err != nil {
		t.Fatal(err)
	}
	if !reload(t, "s1").EffectiveWorkingSince().IsZero() {
		t.Fatal("the finished turn should hide the working mark")
	}
	if _, err := AcknowledgeAttention("s1"); err != nil {
		t.Fatal(err)
	}
	if got := reload(t, "s1"); got.AttentionFlag || !got.EffectiveWorkingSince().IsZero() {
		t.Fatalf("opening must not show the session as working again: flag=%v working=%v", got.AttentionFlag, got.WorkingSince)
	}
}

func TestStoppingIsNotActivity(t *testing.T) {
	seedSession(t, "s1")
	// Not working: an idle report writes nothing.
	before := reload(t, "s1").UpdatedAt
	if err := SetAgentWorking("s1", false); err != nil {
		t.Fatal(err)
	}
	if !reload(t, "s1").UpdatedAt.Equal(before) {
		t.Fatal("an idle report on an idle session must not touch UpdatedAt")
	}
	if err := SetAgentWorking("s1", true); err != nil {
		t.Fatal(err)
	}
	started := reload(t, "s1").UpdatedAt
	if err := SetAgentWorking("s1", false); err != nil {
		t.Fatal(err)
	}
	if got := reload(t, "s1"); !got.WorkingSince.IsZero() || !got.UpdatedAt.Equal(started) {
		t.Fatalf("working=%v updated=%v want stopped and UpdatedAt %v", got.WorkingSince, got.UpdatedAt, started)
	}
	if err := SetAgentWorking("missing", false); err == nil {
		t.Fatal("expected an error for an unknown session")
	}
}

func TestUndoDonePutsBackThePinAndTheOpenQuestion(t *testing.T) {
	seedSession(t, "s1")
	store, _ := LoadSessions()
	if err := store.SetPinned("s1", true); err != nil {
		t.Fatal(err)
	}
	if err := SetAttention("s1", "Rebase first?", "manual", AttentionKindQuestion); err != nil {
		t.Fatal(err)
	}
	if _, err := AcknowledgeAttention("s1"); err != nil {
		t.Fatal(err)
	}
	before := reload(t, "s1")

	undo, err := FileDone("s1")
	if err != nil {
		t.Fatal(err)
	}
	if got := reload(t, "s1"); got.DoneAt.IsZero() || got.Pinned || got.AttentionFlag {
		t.Fatalf("not filed: done=%v pinned=%v flag=%v", got.DoneAt, got.Pinned, got.AttentionFlag)
	}
	restored, err := UndoDone("s1", undo)
	if err != nil || !restored {
		t.Fatalf("restored=%v err=%v", restored, err)
	}
	got := reload(t, "s1")
	if !got.DoneAt.IsZero() || !got.Pinned || !got.AttentionFlag || got.AttentionReason != "Rebase first?" ||
		got.EffectiveAttentionKind() != AttentionKindQuestion || !got.AttentionSeen() || !got.UpdatedAt.Equal(before.UpdatedAt) {
		t.Fatalf("undo did not restore the session: %+v", got)
	}
}

func TestUndoDoneDoesNothingOnceTheSessionMovedOn(t *testing.T) {
	seedSession(t, "s1")
	undo, err := FileDone("s1")
	if err != nil {
		t.Fatal(err)
	}
	// The agent started a new turn, which reopened the session.
	if err := SetAgentWorking("s1", true); err != nil {
		t.Fatal(err)
	}
	if restored, err := UndoDone("s1", undo); err != nil || restored {
		t.Fatalf("restored=%v err=%v; a reopened session must be left alone", restored, err)
	}
	// Filed again later: the old undo belongs to the earlier filing.
	if _, err := FileDone("s1"); err != nil {
		t.Fatal(err)
	}
	if restored, _ := UndoDone("s1", undo); restored {
		t.Fatal("an undo from an earlier filing must not reopen a later one")
	}
	if _, err := FileDone("missing"); err == nil {
		t.Fatal("expected an error for an unknown session")
	}
}

func TestUndoDismissPutsTheFlagBackUnlessANewerOneArrived(t *testing.T) {
	seedSession(t, "s1")
	if err := SetAttention("s1", "Allow git push?", "manual", AttentionKindPermission); err != nil {
		t.Fatal(err)
	}
	flagged := reload(t, "s1")
	undo, err := DismissAttention("s1")
	if err != nil || reload(t, "s1").AttentionFlag {
		t.Fatalf("dismiss failed: %v", err)
	}
	restored, err := UndoDismiss("s1", undo)
	got := reload(t, "s1")
	if err != nil || !restored || !got.AttentionFlag || got.EffectiveAttentionKind() != AttentionKindPermission ||
		!got.AttentionTime.Equal(flagged.AttentionTime) || !got.UpdatedAt.Equal(flagged.UpdatedAt) {
		t.Fatalf("restored=%v err=%v got=%+v", restored, err, got)
	}

	undo, _ = DismissAttention("s1")
	if err := SetAttention("s1", "Pi stopped with an error", "manual", AttentionKindError); err != nil {
		t.Fatal(err)
	}
	if restored, _ := UndoDismiss("s1", undo); restored || reload(t, "s1").EffectiveAttentionKind() != AttentionKindError {
		t.Fatal("a newer flag must win over an undo")
	}
	// Dismissing a session with no flag leaves nothing to undo.
	seedSession(t, "s2")
	undo, err = DismissAttention("s2")
	if err != nil {
		t.Fatal(err)
	}
	if restored, _ := UndoDismiss("s2", undo); restored {
		t.Fatal("nothing was dismissed, so nothing should be restored")
	}
}

func TestManagedOpeningRequiresMatchingFlagAndInstance(t *testing.T) {
	seedSession(t, "s1")
	if err := SetAttention("s1", "Pi done", "manual", AttentionKindTurnFinished); err != nil {
		t.Fatal(err)
	}
	s := reload(t, "s1")
	ref := SessionRef{Name: s.Name, InstanceID: s.InstanceID}
	if still, err := ref.AcknowledgeAttention(s.AttentionTime.Add(-time.Second)); err != nil || !still {
		t.Fatalf("stale open: %v %v", still, err)
	}
	wrong := SessionRef{Name: s.Name, InstanceID: "si_000000000000000000000000"}
	if _, err := wrong.AcknowledgeAttention(s.AttentionTime); err == nil {
		t.Fatal("accepted wrong instance")
	}
	if !reload(t, "s1").AttentionFlag {
		t.Fatal("cleared another flag")
	}
	if still, err := ref.AcknowledgeAttention(s.AttentionTime); err != nil || still {
		t.Fatalf("matching open: %v %v", still, err)
	}
}
