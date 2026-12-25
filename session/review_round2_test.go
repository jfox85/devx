package session

import (
	"context"
	"testing"
	"time"
)

func TestAReviewRequestComesBackAfterTheQuestionThatCoveredIt(t *testing.T) {
	seedSession(t, "s1")
	if err := SetAttention("s1", "PR merged; 3 files were never committed", "manual", AttentionKindReview); err != nil {
		t.Fatal(err)
	}
	if _, err := AcknowledgeAttention("s1"); err != nil {
		t.Fatal(err)
	}
	// The agent asks something: that is more urgent and takes the slot.
	if err := SetAttention("s1", "Rebase first?", "manual", AttentionKindQuestion); err != nil {
		t.Fatal(err)
	}
	if got := reload(t, "s1"); got.EffectiveAttentionKind() != AttentionKindQuestion {
		t.Fatalf("kind = %q, want question", got.EffectiveAttentionKind())
	}
	// The owner answers; the review request is still open and returns, seen as before.
	if err := SetAgentWorking("s1", true); err != nil {
		t.Fatal(err)
	}
	got := reload(t, "s1")
	if got.EffectiveAttentionKind() != AttentionKindReview || got.AttentionReason != "PR merged; 3 files were never committed" || !got.AttentionSeen() {
		t.Fatalf("review did not come back: kind=%q reason=%q seen=%v", got.EffectiveAttentionKind(), got.AttentionReason, got.AttentionSeen())
	}

	// Dismissing the question brings the review back too, and undo restores both.
	if err := SetAttention("s1", "Squash the commits?", "manual", AttentionKindQuestion); err != nil {
		t.Fatal(err)
	}
	undo, err := DismissAttention("s1")
	if err != nil || reload(t, "s1").EffectiveAttentionKind() != AttentionKindReview {
		t.Fatalf("after dismiss: kind=%q err=%v", reload(t, "s1").EffectiveAttentionKind(), err)
	}
	if restored, err := UndoDismiss("s1", undo); err != nil || !restored {
		t.Fatalf("restored=%v err=%v", restored, err)
	}
	if got := reload(t, "s1"); got.EffectiveAttentionKind() != AttentionKindQuestion || got.AttentionReason != "Squash the commits?" {
		t.Fatalf("undo: kind=%q reason=%q", got.EffectiveAttentionKind(), got.AttentionReason)
	}
	// Filing the session Done closes both.
	if err := SetDone("s1", true); err != nil {
		t.Fatal(err)
	}
	if err := SetDone("s1", false); err != nil {
		t.Fatal(err)
	}
	if reload(t, "s1").AttentionFlag {
		t.Fatal("Done must close the covered review request as well")
	}
}

func TestSetAttentionSaysWhenItKeptTheOpenFlagInstead(t *testing.T) {
	seedSession(t, "s1")
	if applied, err := FlagAttention("s1", "Rebase first?", "manual", AttentionKindQuestion); err != nil || !applied {
		t.Fatalf("applied=%v err=%v", applied, err)
	}
	before := reload(t, "s1").UpdatedAt
	applied, err := FlagAttention("s1", "look at the migration", "manual", "")
	if err != nil || applied {
		t.Fatalf("applied=%v err=%v; a note must not replace an open question", applied, err)
	}
	// A flag that was not recorded is not activity either.
	if got := reload(t, "s1"); got.AttentionReason != "Rebase first?" || !got.UpdatedAt.Equal(before) {
		t.Fatalf("reason=%q updated=%v want unchanged %v", got.AttentionReason, got.UpdatedAt, before)
	}
}

func TestTheDeployedPiBridgeReasonStillEndsATurn(t *testing.T) {
	for _, reason := range []string{"Pi task 42 finished", "Pi task a1b2-c3 finished"} {
		if got := InferAttentionKind(reason, "manual"); got != AttentionKindTurnFinished {
			t.Errorf("InferAttentionKind(%q) = %q, want turn_finished", reason, got)
		}
	}
	if got := InferAttentionKind("Pi task list is not finished", "manual"); got != AttentionKindManual {
		t.Errorf("free text was read as %q", got)
	}
}

func TestMarkDoneWorksOnASessionWhoseFilingWasOverriddenByAnOlderBuild(t *testing.T) {
	seedSession(t, "s1")
	if err := SetDone("s1", true); err != nil {
		t.Fatal(err)
	}
	stale := reload(t, "s1").DoneAt
	// A build that does not know about Done flags the session and leaves done_at.
	store, err := LoadSessions()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateSession("s1", func(s *Session) {
		s.AttentionFlag, s.AttentionReason, s.AttentionSource = true, "Claude Done", "manual"
		s.AttentionKind, s.AttentionKindAt = "", time.Time{}
		s.AttentionTime = stale.Add(time.Second)
	}); err != nil {
		t.Fatal(err)
	}
	if !reload(t, "s1").EffectiveDoneAt().IsZero() {
		t.Fatal("the newer flag should have reopened the session")
	}
	// It shows as open, so Mark done must file it again and be undoable.
	undo, err := FileDone("s1")
	if err != nil || !undo.Changed {
		t.Fatalf("FileDone did nothing: %+v err=%v", undo, err)
	}
	got := reload(t, "s1")
	if got.EffectiveDoneAt().IsZero() || !got.DoneAt.After(stale) || got.AttentionFlag {
		t.Fatalf("not filed again: done=%v (was %v) flag=%v", got.DoneAt, stale, got.AttentionFlag)
	}
	if restored, err := UndoDone("s1", undo); err != nil || !restored {
		t.Fatalf("restored=%v err=%v", restored, err)
	}
}

func TestUndoSnoozeDoesNotFileASessionThatWasFlaggedSince(t *testing.T) {
	seedSession(t, "s1")
	if err := SetDone("s1", true); err != nil {
		t.Fatal(err)
	}
	undo, err := SnoozeUndoable("s1", time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if err := SetAttention("s1", "Pi is waiting for your input", "manual", ""); err != nil {
		t.Fatal(err)
	}
	// The snooze is taken back, but the session is not filed underneath the flag.
	restored, err := UndoSnooze("s1", undo)
	if got := reload(t, "s1"); err != nil || !restored || !got.DoneAt.IsZero() || !got.SnoozedUntil.IsZero() || !got.AttentionFlag {
		t.Fatalf("restored=%v err=%v done=%v snoozed=%v flag=%v", restored, err, got.DoneAt, got.SnoozedUntil, got.AttentionFlag)
	}
}

func TestWaitWithStartWithinIgnoresWhatWasLeftFromTheTurnBefore(t *testing.T) {
	for kind, leftover := range map[string]string{AttentionKindTurnFinished: AgentFinished, AttentionKindQuestion: AgentBlocked, AttentionKindError: AgentFailed} {
		t.Run(kind, func(t *testing.T) {
			seedSession(t, "s1")
			// The previous turn ended and nobody has looked at it.
			if err := SetAttention("s1", "from the turn before", "manual", kind); err != nil {
				t.Fatal(err)
			}
			// A new prompt was just sent; its turn-start report has not landed.
			out := waitInBackground(t, context.Background(), "s1", WaitOptions{StartWithin: time.Minute})
			stillWaiting(t, out)
			if err := SetAgentWorking("s1", true); err != nil {
				t.Fatal(err)
			}
			stillWaiting(t, out)
			if err := SetAttention("s1", "Pi stopped with an error", "manual", AttentionKindError); err != nil {
				t.Fatal(err)
			}
			got := answer(t, out)
			if got.err != nil || got.result.State != AgentFailed || got.result.Reason != "Pi stopped with an error" || !got.result.Ended {
				t.Fatalf("got %+v err %v; leftover state was %s", got.result, got.err, leftover)
			}
		})
	}
}

func TestWaitSeesATurnThatStartedAndEndedBetweenTwoLooks(t *testing.T) {
	seedSession(t, "s1")
	out := waitInBackground(t, context.Background(), "s1", WaitOptions{StartWithin: time.Minute})
	stillWaiting(t, out)
	// Start and stop faster than the poll: the working state is never observed.
	store, err := LoadSessions()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateSession("s1", func(s *Session) { s.LastTurnAt = time.Now() }); err != nil {
		t.Fatal(err)
	}
	if got := answer(t, out); got.err != nil || got.result.State != AgentIdle || !got.result.Ended {
		t.Fatalf("got %+v err %v", got.result, got.err)
	}
}

func TestWaitMarksResultsThatDidNotEnd(t *testing.T) {
	seedSession(t, "s1")
	if err := SetAgentWorking("s1", true); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*testPoll)
	defer cancel()
	if got := answer(t, waitInBackground(t, ctx, "s1", WaitOptions{})); got.result.Ended {
		t.Fatalf("a wait that timed out must not report the turn as ended: %+v", got.result)
	}
	// An agent that never started within the allowance did not end a turn either.
	seedSession(t, "s2")
	if got := answer(t, waitInBackground(t, context.Background(), "s2", WaitOptions{StartWithin: 10 * testPoll})); got.result.Ended || got.result.State != AgentIdle {
		t.Fatalf("never started: %+v", got.result)
	}
	// Without an allowance, an idle agent is a plain answer.
	if got := answer(t, waitInBackground(t, context.Background(), "s2", WaitOptions{})); !got.result.Ended {
		t.Fatalf("idle with no allowance: %+v", got.result)
	}
}

func TestAFinishedTurnReplacesAPermissionRequestButNotAQuestion(t *testing.T) {
	seedSession(t, "s1")
	if err := SetAttention("s1", "Allow git push?", "manual", AttentionKindPermission); err != nil {
		t.Fatal(err)
	}
	// The owner allowed it inside the agent, and the turn ran to its end
	// without the agent reporting that it resumed.
	if applied, err := FlagAttention("s1", "agy is waiting for your input", "agy", ""); err != nil || !applied {
		t.Fatalf("applied=%v err=%v", applied, err)
	}
	if got := reload(t, "s1"); got.AgentState() != AgentFinished {
		t.Fatalf("state = %q; an agent that finished its turn is no longer blocked", got.AgentState())
	}
	// A question ends the turn itself, so a later "waiting" notice is about
	// the same stop and must not hide it.
	if err := SetAttention("s1", "Rebase first?", "manual", AttentionKindQuestion); err != nil {
		t.Fatal(err)
	}
	if applied, _ := FlagAttention("s1", "Claude is waiting for your input", "manual", ""); applied {
		t.Fatal("a waiting notice replaced an open question")
	}
}

func TestAReviewRaisedWhileAQuestionIsOpenWaitsBehindIt(t *testing.T) {
	seedSession(t, "s1")
	if err := SetAttention("s1", "Rebase first?", "manual", AttentionKindQuestion); err != nil {
		t.Fatal(err)
	}
	if applied, err := FlagAttention("s1", "PR closed without merging", "manual", AttentionKindReview); err != nil || !applied {
		t.Fatalf("applied=%v err=%v", applied, err)
	}
	if got := reload(t, "s1"); got.EffectiveAttentionKind() != AttentionKindQuestion {
		t.Fatalf("kind = %q; the question stays in front", got.EffectiveAttentionKind())
	}
	if _, err := DismissAttention("s1"); err != nil {
		t.Fatal(err)
	}
	if got := reload(t, "s1"); got.EffectiveAttentionKind() != AttentionKindReview || got.AttentionReason != "PR closed without merging" {
		t.Fatalf("after the question: kind=%q reason=%q", got.EffectiveAttentionKind(), got.AttentionReason)
	}
}

func TestWaitIgnoresANoteThatDoesNotEndATurn(t *testing.T) {
	seedSession(t, "s1")
	out := waitInBackground(t, context.Background(), "s1", WaitOptions{StartWithin: time.Minute})
	stillWaiting(t, out)
	// The owner adds a note, and a PR watcher asks for a review, while the
	// agent is still starting. Neither is how the turn ended.
	if err := SetAttention("s1", "look at the migration", "manual", AttentionKindManual); err != nil {
		t.Fatal(err)
	}
	if err := SetAttention("s1", "PR merged; 3 files never committed", "manual", AttentionKindReview); err != nil {
		t.Fatal(err)
	}
	stillWaiting(t, out)
	// (A finished turn would not replace the open review request; an error does.)
	if err := SetAttention("s1", "Pi stopped with an error", "manual", AttentionKindError); err != nil {
		t.Fatal(err)
	}
	if got := answer(t, out); got.err != nil || !got.result.Ended || got.result.State != AgentFailed {
		t.Fatalf("got %+v err %v", got.result, got.err)
	}
}

func TestAReviewRaisedOverAnErrorWaitsBehindIt(t *testing.T) {
	seedSession(t, "s1")
	if err := SetAttention("s1", "Pi stopped with an error", "manual", AttentionKindError); err != nil {
		t.Fatal(err)
	}
	if applied, err := FlagAttention("s1", "PR merged; 3 files never committed", "manual", AttentionKindReview); err != nil || !applied {
		t.Fatalf("applied=%v err=%v", applied, err)
	}
	got := reload(t, "s1")
	if got.EffectiveAttentionKind() != AttentionKindError || got.AgentState() != AgentFailed {
		t.Fatalf("kind=%q state=%q; the error must stay in front", got.EffectiveAttentionKind(), got.AgentState())
	}
	// Opening the session clears the error; the review is still open.
	if _, err := AcknowledgeAttention("s1"); err != nil {
		t.Fatal(err)
	}
	if got := reload(t, "s1"); got.EffectiveAttentionKind() != AttentionKindReview {
		t.Fatalf("after the error: kind=%q", got.EffectiveAttentionKind())
	}
}
