package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jfox85/devx/internal/directory"
	"github.com/jfox85/devx/internal/managed"
)

// The agent API lets DevX's MCP server start and follow Boat jobs without a
// browser login. Its credential reaches only jobs and VMs it started itself:
// never the owner's sessions, the Mac worker, terminals or the directory.

const (
	defaultAgentVMs   = 3
	defaultAgentDaily = 20
)

func (p *pilotServer) agentRoutes(mux *http.ServeMux) error {
	if p.AgentToken == "" {
		return nil
	}
	if !directory.ValidToken.MatchString(p.AgentToken) || p.AgentToken == p.access.OwnerToken || p.AgentToken == p.access.ViewerToken || p.AgentMaxVMs < 0 || p.AgentMaxDaily < 0 {
		return errors.New("invalid agent access")
	}
	for _, worker := range p.access.Workers {
		if worker.Token == p.AgentToken {
			return errors.New("agent token must not be shared")
		}
	}
	want := sha256.Sum256([]byte("Bearer " + p.AgentToken))
	handle := func(pattern string, fn http.HandlerFunc) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			got := sha256.Sum256([]byte(r.Header.Get("Authorization")))
			if len(r.Header.Values("Authorization")) != 1 || subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
				http.Error(w, "unauthorized", 401)
				return
			}
			fn(w, r)
		})
	}
	handle("GET /v1/agent/hosts", p.agentHosts)
	handle("POST /v1/agent/jobs", func(w http.ResponseWriter, r *http.Request) { p.launch(w, r, true) })
	handle("GET /v1/agent/jobs/{id}", p.agentJob)
	handle("POST /v1/agent/jobs/{id}/send", p.agentSend)
	handle("POST /v1/agent/jobs/{id}/stop", p.agentStop)
	handle("POST /v1/agent/jobs/{id}/finish", p.agentFinish)
	return nil
}

func (p *pilotServer) agentVMs() int {
	if p.AgentMaxVMs > 0 {
		return p.AgentMaxVMs
	}
	return defaultAgentVMs
}

func (q *launchQueue) load(id string) (launchRecord, bool) {
	var j launchRecord
	if !boatRequestID.MatchString(id) {
		return j, false
	}
	data, err := os.ReadFile(filepath.Join(q.dir, id+".json"))
	return j, err == nil && json.Unmarshal(data, &j) == nil && j.View.Request == id
}

// agentHeld lists the VMs that agent jobs created and that still exist or are
// being created. The caller holds the queue lock.
func (p *pilotServer) agentHeld(state boatState) map[string]bool {
	held := map[string]bool{}
	for id, view := range p.launches.jobs {
		lease := slices.IndexFunc(state.Leases, func(l boatLease) bool { return l.Worker == view.Worker })
		if lease < 0 && view.terminal() || lease >= 0 && state.Leases[lease].State == "paused" {
			continue
		}
		if j, ok := p.launches.load(id); ok && j.Agent && j.Allocation != "" {
			held[view.Worker] = true
		}
	}
	return held
}

// agentMayLaunch returns why an agent may not use worker, or "".
func (p *pilotServer) agentMayLaunch(worker string, state boatState) string {
	held := p.agentHeld(state)
	if worker != "new-boat" {
		if !held[worker] {
			return "agents can only reuse a VM that an agent started"
		}
		return ""
	}
	if len(held) >= p.agentVMs() {
		return "agent VM limit reached; finish a VM or reuse one"
	}
	daily, recent := p.AgentMaxDaily, 0
	if daily == 0 {
		daily = defaultAgentDaily
	}
	for id, view := range p.launches.jobs {
		if time.Since(time.Unix(view.Created, 0)) < 24*time.Hour {
			if j, ok := p.launches.load(id); !ok || j.Agent && j.Allocation != "" {
				recent++
			}
		}
	}
	if recent >= daily {
		return "agents have started as many VMs as allowed in 24 hours; reuse one"
	}
	return ""
}

func (p *pilotServer) agentHosts(w http.ResponseWriter, r *http.Request) {
	state, err := p.boatCall(r.Context(), "state", boatRequest{})
	if err != nil {
		http.Error(w, "Boat is unavailable", 503)
		return
	}
	p.launches.mu.Lock()
	held := p.agentHeld(state)
	p.launches.mu.Unlock()
	type vm struct {
		Worker, Project, State string
		Deadline               int64
	}
	vms := []vm{}
	for _, l := range state.Leases {
		if held[l.Worker] {
			vms = append(vms, vm{l.Worker, l.Project, l.State, l.Deadline})
		}
	}
	result(w, map[string]any{"Projects": state.Projects, "Models": state.Models, "VMs": vms, "MaxVMs": p.agentVMs()})
}

func (p *pilotServer) agentRunner(w http.ResponseWriter, r *http.Request) (*launchRunner, context.CancelFunc) {
	p.launches.mu.Lock()
	j, ok := p.launches.load(r.PathValue("id"))
	p.launches.mu.Unlock()
	if !ok || !j.Agent {
		http.Error(w, "no such job", 404)
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	return &launchRunner{p, j, ctx, ownerSession{ID: managed.Random(), End: time.Now().Add(time.Minute)}}, cancel
}

type agentChat struct {
	Available bool
	Binding   struct {
		Instance string
		Session  string `json:"session_id"`
	}
	Snapshot struct {
		State    string
		Model    string
		Run      string `json:"run_id"`
		Messages []struct {
			Role, Text       string
			Error, Truncated bool
		}
		Followups     []json.RawMessage `json:"queued_followups"`
		Queue         []json.RawMessage
		QueuePaused   bool `json:"queue_paused"`
		NativePending bool `json:"native_pending"`
	}
}

// queued reports accepted messages Pi has not started: the transcript still
// ends in the answer to an earlier one.
func (c agentChat) queued() bool {
	return len(c.Snapshot.Followups) > 0 || len(c.Snapshot.Queue) > 0 || c.Snapshot.NativePending
}

func (a *launchRunner) chat() (agentChat, bool) {
	var c agentChat
	ok := a.View.Stage == "sent" && a.Query != "" && a.call(a.chatGrant(), "pi-chat"+a.Query, nil, &c) && c.Available
	return c, ok
}

// agentJob reports the launch and, once Pi has the prompt, the conversation's
// state and its answer to the latest message.
func (p *pilotServer) agentJob(w http.ResponseWriter, r *http.Request) {
	a, cancel := p.agentRunner(w, r)
	if a == nil {
		return
	}
	defer cancel()
	out := map[string]any{"Job": a.View}
	if c, ok := a.chat(); ok {
		answer, failed, truncated := "", false, false
		for i := len(c.Snapshot.Messages) - 1; i >= 0 && !c.queued(); i-- {
			m := c.Snapshot.Messages[i]
			if m.Role == "user" {
				break
			}
			if m.Role == "assistant" && (m.Text != "" || m.Error) {
				answer, failed, truncated = m.Text, m.Error, m.Truncated
				break
			}
		}
		out["Chat"] = map[string]any{"State": c.Snapshot.State, "Model": c.Snapshot.Model, "Answer": answer, "Failed": failed, "Truncated": truncated, "Queued": c.queued(), "Held": c.queued() && c.Snapshot.QueuePaused}
	}
	result(w, out)
}

// command sends one chat command. The caller's request id makes a retry safe.
func (a *launchRunner) command(w http.ResponseWriter, c agentChat, fields map[string]string) bool {
	fields["instance"], fields["session_id"] = c.Binding.Instance, c.Binding.Session
	var receipt struct {
		launchReceipt
		Error string
	}
	if !a.call(a.chatGrant(), "pi-chat/commands"+a.Query, fields, &receipt) || receipt.ID != fields["request_id"] {
		http.Error(w, "delivery unconfirmed; check the job before sending again", 502)
		return false
	}
	result(w, map[string]string{"State": receipt.State, "Error": receipt.Error})
	return receipt.State == "accepted"
}

func (p *pilotServer) agentSend(w http.ResponseWriter, r *http.Request) {
	var in struct{ Command, Prompt string }
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 400<<10))
	dec.DisallowUnknownFields()
	prompt := func() string { return strings.TrimSpace(in.Prompt) }
	if dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF || uuid.Validate(in.Command) != nil || prompt() == "" || len(in.Prompt) > 65536 || strings.HasPrefix(prompt(), "/") || strings.HasPrefix(prompt(), "!") {
		http.Error(w, "invalid message", 400)
		return
	}
	a, cancel := p.agentRunner(w, r)
	if a == nil {
		return
	}
	defer cancel()
	c, ok := a.chat()
	if !ok {
		http.Error(w, "the session is not running", 409)
		return
	}
	a.command(w, c, map[string]string{"action": "send", "text": in.Prompt, "delivery": "followUp", "request_id": in.Command})
}

func (p *pilotServer) agentStop(w http.ResponseWriter, r *http.Request) {
	a, cancel := p.agentRunner(w, r)
	if a == nil {
		return
	}
	defer cancel()
	c, ok := a.chat()
	if !ok || c.Snapshot.Run == "" {
		http.Error(w, "nothing is running", 409)
		return
	}
	if a.command(w, c, map[string]string{"action": "stop", "run_id": c.Snapshot.Run, "request_id": uuid.NewString()}) && len(c.Snapshot.Followups) > 0 && !c.Snapshot.QueuePaused {
		// Stop holds the messages queued behind the turn. Only the turn was
		// cancelled, so let them run once Pi is idle,
		// unless someone had already paused them.
		a.call(a.chatGrant(), "pi-chat/commands"+a.Query, map[string]string{"action": "queue_resume", "instance": c.Binding.Instance, "session_id": c.Binding.Session, "request_id": uuid.NewString()}, nil)
	}
}

func (q *launchQueue) ownerMark(worker string) string { return filepath.Join(q.dir, worker+".owner") }

// noteOwnerUse records, before it happens, that the owner is about to work on
// a VM an agent started. Agents can then no longer stop it, even if the work
// leaves no session to find, such as a terminal. Just reading a chat does not
// count; messages sent to one are recorded by the relay. It answers the request and returns false if this cannot be saved.
func (p *pilotServer) noteOwnerUse(w http.ResponseWriter, r *http.Request) bool {
	if p.launches == nil || r.Method != http.MethodPost {
		return true
	}
	switch r.URL.Path {
	case "/pilot/api/create", "/pilot/api/boat/jobs", "/pilot/api/boat/resume", "/pilot/api/terminal", "/pilot/api/resume", "/pilot/api/resume-full":
	default:
		return true
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 400<<10))
	if err != nil {
		http.Error(w, "invalid request", 400)
		return false
	}
	r.Body = io.NopCloser(bytes.NewReader(data))
	var in struct{ Worker, ID string }
	_ = json.Unmarshal(data, &in) // the handler reports a malformed body
	worker := in.Worker
	if worker == "" {
		worker, _, _ = strings.Cut(in.ID, "~")
	}
	if !p.markOwnerUse(worker) {
		http.Error(w, "could not record use of this VM", 503)
		return false
	}
	return true
}

// markOwnerUse makes worker the owner's if an agent started it. It returns
// false if that could not be saved.
func (p *pilotServer) markOwnerUse(worker string) bool {
	if p.launches == nil || !boatID.MatchString(worker) {
		return true
	}
	p.launches.mu.Lock()
	defer p.launches.mu.Unlock()
	for id, view := range p.launches.jobs {
		if view.Worker != worker {
			continue
		}
		if j, ok := p.launches.load(id); !ok || j.Agent {
			return os.WriteFile(p.launches.ownerMark(worker), nil, 0600) == nil
		}
	}
	return true
}

// onlyAgentSessions reports whether everything on worker was started by an
// agent and the owner never worked there. Unreadable state counts as no:
// stopping a VM ends all its sessions. The caller holds the queue lock.
func (p *pilotServer) onlyAgentSessions(ctx context.Context, worker string) bool {
	rec := httptest.NewRecorder()
	p.directory(rec, httptest.NewRequestWithContext(ctx, "GET", "/?limit=100&worker="+worker, nil), "")
	var page directory.Page
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &page) != nil || page.Next != "" {
		return false
	}
	if _, err := os.Lstat(p.launches.ownerMark(worker)); !errors.Is(err, os.ErrNotExist) {
		return false
	}
	started := map[string]bool{}
	for id, view := range p.launches.jobs {
		if view.Worker != worker {
			continue
		}
		j, ok := p.launches.load(id)
		if !ok || !j.Agent {
			return false
		}
		started[view.Session] = true
	}
	return !slices.ContainsFunc(page.Sessions, func(s directory.Session) bool { return !started[s.ID] })
}

// agentFinish snapshots and stops the VM, ending every session on it. It
// refuses while the owner has a session there.
func (p *pilotServer) agentFinish(w http.ResponseWriter, r *http.Request) {
	a, cancel := p.agentRunner(w, r)
	if a == nil {
		return
	}
	defer cancel()
	// Held until the VM is asked to stop, so no owner work can slip in between.
	p.launches.mu.Lock()
	defer p.launches.mu.Unlock()
	if !p.onlyAgentSessions(a.ctx, a.View.Worker) {
		http.Error(w, "the owner has used this VM, or its sessions could not be checked; the owner must stop it", 409)
		return
	}
	if _, err := p.boatCall(a.ctx, "pause", boatRequest{Worker: a.View.Worker}); err != nil {
		http.Error(w, "stop unconfirmed; check the VM", 503)
		return
	}
	result(w, map[string]bool{"ok": true})
}
