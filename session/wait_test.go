package session

import (
	"context"
	"errors"
	"testing"
	"time"
)

const testPoll = 5 * time.Millisecond

// waitInBackground starts WaitForAgent and returns a channel with its answer.
func waitInBackground(t *testing.T, ctx context.Context, name string, opts WaitOptions) <-chan waitAnswer {
	t.Helper()
	opts.Poll = testPoll
	out := make(chan waitAnswer, 1)
	go func() {
		result, err := WaitForAgent(ctx, name, opts)
		out <- waitAnswer{result, err}
	}()
	return out
}

type waitAnswer struct {
	result WaitResult
	err    error
}

func stillWaiting(t *testing.T, out <-chan waitAnswer) {
	t.Helper()
	select {
	case got := <-out:
		t.Fatalf("returned early with %+v, err %v", got.result, got.err)
	case <-time.After(10 * testPoll):
	}
}

func answer(t *testing.T, out <-chan waitAnswer) waitAnswer {
	t.Helper()
	select {
	case got := <-out:
		return got
	case <-time.After(5 * time.Second):
		t.Fatal("WaitForAgent did not return")
		return waitAnswer{}
	}
}

func TestWaitReturnsAtOnceWhenTheAgentIsNotWorking(t *testing.T) {
	seedSession(t, "s1")
	got := answer(t, waitInBackground(t, context.Background(), "s1", WaitOptions{}))
	if got.err != nil || got.result.State != AgentIdle {
		t.Fatalf("got %+v, err %v", got.result, got.err)
	}
}

func TestWaitBlocksWhileTheAgentWorksAndReportsHowTheTurnEnded(t *testing.T) {
	seedSession(t, "s1")
	if err := SetAgentWorking("s1", true); err != nil {
		t.Fatal(err)
	}
	out := waitInBackground(t, context.Background(), "s1", WaitOptions{})
	stillWaiting(t, out)
	// A new artifact is not the end of the turn.
	if err := SetAttention("s1", "New artifact: Plan", "artifact", ""); err != nil {
		t.Fatal(err)
	}
	stillWaiting(t, out)
	if err := SetAttention("s1", "Should I commit it?", "manual", AttentionKindQuestion); err != nil {
		t.Fatal(err)
	}
	got := answer(t, out)
	want := WaitResult{Name: "s1", State: AgentBlocked, Kind: AttentionKindQuestion, Reason: "Should I commit it?", Ended: true}
	if got.err != nil || got.result != want {
		t.Fatalf("got %+v, err %v; want %+v", got.result, got.err, want)
	}
}

func TestWaitGivesUpWhenItsContextEnds(t *testing.T) {
	seedSession(t, "s1")
	if err := SetAgentWorking("s1", true); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*testPoll)
	defer cancel()
	got := answer(t, waitInBackground(t, ctx, "s1", WaitOptions{}))
	if !errors.Is(got.err, context.DeadlineExceeded) || got.result.State != AgentWorking {
		t.Fatalf("got %+v, err %v; want a working agent and a deadline error", got.result, got.err)
	}
}

func TestWaitFailsForAnUnknownOrRemovedSession(t *testing.T) {
	seedSession(t, "s1")
	if _, err := WaitForAgent(context.Background(), "nope", WaitOptions{Poll: testPoll}); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("unknown session: err = %v", err)
	}
	if err := SetAgentWorking("s1", true); err != nil {
		t.Fatal(err)
	}
	out := waitInBackground(t, context.Background(), "s1", WaitOptions{})
	stillWaiting(t, out)
	store, err := LoadSessions()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.RemoveSession("s1"); err != nil {
		t.Fatal(err)
	}
	if got := answer(t, out); !errors.Is(got.err, ErrSessionNotFound) {
		t.Fatalf("removed session: got %+v, err %v", got.result, got.err)
	}
}

func TestWaitCanGiveAnIdleAgentTimeToStart(t *testing.T) {
	seedSession(t, "s1")
	// A prompt was just sent and the agent has not reported its turn yet.
	out := waitInBackground(t, context.Background(), "s1", WaitOptions{StartWithin: time.Minute})
	stillWaiting(t, out)
	if err := SetAgentWorking("s1", true); err != nil {
		t.Fatal(err)
	}
	stillWaiting(t, out)
	if err := SetAttention("s1", "Pi finished a turn", "manual", AttentionKindTurnFinished); err != nil {
		t.Fatal(err)
	}
	if got := answer(t, out); got.err != nil || got.result.State != AgentFinished {
		t.Fatalf("got %+v, err %v", got.result, got.err)
	}

	// An agent that never starts is reported idle once the allowance is used up.
	seedSession(t, "s2")
	got := answer(t, waitInBackground(t, context.Background(), "s2", WaitOptions{StartWithin: 10 * testPoll}))
	if got.err != nil || got.result.State != AgentIdle {
		t.Fatalf("never started: got %+v, err %v", got.result, got.err)
	}
}
