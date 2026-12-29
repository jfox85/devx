// Package piagent manages Pi coding-agent sessions that DevX launches on
// behalf of a local MCP client while keeping them visible to, and
// controllable by, the human.
//
// Design (see docs/pi-mcp.md for the full write-up):
//
//   - Each managed agent is one interactive Pi TUI running in a dedicated tmux
//     window of a normal DevX session. There is no hidden headless process: the
//     pane a human attaches to is the process that receives remote prompts.
//   - A bridge extension (bridge/devx-bridge.ts) loaded into that Pi process
//     delivers queued dispatches with pi.sendUserMessage and reports results. It
//     never goes through tmux keystrokes, so prompts are never typed into a shell
//     or a human's half-written input.
//   - A lease in agent.json decides who drives the agent. Human input in the TUI,
//     or an explicit takeover, moves the lease to the human; queued remote
//     dispatches then wait until a human releases control.
//   - All shared state changes happen under one per-agent lock that the Go side
//     and the Node bridge both honor.
package piagent

import "time"

// Lease holders.
const (
	LeaseManaged = "managed"
	LeaseHuman   = "human"
)

// Task states exposed to MCP clients.
const (
	TaskWaiting   = "waiting"   // accepted, not yet delivered to Pi
	TaskRunning   = "running"   // delivered to Pi; turn in progress
	TaskCompleted = "completed" // Pi settled with a normal stop
	TaskFailed    = "failed"    // Pi settled with an error
	TaskCancelled = "cancelled" // cancelled before delivery, or aborted
	TaskUnknown   = "unknown"   // delivered, but the Pi process that held it is gone
)

// Waiting reasons explain why a waiting task has not been delivered.
const (
	WaitHumanControl = "human_control"
	WaitBusy         = "busy"
	WaitQueued       = "queued_behind_other_task"
	WaitBridgeOnline = "bridge_starting_or_offline"
	WaitBindingStale = "pane_binding_stale"
	WaitDelivering   = "pending_delivery" // eligible; the bridge picks it up on its next tick
)

// Agent states.
const (
	AgentIdle        = "idle"
	AgentRunning     = "running"
	AgentHuman       = "human_control"
	AgentUnknown     = "unknown"
	AgentStaleBind   = "binding_stale"
	AgentPaneExited  = "pane_exited"
	AgentNotLaunched = "not_launched"
	AgentRetired     = "retired"
	// AgentAdoptedPending: an existing human Pi was adopted but is still the
	// original process without the DevX bridge; a relaunch (same Pi session)
	// is needed before tasks can be delivered.
	AgentAdoptedPending = "adopted_pending_relaunch"
)

const (
	// MaxPromptBytes bounds a dispatched prompt.
	MaxPromptBytes = 64 << 10
	// MaxExcerptBytes bounds result excerpts in status/send responses.
	MaxExcerptBytes = 4 << 10
	// MaxProgressExcerptBytes bounds the mid-task progress excerpt (latest
	// assistant message) in status responses and progress events.
	MaxProgressExcerptBytes = 500
	// MaxProgressToolBytes bounds the reported last tool name.
	MaxProgressToolBytes = 128
	// MaxResultChunk bounds one cursor read of a full result.
	MaxResultChunk = 16 << 10
	// MaxEventsPage bounds one page of events.
	MaxEventsPage = 200
	// BridgeStaleAfter is how old a bridge heartbeat may be before the
	// bridge is considered offline.
	BridgeStaleAfter = 5 * time.Second
)

// Lease records who currently drives an agent. Generation increments on every
// change so clients can detect that control moved underneath them.
type Lease struct {
	Holder     string    `json:"holder"`
	Generation int64     `json:"generation"`
	Since      time.Time `json:"since"`
	Reason     string    `json:"reason,omitempty"`
	By         string    `json:"by,omitempty"`
}

// Binding is the exact tmux location of the agent's Pi process.
type Binding struct {
	TmuxSession string `json:"tmux_session"`
	WindowID    string `json:"window_id"`
	PaneID      string `json:"pane_id"`
}

// Agent is the durable record for one managed Pi session.
type Agent struct {
	ID          string    `json:"id"`
	DevxSession string    `json:"devx_session"`
	Project     string    `json:"project,omitempty"`
	Worktree    string    `json:"worktree"`
	PiSessionID string    `json:"pi_session_id"`
	Binding     Binding   `json:"binding"`
	Lease       Lease     `json:"lease"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
	LaunchCount int       `json:"launch_count"`
	LaunchNonce string    `json:"launch_nonce,omitempty"`
	// LastLaunchAt is when the latest launch was recorded (before Pi starts).
	LastLaunchAt time.Time `json:"last_launch_at,omitempty"`
	// PaneLaunched is set once DevX has started Pi in the bound pane (a
	// launch or respawn completed). Until then an adopted agent's pane still
	// runs the human's own command.
	PaneLaunched  bool   `json:"pane_launched,omitempty"`
	CreatedBy     string `json:"created_by,omitempty"`
	StartTaskID   string `json:"start_task_id,omitempty"`
	StartIdemHash string `json:"start_idempotency_hash,omitempty"`
	// RetiredAt is set when the agent's DevX session was removed. A retired
	// agent keeps its records for inspection but accepts no new work.
	RetiredAt *time.Time `json:"retired_at,omitempty"`
	// Adopted marks an agent registered for an existing human-created DevX
	// session and Pi (devx agent adopt) rather than created by Start. Its
	// session is the owner's normal session: DevX never creates windows in
	// it and only ever respawns the exact adopted pane.
	Adopted bool `json:"adopted,omitempty"`
	// SessionInstanceID is the instance id of the exact DevX session record
	// this agent was bound to (at start or adoption, or by the reviewed
	// `devx session instances` migration). A session recreated under the same
	// name has a different id, so the agent is never bound to it implicitly.
	// Empty for agents from before instance ids that were not migrated.
	SessionInstanceID string `json:"session_instance_id,omitempty"`
	// SessionCreatedAt is the bound session record's created_at. It is the
	// identity witness when an older DevX writer dropped the record's
	// instance_id (see session.MatchesBoundInstance): authorization-relevant.
	SessionCreatedAt time.Time `json:"session_created_at,omitempty"`
	// Model is the "provider/model-id" Pi is launched with (--model), or ""
	// for Pi's default. Set from pi_start_task's model; the bridge updates
	// it whenever the session's model changes (pi_send model, /model), so a
	// relaunch resumes on the model the session last used.
	Model string `json:"model,omitempty"`
	// Harness is the agent program this agent runs: HarnessAgy, or "" for Pi
	// (every record from before harnesses could be chosen).
	Harness string `json:"harness,omitempty"`
	// LaunchModel is the model the current Pi process was launched with
	// (--model; "" = Pi's default), stamped by DevX with each launch's
	// nonce. Unlike Model, the bridge never writes it.
	LaunchModel string `json:"launch_model,omitempty"`
}

// HarnessName is the agent's harness, HarnessPi unless recorded otherwise.
func (a *Agent) HarnessName() string { return harnessOrPi(a.Harness) }

// adoptedPaneUnlaunched reports whether a is adopted and its bound pane
// still runs the human's original Pi because DevX has not completed a launch
// in it. A launch attempt that failed before Pi started does not count.
// Records from before PaneLaunched/LastLaunchAt existed carry only
// LaunchCount; for them any launch counts as completed, as it always did.
func (a *Agent) adoptedPaneUnlaunched() bool {
	if !a.Adopted || a.PaneLaunched {
		return false
	}
	legacyLaunched := a.LaunchCount > 0 && a.LastLaunchAt.IsZero()
	return !legacyLaunched
}

// Task is one dispatched prompt.
type Task struct {
	ID              string     `json:"id"`
	AgentID         string     `json:"agent_id"`
	Order           int64      `json:"order"`
	Prompt          string     `json:"prompt"`
	IdempotencyHash string     `json:"idempotency_hash"`
	State           string     `json:"state"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
	DeliveredAt     *time.Time `json:"delivered_at,omitempty"`
	ConfirmedAt     *time.Time `json:"confirmed_at,omitempty"`
	// AcceptedAs is how Pi took the prompt: "turn" (Pi was idle and started
	// a turn for it) or "followUp" (Pi was already busy and queued it
	// internally; the bridge never delivers as steer).
	AcceptedAs string `json:"accepted_as,omitempty"`
	// Model is a model switch requested with this task (pi_send model):
	// the bridge switches the session to it before handing the prompt to
	// Pi, and fails the task instead if the switch fails. "" = no switch.
	Model string `json:"model,omitempty"`
	// AcceptedModel is the model Pi was on when it accepted the prompt
	// (written by bridges with protocol >= BridgeModelProtocol).
	AcceptedModel   string     `json:"accepted_model,omitempty"`
	FinishedAt      *time.Time `json:"finished_at,omitempty"`
	BridgeInstance  string     `json:"bridge_instance,omitempty"`
	LeaseGeneration int64      `json:"lease_generation_at_delivery,omitempty"`
	CancelRequested bool       `json:"cancel_requested,omitempty"`
	// CancelRequestedAt and CancelLeaseGeneration record when, and under
	// which lease generation, a running task's cancellation was requested.
	// The bridge aborts only while the lease is still managed at that same
	// generation; any control change in between withholds the abort.
	CancelRequestedAt     *time.Time `json:"cancel_requested_at,omitempty"`
	CancelLeaseGeneration int64      `json:"cancel_lease_generation,omitempty"`
	// CancelProtocol is the protocol of the bridge holding the task when a
	// running cancellation was requested. 0 means the request predates
	// protocol gating (made by an older DevX against an older bridge).
	CancelProtocol int `json:"cancel_protocol,omitempty"`
	// AbortSentAt is written by the bridge under the lock immediately
	// before it calls ctx.abort() (at most once per task).
	AbortSentAt *time.Time `json:"abort_sent_at,omitempty"`
	// AbortWithheld explains why the bridge refused to abort a requested
	// cancellation (human control, human input, Pi-queued messages).
	AbortWithheld   string `json:"abort_withheld,omitempty"`
	HumanIntervened bool   `json:"human_intervened,omitempty"`
	// Revision increments on every write (Go and bridge). Edits of pending
	// work are compare-and-swap on it.
	Revision int64 `json:"revision,omitempty"`
	// EditKeys holds the idempotency hashes of edits applied to this task
	// (bounded), so a retried edit is recognised as already applied.
	EditKeys []string `json:"edit_keys,omitempty"`
	// Supersedes/SupersededBy link a pending task to its replacement.
	Supersedes   string `json:"supersedes,omitempty"`
	SupersededBy string `json:"superseded_by,omitempty"`
	StopReason   string `json:"stop_reason,omitempty"`
	Error        string `json:"error,omitempty"`
	ResultBytes  int64  `json:"result_bytes,omitempty"`
	Note         string `json:"note,omitempty"`
}

// Delivery phases: where a task is in the hand-off to Pi. They separate
// what DevX did (queued, handed to Pi) from what Pi did (accepted the
// prompt into a turn) and from the outcome.
const (
	PhaseQueued    = "queued"    // in the DevX queue; Pi has not seen it
	PhaseDelivered = "delivered" // handed to Pi; not yet accepted into a turn
	PhaseAccepted  = "accepted"  // Pi accepted it; the turn is in progress
	PhaseFinished  = "finished"  // terminal; see State
)

// Phase reports the task's delivery phase.
func (t *Task) Phase() string {
	switch {
	case t.Terminal():
		return PhaseFinished
	case t.State == TaskWaiting:
		return PhaseQueued
	case t.ConfirmedAt != nil:
		return PhaseAccepted
	}
	return PhaseDelivered
}

// Cancel outcomes reported for a task whose cancellation was requested.
// They distinguish requested (abort_pending), dispatched (abort_sent,
// abort_unconfirmed) and settled outcomes. "Settled" describes Pi's agent
// loop only: DevX does not track subprocesses spawned by tools or
// extensions and makes no claim that their process trees exited.
const (
	CancelBeforeDelivery   = "cancelled_before_delivery"
	CancelBeforeAcceptance = "cancelled_before_acceptance"
	CancelAbortPending     = "abort_pending"     // requested; the bridge has not acted yet
	CancelAbortSent        = "abort_sent"        // ctx.abort() was called; waiting for Pi to settle
	CancelAbortUnconfirmed = "abort_unconfirmed" // abort sent, but Pi has not settled within AbortConfirmAfter
	CancelAborted          = "aborted"           // Pi settled the turn as aborted
	CancelWithheld         = "abort_withheld"    // the bridge refused: see abort_withheld reason
	CancelFinishedFirst    = "finished_before_abort"
	CancelOutcomeUnknown   = "outcome_unknown" // the Pi process holding the turn went away
	// CancelLegacyRequested: a running cancel recorded before protocol
	// gating, held by a bridge that does not report whether it dispatched an
	// abort. Only the eventual settle is observable.
	CancelLegacyRequested = "abort_requested_legacy_bridge"
	CancelSuperseded      = "superseded"
)

// AbortConfirmAfter bounds how long an abort may stay unsettled before it
// is reported as unconfirmed. Nothing is escalated: no keystrokes, no kill.
const AbortConfirmAfter = 30 * time.Second

// CancelOutcome describes what became of a cancellation request, or "" if
// none was made.
func (t *Task) CancelOutcome(now time.Time) string {
	if t.SupersededBy != "" {
		return CancelSuperseded
	}
	if !t.CancelRequested {
		return ""
	}
	switch {
	case t.State == TaskCancelled && t.DeliveredAt == nil:
		return CancelBeforeDelivery
	case t.State == TaskCancelled && t.ConfirmedAt == nil:
		return CancelBeforeAcceptance
	case t.State == TaskCancelled && (t.AbortSentAt != nil || t.Note == "aborted on request"):
		// The note is what bridges from before abort_sent_at write.
		return CancelAborted
	case t.State == TaskUnknown:
		return CancelOutcomeUnknown
	case t.AbortWithheld != "":
		return CancelWithheld
	case t.Terminal():
		return CancelFinishedFirst
	case t.State == TaskRunning && t.CancelProtocol < BridgeCancelProtocol && t.AbortSentAt == nil:
		return CancelLegacyRequested
	case t.AbortSentAt != nil && now.Sub(*t.AbortSentAt) > AbortConfirmAfter:
		return CancelAbortUnconfirmed
	case t.AbortSentAt != nil:
		return CancelAbortSent
	}
	return CancelAbortPending
}

// Terminal reports whether the task will not change state again.
func (t *Task) Terminal() bool {
	switch t.State {
	case TaskCompleted, TaskFailed, TaskCancelled, TaskUnknown:
		return true
	}
	return false
}

// Bridge is the heartbeat the extension writes from inside Pi.
type Bridge struct {
	Instance      string    `json:"instance"`
	Nonce         string    `json:"nonce"`
	HumanTyping   bool      `json:"human_typing,omitempty"`
	PID           int       `json:"pid"`
	Pane          string    `json:"pane"`
	PiSessionID   string    `json:"pi_session_id"`
	PiSessionFile string    `json:"pi_session_file,omitempty"`
	Idle          bool      `json:"idle"`
	CurrentTask   string    `json:"current_task,omitempty"`
	Heartbeat     time.Time `json:"heartbeat"`
	Mode          string    `json:"mode,omitempty"`
	// Protocol is the bridge's control protocol version (see
	// BridgeProtocol). Bridges from before versioning write none (0).
	Protocol int `json:"protocol,omitempty"`
	// Model is the session's current model as "provider/model-id"
	// (protocol >= 4; "" if Pi has none selected or an older bridge).
	Model string `json:"model,omitempty"`
	// NeedsHuman is a question only a person at the pane can answer, such as
	// an Antigravity permission prompt ("" = none).
	NeedsHuman string `json:"needs_human,omitempty"`
}

// BridgeProtocol is the control protocol of the bridge embedded in this
// build. Version 2 adds: dropping a cancelled injection before acceptance,
// skipping cancel-flagged waiting tasks, aborting only accepted turns once
// under the same managed lease generation with no Pi-queued messages, and
// recording abort_sent/abort_withheld. Version 3 adds mid-task progress
// records (results/<task>.progress.json and "progress" events) and leaves
// the cancel semantics of 2 unchanged. A running Pi keeps the bridge it was
// launched with: restarting the MCP server does not refresh it; only a
// relaunch of that agent (a human action) does. Version 4 adds model
// handling: the heartbeat reports the current model, a task carrying a
// model switches the session to it before delivery (or fails without
// running), the model a task was accepted on is recorded, and model changes
// are written back to the agent record.
const BridgeProtocol = 4

// BridgeModelProtocol is the oldest bridge protocol that applies per-task
// model switches and reports the current model.
const BridgeModelProtocol = 4

// BridgeCancelProtocol is the oldest bridge protocol whose running-cancel
// handling this build relies on. Bridges at or above it may be asked to
// abort a running turn.
const BridgeCancelProtocol = 2

// BridgeProgressProtocol is the oldest bridge protocol that reports mid-task
// progress. Older bridges work as before and simply report none.
const BridgeProgressProtocol = 3

// Progress is the bridge's record of the newest completed assistant turn of
// a running task (results/<task>.progress.json). Excerpt is raw (bounded by
// the bridge); it is redacted and cut on read.
type Progress struct {
	TaskID           string    `json:"task_id"`
	Turn             int       `json:"turn"`
	At               time.Time `json:"at"`
	Excerpt          string    `json:"excerpt"`
	ExcerptTruncated bool      `json:"excerpt_truncated,omitempty"`
	LastTool         string    `json:"last_tool,omitempty"`
}

// ProgressView is the client-facing latest_progress: redacted and bounded.
type ProgressView struct {
	At               time.Time `json:"at"`
	Turn             int       `json:"turn"`
	Excerpt          string    `json:"excerpt"`
	ExcerptTruncated bool      `json:"excerpt_truncated,omitempty"`
	LastTool         string    `json:"last_tool,omitempty"`
}

// Event is one entry in an agent's durable, cursor-addressable event log.
type Event struct {
	Seq    int64          `json:"seq"`
	Time   time.Time      `json:"time"`
	Type   string         `json:"type"`
	TaskID string         `json:"task_id,omitempty"`
	Source string         `json:"source"`
	Data   map[string]any `json:"data,omitempty"`
}
