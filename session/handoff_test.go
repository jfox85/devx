package session

import "testing"

func TestAHandoffFlagWaitsForTheOwnerWithoutEndingTheAgentsTurn(t *testing.T) {
	seedSession(t, "s1")
	if err := SetAgentWorking("s1", true); err != nil {
		t.Fatal(err)
	}
	if err := FlagHandoff("s1", "Set up Access"); err != nil {
		t.Fatal(err)
	}
	s := reload(t, "s1")
	if s.EffectiveAttentionKind() != AttentionKindReview || s.AttentionReason != "Handoff ready: Set up Access" {
		t.Fatalf("flag = %s %q", s.EffectiveAttentionKind(), s.AttentionReason)
	}
	if s.EffectiveWorkingSince().IsZero() {
		t.Fatal("writing a handoff must not end the agent's turn")
	}
}

func TestStartingAHandoffClearsOnlyItsOwnFlag(t *testing.T) {
	seedSession(t, "s1")
	// Another one is still waiting: the flag moves on to it.
	_ = FlagHandoff("s1", "Second")
	if err := ResolveHandoffFlag("s1", "First"); err != nil {
		t.Fatal(err)
	}
	if s := reload(t, "s1"); s.AttentionReason != "Handoff ready: First" {
		t.Fatalf("reason = %q", s.AttentionReason)
	}
	if err := ResolveHandoffFlag("s1", ""); err != nil {
		t.Fatal(err)
	}
	if reload(t, "s1").AttentionFlag {
		t.Fatal("the last handoff was started, so nothing waits")
	}
	// Dismissed already: starting one must not bring a flag back.
	if err := ResolveHandoffFlag("s1", "First"); err != nil {
		t.Fatal(err)
	}
	if reload(t, "s1").AttentionFlag {
		t.Fatal("a dismissed flag came back")
	}
	// A review of another sort, and a question in front of a handoff, stay.
	_ = SetAttention("s1", "PR merged with files left", "manual", AttentionKindReview)
	_ = ResolveHandoffFlag("s1", "")
	if reload(t, "s1").AttentionReason != "PR merged with files left" {
		t.Fatal("another review request was cleared")
	}
	seedSession(t, "s2")
	_ = SetAttention("s2", "Which file?", "manual", AttentionKindQuestion)
	_ = FlagHandoff("s2", "Later")
	_ = ResolveHandoffFlag("s2", "")
	if s := reload(t, "s2"); s.AttentionReason != "Which file?" || s.HeldReview != nil {
		t.Fatalf("reason=%q held=%+v", s.AttentionReason, s.HeldReview)
	}
}

func TestAHandoffDoesNotLoseAReviewAlreadyWaiting(t *testing.T) {
	seedSession(t, "s1")
	_ = SetAttention("s1", "PR merged with files left", "manual", AttentionKindReview)
	_ = FlagHandoff("s1", "First")
	_ = FlagHandoff("s1", "Second")
	if s := reload(t, "s1"); s.AttentionReason != "Handoff ready: Second" {
		t.Fatalf("reason = %q", s.AttentionReason)
	}
	if err := ResolveHandoffFlag("s1", ""); err != nil {
		t.Fatal(err)
	}
	if s := reload(t, "s1"); s.AttentionReason != "PR merged with files left" {
		t.Fatalf("the earlier review was lost: %q", s.AttentionReason)
	}
}

func TestReviewsBehindAQuestionAndAHandoffAllComeBack(t *testing.T) {
	seedSession(t, "s1")
	reason := func() string { return reload(t, "s1").AttentionReason }
	_ = SetAttention("s1", "PR merged with files left", "manual", AttentionKindReview)
	_ = FlagHandoff("s1", "Side task")
	_ = SetAttention("s1", "Which file?", "manual", AttentionKindQuestion)
	if reason() != "Which file?" {
		t.Fatalf("reason = %q", reason())
	}
	if err := SetAgentWorking("s1", true); err != nil { // the owner answered
		t.Fatal(err)
	}
	if reason() != "Handoff ready: Side task" {
		t.Fatalf("after the answer: %q", reason())
	}
	_ = ResolveHandoffFlag("s1", "")
	if reason() != "PR merged with files left" {
		t.Fatalf("after the handoff started: %q", reason())
	}
	// Another review in front of a handoff does not lose the handoff.
	seedSession(t, "s1")
	_ = FlagHandoff("s1", "Side task")
	_ = SetAttention("s1", "PR merged", "manual", AttentionKindReview)
	if _, err := FileDone("s1"); err != nil {
		t.Fatal(err)
	}
	if s := reload(t, "s1"); s.AttentionFlag || s.HeldReview != nil {
		t.Fatalf("Done must close all of them: %+v %+v", s.AttentionReason, s.HeldReview)
	}
}
