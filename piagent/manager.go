package piagent

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jfox85/devx/agy"
	"github.com/jfox85/devx/pichat"
)

// PermissionError marks a request the caller is not allowed to make. MCP
// surfaces these distinctly from operational failures.
type PermissionError struct{ Msg string }

func (e *PermissionError) Error() string { return "permission denied: " + e.Msg }

func denied(format string, a ...any) error { return &PermissionError{Msg: fmt.Sprintf(format, a...)} }

// Denied builds a PermissionError for SessionCreator implementations.
func Denied(format string, a ...any) error { return denied(format, a...) }

// IsPermissionDenied reports whether err is a PermissionError.
func IsPermissionDenied(err error) bool {
	var p *PermissionError
	return errors.As(err, &p)
}

// CreatedSession is what a SessionCreator returns for a new DevX session.
// InstanceID and CreatedAt identify the exact session record; the agent
// records them as its binding (Agent.SessionInstanceID). Empty means the
// creator cannot identify instances (test doubles, older builds).
type CreatedSession struct {
	Name       string
	Path       string
	Project    string
	TmuxName   string
	InstanceID string
	CreatedAt  time.Time
	// Warnings are for whoever started the agent, possibly a remote client.
	Warnings []string
}

// SessionCreator creates and prepares new DevX sessions. The production
// implementation creates a local-only session (no ports, routes, templates
// or project services) bound to the agent id; tests use a temp dir.
type SessionCreator interface {
	// Create makes a new session owned by agentID. If the session already
	// exists it may be adopted only when it was created for this same agent
	// by an earlier interrupted attempt of this start. Anything else belongs
	// to someone else: fail.
	Create(name, project, agentID string) (CreatedSession, error)
	// EnsureTmux makes sure the session's tmux session exists and belongs
	// to agent a. For an agent bound to a session instance the session
	// record must be that instance (session.MatchesBoundInstance); a
	// recreated session is refused even if its marker names the agent.
	EnsureTmux(name string, a *Agent) error
	// Exists reports whether a DevX session with this name exists.
	Exists(name string) (bool, error)
}

// SessionAdopter is implemented by SessionCreators that can register an
// existing, human-created DevX session for an adopted agent. Adopt must
// verify the session exists, is not local-only, and is not already managed,
// then record agentID on it; ReleaseAdoption undoes that record (used when
// adoption fails after the marker was written). VerifyAdopted checks,
// without writing anything, that the session still carries agentID's
// adoption marker and returns it (used to re-verify before relaunch, so a
// recreated session is never re-adopted implicitly).
type SessionAdopter interface {
	Adopt(name, agentID string) (AdoptedSession, error)
	ReleaseAdoption(name, agentID string) error
	VerifyAdopted(name string, a *Agent) (AdoptedSession, error)
}

// AdoptedSession describes the existing session an agent was adopted into.
type AdoptedSession struct {
	Name       string
	Path       string
	Project    string
	TmuxName   string
	InstanceID string
	CreatedAt  time.Time
}

// Config controls how agents are launched.
type Config struct {
	// PiCommand is the Pi executable. Defaults to "pi".
	PiCommand string
	// PiCommandArgs are placed right after PiCommand (e.g. when PiCommand is
	// a wrapper such as env). Human-owned configuration only.
	PiCommandArgs []string
	// PiArgs are extra arguments appended to the Pi command line. They come
	// from human-owned configuration, never from MCP callers.
	PiArgs []string
	// AgyCommand is the Antigravity executable; "" uses the owner's
	// agy.command. AgyArgs are extra `agy acp` arguments. Both are
	// human-owned configuration, never from MCP callers.
	AgyCommand string
	AgyArgs    []string
	// BoatManager is the origin of the DevX manager that runs Boat VMs, and
	// BoatTokenFile holds its agent token. Empty = no Boat host.
	BoatManager   string
	BoatTokenFile string
	// PassEnv names environment variables copied into the launch script.
	PassEnv []string
	// AllowedProjects is the allowlist for start. "*" allows every project,
	// including projects registered later. Empty denies all starts.
	AllowedProjects []string
	// LaunchPolicyErr, when set, means the owner's launch policy could not
	// be loaded. Start, launch and relaunch then fail closed with this error;
	// read-only and control operations keep working.
	LaunchPolicyErr error
	// DevxExecutable lets the bridge raise DevX attention flags. Optional.
	DevxExecutable string
	// ChatReadOnly opts new launches into the optional, observation-only web
	// view. It never changes the automation lease or grants human write access.
	ChatReadOnly bool
	// WindowName is the tmux window name for agents.
	WindowName string
}

// Manager implements the managed-agent operations shared by MCP and CLI.
type Manager struct {
	Store   *Store
	Tmux    Tmux
	Creator SessionCreator
	Config  Config
	// bridgeSrc overrides the embedded bridge (tests only: fixtures that
	// run an older bridge to validate mixed-version behavior).
	bridgeSrc []byte
	// listModels overrides `pi --list-models` (tests only).
	listModels func() ([]string, error)
	thinking   thinkingCatalog
	// listAgyModels overrides `agy models` (tests only).
	listAgyModels func() ([]agy.Model, error)
	models        modelCatalog
}

func NewManager(store *Store, tmux Tmux, creator SessionCreator, cfg Config) *Manager {
	if cfg.PiCommand == "" {
		cfg.PiCommand = "pi"
	}
	if cfg.WindowName == "" {
		cfg.WindowName = "pi-agent"
	}
	return &Manager{Store: store, Tmux: tmux, Creator: creator, Config: cfg}
}

func hashKey(parts ...string) string {
	h := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(h[:16])
}

func validatePrompt(p string) error {
	if strings.TrimSpace(p) == "" {
		return fmt.Errorf("prompt is required")
	}
	if len(p) > MaxPromptBytes {
		return fmt.Errorf("prompt is %d bytes; limit is %d", len(p), MaxPromptBytes)
	}
	if !utf8.ValidString(p) {
		return fmt.Errorf("prompt must be valid UTF-8")
	}
	return nil
}

func validateIdemKey(k string) error {
	if strings.TrimSpace(k) == "" {
		return fmt.Errorf("idempotency_key is required so retried dispatches cannot duplicate work")
	}
	if len(k) > 200 {
		return fmt.Errorf("idempotency_key is too long")
	}
	return nil
}

func (m *Manager) projectAllowed(p string) bool {
	return ProjectAllowed(m.Config.AllowedProjects, p)
}

// ProjectAllowed checks an owner's project allowlist. Only the complete "*"
// entry is a wildcard; other entries match project aliases exactly.
func ProjectAllowed(allowed []string, project string) bool {
	if project == "" {
		return false
	}
	for _, a := range allowed {
		if a == "*" || a == project {
			return true
		}
	}
	return false
}

// StartRequest starts a new Pi agent in a NEW DevX session.
type StartRequest struct {
	Project        string
	SessionName    string
	Prompt         string
	IdempotencyKey string
	By             string
	// Model optionally selects the model ("provider/model-id", or a model
	// id only one provider offers). "" launches Pi on its default model.
	Model string
	// Agent optionally names the harness; "" chooses it from Model.
	Agent string
}

// StartResult identifies what was (or had already been) started.
type StartResult struct {
	AgentID     string `json:"agent_id"`
	TaskID      string `json:"task_id"`
	Session     string `json:"session"`
	PiSessionID string `json:"pi_session_id"`
	Replayed    bool   `json:"replayed"`
	// Model is the validated model Pi is launched with ("" = Pi's default).
	Model string `json:"model"`
	// Agent is the harness it runs in; Note says when Model was renamed.
	Agent string `json:"agent"`
	Note  string `json:"note,omitempty"`
	// Warnings say what the caller should know about the new session, such as
	// that its code may be out of date. A replay repeats them.
	Warnings []string `json:"warnings,omitempty"`
}

// Start is idempotent on IdempotencyKey: a retry after a dropped response or
// a crash mid-start returns (and finishes) the original start instead of
// creating a second session or task. A requested model is validated against
// Pi's available models before anything is created.
func (m *Manager) Start(req StartRequest) (*StartResult, error) {
	if err := validateIdemKey(req.IdempotencyKey); err != nil {
		return nil, err
	}
	if err := validatePrompt(req.Prompt); err != nil {
		return nil, err
	}
	if err := m.launchPolicyUsable(); err != nil {
		return nil, err
	}
	if !m.projectAllowed(req.Project) {
		return nil, denied("project %q is not in the pi_mcp allowlist", req.Project)
	}
	if err := checkModelSyntax(req.Model); err != nil {
		return nil, err
	}
	wantHarness, err := normalizeHarness(req.Agent)
	if err != nil {
		return nil, err
	}
	keyHash := hashKey("start", req.IdempotencyKey)
	reqHash := hashKey(req.Project, req.SessionName, req.Prompt)
	var result *StartResult
	err = m.Store.withIdemLock(keyHash, func() error {
		rec, err := m.Store.loadIdem(keyHash)
		switch {
		case err == nil:
			// A replay is judged against the recorded request only: the
			// model catalog may have changed (or be unreadable) since, and
			// that must never make an already started task look unstarted.
			harness := harnessOrPi(rec.Harness)
			if rec.RequestHash != reqHash || !rec.sameModel(req.Model) || (wantHarness != "" && wantHarness != harness) {
				return fmt.Errorf("idempotency_key was already used for a different start request")
			}
			req.Model, req.Agent = rec.Model, harness
			result = &StartResult{AgentID: rec.AgentID, TaskID: rec.TaskID, Session: rec.SessionName, PiSessionID: rec.PiSessionID, Replayed: true, Model: rec.Model, Agent: harness, Note: rec.Note}
		case errors.Is(err, ErrNotFound):
			// Validate before anything is created or recorded.
			route, err := m.RouteModel(wantHarness, req.Model)
			if err != nil {
				return err
			}
			requested, model := strings.TrimSpace(req.Model), route.Model
			req.Model, req.Agent = model, route.Agent
			name := req.SessionName
			agentID := newAgentID()
			if name == "" {
				prefix := "pi-"
				if route.Agent == HarnessAgy {
					prefix = "agy-"
				}
				name = prefix + strings.TrimPrefix(agentID, "pa_")
			}
			exists, err := m.Creator.Exists(name)
			if err != nil {
				return err
			}
			if exists {
				return denied("session %q already exists; MCP may only start agents in new sessions", name)
			}
			rec = &idemRecord{Kind: "start", KeyHash: keyHash, RequestHash: reqHash, AgentID: agentID, TaskID: newTaskID(),
				PiSessionID: newPiSessionID(time.Now()), SessionName: name, CreatingSession: true, CreatedAt: m.Store.now(), Model: model, Note: route.Note}
			if route.Agent != HarnessPi {
				rec.Harness = route.Agent
			}
			if !strings.EqualFold(requested, model) {
				rec.RequestedModel = requested
			}
			// Persist the IDs before any side effect so a crash can resume
			// with the same identities.
			if err := m.Store.saveIdem(rec); err != nil {
				return err
			}
			result = &StartResult{AgentID: rec.AgentID, TaskID: rec.TaskID, Session: rec.SessionName, PiSessionID: rec.PiSessionID, Model: model, Agent: route.Agent, Note: route.Note}
		default:
			return err
		}
		err = m.completeStart(rec, req)
		result.Warnings = rec.Warnings
		return err
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// completeStart performs (or resumes) each start step; every step is
// idempotent so a retry after a crash finishes the original start.
func (m *Manager) completeStart(rec *idemRecord, req StartRequest) error {
	agent, err := m.Store.LoadAgent(rec.AgentID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	if agent == nil {
		created, err := m.Creator.Create(rec.SessionName, req.Project, rec.AgentID)
		if err != nil {
			return fmt.Errorf("create session %q: %w", rec.SessionName, err)
		}
		if len(created.Warnings) > 0 {
			rec.Warnings = created.Warnings
			if err := m.Store.saveIdem(rec); err != nil {
				return err
			}
		}
		now := m.Store.now()
		agent = &Agent{
			ID: rec.AgentID, DevxSession: created.Name, Project: created.Project, Worktree: created.Path,
			SessionInstanceID: created.InstanceID, SessionCreatedAt: created.CreatedAt,
			PiSessionID: rec.PiSessionID, Binding: Binding{TmuxSession: created.TmuxName},
			Lease:     Lease{Holder: LeaseManaged, Generation: 1, Since: now, Reason: "created"},
			CreatedAt: now, CreatedBy: req.By, StartTaskID: rec.TaskID, StartIdemHash: rec.KeyHash,
			Model: req.Model, Harness: rec.Harness,
		}
		if err := m.Store.ensureAgentDirs(agent.ID); err != nil {
			return err
		}
		err = m.Store.WithAgentLock(agent.ID, func() error {
			if err := m.Store.SaveAgent(agent); err != nil {
				return err
			}
			data := map[string]any{"session": agent.DevxSession, "pi_session_id": agent.PiSessionID}
			if agent.Model != "" {
				data["model"] = agent.Model
			}
			_, err := m.Store.AppendEvent(agent.ID, Event{Type: "agent_created", Source: "devx", Data: withInstance(data, agent)})
			return err
		})
		if err != nil {
			return err
		}
	}
	if _, err := m.Store.LoadTask(agent.ID, rec.TaskID); errors.Is(err, ErrNotFound) {
		// The first task carries the model too, so the bridge verifies Pi
		// really is on it before running the prompt (switching, or failing
		// the task unrun, if Pi fell back to another model).
		if err := m.Store.WithAgentLock(agent.ID, func() error {
			return m.enqueueLocked(agent.ID, rec.TaskID, req.Prompt, rec.KeyHash, req.Model)
		}); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	// Decide whether to launch under the launch lock, from a fresh read: a
	// recover or relaunch may have launched the agent since it was loaded.
	return m.withLaunchLock(agent.ID, func() error {
		agent, err := m.Store.LoadAgent(agent.ID)
		if err != nil {
			return err
		}
		if agent.Binding.PaneID == "" {
			return m.launchLocked(agent.ID, false)
		}
		switch p := m.Tmux.Pane(agent.Binding.PaneID); {
		case p.QueryFailed:
			// The task is queued; launching now could start a second Pi next to
			// a live one. A retry with the same key resumes from here.
			return fmt.Errorf("%w: pane %s state unknown; retry with the same idempotency_key", ErrTmuxUnavailable, agent.Binding.PaneID)
		case !p.Exists || !paneIsAgents(p, agent):
			// Gone, or the id now names an unrelated pane (restarted tmux
			// server): launch a fresh pi-agent window.
			return m.launchLocked(agent.ID, false)
		}
		return nil
	})
}

// enqueueLocked queues a task. model, when set, is a validated model the
// bridge switches the session to before delivering the prompt.
func (m *Manager) enqueueLocked(agentID, taskID, prompt, idemHash, model string) error {
	tasks, err := m.Store.ListTasks(agentID)
	if err != nil {
		return err
	}
	order := int64(1)
	if n := len(tasks); n > 0 {
		order = tasks[n-1].Order + 1
	}
	now := m.Store.now()
	t := &Task{ID: taskID, AgentID: agentID, Order: order, Prompt: prompt, IdempotencyHash: idemHash, State: TaskWaiting, CreatedAt: now, Model: model}
	if err := m.Store.SaveTask(t); err != nil {
		return err
	}
	data := map[string]any{"order": order, "prompt_bytes": len(prompt)}
	if model != "" {
		data["model"] = model
	}
	_, err = m.Store.AppendEvent(agentID, Event{Type: "task_queued", TaskID: taskID, Source: "devx", Data: data})
	return err
}

// withInstance adds the agent's session-instance binding to an event. The
// append-only event log is the durable record of the binding: an older DevX
// binary that rewrites agent.json drops the new fields, but never rewrites
// past events, so the migration can restore the exact binding from here.
func withInstance(data map[string]any, a *Agent) map[string]any {
	if a.SessionInstanceID != "" {
		data["session_instance_id"] = a.SessionInstanceID
		data["session_created_at"] = a.SessionCreatedAt.Format(time.RFC3339Nano)
	}
	return data
}

// RecordedBinding returns the most recent session-instance binding recorded
// in the agent's event log (agent_created, agent_adopted or
// session_instance_bound; cleared by session_instance_unbound), or "" if
// none. A session_instance_bound event counts only if it records an accepted
// basis (marker, owner_confirmed or event_log): pre-release migration builds
// wrote basis-less events for bindings inferred from timestamps alone, and
// those must never be restored as trusted bindings.
func (s *Store) RecordedBinding(agentID string) (string, time.Time, error) {
	var id string
	var at time.Time
	after := int64(0)
	for {
		evs, last, err := s.ReadEvents(agentID, after, MaxEventsPage)
		if err != nil {
			return "", time.Time{}, err
		}
		for _, e := range evs {
			switch e.Type {
			case "agent_created", "agent_adopted", "session_instance_bound":
				if b, _ := e.Data["basis"].(string); e.Type == "session_instance_bound" && !acceptedBindingBasis(b) {
					continue
				}
				if v, _ := e.Data["session_instance_id"].(string); v != "" {
					id = v
					at = time.Time{}
					if ts, _ := e.Data["session_created_at"].(string); ts != "" {
						at, _ = time.Parse(time.RFC3339Nano, ts)
					}
				}
			case "session_instance_unbound":
				id, at = "", time.Time{}
			}
		}
		// ReadEvents returns the log's highest seq, not the last seq of this
		// page: advance from the last event actually returned.
		if len(evs) == 0 {
			return id, at, nil
		}
		after = evs[len(evs)-1].Seq
		if after >= last {
			return id, at, nil
		}
	}
}

// launchPolicyUsable refuses when the owner's launch policy failed to load.
// The message is generic (it reaches remote MCP clients); the load error
// itself is reported locally by whoever built the Config.
func (m *Manager) launchPolicyUsable() error {
	if m.Config.LaunchPolicyErr != nil {
		return denied("the pi_mcp launch policy in the owner DevX config is unreadable, untrusted or invalid; nothing was started")
	}
	return nil
}

// launch starts Pi in a dedicated window (or respawns the bound pane) with a
// fresh launch nonce. Bridges started with an older nonce are fenced out.
func (m *Manager) launch(agentID string, relaunch bool) error {
	return m.withLaunchLock(agentID, func() error { return m.launchLocked(agentID, relaunch) })
}

// withLaunchLock serializes every launch of one agent across processes
// (MCP start, `devx agent relaunch`, `devx session recover`), so two of them
// can never both decide the agent is down and each start a Pi. It is a
// Go-only lock, separate from the agent lock the Node bridge shares, because
// a launch runs tmux commands that must not hold up the bridge.
func (m *Manager) withLaunchLock(agentID string, fn func() error) error {
	// Policy first: an unusable launch policy denies before anything,
	// including the lock directory, is touched.
	if err := m.launchPolicyUsable(); err != nil {
		return err
	}
	if !ValidAgentID(agentID) {
		return fmt.Errorf("invalid agent id %q", agentID)
	}
	// The agent directory must already exist (start creates it); never
	// create one for an unknown or mistyped id.
	if _, err := os.Stat(m.Store.AgentDir(agentID)); err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("agent %s: %w", agentID, ErrNotFound)
		}
		return err
	}
	release, err := acquireOwnedDirLock(filepath.Join(m.Store.AgentDir(agentID), launchLockName), launchLockTimeout, launchLockStale)
	if errors.Is(err, errLockTimeout) {
		return fmt.Errorf("agent %s: another launch is still in progress: %w", agentID, err)
	}
	if err != nil {
		return fmt.Errorf("agent %s: %w", agentID, err)
	}
	defer release()
	return fn()
}

func (m *Manager) launchLocked(agentID string, relaunch bool) error {
	if err := m.launchPolicyUsable(); err != nil {
		return err
	}
	agent, err := m.Store.LoadAgent(agentID)
	if err != nil {
		return err
	}
	if agent.Adopted {
		// The owner's own session: never create or modify it. Only verify
		// it is still the session this agent adopted.
		adopter, ok := m.Creator.(SessionAdopter)
		if !ok {
			return fmt.Errorf("this DevX build cannot relaunch adopted agents")
		}
		// Read-only: never re-mark the session. A session whose marker is
		// gone (recreated, or dropped by an older writer) needs a fresh,
		// deliberate `devx agent adopt` or the reviewed migration.
		// VerifyAdopted enforces the instance binding (including the
		// created_at witness when an older writer dropped the id).
		if _, err := adopter.VerifyAdopted(agent.DevxSession, agent); err != nil {
			return fmt.Errorf("verify adopted session: %w", err)
		}
	} else if err := m.Creator.EnsureTmux(agent.DevxSession, agent); err != nil {
		return fmt.Errorf("ensure tmux session: %w", err)
	}
	// Query the pane ONCE and use that answer for the whole launch. Fail
	// closed before changing anything: with the pane's state unknown, a
	// relaunch could orphan a live turn or open a second Pi window.
	var pane PaneInfo
	if agent.Binding.PaneID != "" {
		if pane = m.Tmux.Pane(agent.Binding.PaneID); pane.QueryFailed {
			return fmt.Errorf("%w: pane %s state unknown; nothing was changed, retry", ErrTmuxUnavailable, agent.Binding.PaneID)
		}
	}
	nonce := randomHex(12)
	src := m.bridgeSrc
	if src == nil {
		src = bridgeSource
	}
	bridgePath, err := writeBridgeSource(m.Store.Root, src)
	if err != nil {
		return err
	}
	chatPath := ""
	if m.Config.ChatReadOnly && agent.HarnessName() == HarnessPi {
		var chatErr error
		chatErr = pichat.IgnoreRuntimeFiles(agent.Worktree)
		if chatErr == nil {
			// Managed observers never publish automatic runtime updates. Pin each
			// new launch to this build so an older current.json cannot keep
			// relaunched agents on a stale bridge or alter running observers.
			chatPath, chatErr = pichat.WriteExtension(filepath.Join(m.Store.Root, "chat", pichat.RuntimeVersion()))
		}
		if chatErr != nil {
			// Optional observation must not prevent ordinary managed dispatch.
			fmt.Fprintln(os.Stderr, "devx: optional managed Pi Chat unavailable")
		}
	}
	var agyArgv []string
	if agent.HarnessName() == HarnessAgy {
		if agyArgv, err = m.agyArgv(agent, bridgePath); err != nil {
			return err
		}
	}
	scriptPath := filepath.Join(m.Store.AgentDir(agent.ID), "launch.sh")
	writeScript := func(a *Agent) error {
		if err := writeFileAtomic(scriptPath, []byte(m.harnessScript(a, nonce, bridgePath, chatPath, agyArgv))); err != nil {
			return err
		}
		return os.Chmod(scriptPath, 0o700)
	}
	if err := writeScript(agent); err != nil {
		return err
	}
	// Record the nonce before the process starts so the bridge can verify it.
	err = m.Store.WithAgentLock(agent.ID, func() error {
		a, err := m.Store.LoadAgent(agent.ID)
		if err != nil {
			return err
		}
		// The running (old) bridge may have recorded a model change since
		// the script was written; it is fenced only once the nonce below
		// rotates. Launch on the model read under this lock, rewriting the
		// script before rotating so a write failure rotates nothing.
		if a.Model != agent.Model {
			if err := writeScript(a); err != nil {
				return err
			}
		}
		a.LaunchModel = a.Model
		// Carry a legacy record's completed launch over before stamping
		// this attempt, so a failure now cannot make it look unlaunched.
		if !a.adoptedPaneUnlaunched() && a.LaunchCount > 0 {
			a.PaneLaunched = true
		}
		a.LaunchNonce = nonce
		a.LaunchCount++
		a.LastLaunchAt = m.Store.now()
		if err := m.markOrphanedLocked(a, "Pi was relaunched while this task was running"); err != nil {
			return err
		}
		return m.Store.SaveAgent(a)
	})
	if err != nil {
		return err
	}
	tmuxName := agent.Binding.TmuxSession
	if tmuxName == "" {
		tmuxName = agent.DevxSession
	}
	var windowID, paneID string
	// Respawn only a pane that is still this agent's: after a tmux server
	// restart the bound id can name an unrelated pane (see paneIsAgents).
	if relaunch && pane.Exists && pane.InSession(tmuxName) && paneIsAgents(pane, agent) {
		if err := m.Tmux.RespawnPane(agent.Binding.PaneID, agent.Worktree, scriptPath); err != nil {
			return err
		}
		windowID, paneID = pane.WindowID, agent.Binding.PaneID
	} else if agent.Adopted {
		// Never add windows to the owner's own session: only the exact
		// adopted pane may be (re)used.
		return denied("adopted agent %s: pane %s is gone or no longer in session %q; adopt the session's Pi pane again", agent.ID, agent.Binding.PaneID, tmuxName)
	} else {
		windowID, paneID, err = m.Tmux.NewWindow(tmuxName, m.Config.WindowName, agent.Worktree, scriptPath)
		if err != nil {
			return err
		}
	}
	return m.Store.WithAgentLock(agent.ID, func() error {
		a, err := m.Store.LoadAgent(agent.ID)
		if err != nil {
			return err
		}
		a.Binding = Binding{TmuxSession: tmuxName, WindowID: windowID, PaneID: paneID}
		a.PaneLaunched = true
		if err := m.Store.SaveAgent(a); err != nil {
			return err
		}
		_, err = m.Store.AppendEvent(a.ID, Event{Type: "launched", Source: "devx", Data: map[string]any{"pane": paneID, "window": windowID, "launch": a.LaunchCount, "relaunch": relaunch}})
		return err
	})
}

// paneIsAgents reports whether pane can still be agent a's pane. tmux pane
// ids are unique per server only: after a reboot or kill-server a new server
// numbers panes from %0 again, so an old binding can name an unrelated pane
// (another session's shell, or the devx-local window of the agent's own
// recreated session). Every pane DevX runs Pi in is created or respawned with
// the agent's launch.sh, so a pane whose start command does not name it is
// not the agent's. Adopted panes DevX has not yet launched Pi in (even if
// an earlier attempt failed) run the human's own command and cannot be told apart this way, nor can panes on tmux builds
// that do not report the start command: both are assumed to be the agent's,
// as before.
func paneIsAgents(p PaneInfo, a *Agent) bool {
	if !p.Exists || !p.HasStartCommand || a.adoptedPaneUnlaunched() {
		return true
	}
	return strings.Contains(p.StartCommand, a.ID+string(filepath.Separator)+"launch.sh")
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'" }

func (m *Manager) launchScript(a *Agent, nonce, bridgePath string, chatExtensions ...string) string {
	chatPath := ""
	if len(chatExtensions) > 0 {
		chatPath = chatExtensions[0]
	}
	return m.harnessScript(a, nonce, bridgePath, chatPath, nil)
}

// harnessScript is the pane's launch script. agyArgv, when set, runs
// Antigravity's chat bridge instead of Pi.
func (m *Manager) harnessScript(a *Agent, nonce, bridgePath, chatPath string, agyArgv []string) string {
	if !m.Config.ChatReadOnly {
		chatPath = ""
	}
	var b strings.Builder
	b.WriteString("#!/bin/sh\n# Generated by devx for managed Pi agent " + a.ID + ". Do not edit.\n")
	env := map[string]string{
		"DEVX_PI_AGENT_ROOT":   m.Store.Root,
		"DEVX_PI_AGENT_ID":     a.ID,
		"DEVX_PI_LAUNCH_NONCE": nonce,
		"DEVX_PI_DEVX_SESSION": a.DevxSession,
	}
	if agyArgv != nil {
		env["SESSION_NAME"] = a.DevxSession // for the permission flag
	}
	if chatPath != "" || agyArgv != nil {
		env["DEVX_PI_CHAT_DIR"] = filepath.Join(a.Worktree, ".devx", "pi-chat")
		env["DEVX_PI_CHAT_WORKTREE"] = a.Worktree
		env["DEVX_PI_CHAT_SESSION_INSTANCE"] = a.SessionInstanceID
		env["DEVX_PI_CHAT_SESSION_CREATED_AT"] = a.SessionCreatedAt.Format(time.RFC3339Nano)
		env["DEVX_PI_CHAT_READ_ONLY"] = "1"
	}
	if m.Config.DevxExecutable != "" {
		env["DEVX_PI_DEVX_EXECUTABLE"] = m.Config.DevxExecutable
	}
	for _, k := range m.Config.PassEnv {
		if v, ok := os.LookupEnv(k); ok {
			env[k] = v
		}
	}
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sortStrings(keys)
	for _, k := range keys {
		fmt.Fprintf(&b, "export %s=%s\n", k, shellQuote(env[k]))
	}
	fmt.Fprintf(&b, "cd %s || exit 1\n", shellQuote(a.Worktree))
	args := append([]string{m.Config.PiCommand}, m.Config.PiCommandArgs...)
	args = append(args, "--session-id", a.PiSessionID)
	if !a.Adopted {
		// Adopted sessions keep the owner's own Pi session name.
		args = append(args, "--name", "devx "+a.DevxSession)
	}
	args = append(args, "-e", bridgePath)
	if chatPath != "" {
		args = append(args, "-e", chatPath)
	}
	args = append(args, m.Config.PiArgs...)
	if a.Model != "" {
		// After the owner's pi_args: Pi takes the last --model, so the
		// agent's model wins over an owner default. It also overrides the
		// model a resumed session last recorded, which is why the bridge
		// keeps a.Model in step with model changes.
		args = append(args, "--model", a.Model)
	}
	label := "Pi"
	if agyArgv != nil {
		label, args = "Antigravity", agyArgv
		if id := agy.ModelID(a.Model); id != "" {
			args = append(append([]string{}, args...), "--model", id)
		}
	}
	quoted := make([]string, len(args))
	for i, s := range args {
		quoted[i] = shellQuote(s)
	}
	b.WriteString(strings.Join(quoted, " ") + "\n")
	b.WriteString("status=$?\n")
	fmt.Fprintf(&b, "echo\necho \"=== %s exited (status $status). Managed agent %s is offline. ===\"\n", label, a.ID)
	fmt.Fprintf(&b, "echo \"Relaunch it with: devx agent relaunch %s\"\n", a.ID)
	// Hold the pane without a shell so nothing typed here can execute and
	// devx never has a shell it could mistake for Pi.
	b.WriteString("exec tail -f /dev/null\n")
	return b.String()
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

// SendRequest queues a follow-up prompt for an existing managed agent.
type SendRequest struct {
	AgentID        string
	Prompt         string
	IdempotencyKey string
	// Model optionally switches the agent's session to this model right
	// before this prompt is delivered (and for the rest of the session).
	Model string
}

// SendResult describes the queued (or previously queued) task.
type SendResult struct {
	TaskID   string `json:"task_id"`
	Replayed bool   `json:"replayed"`
	Model    string `json:"model,omitempty"`
}

func (m *Manager) Send(req SendRequest) (*SendResult, error) {
	if err := validateIdemKey(req.IdempotencyKey); err != nil {
		return nil, err
	}
	if err := validatePrompt(req.Prompt); err != nil {
		return nil, err
	}
	agent, err := m.Store.LoadAgent(req.AgentID)
	if err != nil {
		return nil, err
	}
	if agent.RetiredAt != nil {
		return nil, denied("agent %s is retired: its session %q was removed", agent.ID, agent.DevxSession)
	}
	if err := checkModelSyntax(req.Model); err != nil {
		return nil, err
	}
	keyHash := hashKey("send", req.AgentID, req.IdempotencyKey)
	reqHash := hashKey(req.Prompt)
	var out *SendResult
	err = m.Store.withIdemLock(keyHash, func() error {
		rec, err := m.Store.loadIdem(keyHash)
		if err == nil {
			// Judged against the record only (see Start).
			if rec.RequestHash != reqHash || !rec.sameModel(req.Model) {
				return fmt.Errorf("idempotency_key was already used for a different prompt")
			}
			out = &SendResult{TaskID: rec.TaskID, Replayed: true, Model: rec.Model}
			// Finish an enqueue interrupted after the record was written.
			if _, err := m.Store.LoadTask(req.AgentID, rec.TaskID); errors.Is(err, ErrNotFound) {
				return m.Store.WithAgentLock(req.AgentID, func() error {
					return m.enqueueLocked(req.AgentID, rec.TaskID, req.Prompt, keyHash, rec.Model)
				})
			}
			return nil
		}
		if !errors.Is(err, ErrNotFound) {
			return err
		}
		// A session stays in its harness: a model that needs the other one
		// is refused, naming where to start it.
		route, err := m.RouteModel(agent.HarnessName(), req.Model)
		if err != nil {
			return err
		}
		model := route.Model
		if model != "" {
			// Refuse before recording anything: a bridge that cannot switch
			// models would deliver the prompt on the wrong model.
			if err := m.Store.WithAgentLock(req.AgentID, func() error {
				a, err := m.Store.LoadAgent(req.AgentID)
				if err != nil {
					return err
				}
				return m.requireModelSwitchLocked(a)
			}); err != nil {
				return err
			}
		}
		rec = &idemRecord{Kind: "send", KeyHash: keyHash, RequestHash: reqHash, AgentID: req.AgentID, TaskID: newTaskID(), CreatedAt: m.Store.now(), Model: model}
		if requested := strings.TrimSpace(req.Model); !strings.EqualFold(requested, model) {
			rec.RequestedModel = requested
		}
		if err := m.Store.saveIdem(rec); err != nil {
			return err
		}
		out = &SendResult{TaskID: rec.TaskID, Model: model}
		return m.Store.WithAgentLock(req.AgentID, func() error {
			return m.enqueueLocked(req.AgentID, rec.TaskID, req.Prompt, keyHash, model)
		})
	})
	return out, err
}

// Cancel cancels a task by id (see CancelTask).
func (m *Manager) Cancel(taskID string) (*Task, error) {
	return m.CancelTask(CancelRequest{TaskID: taskID})
}

// CancelTask cancels a waiting task immediately, or asks the bridge to abort
// a running one. While a human holds control, running (accepted) work
// belongs to the human and remote cancellation is denied; a task handed to
// Pi but not yet accepted can still be cancelled, which only drops the
// injection. The bridge re-checks control at the moment it would abort and
// withholds the abort if control changed.
// Repeating a cancellation is a no-op that reports the current outcome.
func (m *Manager) CancelTask(req CancelRequest) (*Task, error) {
	agentID := req.AgentID
	if agentID == "" {
		t, err := m.Store.FindTask(req.TaskID)
		if err != nil {
			return nil, err
		}
		agentID = t.AgentID
	}
	var out *Task
	err := m.Store.WithAgentLock(agentID, func() error {
		a, t, err := m.loadAgentTaskLocked(agentID, req.TaskID)
		if err != nil {
			return err
		}
		out = t
		// A withheld abort may be requested again once DevX holds control
		// again (the human released): that is a new, deliberate request.
		rearm := t.State == TaskRunning && t.CancelRequested && t.AbortWithheld != "" && t.AbortSentAt == nil && a.Lease.Holder == LeaseManaged
		// A waiting task is always cancellable, even if it carries a stale
		// cancel flag (e.g. an older bridge put a cancelled hand-off back).
		if t.Terminal() || (t.State == TaskRunning && t.CancelRequested && !rearm) {
			return nil // already cancelled, finished, or requested: idempotent
		}
		if req.ExpectedRevision != nil && *req.ExpectedRevision != t.Revision {
			return &ConflictError{TaskID: t.ID, Expected: *req.ExpectedRevision, Current: t.Revision, State: t.State, Phase: t.Phase(),
				Reason: "the task changed since you read it; re-read it and retry with the current revision"}
		}
		now := m.Store.now()
		switch t.State {
		case TaskWaiting:
			t.CancelRequested, t.CancelRequestedAt = true, &now
			t.State, t.FinishedAt, t.Note = TaskCancelled, &now, "cancelled before delivery"
			if err := m.Store.SaveTask(t); err != nil {
				return err
			}
			_, err = m.Store.AppendEvent(t.AgentID, Event{Type: "task_cancelled", TaskID: t.ID, Source: "devx", Data: map[string]any{"delivered": false}})
			return err
		case TaskRunning:
			// Handed to Pi but not accepted: cancelling only drops the
			// injection (the bridge's input handler), it cannot interrupt
			// anything, so it is allowed under human control too.
			if a.Lease.Holder == LeaseHuman && t.ConfirmedAt != nil {
				return denied("a human has control of agent %s; running work can only be stopped from the Pi session", a.ID)
			}
			// The cancel is carried out by the bridge holding the task, and
			// a running Pi keeps the bridge it was launched with. Only a
			// bridge that speaks this protocol drops unaccepted injections
			// and guards aborts; an older one would start the prompt and
			// abort whatever turn is running, possibly a human's. Refuse
			// rather than record a request it would misinterpret.
			if err := m.requireBridgeProtocolLocked(a, t); err != nil {
				return err
			}
			t.CancelRequested, t.CancelRequestedAt, t.CancelLeaseGeneration, t.AbortWithheld = true, &now, a.Lease.Generation, ""
			t.CancelProtocol = BridgeProtocol
			if err := m.Store.SaveTask(t); err != nil {
				return err
			}
			_, err = m.Store.AppendEvent(t.AgentID, Event{Type: "cancel_requested", TaskID: t.ID, Source: "devx",
				Data: map[string]any{"phase": t.Phase(), "lease_generation": a.Lease.Generation, "rearmed": rearm}})
			return err
		}
		return nil
	})
	return out, err
}

// ErrBridgeUpgradeRequired reports that the Pi bridge holding a task does
// not support an operation; the agent must be relaunched by a human.
var ErrBridgeUpgradeRequired = errors.New("bridge upgrade required")

// Kinds of BridgeUpgradeError.
const (
	// BridgeKindUpgrade: the live bridge holding the task speaks an older
	// protocol; only a human relaunch helps.
	BridgeKindUpgrade = "bridge_upgrade_required"
	// BridgeKindUnavailable: the bridge holding the task is not reporting
	// (no/stale heartbeat, a different instance, fenced or stopped). It may
	// be transient: retry, inspect the session, do not relaunch blindly.
	BridgeKindUnavailable = "bridge_unavailable"
)

// BridgeUpgradeError explains why an operation was refused for the bridge
// holding a task. Nothing is recorded when it is returned.
type BridgeUpgradeError struct {
	Kind     string // BridgeKindUpgrade or BridgeKindUnavailable
	AgentID  string
	TaskID   string
	Protocol int // protocol of the bridge holding the task; -1 if not known
	Reason   string
}

func (e *BridgeUpgradeError) Error() string {
	if e.Kind == BridgeKindUnavailable {
		return fmt.Sprintf("cannot cancel running task %s: %s. Nothing was recorded. This may be transient: retry, "+
			"or inspect agent %s (devx agent status); relaunching would mark the running task unknown", e.TaskID, e.Reason, e.AgentID)
	}
	return fmt.Sprintf("cannot cancel running task %s: %s. Nothing was recorded. Restarting the MCP server does not refresh a running Pi; "+
		"a human must relaunch agent %s (devx agent relaunch) to load bridge protocol %d, or stop the turn from the Pi session",
		e.TaskID, e.Reason, e.AgentID, BridgeProtocol)
}

func (e *BridgeUpgradeError) Unwrap() error { return ErrBridgeUpgradeRequired }

// requireBridgeProtocolLocked checks that the live bridge holding running
// task t supports this build's cancel protocol. Callers hold the agent lock.
func (m *Manager) requireBridgeProtocolLocked(a *Agent, t *Task) error {
	b, err := m.Store.LoadBridge(a.ID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	fail := func(kind string, proto int, reason string) error {
		return &BridgeUpgradeError{Kind: kind, AgentID: a.ID, TaskID: t.ID, Protocol: proto, Reason: reason}
	}
	switch {
	case b == nil:
		return fail(BridgeKindUnavailable, -1, "no bridge heartbeat is recorded for this agent")
	case b.Instance != t.BridgeInstance:
		return fail(BridgeKindUnavailable, -1, "the Pi process that received this task is not the one currently reporting")
	case time.Since(b.Heartbeat) >= BridgeStaleAfter || b.Mode == "fenced" || b.Mode == "stopped" || b.Nonce != a.LaunchNonce:
		return fail(BridgeKindUnavailable, b.Protocol, "the bridge holding this task is not online")
	case b.Protocol < BridgeCancelProtocol:
		return fail(BridgeKindUpgrade, b.Protocol, fmt.Sprintf("the bridge holding this task speaks protocol %d (launched before this DevX build)", b.Protocol))
	}
	return nil
}

// Takeover gives a human control. Queued remote work stops being delivered
// until Release. A task already delivered keeps running in Pi, where the
// human can see and interrupt it.
func (m *Manager) Takeover(agentID, by string) (*Agent, error) {
	return m.setLease(agentID, LeaseHuman, "explicit_takeover", by, false)
}

// Release returns control to managed dispatch. Only humans (CLI or the Pi
// TUI command) can release; it is deliberately not exposed over MCP.
func (m *Manager) Release(agentID, by string, dropQueued bool) (*Agent, error) {
	return m.setLease(agentID, LeaseManaged, "explicit_release", by, dropQueued)
}

func (m *Manager) setLease(agentID, holder, reason, by string, dropQueued bool) (*Agent, error) {
	var out *Agent
	err := m.Store.WithAgentLock(agentID, func() error {
		a, err := m.Store.LoadAgent(agentID)
		if err != nil {
			return err
		}
		out = a
		if dropQueued {
			tasks, err := m.Store.ListTasks(agentID)
			if err != nil {
				return err
			}
			for _, t := range tasks {
				if t.State != TaskWaiting {
					continue
				}
				now := m.Store.now()
				t.State, t.FinishedAt, t.Note = TaskCancelled, &now, "dropped by human on release"
				if err := m.Store.SaveTask(t); err != nil {
					return err
				}
				if _, err := m.Store.AppendEvent(agentID, Event{Type: "task_cancelled", TaskID: t.ID, Source: "human", Data: map[string]any{"delivered": false, "reason": "dropped_on_release"}}); err != nil {
					return err
				}
			}
		}
		if a.Lease.Holder == holder {
			return nil
		}
		prev := a.Lease.Holder
		a.Lease = Lease{Holder: holder, Generation: a.Lease.Generation + 1, Since: m.Store.now(), Reason: reason, By: by}
		if err := m.Store.SaveAgent(a); err != nil {
			return err
		}
		_, err = m.Store.AppendEvent(agentID, Event{Type: "lease_changed", Source: "human", Data: map[string]any{"from": prev, "to": holder, "generation": a.Lease.Generation, "reason": reason}})
		return err
	})
	return out, err
}

// Relaunch restarts Pi for an agent whose process exited, resuming the same
// Pi session ID so conversation history and identity are preserved.
func (m *Manager) Relaunch(agentID string, force bool) error {
	return m.withLaunchLock(agentID, func() error { return m.relaunchLocked(agentID, force, -1) })
}

// launchStartGrace is how long after a launch a non-forced relaunch assumes
// the new Pi may still be starting (its bridge has not reported yet).
const launchStartGrace = 60 * time.Second

// launchStillStarting reports whether the agent's latest launch is recent,
// its pane is the agent's own and alive, and the Pi it started has not yet
// reported (the bridge still carries an older launch nonce). Relaunching
// then would kill a Pi that is starting, not one that crashed.
func launchStillStarting(v *AgentView, now time.Time) bool {
	a := v.Agent
	if a.LastLaunchAt.IsZero() || now.Sub(a.LastLaunchAt) >= launchStartGrace || !v.PaneAlive || v.PaneForeign {
		return false
	}
	return v.Bridge == nil || v.Bridge.Nonce != a.LaunchNonce
}

// ErrLaunchedSinceCheck means the agent was (re)launched after the caller
// last looked at it, so the caller's decision to relaunch is out of date.
var ErrLaunchedSinceCheck = errors.New("agent was launched since it was checked")

// RelaunchIfUnchanged relaunches like Relaunch(id, false), but only if the
// agent's launch count is still expectLaunchCount: nobody launched it since
// the caller decided it needed recovery. The check and the launch run under
// the agent's launch lock, so concurrent recoveries start at most one Pi.
func (m *Manager) RelaunchIfUnchanged(agentID string, expectLaunchCount int) error {
	return m.withLaunchLock(agentID, func() error { return m.relaunchLocked(agentID, false, expectLaunchCount) })
}

func (m *Manager) relaunchLocked(agentID string, force bool, expectLaunchCount int) error {
	view, err := m.AgentStatus(agentID)
	if err != nil {
		return err
	}
	if expectLaunchCount >= 0 && view.Agent.LaunchCount != expectLaunchCount {
		return fmt.Errorf("%w (launch %d, expected %d)", ErrLaunchedSinceCheck, view.Agent.LaunchCount, expectLaunchCount)
	}
	if !force && launchStillStarting(view, m.Store.now()) {
		return fmt.Errorf("agent %s was launched %s ago and its Pi has not reported yet; refusing to replace a Pi that may still be starting (wait, or use --force)",
			agentID, m.Store.now().Sub(view.Agent.LastLaunchAt).Round(time.Second))
	}
	if view.BridgeOnline && !force {
		return fmt.Errorf("agent %s is running in pane %s; refusing to relaunch a live Pi (use --force to replace it)", agentID, view.Agent.Binding.PaneID)
	}
	if view.State == AgentAdoptedPending && !force {
		// The adopted Pi has no bridge, so DevX cannot tell whether it is
		// busy or holds an unsent draft. Only the owner can decide.
		return fmt.Errorf("agent %s was adopted from a running Pi in pane %s that DevX cannot see into; "+
			"make sure that Pi is idle with nothing unsent in its editor, then rerun with --force. "+
			"The pane's process is replaced by Pi resuming the same conversation (session %s) with the DevX bridge", agentID, view.Agent.Binding.PaneID, view.Agent.PiSessionID)
	}
	return m.launchLocked(agentID, true)
}

// AdoptRequest registers an existing DevX session's running Pi as a managed
// agent. It is a human (CLI) action and is never exposed over MCP.
type AdoptRequest struct {
	Session     string // DevX session name
	PaneID      string // exact tmux pane (%id) running the session's Pi
	PiSessionID string // Pi session ID of that conversation
	By          string
}

// AdoptResult identifies the adopted agent.
type AdoptResult struct {
	AgentID  string `json:"agent_id"`
	Session  string `json:"session"`
	Pane     string `json:"pane"`
	Replayed bool   `json:"replayed"`
}

var piSessionIDRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)

// Adopt registers an existing session's Pi without touching it: no tmux
// command other than reading the pane, no relaunch, no prompt. The agent
// starts under human control, so nothing is delivered until the owner
// relaunches (to load the bridge) and releases. Adopting the same session,
// pane and Pi session again returns the existing agent.
func (m *Manager) Adopt(req AdoptRequest) (*AdoptResult, error) {
	adopter, ok := m.Creator.(SessionAdopter)
	if !ok {
		return nil, fmt.Errorf("this DevX build cannot adopt sessions")
	}
	if !strings.HasPrefix(req.PaneID, "%") || len(req.PaneID) < 2 {
		return nil, fmt.Errorf("pane must be an exact tmux pane id like %%12")
	}
	if !piSessionIDRe.MatchString(req.PiSessionID) {
		return nil, fmt.Errorf("invalid Pi session id %q", req.PiSessionID)
	}
	agents, err := m.Store.ListAgents()
	if err != nil {
		return nil, err
	}
	for _, a := range agents {
		if a.RetiredAt != nil || a.DevxSession != req.Session {
			continue
		}
		if a.Adopted && a.Binding.PaneID == req.PaneID && a.PiSessionID == req.PiSessionID {
			// Replay writes nothing, and never rebinds: the session must
			// still be the instance this agent adopted.
			if _, err := adopter.VerifyAdopted(req.Session, a); err != nil {
				return nil, fmt.Errorf("adoption replay for agent %s: %w", a.ID, err)
			}
			return &AdoptResult{AgentID: a.ID, Session: a.DevxSession, Pane: a.Binding.PaneID, Replayed: true}, nil
		}
		return nil, denied("session %q is already managed by agent %s", req.Session, a.ID)
	}
	agentID := newAgentID()
	sess, err := adopter.Adopt(req.Session, agentID)
	if err != nil {
		return nil, err
	}
	undo := func(cause error) error {
		if rerr := adopter.ReleaseAdoption(req.Session, agentID); rerr != nil {
			return fmt.Errorf("%w (and releasing the session marker failed: %v)", cause, rerr)
		}
		return cause
	}
	pane := m.Tmux.Pane(req.PaneID)
	switch {
	case pane.QueryFailed:
		return nil, undo(fmt.Errorf("%w: cannot inspect pane %s; nothing was adopted, retry", ErrTmuxUnavailable, req.PaneID))
	case !pane.Exists || pane.Dead:
		return nil, undo(fmt.Errorf("pane %s does not exist or is dead", req.PaneID))
	case !pane.InSession(sess.TmuxName):
		return nil, undo(denied("pane %s is not in session %q", req.PaneID, sess.TmuxName))
	case pane.Command != "pi" && pane.Command != "node":
		return nil, undo(denied("pane %s is running %q, not Pi; adopt the pane where the session's Pi runs", req.PaneID, pane.Command))
	}
	now := m.Store.now()
	agent := &Agent{
		ID: agentID, DevxSession: sess.Name, Project: sess.Project, Worktree: sess.Path, PiSessionID: req.PiSessionID,
		SessionInstanceID: sess.InstanceID, SessionCreatedAt: sess.CreatedAt,
		Binding:   Binding{TmuxSession: sess.TmuxName, WindowID: pane.WindowID, PaneID: req.PaneID},
		Lease:     Lease{Holder: LeaseHuman, Generation: 1, Since: now, Reason: "adopted", By: req.By},
		CreatedAt: now, CreatedBy: req.By, Adopted: true,
	}
	if err := m.Store.ensureAgentDirs(agent.ID); err != nil {
		return nil, undo(err)
	}
	err = m.Store.WithAgentLock(agent.ID, func() error {
		if err := m.Store.SaveAgent(agent); err != nil {
			return err
		}
		_, err := m.Store.AppendEvent(agent.ID, Event{Type: "agent_adopted", Source: "human", Data: withInstance(map[string]any{
			"session": agent.DevxSession, "pane": req.PaneID, "window": pane.WindowID, "pi_session_id": req.PiSessionID}, agent)})
		return err
	})
	if err != nil {
		_ = os.RemoveAll(m.Store.AgentDir(agent.ID))
		return nil, undo(err)
	}
	return &AdoptResult{AgentID: agent.ID, Session: agent.DevxSession, Pane: req.PaneID}, nil
}

// markOrphanedLocked moves running tasks whose bridge instance is gone to
// unknown: they were delivered, so they may have done work, but no live
// process can report their outcome.
func (m *Manager) markOrphanedLocked(a *Agent, note string) error {
	tasks, err := m.Store.ListTasks(a.ID)
	if err != nil {
		return err
	}
	for _, t := range tasks {
		if t.State != TaskRunning {
			continue
		}
		now := m.Store.now()
		t.State, t.FinishedAt, t.Note = TaskUnknown, &now, note
		if err := m.Store.SaveTask(t); err != nil {
			return err
		}
		if _, err := m.Store.AppendEvent(a.ID, Event{Type: "task_unknown", TaskID: t.ID, Source: "devx", Data: map[string]any{"reason": note}}); err != nil {
			return err
		}
	}
	return nil
}

// AgentView is the reconciled status of an agent.
type AgentView struct {
	Agent        *Agent  `json:"agent"`
	State        string  `json:"state"`
	BridgeOnline bool    `json:"bridge_online"`
	Bridge       *Bridge `json:"bridge,omitempty"`
	PaneAlive    bool    `json:"pane_alive"`
	// PaneForeign means the bound pane id exists but provably belongs to
	// something else (its start command is not this agent's launch script),
	// typically because a restarted tmux server reused the id.
	PaneForeign bool `json:"pane_foreign,omitempty"`
	// BridgeDead means the Pi that last reported is confirmed gone: it shut
	// down, or its heartbeat is stale and its process no longer exists.
	BridgeDead  bool   `json:"bridge_dead,omitempty"`
	BindingOK   bool   `json:"binding_ok"`
	Detail      string `json:"detail,omitempty"`
	CurrentTask string `json:"current_task,omitempty"`
	Waiting     int    `json:"waiting_tasks"`
	LastSeq     int64  `json:"last_event_seq"`
	AttachHint  string `json:"attach_hint"`
	// BridgeProtocol is what the agent's live bridge reports (0 = a bridge
	// from before protocol versioning). BridgeUpgradeNeeded means the
	// running Pi was launched with an older bridge than this build's: it
	// lacks some features until a human relaunches it (protocol < 2: running
	// cancel is refused; protocol < 3: no mid-task progress is reported).
	BridgeProtocol      int  `json:"bridge_protocol"`
	BridgeUpgradeNeeded bool `json:"bridge_upgrade_needed,omitempty"`
	// Model is the model the agent's current Pi last reported
	// ("provider/model-id"); "" when unknown (not reported yet since the
	// latest launch, or a bridge older than BridgeModelProtocol).
	Model string `json:"model,omitempty"`
	// LatestProgress is the newest progress the bridge recorded for
	// CurrentTask (redacted, bounded); nil when there is no running task or
	// its bridge has not reported any (bridges before protocol 3 never do).
	LatestProgress *ProgressView `json:"latest_progress,omitempty"`
}

// AgentStatus reconciles durable state with tmux and the bridge heartbeat.
// It is safe to call after an MCP server restart: nothing lives in memory.
func (m *Manager) AgentStatus(agentID string) (*AgentView, error) {
	return m.agentStatus(agentID, true)
}

// PeekStatus is AgentStatus without reconciliation: it never moves orphaned
// running tasks to unknown, so a dry run or a plan can look without writing
// task state. The view is the same except that such tasks still show as
// running.
func (m *Manager) PeekStatus(agentID string) (*AgentView, error) {
	return m.agentStatus(agentID, false)
}

func (m *Manager) agentStatus(agentID string, reconcile bool) (*AgentView, error) {
	var view *AgentView
	err := m.Store.WithAgentLock(agentID, func() error {
		a, err := m.Store.LoadAgent(agentID)
		if err != nil {
			return err
		}
		v := &AgentView{Agent: a, AttachHint: fmt.Sprintf("devx session attach %s  (window %q); take control with: devx agent takeover %s", a.DevxSession, m.Config.WindowName, a.ID)}
		pane := m.Tmux.Pane(a.Binding.PaneID)
		v.PaneForeign = pane.Exists && !paneIsAgents(pane, a)
		v.PaneAlive = pane.Exists && !pane.Dead
		// A grouped viewer session (e.g. "<session>-web") shares the bound
		// window; tmux may name it instead of the bound session. That is the
		// same pane in the same window, not a moved one.
		v.BindingOK = pane.InSession(a.Binding.TmuxSession) && pane.WindowID == a.Binding.WindowID
		b, berr := m.Store.LoadBridge(a.ID)
		bridgeDead := false
		if berr == nil {
			v.Bridge = b
			fresh := time.Since(b.Heartbeat) < BridgeStaleAfter
			v.BridgeOnline = fresh && b.Pane == a.Binding.PaneID && b.Nonce == a.LaunchNonce && b.Mode != "fenced" && b.Mode != "stopped"
			// The process that wrote the heartbeat is gone (crash or kill -9:
			// no shutdown hook ran). The pane may still exist because the
			// launch script holds it open for inspection.
			bridgeDead = b.Mode == "stopped" || (!fresh && !processAlive(b.PID))
			v.BridgeDead = bridgeDead
			v.BridgeProtocol = b.Protocol
			v.BridgeUpgradeNeeded = v.BridgeOnline && b.Protocol < BridgeProtocol
			v.Model = reportedModel(a, b)
		}
		tasks, err := m.Store.ListTasks(a.ID)
		if err != nil {
			return err
		}
		running := ""
		for _, t := range tasks {
			if t.State == TaskWaiting {
				v.Waiting++
			}
			if t.State == TaskRunning {
				running = t.ID
				// A different live bridge instance cannot be holding this
				// turn, and a missing pane cannot finish it.
				sameInstanceDead := bridgeDead && v.Bridge.Instance == t.BridgeInstance
				// Only a CONFIRMED absence or dead pane counts: a failed
				// tmux query (busy/restarting server, timeout, tmux not on
				// PATH) proves nothing and must not terminalize the task.
				// A fresh heartbeat from the very Pi instance holding this
				// turn proves it is alive, whatever tmux says (wrong socket,
				// misclassified error): never orphan it. If the pane really
				// died, the heartbeat goes stale and this re-evaluates.
				sameInstanceLive := v.BridgeOnline && v.Bridge.Instance == t.BridgeInstance
				paneGone := !sameInstanceLive && !pane.QueryFailed && (!pane.Exists || pane.Dead) && a.Binding.PaneID != ""
				if reconcile && ((v.BridgeOnline && v.Bridge.Instance != t.BridgeInstance) || sameInstanceDead || paneGone) {
					if err := m.markOrphanedLocked(a, "the Pi process that received this task is gone; outcome unknown — inspect the session"); err != nil {
						return err
					}
					running = ""
				}
			}
		}
		v.CurrentTask = running
		if running != "" {
			v.LatestProgress = m.Store.ReadProgress(a.ID, running)
		}
		switch {
		case a.RetiredAt != nil:
			v.State, v.Detail = AgentRetired, fmt.Sprintf("session %q was removed; records kept for inspection", a.DevxSession)
		case a.Binding.PaneID == "":
			v.State, v.Detail = AgentNotLaunched, "start did not finish launching Pi; retry the start with the same idempotency_key"
		case pane.QueryFailed:
			v.State, v.Detail = AgentUnknown, "tmux could not be queried (server busy, restarting or unavailable); pane state unknown, nothing was changed"
		case !pane.Exists:
			v.State, v.Detail = AgentPaneExited, "the bound tmux pane no longer exists"
		case v.PaneForeign:
			v.State, v.Detail = AgentStaleBind, fmt.Sprintf("pane id %s was reused by an unrelated pane (tmux server restarted?); the agent's own pane is gone", a.Binding.PaneID)
		case !v.BindingOK:
			v.State, v.Detail = AgentStaleBind, fmt.Sprintf("pane %s now belongs to %s/%s, not the bound window", a.Binding.PaneID, pane.SessionName, pane.WindowID)
		case a.adoptedPaneUnlaunched():
			v.State, v.Detail = AgentAdoptedPending, fmt.Sprintf("adopted; the session's Pi runs without the DevX bridge. When it is idle, run: devx agent relaunch %s --force (same conversation), then /devx-release", a.ID)
		case !v.BridgeOnline && bridgeDead:
			v.State, v.Detail = AgentPaneExited, "Pi exited; the pane is holding for inspection (devx agent relaunch resumes the same Pi session)"
		case !v.BridgeOnline:
			v.State, v.Detail = AgentUnknown, "the Pi bridge has not reported recently (starting, blocked, or exited)"
		case a.Lease.Holder == LeaseHuman:
			v.State = AgentHuman
		case running != "" || !v.Bridge.Idle:
			v.State = AgentRunning
		default:
			v.State = AgentIdle
		}
		_, v.LastSeq, _ = m.Store.ReadEvents(a.ID, 1<<62, 1)
		view = v
		return nil
	})
	return view, err
}

// TaskView is the client-facing status of one task.
type TaskView struct {
	TaskID          string     `json:"task_id"`
	AgentID         string     `json:"agent_id"`
	State           string     `json:"state"`
	Phase           string     `json:"phase"`
	Revision        int64      `json:"revision"`
	WaitingReason   string     `json:"waiting_reason,omitempty"`
	CancelRequested bool       `json:"cancel_requested,omitempty"`
	CancelOutcome   string     `json:"cancel_outcome,omitempty"`
	AbortSentAt     *time.Time `json:"abort_sent_at,omitempty"`
	AbortWithheld   string     `json:"abort_withheld,omitempty"`
	AcceptedAt      *time.Time `json:"accepted_at,omitempty"`
	AcceptedAs      string     `json:"accepted_as,omitempty"`
	// RequestedModel is the model switch requested with this task (pi_send
	// model); Model is the model Pi was on when it accepted the prompt,
	// i.e. the model the task ran on (absent before acceptance and for
	// bridges older than BridgeModelProtocol).
	RequestedModel  string     `json:"requested_model,omitempty"`
	Model           string     `json:"model,omitempty"`
	Supersedes      string     `json:"supersedes,omitempty"`
	SupersededBy    string     `json:"superseded_by,omitempty"`
	HumanIntervened bool       `json:"human_intervened,omitempty"`
	StopReason      string     `json:"stop_reason,omitempty"`
	Error           string     `json:"error,omitempty"`
	Note            string     `json:"note,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
	DeliveredAt     *time.Time `json:"delivered_at,omitempty"`
	FinishedAt      *time.Time `json:"finished_at,omitempty"`
	ResultBytes     int        `json:"result_bytes,omitempty"`
	Excerpt         string     `json:"result_excerpt,omitempty"`
	ExcerptTrunc    bool       `json:"result_excerpt_truncated,omitempty"`
	// LatestProgress is the newest mid-task progress the bridge recorded
	// for this task (redacted, bounded). Absent until the first completed
	// assistant turn is recorded, and always absent with bridges older than
	// protocol 3. After the task finishes it is the last progress recorded
	// before the result; read the result itself with pi_result.
	LatestProgress *ProgressView `json:"latest_progress,omitempty"`
}

func (m *Manager) TaskStatus(taskID string) (*TaskView, *AgentView, error) {
	t, err := m.Store.FindTask(taskID)
	if err != nil {
		return nil, nil, err
	}
	av, err := m.AgentStatus(t.AgentID)
	if err != nil {
		return nil, nil, err
	}
	t, err = m.Store.LoadTask(t.AgentID, taskID) // re-read after reconciliation
	if err != nil {
		return nil, nil, err
	}
	tv := &TaskView{TaskID: t.ID, AgentID: t.AgentID, State: t.State, Phase: t.Phase(), Revision: t.Revision,
		CancelRequested: t.CancelRequested, CancelOutcome: t.CancelOutcome(m.Store.now()), AbortSentAt: t.AbortSentAt, AbortWithheld: t.AbortWithheld,
		HumanIntervened: t.HumanIntervened, AcceptedAt: t.ConfirmedAt, AcceptedAs: t.AcceptedAs, RequestedModel: t.Model, Model: t.AcceptedModel,
		Supersedes: t.Supersedes, SupersededBy: t.SupersededBy,
		StopReason: t.StopReason, Error: Redact(t.Error), Note: t.Note, CreatedAt: t.CreatedAt, DeliveredAt: t.DeliveredAt, FinishedAt: t.FinishedAt}
	if t.State == TaskWaiting {
		tv.WaitingReason = m.waitingReason(av, t)
	} else {
		tv.LatestProgress = m.Store.ReadProgress(t.AgentID, t.ID)
	}
	if text, ok, err := m.Store.ReadResult(t.AgentID, t.ID); err != nil {
		return nil, nil, err
	} else if ok {
		tv.ResultBytes = len(text)
		tv.Excerpt, tv.ExcerptTrunc = tailExcerpt(text, MaxExcerptBytes)
	}
	return tv, av, nil
}

func (m *Manager) waitingReason(av *AgentView, t *Task) string {
	tasks, _ := m.Store.ListTasks(t.AgentID)
	first := ""
	for _, o := range tasks {
		if o.State == TaskWaiting {
			first = o.ID
			break
		}
	}
	return waitingReasonFor(av, t, first)
}

// waitingReasonFor explains why waiting task t has not been delivered;
// firstWaiting is the id of the oldest waiting task (delivered next).
func waitingReasonFor(av *AgentView, t *Task, firstWaiting string) string {
	switch {
	case av.Agent.Lease.Holder == LeaseHuman:
		return WaitHumanControl
	case av.State == AgentStaleBind || av.State == AgentPaneExited:
		return WaitBindingStale
	case av.State == AgentAdoptedPending:
		return WaitBridgeOnline
	case !av.BridgeOnline:
		return WaitBridgeOnline
	case av.CurrentTask != "":
		return WaitQueued
	case av.Bridge != nil && !av.Bridge.Idle:
		return WaitBusy
	}
	if firstWaiting != "" && firstWaiting != t.ID {
		return WaitQueued
	}
	if av.Bridge != nil && av.Bridge.HumanTyping {
		return WaitBusy
	}
	return WaitDelivering
}

// ResultChunk is a cursor-addressed slice of a task's final text.
type ResultChunk struct {
	TaskID     string `json:"task_id"`
	State      string `json:"state"`
	Available  bool   `json:"available"`
	Offset     int    `json:"offset"`
	NextOffset int    `json:"next_offset"`
	TotalBytes int    `json:"total_bytes"`
	EOF        bool   `json:"eof"`
	Text       string `json:"text"`
	// Model is the model the task ran on (see TaskView.Model).
	Model string `json:"model,omitempty"`
}

// Result returns up to maxBytes of the (redacted) final text from offset.
func (m *Manager) Result(taskID string, offset, maxBytes int) (*ResultChunk, error) {
	tv, _, err := m.TaskStatus(taskID)
	if err != nil {
		return nil, err
	}
	if maxBytes <= 0 || maxBytes > MaxResultChunk {
		maxBytes = MaxResultChunk
	}
	text, ok, err := m.Store.ReadResult(tv.AgentID, taskID)
	if err != nil {
		return nil, err
	}
	c := &ResultChunk{TaskID: taskID, State: tv.State, Available: ok, Offset: offset, TotalBytes: len(text), Model: tv.Model}
	if offset < 0 || offset > len(text) {
		return nil, fmt.Errorf("offset %d is outside the result (0..%d)", offset, len(text))
	}
	// Back up to the start of the rune containing offset. If offset is not
	// inside a valid rune (stray continuation bytes), keep the requested
	// offset: backing up would return the client's cursor to an earlier
	// position and loop it.
	requested := offset
	for back := 0; back < utf8.UTFMax-1 && offset > 0 && offset < len(text) && !utf8.RuneStart(text[offset]); back++ {
		offset--
	}
	if offset != requested {
		if _, size := utf8.DecodeRuneInString(text[offset:]); offset+size <= requested {
			offset = requested
		}
	}
	c.Offset = offset
	chunk, _ := headExcerpt(text[offset:], maxBytes)
	if chunk == "" && offset < len(text) {
		// max_bytes is smaller than the rune at offset: return that one
		// whole rune so the cursor always advances.
		_, size := utf8.DecodeRuneInString(text[offset:])
		chunk = text[offset : offset+size]
	}
	c.Text = chunk
	c.NextOffset = offset + len(chunk)
	c.EOF = c.NextOffset >= len(text)
	return c, nil
}

// Events returns events after the cursor. With wait > 0 it blocks (by
// watching the local log, not by polling any model) until a new event is
// written or wait elapses.
func (m *Manager) Events(agentID string, after int64, limit int, wait time.Duration) ([]Event, int64, error) {
	if _, err := m.Store.LoadAgent(agentID); err != nil {
		return nil, 0, err
	}
	if wait > 30*time.Second {
		wait = 30 * time.Second
	}
	deadline := time.Now().Add(wait)
	for {
		evs, last, err := m.Store.ReadEvents(agentID, after, limit)
		if err != nil || len(evs) > 0 || time.Now().After(deadline) {
			for i := range evs {
				if evs[i].Type == EventProgress {
					evs[i].Data = progressEventData(evs[i].Data)
					continue
				}
				evs[i].Data = redactData(evs[i].Data)
			}
			return evs, last, err
		}
		time.Sleep(150 * time.Millisecond)
	}
}

func redactData(d map[string]any) map[string]any {
	for k, v := range d {
		if s, ok := v.(string); ok {
			d[k] = Redact(s)
		}
	}
	return d
}

// List returns reconciled views for all managed agents.
func (m *Manager) List() ([]*AgentView, error) {
	agents, err := m.Store.ListAgents()
	if err != nil {
		return nil, err
	}
	out := make([]*AgentView, 0, len(agents))
	for _, a := range agents {
		v, err := m.AgentStatus(a.ID)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// Inspect returns a read-only snapshot of the agent's pane.
func (m *Manager) Inspect(agentID string, lines int) (string, error) {
	a, err := m.Store.LoadAgent(agentID)
	if err != nil {
		return "", err
	}
	if lines <= 0 || lines > 2000 {
		lines = 200
	}
	if p := m.Tmux.Pane(a.Binding.PaneID); p.Exists && !paneIsAgents(p, a) {
		return "", fmt.Errorf("agent %s: pane id %s now belongs to an unrelated pane (tmux server restarted?); not capturing it", a.ID, a.Binding.PaneID)
	}
	return m.Tmux.Capture(a.Binding.PaneID, lines)
}

// RetireForSession retires agentID after its DevX session was removed: it
// marks the agent retired, cancels its waiting tasks, and records an event.
// Records are kept. It is a no-op if the agent does not exist, is already
// retired, or belongs to a different session.
func (m *Manager) RetireForSession(agentID, session string) error {
	if _, err := m.Store.LoadAgent(agentID); errors.Is(err, ErrNotFound) {
		return nil
	} else if err != nil {
		return err
	}
	return m.Store.WithAgentLock(agentID, func() error {
		a, err := m.Store.LoadAgent(agentID)
		if err != nil {
			return err
		}
		if a.RetiredAt != nil || a.DevxSession != session {
			return nil
		}
		tasks, err := m.Store.ListTasks(agentID)
		if err != nil {
			return err
		}
		now := m.Store.now()
		for _, t := range tasks {
			switch t.State {
			case TaskWaiting:
				t.State, t.FinishedAt, t.Note = TaskCancelled, &now, "session removed"
			case TaskRunning:
				t.State, t.FinishedAt, t.Note = TaskUnknown, &now, "session removed while running"
			default:
				continue
			}
			if err := m.Store.SaveTask(t); err != nil {
				return err
			}
		}
		a.RetiredAt = &now
		if err := m.Store.SaveAgent(a); err != nil {
			return err
		}
		_, err = m.Store.AppendEvent(agentID, Event{Type: "agent_retired", Source: "devx", Data: map[string]any{"session": session}})
		return err
	})
}

// acceptedBindingBasis reports whether a migration binding event records a
// basis this build trusts.
func acceptedBindingBasis(b string) bool {
	return b == BasisMarker || b == BasisOwnerConfirmed || b == BasisEventLog
}
