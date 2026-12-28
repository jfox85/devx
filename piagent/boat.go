package piagent

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

// Boat jobs run Pi on a boat.dev VM through the DevX manager's agent API.
// Nothing about them is stored here: a job's id comes from the caller's
// idempotency key, and the manager recognises a repeated id.

// HostBoat starts a new VM; a "Boat-<id>" host reuses one an agent started.
const (
	HostLocal = "local"
	HostBoat  = "boat"
)

var (
	boatJobPattern = regexp.MustCompile(`^boat_[0-9a-f]{32}$`)
	boatVMPattern  = regexp.MustCompile(`^Boat-[0-9a-f]{24}$`)
)

// IsBoatJob reports an id returned for a job on a Boat VM.
func IsBoatJob(id string) bool { return boatJobPattern.MatchString(id) }

// HostError is a refused or failed Boat request.
type HostError struct {
	Message string
	// Uncertain means the request may have taken effect.
	Uncertain bool
}

func (e *HostError) Error() string { return e.Message }

type boatHosts struct {
	Projects []string
	Models   struct {
		Models  []string `json:"models"`
		Default string   `json:"default"`
	}
	VMs []struct {
		Worker, Project, State string
		Deadline               int64
	}
	MaxVMs int
}

func (m *Manager) boatEnabled() bool { return m.Config.BoatManager != "" }

func (m *Manager) boatCall(method, path string, in, out any) error {
	if err := m.launchPolicyUsable(); err != nil {
		return err
	}
	if !m.boatEnabled() {
		return &HostError{Message: "Boat hosts are not configured (pi_mcp.boat in the owner's DevX config)"}
	}
	base, err := url.Parse(m.Config.BoatManager)
	if err != nil || base.Host == "" || base.User != nil || base.Path != "" || (base.Scheme != "https" && base.Hostname() != "127.0.0.1") {
		return &HostError{Message: "pi_mcp.boat.manager must be an https origin"}
	}
	file := m.Config.BoatTokenFile
	info, err := os.Lstat(file)
	if err != nil || !filepath.IsAbs(file) || !info.Mode().IsRegular() || info.Size() > 4096 || (runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0) {
		return &HostError{Message: "pi_mcp.boat.token_file must be an absolute path to a private (0600) file"}
	}
	token, err := os.ReadFile(file)
	if err != nil {
		return &HostError{Message: "the Boat token file could not be read"}
	}
	var body io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, m.Config.BoatManager+"/v1/agent/"+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(token)))
	req.Header.Set("Content-Type", "application/json")
	client := http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return &HostError{Message: "the DevX manager could not be reached; retry with the same idempotency_key", Uncertain: method != http.MethodGet}
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if res.StatusCode == http.StatusNotFound && method == http.MethodGet && strings.HasPrefix(path, "jobs/") {
		return ErrNotFound
	}
	if res.StatusCode < 200 || res.StatusCode > 299 {
		message := strings.TrimSpace(string(data))
		if len(message) > 200 {
			message = message[:200]
		}
		return &HostError{Message: fmt.Sprintf("the DevX manager refused (%d): %s", res.StatusCode, message), Uncertain: res.StatusCode >= 500 && method != http.MethodGet}
	}
	if err != nil || json.Unmarshal(data, out) != nil {
		return &HostError{Message: "the DevX manager sent an unreadable reply", Uncertain: method != http.MethodGet}
	}
	return nil
}

// Hosts lists where a task can run, for pi_list_models.
func (m *Manager) Hosts() []map[string]any {
	hosts := []map[string]any{{"host": HostLocal, "agents": []string{HarnessPi, HarnessAgy}, "default": true}}
	if !m.boatEnabled() {
		return hosts
	}
	boat := map[string]any{"host": HostBoat, "agents": []string{HarnessPi}, "models": []string{}}
	var state boatHosts
	if err := m.boatCall(http.MethodGet, "hosts", nil, &state); err != nil {
		boat["error"] = Redact(err.Error())
	} else {
		vms := []map[string]any{}
		for _, vm := range state.VMs {
			vms = append(vms, map[string]any{"host": vm.Worker, "project": vm.Project, "state": vm.State, "expires": time.Unix(vm.Deadline, 0).UTC()})
		}
		boat["models"], boat["default_model"], boat["projects"] = append([]string{}, state.Models.Models...), state.Models.Default, state.Projects
		boat["running_vms"], boat["max_vms"] = vms, state.MaxVMs
	}
	return append(hosts, boat)
}

// boatModel picks a VM's name for a model: the exact one, or the same model
// under another provider's name.
func boatModel(requested string, valid []string) (string, error) {
	if ref, err := resolveModelRef(requested, valid); err == nil {
		return ref, nil
	}
	_, id, _ := strings.Cut(requested, "/")
	if ref, err := resolveModelRef(id, valid); id != "" && err == nil {
		return ref, nil
	}
	return "", &ModelError{Requested: requested, Agent: HostBoat, Reason: "unknown_or_unavailable", Suggestions: suggestModels(requested, valid), Valid: valid}
}

// StartBoat starts Pi on a Boat VM. host is HostBoat or a VM to reuse.
func (m *Manager) StartBoat(req StartRequest, host string) (map[string]any, error) {
	if err := validateIdemKey(req.IdempotencyKey); err != nil {
		return nil, err
	}
	if err := validatePrompt(req.Prompt); err != nil {
		return nil, err
	}
	if err := boatPrompt(req.Prompt); err != nil {
		return nil, err
	}
	if err := m.launchPolicyUsable(); err != nil {
		return nil, err
	}
	if !m.projectAllowed(req.Project) {
		return nil, denied("project %q is not in the pi_mcp allowlist", req.Project)
	}
	harness, err := normalizeHarness(req.Agent)
	if err != nil {
		return nil, err
	}
	requested := strings.TrimSpace(req.Model)
	if err := checkModelSyntax(requested); err != nil {
		return nil, err
	}
	if harness == HarnessAgy || IsGeminiModel(requested) || strings.HasPrefix(requested, "agy/") {
		return nil, &HostError{Message: "Boat VMs run Pi only, so Gemini and Antigravity are unavailable there; use host \"local\". Nothing was started"}
	}
	var state boatHosts
	if err := m.boatCall(http.MethodGet, "hosts", nil, &state); err != nil {
		return nil, err
	}
	model := state.Models.Default
	if requested != "" {
		if model, err = boatModel(requested, state.Models.Models); err != nil {
			return nil, err
		}
	}
	id := hashKey("boat", req.IdempotencyKey)
	name := req.SessionName
	if name == "" {
		name = "agent-" + id[:12]
	}
	worker := "new-boat"
	if host != HostBoat {
		worker = host
	}
	var job boatJobView
	err = m.boatCall(http.MethodPost, "jobs", map[string]string{"Request": id, "Worker": worker, "Project": req.Project, "Name": name, "Model": model, "Prompt": req.Prompt}, &job)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"agent_id": "boat_" + id, "task_id": "boat_" + id, "session": job.Name, "agent": HarnessPi, "host": job.Worker, "launch_model": model, "delivery": "queued", "stage": job.Stage,
		"next": "Follow it with pi_status. A new VM takes a few minutes. Call pi_finish_host when the VM is no longer needed."}
	if requested != "" && !strings.EqualFold(model, requested) {
		out["note"] = fmt.Sprintf("%s runs on Boat as %s", requested, model)
	}
	return out, nil
}

// boatPrompt refuses text the VM's Pi would take as a command.
func boatPrompt(prompt string) error {
	if p := strings.TrimSpace(prompt); strings.HasPrefix(p, "/") || strings.HasPrefix(p, "!") {
		return fmt.Errorf("a prompt for a Boat VM cannot start with / or !")
	}
	return nil
}

type boatJobView struct{ Worker, Project, Name, Stage, Detail string }

type boatStatus struct {
	Job  boatJobView
	Chat *struct {
		State, Model, Answer string
		Failed, Truncated    bool
		// Queued: an accepted message has not started. Held: nor will it
		// until someone resolves the queue in the session.
		Queued, Held bool
	}
}

func (s boatStatus) state() string {
	switch {
	case s.Job.Stage == "failed":
		return TaskFailed
	case s.Job.Stage == "uncertain":
		return TaskUnknown
	case s.Job.Stage != "sent":
		return TaskWaiting
	case s.Chat == nil:
		return TaskUnknown
	case s.Chat.Held && s.Chat.State == "idle":
		return TaskUnknown
	case s.Chat.State != "idle" || s.Chat.Queued:
		return TaskRunning
	case s.Chat.Failed:
		return TaskFailed
	case s.Chat.Answer == "":
		// Accepted but not started yet, or it ended without a word.
		return TaskRunning
	}
	return TaskCompleted
}

// BoatStatus describes a job and its answer to the latest message.
func (m *Manager) BoatStatus(id string) (map[string]any, error) {
	s, err := m.fetchBoat(id)
	if err != nil {
		return nil, err
	}
	task := map[string]any{"task_id": id, "agent_id": id, "state": s.state(), "stage": s.Job.Stage}
	if s.Job.Detail != "" {
		task["note"] = s.Job.Detail
	}
	if s.Job.Stage == "sent" && s.Chat == nil {
		task["note"] = "the VM or its Pi is not reachable (starting, paused or finished)"
	}
	agent := map[string]any{"agent_id": id, "agent": HarnessPi, "host": s.Job.Worker, "project": s.Job.Project, "session": s.Job.Name}
	if s.Chat != nil && s.Chat.Held {
		task["note"] = "a queued message is held in the session; a person must resume or remove it there"
	}
	if s.Chat != nil {
		text := Redact(s.Chat.Answer)
		excerpt, cut := tailExcerpt(text, MaxExcerptBytes)
		task["result_excerpt"], task["result_excerpt_truncated"], task["result_bytes"] = excerpt, cut, len(text)
		agent["model"], agent["state"] = s.Chat.Model, s.Chat.State
	}
	return map[string]any{"task": task, "agent": agent}, nil
}

// BoatResult reads the latest answer in chunks, like Result.
func (m *Manager) BoatResult(id string, offset, maxBytes int) (map[string]any, error) {
	s, err := m.fetchBoat(id)
	if err != nil {
		return nil, err
	}
	text := ""
	if s.Chat != nil {
		text = Redact(s.Chat.Answer)
	}
	if offset < 0 || offset > len(text) {
		return nil, fmt.Errorf("offset %d is outside the result (0..%d)", offset, len(text))
	}
	if maxBytes < 4 || maxBytes > MaxResultChunk {
		maxBytes = MaxResultChunk
	}
	chunk, _ := headExcerpt(text[offset:], maxBytes)
	next := offset + len(chunk)
	out := map[string]any{"task_id": id, "state": s.state(), "available": s.Chat != nil, "offset": offset, "next_offset": next, "total_bytes": len(text), "eof": next >= len(text), "text": chunk}
	if s.Chat != nil {
		out["model"] = s.Chat.Model
		if s.Chat.Truncated {
			out["truncated_at_source"] = true
		}
	}
	return out, nil
}

func (m *Manager) fetchBoat(id string) (boatStatus, error) {
	var s boatStatus
	err := m.boatCall(http.MethodGet, "jobs/"+strings.TrimPrefix(id, "boat_"), nil, &s)
	return s, err
}

// SendBoat queues a follow-up in the job's conversation.
func (m *Manager) SendBoat(req SendRequest) (map[string]any, error) {
	if err := validateIdemKey(req.IdempotencyKey); err != nil {
		return nil, err
	}
	if err := errors.Join(validatePrompt(req.Prompt), boatPrompt(req.Prompt)); err != nil {
		return nil, err
	}
	if strings.TrimSpace(req.Model) != "" {
		return nil, &HostError{Message: "the model of a Boat session cannot be changed; start another with the model you want. Nothing was queued"}
	}
	// The same key gives the same command id, which Pi's bridge deduplicates.
	h := hashKey("boat-send", req.AgentID, req.IdempotencyKey)
	command := h[:8] + "-" + h[8:12] + "-4" + h[13:16] + "-8" + h[17:20] + "-" + h[20:32]
	return m.boatCommand(req.AgentID, "send", map[string]string{"Command": command, "Prompt": req.Prompt})
}

// CancelBoat stops the running turn.
func (m *Manager) CancelBoat(id string) (map[string]any, error) {
	return m.boatCommand(id, "stop", nil)
}

func (m *Manager) boatCommand(id, action string, in any) (map[string]any, error) {
	var receipt struct{ State, Error string }
	if err := m.boatCall(http.MethodPost, "jobs/"+strings.TrimPrefix(id, "boat_")+"/"+action, in, &receipt); err != nil {
		return nil, err
	}
	if receipt.State == "rejected" {
		return nil, &HostError{Message: "Pi on the VM refused: " + Redact(receipt.Error)}
	}
	return map[string]any{"task_id": id, "agent_id": id, "delivery": receipt.State}, nil
}

// FinishBoat snapshots and stops the VM a job runs on.
func (m *Manager) FinishBoat(id string) (map[string]any, error) {
	var ok map[string]any
	if err := m.boatCall(http.MethodPost, "jobs/"+strings.TrimPrefix(id, "boat_")+"/finish", nil, &ok); err != nil {
		return nil, err
	}
	return map[string]any{"task_id": id, "stopping": true}, nil
}
