package session

// What a session's agent is doing, worked out from its working mark and flag.
const (
	// AgentWorking: a turn is running.
	AgentWorking = "working"
	// AgentBlocked: the agent asked a question or needs a permission.
	AgentBlocked = "blocked"
	// AgentFailed: the turn ended in an error.
	AgentFailed = "failed"
	// AgentFinished: the turn ended and nobody has looked at it yet.
	AgentFinished = "finished"
	// AgentIdle: nothing is running and nothing is waiting.
	AgentIdle = "idle"
)

// AgentState reports what the session's agent is doing. Flags that are not
// about the agent's turn (a new artifact, a review request) do not change it.
func (s *Session) AgentState() string {
	if s == nil {
		return AgentIdle
	}
	if !s.EffectiveWorkingSince().IsZero() {
		return AgentWorking
	}
	if !s.AttentionFlag {
		return AgentIdle
	}
	switch s.EffectiveAttentionKind() {
	case AttentionKindQuestion, AttentionKindPermission:
		return AgentBlocked
	case AttentionKindError:
		return AgentFailed
	case AttentionKindTurnFinished:
		return AgentFinished
	}
	return AgentIdle
}
