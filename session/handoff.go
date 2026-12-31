package session

import "strings"

// handoffReason starts the attention reason of a session with a handoff
// waiting for the owner. The web sidebar looks for it too (sessionOrdering.js).
const handoffReason = "Handoff ready: "

// handoffSource is the attention source of a handoff's flag. A handoff goes
// in front of another review request, which comes back once it is started.
const handoffSource = "handoff"

// FlagHandoff asks the owner to review a handoff an agent wrote. It is a
// review request: it waits until dealt with, and does not end the agent's
// turn, because the agent that wrote it carries on with its own work.
func FlagHandoff(sessionName, title string) error {
	_, err := FlagAttention(sessionName, handoffReason+title, handoffSource, AttentionKindReview)
	return err
}

// ResolveHandoffFlag updates the flag after a handoff was started: it moves
// on to the handoff titled next, or clears when next is empty. Flags about
// anything else are left alone, and a flag the owner dismissed stays gone.
func ResolveHandoffFlag(sessionName, next string) error {
	return updateSessionQuietlyIf(sessionName, func(s *Session) bool {
		for held := s.HeldReview; held != nil; held = held.Behind {
			if held.Source != handoffSource {
				continue
			}
			if next == "" {
				s.HeldReview = s.HeldReview.without(true)
			} else {
				held.Reason = handoffReason + next
			}
			return true
		}
		if s.EffectiveAttentionKind() != AttentionKindReview || !strings.HasPrefix(s.AttentionReason, handoffReason) {
			return false
		}
		if next == "" {
			s.ResetAttention()
		} else {
			s.AttentionReason = handoffReason + next
		}
		return true
	})
}

// ClearStartModel records that used's start model and effort have been used. A session
// made again under the same name since then keeps its own.
func ClearStartModel(used *Session) error {
	return updateSessionQuietlyIf(used.Name, func(s *Session) bool {
		if s.StartModel == "" || s.InstanceID != used.InstanceID {
			return false
		}
		s.StartModel, s.StartEffort = "", ""
		return true
	})
}
