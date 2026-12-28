package session

import (
	"errors"
	"fmt"
	"time"
)

// MaxSnooze is the longest a session can be snoozed.
const MaxSnooze = 366 * 24 * time.Hour

// ErrInvalidSnooze marks a snooze time that cannot be used.
var ErrInvalidSnooze = errors.New("invalid snooze time")

// SnoozedAt reports whether the session is snoozed at the given time. A
// question, permission request or error raised after the snooze was set ends
// it, even when the build that raised it left the snooze in place. One that
// was already open when the owner snoozed stays hidden: that was their choice.
func (s *Session) SnoozedAt(now time.Time) bool {
	if s == nil || s.SnoozedUntil.IsZero() || !s.SnoozedUntil.After(now) {
		return false
	}
	return !(s.AttentionFlag && attentionWakes(s.EffectiveAttentionKind()) && s.AttentionTime.After(s.SnoozedSince))
}

// endSnooze clears the snooze.
func (s *Session) endSnooze() {
	s.SnoozedUntil = time.Time{}
	s.SnoozedSince = time.Time{}
}

// attentionWakes reports whether a flag of this kind ends a snooze: the agent
// is blocked on the owner or has failed. A finished turn, a new artifact or a
// review request is kept for when the snooze ends.
func attentionWakes(kind string) bool {
	return kind == AttentionKindQuestion || kind == AttentionKindPermission || kind == AttentionKindError
}

// Snooze hides a session from the main list until the given time. It is a
// filing decision, not activity, so UpdatedAt is left alone. Snoozing a Done
// session reopens it, since it is now due to come back.
func Snooze(sessionName string, until time.Time) error {
	_, err := SnoozeUndoable(sessionName, until)
	return err
}

// SnoozeUndoable snoozes like Snooze and returns what it replaced: an earlier
// snooze and a Done filing.
func SnoozeUndoable(sessionName string, until time.Time) (UndoState, error) {
	return SessionRef{Name: sessionName}.SnoozeUndoable(until)
}

func (ref SessionRef) SnoozeUndoable(until time.Time) (UndoState, error) {
	now := time.Now()
	if !until.After(now) {
		return UndoState{}, fmt.Errorf("%w: it must be in the future", ErrInvalidSnooze)
	}
	if until.After(now.Add(MaxSnooze)) {
		return UndoState{}, fmt.Errorf("%w: it must be within a year", ErrInvalidSnooze)
	}
	var undo UndoState
	err := ref.update(func(s *Session) {
		undo = UndoState{DoneAt: s.DoneAt, SnoozedUntil: s.SnoozedUntil, SnoozedSince: s.SnoozedSince, LastTurnAt: s.LastTurnAt, Changed: true}
		s.SnoozedUntil = until
		s.SnoozedSince = now
		s.DoneAt = time.Time{}
		undo.snoozedTo, undo.snoozedAt = until, now
	})
	return undo, err
}

// UndoSnooze takes back the snooze that produced undo, restoring an earlier
// snooze and a Done filing. It does nothing, and reports false, when the
// session was woken, snoozed again, filed or prompted in the meantime.
func UndoSnooze(sessionName string, undo UndoState) (bool, error) {
	return SessionRef{Name: sessionName}.UndoSnooze(undo)
}

func (ref SessionRef) UndoSnooze(undo UndoState) (bool, error) {
	restored := false
	err := ref.updateIf(func(s *Session) bool {
		if !undo.Changed || !s.SnoozedUntil.Equal(undo.snoozedTo) || !s.SnoozedSince.Equal(undo.snoozedAt) ||
			!s.DoneAt.IsZero() || s.LastTurnAt.After(undo.LastTurnAt) {
			return false
		}
		s.SnoozedUntil, s.SnoozedSince = undo.SnoozedUntil, undo.SnoozedSince
		// A session flagged since the snooze is not filed Done again
		// underneath that flag; only the snooze is taken back.
		if !(s.AttentionFlag && s.AttentionTime.After(undo.snoozedAt)) {
			s.DoneAt = undo.DoneAt
		}
		restored = true
		return true
	})
	return restored, err
}

// Wake ends a session's snooze.
func Wake(sessionName string) error {
	return SessionRef{Name: sessionName}.Wake()
}

func (ref SessionRef) Wake() error {
	return ref.updateIf(func(s *Session) bool {
		if s.SnoozedUntil.IsZero() {
			return false
		}
		s.endSnooze()
		s.ReturnedAt = time.Now()
		return true
	})
}
