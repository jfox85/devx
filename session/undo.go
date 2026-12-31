package session

import "time"

// UndoState is what a one-click filing action replaced, kept briefly so the
// owner can take the click back. It is a snapshot of presentation state only.
type UndoState struct {
	// DoneAt identifies the filing an undo belongs to; zero for a dismissal.
	DoneAt       time.Time
	Pinned       bool
	SnoozedUntil time.Time
	SnoozedSince time.Time
	// LastTurnAt is the agent's last turn start when the action was taken; a
	// later one means the agent has acted since.
	LastTurnAt time.Time
	Attention  attentionSnapshot
	// Changed is false when the action found nothing to change, so there is
	// nothing to undo.
	Changed bool
	// snoozedTo and snoozedAt identify the snooze an undo belongs to.
	snoozedTo, snoozedAt time.Time
	// after is the flag a dismissal left showing: none, or a review request
	// the dismissed flag had covered.
	after attentionSnapshot
}

type attentionSnapshot struct {
	Flag   bool
	Reason string
	Source string
	Kind   string
	KindAt time.Time
	Time   time.Time
	SeenAt time.Time
	Held   *HeldAttention
}

func snapshotAttention(s *Session) attentionSnapshot {
	return attentionSnapshot{
		Flag: s.AttentionFlag, Reason: s.AttentionReason, Source: s.AttentionSource,
		Kind: s.AttentionKind, KindAt: s.AttentionKindAt, Time: s.AttentionTime, SeenAt: s.AttentionSeenAt,
		Held: s.HeldReview,
	}
}

func (a attentionSnapshot) restore(s *Session) {
	s.AttentionFlag, s.AttentionReason, s.AttentionSource = a.Flag, a.Reason, a.Source
	s.AttentionKind, s.AttentionKindAt, s.AttentionTime, s.AttentionSeenAt = a.Kind, a.KindAt, a.Time, a.SeenAt
	s.HeldReview = a.Held
}

// sameFlag reports whether two snapshots show the same flag (or both none).
func (a attentionSnapshot) sameFlag(b attentionSnapshot) bool {
	if !a.Flag || !b.Flag {
		return a.Flag == b.Flag
	}
	return a.Reason == b.Reason && a.Kind == b.Kind && a.Time.Equal(b.Time)
}

// FileDone files a session as Done, like SetDone, and returns what that
// replaced: the pin, the snooze and any open flag.
func FileDone(sessionName string) (UndoState, error) {
	return SessionRef{Name: sessionName}.FileDone()
}

func (ref SessionRef) FileDone() (UndoState, error) {
	var undo UndoState
	err := ref.update(func(s *Session) {
		// A filing that a newer flag or turn overrode shows as open, so it
		// can be filed again.
		if !s.EffectiveDoneAt().IsZero() {
			return
		}
		undo = UndoState{Pinned: s.Pinned, SnoozedUntil: s.SnoozedUntil, SnoozedSince: s.SnoozedSince, LastTurnAt: s.LastTurnAt, Attention: snapshotAttention(s), Changed: true}
		// A filing by hand has no automatic reason; one left from an earlier,
		// since reopened, automatic filing would be wrong.
		s.DoneReason = ""
		s.markDone(time.Now())
		undo.DoneAt = s.DoneAt
	})
	return undo, err
}

// UndoDone reopens a session filed by FileDone and puts back what filing
// cleared. It does nothing, and reports false, when the session has moved on:
// reopened, filed again, or flagged since.
func UndoDone(sessionName string, undo UndoState) (bool, error) {
	return SessionRef{Name: sessionName}.UndoDone(undo)
}

func (ref SessionRef) UndoDone(undo UndoState) (bool, error) {
	restored := false
	err := ref.update(func(s *Session) {
		if !undo.Changed || undo.DoneAt.IsZero() || !s.DoneAt.Equal(undo.DoneAt) || s.AttentionFlag {
			return
		}
		s.DoneAt = time.Time{}
		// Put back the pin filing removed, keeping one set since. The working
		// mark is not restored: filing never cleared it, so the session's own
		// record of its agent is already right.
		s.Pinned = s.Pinned || undo.Pinned
		s.SnoozedUntil, s.SnoozedSince = undo.SnoozedUntil, undo.SnoozedSince
		undo.Attention.restore(s)
		restored = true
	})
	return restored, err
}

// DismissAttention clears a session's flag at the owner's request and returns
// it so the dismissal can be undone. Dismissing is not activity in the session.
func DismissAttention(sessionName string) (UndoState, error) {
	return SessionRef{Name: sessionName}.DismissAttention()
}

func (ref SessionRef) DismissAttention() (UndoState, error) {
	var undo UndoState
	err := ref.update(func(s *Session) {
		if !s.AttentionFlag {
			return
		}
		undo = UndoState{LastTurnAt: s.LastTurnAt, Attention: snapshotAttention(s), Changed: true}
		s.ResetAttention()
		undo.after = snapshotAttention(s)
	})
	return undo, err
}

// UndoDismiss puts a dismissed flag back. It does nothing, and reports false,
// when a newer flag arrived, the agent started another turn, or the session
// was filed Done in the meantime.
func UndoDismiss(sessionName string, undo UndoState) (bool, error) {
	return SessionRef{Name: sessionName}.UndoDismiss(undo)
}

func (ref SessionRef) UndoDismiss(undo UndoState) (bool, error) {
	restored := false
	err := ref.update(func(s *Session) {
		// The flag showing now must be what the dismissal left: nothing, or
		// the review request it uncovered.
		if !undo.Changed || !undo.Attention.Flag || !snapshotAttention(s).sameFlag(undo.after) ||
			!s.EffectiveDoneAt().IsZero() || s.LastTurnAt.After(undo.LastTurnAt) {
			return
		}
		undo.Attention.restore(s)
		restored = true
	})
	return restored, err
}
