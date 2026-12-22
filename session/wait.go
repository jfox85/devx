package session

import (
	"context"
	"fmt"
	"time"
)

// WaitOptions tunes WaitForAgent.
type WaitOptions struct {
	// Poll is how often the session record is checked. Zero means one second.
	Poll time.Duration
	// StartWithin gives an agent that is not working yet this long to start
	// its turn, for a wait that begins right after a prompt was sent. Until
	// it runs out, only a turn or flag newer than the wait counts; what the
	// turn before left behind does not. Zero means an agent that is not
	// working ends the wait at once.
	StartWithin time.Duration
}

// WaitResult is what the agent was doing when the wait ended.
type WaitResult struct {
	Name   string `json:"name"`
	State  string `json:"state"`
	Kind   string `json:"kind,omitempty"`
	Reason string `json:"reason,omitempty"`
	// Ended is true when this is how a turn ended (or, with no StartWithin,
	// what the agent was doing when asked). It is false when the wait was cut
	// short, or the agent never started a turn within StartWithin; the state
	// is then only the last one seen.
	Ended bool `json:"ended"`
}

func waitResult(name string, s *Session) WaitResult {
	result := WaitResult{Name: name, State: s.AgentState()}
	if s.AttentionFlag {
		result.Kind = s.EffectiveAttentionKind()
		result.Reason = s.AttentionReason
	}
	return result
}

// WaitForAgent blocks until the session's agent is no longer working, then
// reports how its turn ended. When ctx ends first it returns the state last
// seen together with ctx's error.
//
// It reads the session record on a timer rather than watching the file: the
// record is rewritten by rename, which file watchers handle differently on
// each platform, and a coordinating agent does not need sub-second answers.
func WaitForAgent(ctx context.Context, name string, opts WaitOptions) (WaitResult, error) {
	poll := opts.Poll
	if poll <= 0 {
		poll = time.Second
	}
	ticker := time.NewTicker(poll)
	defer ticker.Stop()
	began := time.Now()
	startBy := began.Add(opts.StartWithin)
	started := false
	for {
		store, err := LoadSessions()
		if err != nil {
			return WaitResult{}, fmt.Errorf("failed to load sessions: %w", err)
		}
		sess, ok := store.GetSession(name)
		if !ok {
			return WaitResult{}, fmt.Errorf("%w: %s", ErrSessionNotFound, name)
		}
		result := waitResult(name, sess)
		// A turn or flag newer than the wait belongs to the turn being waited
		// for, even when it started and ended between two looks.
		// A note or review request raised meanwhile is not how a turn ended.
		fresh := sess.LastTurnAt.After(began) ||
			(sess.AttentionFlag && sess.AttentionTime.After(began) && attentionEndsTurn(sess.EffectiveAttentionKind()))
		switch {
		case result.State == AgentWorking:
			started = true
		case started || fresh || opts.StartWithin <= 0:
			result.Ended = true
			return result, nil
		case !time.Now().Before(startBy):
			// No turn started in time. The state is what was there before.
			return result, nil
		}
		select {
		case <-ctx.Done():
			return result, ctx.Err()
		case <-ticker.C:
		}
	}
}
