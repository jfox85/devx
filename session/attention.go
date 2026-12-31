package session

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Attention kinds say why a session wants its owner. The sidebar uses them to
// decide where a session sits and whether opening it is enough to clear it.
const (
	AttentionKindTurnFinished = "turn_finished"
	AttentionKindQuestion     = "question"
	AttentionKindPermission   = "permission"
	AttentionKindError        = "error"
	AttentionKindArtifact     = "artifact"
	// AttentionKindReview asks the owner to decide what happens to a session,
	// for example one whose PR merged with files left behind. It is about the
	// session, not the agent's turn, so a new turn does not clear it.
	AttentionKindReview = "review"
	AttentionKindManual = "manual"
)

// IsValidAttentionKind reports whether kind is one DevX understands.
func IsValidAttentionKind(kind string) bool {
	switch kind {
	case AttentionKindTurnFinished, AttentionKindQuestion, AttentionKindPermission,
		AttentionKindError, AttentionKindArtifact, AttentionKindReview, AttentionKindManual:
		return true
	}
	return false
}

// InferAttentionKind derives a kind from the free-text reason and source that
// hooks already send, so integrations written before kinds existed still sort
// into the right place.
func InferAttentionKind(reason, source string) string {
	text := strings.ToLower(strings.TrimSpace(reason))
	// Only the exact phrases hooks send are read as a kind. Free text such as
	// "check the unfinished migration" stays a plain manual flag.
	switch {
	case source == "artifact" || strings.HasPrefix(text, "new artifact"):
		return AttentionKindArtifact
	case strings.HasSuffix(text, " needs your permission"):
		return AttentionKindPermission
	case strings.HasSuffix(text, " has a question for you"):
		return AttentionKindQuestion
	case strings.HasSuffix(text, " stopped with an error"):
		return AttentionKindError
	case strings.HasSuffix(text, " is waiting for your input") || text == "claude done" || piTaskFinished.MatchString(text):
		return AttentionKindTurnFinished
	}
	return AttentionKindManual
}

// piTaskFinished is the reason the Pi task bridge sends when a task ends.
// Bridges already installed send it without a kind.
var piTaskFinished = regexp.MustCompile(`^pi task \S+ finished$`)

// attentionReplaces reports whether a new flag of kind takes the place of an
// existing one. A question, permission request or review stays until it is
// answered, so a finished turn, a new artifact or a manual flag does not
// replace it; newer news that the agent is blocked or has failed does. A
// finished turn does replace a permission request: an agent cannot finish a
// turn while it is still waiting to be allowed something.
func attentionReplaces(existing, kind string) bool {
	switch {
	case !attentionWaitsForAnswer(existing), attentionWakes(kind):
		return true
	case existing == AttentionKindReview && kind == AttentionKindReview:
		return true
	case existing == AttentionKindPermission && kind == AttentionKindTurnFinished:
		return true
	}
	return false
}

// EffectiveAttentionKind returns the session's attention kind, inferring it
// for flags written before kinds were stored. It is empty when not flagged.
func (s *Session) EffectiveAttentionKind() string {
	if s == nil || !s.AttentionFlag {
		return ""
	}
	if IsValidAttentionKind(s.AttentionKind) && s.AttentionKindAt.Equal(s.AttentionTime) {
		return s.AttentionKind
	}
	return InferAttentionKind(s.AttentionReason, s.AttentionSource)
}

// AttentionSeen reports whether the owner has opened the session since the
// current flag was set.
func (s *Session) AttentionSeen() bool {
	return s != nil && s.AttentionFlag && !s.AttentionSeenAt.IsZero() && !s.AttentionSeenAt.Before(s.AttentionTime)
}

// EffectiveWorkingSince returns when the agent's current turn started, or the
// zero time if it is not working. A flag that ends the turn and is at least as
// new as the working mark wins, so a flag set by a build that does not know
// about working state still ends it.
func (s *Session) EffectiveWorkingSince() time.Time {
	if s == nil || s.WorkingSince.IsZero() {
		return time.Time{}
	}
	if s.AttentionFlag && attentionEndsTurn(s.EffectiveAttentionKind()) && !s.AttentionTime.Before(s.WorkingSince) {
		return time.Time{}
	}
	return s.WorkingSince
}

// attentionWaitsForAnswer reports whether a flag of this kind stays until the
// owner answers or dismisses it. Looking at the session only marks it seen.
func attentionWaitsForAnswer(kind string) bool {
	return kind == AttentionKindQuestion || kind == AttentionKindPermission || kind == AttentionKindReview
}

// attentionEndsTurn reports whether a flag of this kind means the agent has
// stopped and is no longer working.
func attentionEndsTurn(kind string) bool {
	switch kind {
	case AttentionKindTurnFinished, AttentionKindQuestion, AttentionKindPermission, AttentionKindError:
		return true
	}
	return false
}

// ResetAttention clears the flag and everything recorded about it. A flag that
// ended the agent's turn hides an older working mark (see
// EffectiveWorkingSince); clearing that flag drops the mark too, so a turn
// ended by a build that does not record working state cannot show as running
// again.
func (s *Session) ResetAttention() {
	if s.AttentionFlag && !s.WorkingSince.IsZero() && attentionEndsTurn(s.EffectiveAttentionKind()) && !s.AttentionTime.Before(s.WorkingSince) {
		s.WorkingSince = time.Time{}
	}
	s.AttentionFlag = false
	s.AttentionReason = ""
	s.AttentionSource = ""
	s.AttentionKind = ""
	s.AttentionKindAt = time.Time{}
	s.AttentionTime = time.Time{}
	s.AttentionSeenAt = time.Time{}
	// A review request the cleared flag had covered is still open.
	if held := s.HeldReview; held != nil {
		s.HeldReview = held.Behind
		s.AttentionFlag = true
		s.AttentionReason, s.AttentionSource = held.Reason, held.Source
		s.AttentionKind = AttentionKindReview
		s.AttentionTime, s.AttentionKindAt = held.Time, held.Time
		s.AttentionSeenAt = held.SeenAt
	}
}

// holdReview keeps a review request behind the flag being shown. A handoff
// and another review are different requests, so one of each can wait.
func (s *Session) holdReview(item HeldAttention) {
	item.Behind = s.HeldReview.without(item.Source == handoffSource)
	s.HeldReview = &item
}

// without returns the held requests minus those of one sort.
func (h *HeldAttention) without(handoff bool) *HeldAttention {
	if h == nil {
		return nil
	}
	rest := h.Behind.without(handoff)
	if (h.Source == handoffSource) == handoff {
		return rest
	}
	kept := *h
	kept.Behind = rest
	return &kept
}

// SetAttention flags a session with an explicit kind. An empty kind is
// inferred from the reason and source. A flag reopens a Done session, and a
// flag that ends the agent's turn also ends its working state.
func SetAttention(sessionName, reason, source, kind string) error {
	_, err := FlagAttention(sessionName, reason, source, kind)
	return err
}

// FlagAttention is SetAttention that also reports whether the flag was
// recorded. It is not when the session is already waiting on something that
// this kind of flag must not replace (see attentionReplaces).
func FlagAttention(sessionName, reason, source, kind string) (applied bool, err error) {
	return SessionRef{Name: sessionName}.flagAttention(reason, source, kind, false)
}

// FlagAttentionUnlessDone is FlagAttention for news that must not reopen a
// session the owner has filed.
func (ref SessionRef) FlagAttentionUnlessDone(reason, source, kind string) (applied bool, err error) {
	return ref.flagAttention(reason, source, kind, true)
}

func (ref SessionRef) flagAttention(reason, source, kind string, keepDone bool) (applied bool, err error) {
	sessionName := ref.Name
	if kind == "" {
		kind = InferAttentionKind(reason, source)
	}
	if !IsValidAttentionKind(kind) {
		return false, fmt.Errorf("unknown attention kind %q", kind)
	}
	err = ref.updateIf(func(s *Session) bool {
		if keepDone && !s.EffectiveDoneAt().IsZero() {
			return false
		}
		changed := false
		if !s.DoneAt.IsZero() {
			s.DoneAt = time.Time{}
			changed = true
		}
		if attentionWakes(kind) && !s.CloseRequestedAt.IsZero() {
			// The agent is blocked or failed, so it is not done after all.
			s.CloseRequestedAt = time.Time{}
			changed = true
		}
		if attentionEndsTurn(kind) && !s.WorkingSince.IsZero() {
			s.WorkingSince = time.Time{}
			changed = true
		}
		now := time.Now()
		existing := s.EffectiveAttentionKind()
		switch {
		case kind == AttentionKindReview && (existing == AttentionKindQuestion || existing == AttentionKindPermission || existing == AttentionKindError):
			// The agent is blocked on something more urgent. Keep the review
			// request behind it; it shows once that is answered.
			s.holdReview(HeldAttention{Reason: reason, Source: source, Time: now})
			applied = true
			return true
		case !attentionReplaces(existing, kind):
			// Not recorded, so not activity either: UpdatedAt is left alone.
			return changed
		case existing == AttentionKindReview && (kind != AttentionKindReview || (source == handoffSource) != (s.AttentionSource == handoffSource)):
			s.holdReview(HeldAttention{Reason: s.AttentionReason, Source: s.AttentionSource, Time: s.AttentionTime, SeenAt: s.AttentionSeenAt})
		}
		if kind == AttentionKindReview {
			// This one replaces an older request of its own sort.
			s.HeldReview = s.HeldReview.without(source == handoffSource)
		}
		s.AttentionFlag = true
		s.AttentionReason = reason
		s.AttentionSource = source
		s.AttentionKind = kind
		s.AttentionTime = now
		s.AttentionKindAt = now
		s.AttentionSeenAt = time.Time{}
		if attentionWakes(kind) {
			s.endSnooze()
		}
		// Asking for a decision about a session is not activity in it. Leaving
		// UpdatedAt alone keeps an idle session idle for cleanup.
		if kind != AttentionKindReview {
			s.UpdatedAt = now
		}
		applied = true
		return true
	})
	if errors.Is(err, ErrSessionNotFound) {
		return false, fmt.Errorf("session '%s' not found: %w", sessionName, ErrSessionNotFound)
	}
	return applied, err
}

// AcknowledgeAttention records that the owner looked at a flagged session.
// A question or permission request stays flagged and is marked seen; every
// other kind is cleared. It reports whether the session is still flagged.
func AcknowledgeAttention(sessionName string) (stillFlagged bool, err error) {
	return SessionRef{Name: sessionName}.AcknowledgeAttention(time.Time{})
}

// AcknowledgeAttention leaves a newer flag alone if the directory was stale.
// A zero timestamp is reserved for the local, unconditional open operation.
func (ref SessionRef) AcknowledgeAttention(expected time.Time) (stillFlagged bool, err error) {
	err = ref.update(func(s *Session) {
		if !expected.IsZero() && !s.AttentionTime.Equal(expected) {
			stillFlagged = s.AttentionFlag
			return
		}
		if !s.AttentionFlag {
			return
		}
		if attentionWaitsForAnswer(s.EffectiveAttentionKind()) {
			if !s.AttentionSeen() {
				s.AttentionSeenAt = time.Now()
			}
			stillFlagged = true
			return
		}
		s.ResetAttention()
		// Clearing an error can uncover a review request it had covered.
		stillFlagged = s.AttentionFlag
	})
	return stillFlagged, err
}

// SetAgentWorking records that the session's agent started or stopped a turn.
// Starting a turn answers whatever the agent was waiting on, so it clears the
// agent's own flags (not artifact or manual ones) and reopens a Done session.
func SetAgentWorking(sessionName string, working bool) error {
	store, err := LoadSessions()
	if err != nil {
		return fmt.Errorf("failed to load sessions: %w", err)
	}
	if _, exists := store.GetSession(sessionName); !exists {
		return fmt.Errorf("session '%s' not found", sessionName)
	}
	if !working {
		return clearWorking(sessionName)
	}
	return store.UpdateSession(sessionName, func(s *Session) {
		// Clear the old flag before recording the new turn, so the flag's end
		// of the previous turn is not mistaken for the end of this one.
		if s.AttentionFlag && attentionEndsTurn(s.EffectiveAttentionKind()) {
			s.ResetAttention()
		}
		s.WorkingSince = time.Now()
		s.LastTurnAt = s.WorkingSince
		s.DoneAt = time.Time{}
		s.endSnooze()
	})
}

// clearWorking records that the agent stopped. Stopping is not activity: an
// agent that restarts, reloads or exits must not reset the session's idle
// clock, so this leaves UpdatedAt alone and writes nothing when the session
// was not working.
func clearWorking(sessionName string) error {
	// Decided under the lock: a turn start written by another process just
	// before this call must not be missed.
	return updateSessionQuietlyIf(sessionName, func(s *Session) bool {
		if s.WorkingSince.IsZero() {
			return false
		}
		s.WorkingSince = time.Time{}
		return true
	})
}

// SetAgentWorkingKeepingFlag records the working state without touching the
// attention flag, for integrations that clear only the flags they own.
func SetAgentWorkingKeepingFlag(sessionName string, working bool) error {
	store, err := LoadSessions()
	if err != nil {
		return fmt.Errorf("failed to load sessions: %w", err)
	}
	if _, exists := store.GetSession(sessionName); !exists {
		return fmt.Errorf("session '%s' not found", sessionName)
	}
	if !working {
		return clearWorking(sessionName)
	}
	return NoteTurnStarted(sessionName, time.Now())
}

// NoteTurnStarted records that a turn began at the given time, keeping any
// later start already recorded. Passing the time the prompt was handed over,
// rather than the time of this call, means a turn that has already finished
// and flagged the session is not shown as still running.
func NoteTurnStarted(sessionName string, at time.Time) error {
	store, err := LoadSessions()
	if err != nil {
		return fmt.Errorf("failed to load sessions: %w", err)
	}
	return store.UpdateSession(sessionName, func(s *Session) {
		if s.WorkingSince.Before(at) {
			s.WorkingSince = at
		}
		if s.LastTurnAt.Before(at) {
			s.LastTurnAt = at
		}
		s.DoneAt = time.Time{}
		s.endSnooze()
	})
}

// SetDone marks a session Done or reopens it. Done is a filing decision, not
// activity: it leaves UpdatedAt alone, keeps the worktree, branch and tmux
// session, and unpins the session so it leaves the main list. Filing a session
// closes whatever it was waiting on, including an unanswered question.
func SetDone(sessionName string, done bool) error {
	return SessionRef{Name: sessionName}.SetDone(done)
}

func (ref SessionRef) SetDone(done bool) error {
	return ref.update(func(s *Session) {
		s.DoneReason = ""
		if !done {
			s.DoneAt = time.Time{}
			s.ReturnedAt = time.Now()
			return
		}
		s.markDone(time.Now())
	})
}

// markDone files the session at the given time, keeping an earlier filing
// time. Filing is about the list, not the agent: a turn that is still running
// keeps its working mark, so `devx session wait` still tells the truth.
func (s *Session) markDone(at time.Time) {
	// A filing that a newer flag or turn has overridden no longer counts
	// (see EffectiveDoneAt); this is a new one.
	if s.EffectiveDoneAt().IsZero() {
		s.DoneAt = at
	}
	s.Pinned = false
	s.endSnooze()
	working := s.EffectiveWorkingSince()
	s.HeldReview = nil
	s.ResetAttention()
	s.WorkingSince = working
}

// EffectiveDoneAt is when the session was filed Done, or zero when a flag or a
// turn is newer than the filing. A build that does not know about Done leaves
// done_at in place when it flags a session; this still reopens it.
func (s *Session) EffectiveDoneAt() time.Time {
	if s == nil || s.DoneAt.IsZero() {
		return time.Time{}
	}
	if (s.AttentionFlag && s.AttentionTime.After(s.DoneAt)) || s.LastTurnAt.After(s.DoneAt) || s.WorkingSince.After(s.DoneAt) {
		return time.Time{}
	}
	return s.DoneAt
}

// updateSessionQuietly applies fn under the sessions lock without touching
// UpdatedAt, for presentation state that must not count as session activity.
func updateSessionQuietly(sessionName string, fn func(*Session)) error {
	return updateSessionQuietlyIf(sessionName, func(s *Session) bool { fn(s); return true })
}

// updateSessionQuietlyIf is updateSessionQuietly for a change that may turn
// out to be unnecessary: fn reports whether it changed anything, and the store
// is written only then.
func updateSessionQuietlyIf(sessionName string, fn func(*Session) bool) error {
	return SessionRef{Name: sessionName}.updateIf(fn)
}

// SessionRef checks the worker's instance under the same file lock as the
// write. Local callers may omit InstanceID to address a session by name.
type SessionRef struct{ Name, InstanceID string }

func (ref SessionRef) SetDisplayName(label string) error {
	if !IsValidDisplayName(label) {
		return fmt.Errorf("invalid display name")
	}
	return ref.update(func(s *Session) { s.DisplayName = label })
}
func (ref SessionRef) SetPin(pin bool) error {
	return ref.update(func(s *Session) { s.Pinned = pin })
}
func (ref SessionRef) update(fn func(*Session)) error {
	return ref.updateIf(func(s *Session) bool { fn(s); return true })
}
func (ref SessionRef) updateIf(fn func(*Session) bool) error {
	sessionName := ref.Name
	return withSessionsLock(func() error {
		fresh, err := loadSessionsUnlocked()
		if err != nil {
			return err
		}
		sess, exists := fresh.Sessions[sessionName]
		if !exists || sess == nil || (ref.InstanceID != "" && (sess.InstanceID != ref.InstanceID || sess.IsLocalOnly())) {
			return fmt.Errorf("%w: %s", ErrSessionNotFound, sessionName)
		}
		if !fn(sess) {
			return nil
		}
		return fresh.writeStoreAtomic()
	})
}
