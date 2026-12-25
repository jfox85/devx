package session

import "testing"

func TestAgentStateSaysWhatTheAgentIsDoing(t *testing.T) {
	seedSession(t, "s1")
	state := func() string { return reload(t, "s1").AgentState() }
	if got := state(); got != AgentIdle {
		t.Fatalf("new session = %q, want idle", got)
	}
	if err := SetAgentWorking("s1", true); err != nil {
		t.Fatal(err)
	}
	if got := state(); got != AgentWorking {
		t.Fatalf("after a turn starts = %q, want working", got)
	}
	// Each kind on a session with no open flag: an open question would
	// rightly keep a finished turn from replacing it.
	for _, tc := range []struct{ kind, want string }{
		{AttentionKindQuestion, AgentBlocked},
		{AttentionKindPermission, AgentBlocked},
		{AttentionKindError, AgentFailed},
		{AttentionKindTurnFinished, AgentFinished},
	} {
		if err := ClearAttentionFlag("s1"); err != nil {
			t.Fatal(err)
		}
		if err := SetAttention("s1", "x", "manual", tc.kind); err != nil {
			t.Fatal(err)
		}
		if got := state(); got != tc.want {
			t.Errorf("after a %s flag = %q, want %q", tc.kind, got, tc.want)
		}
	}
	if err := ClearAttentionFlag("s1"); err != nil {
		t.Fatal(err)
	}
	// Flags that are not about the agent's turn do not change its state.
	if err := SetAgentWorking("s1", true); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{AttentionKindArtifact, AttentionKindReview, AttentionKindManual} {
		if err := SetAttention("s1", "x", "manual", kind); err != nil {
			t.Fatal(err)
		}
		if got := state(); got != AgentWorking {
			t.Errorf("a %s flag changed a working agent to %q", kind, got)
		}
	}
	if err := SetAgentWorking("s1", false); err != nil {
		t.Fatal(err)
	}
	if got := state(); got != AgentIdle {
		t.Fatalf("after the agent stops = %q, want idle", got)
	}
}
