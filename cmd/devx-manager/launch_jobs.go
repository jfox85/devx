package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jfox85/devx/internal/directory"
	"github.com/jfox85/devx/internal/managed"
)

// Persist before acknowledging a mobile request. No browser cookie or worker
// grant survives the handoff. Only the private job file contains prompt text.
type launchInput struct{ Request, Worker, Project, Name, Model, Prompt string }
type launchView struct {
	Request, Worker, Project, Name, Session, Stage, Detail string
	Created                                                int64
}
type launchRecord struct {
	View                                                             launchView
	Fingerprint, Model, Prompt, Allocation, Command, Instance, Query string
	// Agent marks a job started with the agent credential.
	Agent bool `json:",omitempty"`
}
type launchQueue struct {
	mu   sync.Mutex
	dir  string
	jobs map[string]launchView
}

func (v launchView) terminal() bool {
	return v.Stage == "sent" || v.Stage == "failed" || v.Stage == "uncertain" || v.Stage == "created"
}
func (q *launchQueue) save(j launchRecord) error {
	f, err := os.CreateTemp(q.dir, ".pending-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = json.NewEncoder(f).Encode(j); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err = os.Rename(f.Name(), filepath.Join(q.dir, j.View.Request+".json")); err != nil {
		return err
	}
	q.jobs[j.View.Request] = j.View
	return nil
}
func (p *pilotServer) loadLaunches(dir string) error {
	q := &launchQueue{dir: filepath.Join(dir, "boat-launches"), jobs: map[string]launchView{}}
	if err := os.MkdirAll(q.dir, 0700); err != nil {
		return err
	}
	p.launches = q
	entries, err := os.ReadDir(q.dir)
	if err != nil {
		return err
	}
	var resume []launchRecord
	state, stateErr := p.boatCall(context.Background(), "state", boatRequest{})
	for _, entry := range entries {
		path := filepath.Join(q.dir, entry.Name())
		if strings.HasPrefix(entry.Name(), ".pending-") {
			_ = os.Remove(path)
			continue
		}
		if !strings.HasSuffix(path, ".json") {
			continue
		}
		var j launchRecord
		b, err := os.ReadFile(path)
		if err != nil || json.Unmarshal(b, &j) != nil || !boatRequestID.MatchString(j.View.Request) || entry.Name() != j.View.Request+".json" || !boatID.MatchString(j.View.Worker) {
			return errors.New("invalid Boat launch file")
		}
		if j.View.terminal() && time.Since(time.Unix(j.View.Created, 0)) > 14*24*time.Hour {
			// An agent's VM must stay counted for as long as it exists.
			exists := stateErr != nil || slices.ContainsFunc(state.Leases, func(l boatLease) bool { return l.Worker == j.View.Worker })
			if !j.Agent || !exists {
				_ = os.Remove(path)
				continue
			}
		}
		q.jobs[j.View.Request] = j.View
		if !j.View.terminal() {
			resume = append(resume, j)
		}
	}
	for _, j := range resume {
		go p.runLaunch(j)
	}
	return nil
}
func (p *pilotServer) launchAPI(w http.ResponseWriter, r *http.Request) { p.launch(w, r, false) }
func (p *pilotServer) launch(w http.ResponseWriter, r *http.Request, agent bool) {
	q := p.launches
	if q == nil {
		http.NotFound(w, r)
		return
	}
	if r.Method == "GET" {
		q.mu.Lock()
		views := make([]launchView, 0, len(q.jobs))
		for _, v := range q.jobs {
			if time.Since(time.Unix(v.Created, 0)) < 14*24*time.Hour {
				views = append(views, v)
			}
		}
		q.mu.Unlock()
		slices.SortFunc(views, func(a, b launchView) int { return int(b.Created - a.Created) })
		writePilotJSONWithETag(w, r, views)
		return
	}
	var in launchInput
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 400<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF || !boatRequestID.MatchString(in.Request) ||
		!directory.ValidID.MatchString(in.Name) || strings.HasSuffix(in.Name, "-web") || !directory.ValidID.MatchString(in.Project) ||
		(in.Worker != "new-boat" && !boatID.MatchString(in.Worker)) || len(in.Prompt) > 65536 || strings.HasPrefix(strings.TrimSpace(in.Prompt), "/") || strings.HasPrefix(strings.TrimSpace(in.Prompt), "!") {
		http.Error(w, "invalid launch", 400)
		return
	}
	data, _ := json.Marshal(in)
	fingerprint := fmt.Sprintf("%x", sha256.Sum256(data))
	q.mu.Lock()
	defer q.mu.Unlock()
	if v, ok := q.jobs[in.Request]; ok {
		var old launchRecord
		b, err := os.ReadFile(filepath.Join(q.dir, in.Request+".json"))
		if err != nil || json.Unmarshal(b, &old) != nil || old.Fingerprint != fingerprint || old.Agent != agent {
			http.Error(w, "request changed", 409)
			return
		}
		result(w, v)
		return
	}
	state, err := p.boatCall(r.Context(), "state", boatRequest{})
	if err != nil || !slices.Contains(state.Projects, in.Project) || (in.Model != "" && !slices.Contains(state.Models.Models, in.Model)) {
		http.Error(w, "project or model unavailable", 409)
		return
	}
	j := launchRecord{View: launchView{Request: in.Request, Worker: in.Worker, Project: in.Project, Name: in.Name, Created: time.Now().Unix(), Stage: "queued"}, Fingerprint: fingerprint, Prompt: in.Prompt, Model: in.Model, Command: uuid.NewString(), Agent: agent}
	if agent {
		if message := p.agentMayLaunch(in.Worker, state); message != "" {
			http.Error(w, message, 409)
			return
		}
	}
	if in.Worker == "new-boat" {
		j.Allocation = strings.ReplaceAll(uuid.NewString(), "-", "")
		j.View.Worker = "Boat-" + j.Allocation[:24]
	} else if !slices.ContainsFunc(state.Leases, func(l boatLease) bool { return l.Worker == in.Worker && l.Project == in.Project && l.active() }) {
		http.Error(w, "inactive worker", 409)
		return
	}
	if err = q.save(j); err != nil {
		http.Error(w, "could not save launch", 503)
		return
	}
	p.emitEvent("boats", "job")
	go p.runLaunch(j)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	result(w, j.View)
}

// Use the same catalog, grants, signed instance checks and loopback worker
// endpoints as interactive sessions. Never accept a guest-supplied URL.
type launchRunner struct {
	*pilotServer
	launchRecord
	ctx   context.Context
	login ownerSession
}

func (a *launchRunner) stage(stage, detail string) bool {
	prevStage := a.View.Stage
	a.View.Stage = stage
	a.View.Detail = detail
	if a.View.terminal() || stage == "sending" {
		a.Prompt = ""
	}
	q := a.launches
	q.mu.Lock()
	err := q.save(a.launchRecord)
	q.mu.Unlock()
	if err != nil {
		return false
	}
	if prevStage != stage {
		a.emitEvent("boats", "job")
		if stage == "sent" || stage == "created" {
			a.emitEvent("directory", "job")
		}
	}
	return true
}
func (a *launchRunner) grant(action string, fields any) string {
	data, _ := json.Marshal(fields)
	r := httptest.NewRequestWithContext(a.ctx, "POST", "/pilot/api/"+action, bytes.NewReader(data))
	w := httptest.NewRecorder()
	if action == "create" {
		a.issueCreate(w, r, a.login)
	} else {
		a.issue(w, r, a.login)
	}
	var g struct {
		Token   string
		Session directory.Session
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &g) != nil {
		return ""
	}
	if action != "create" && (g.Session.ID != a.View.Session || g.Session.Name != a.View.Name || g.Session.Agent != "pi") {
		return ""
	}
	return g.Token
}
func (a *launchRunner) call(token, path string, body any, out any) bool {
	if token == "" {
		return false
	}
	l := a.lease(a.ctx, a.View.Worker)
	if l.Worker == "" || l.Project != a.View.Project {
		return false
	}
	method := "GET"
	var data []byte
	if body != nil {
		method = "POST"
		if _, empty := body.(struct{}); !empty {
			var err error
			data, err = json.Marshal(body)
			if err != nil {
				return false
			}
		}
	}
	req, err := http.NewRequestWithContext(a.ctx, method, "http://127.0.0.1:"+strconv.Itoa(l.Port)+"/api/"+path, bytes.NewReader(data))
	if err != nil {
		return false
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Origin", a.Manager)
	req.Header.Set("Content-Type", "application/json")
	c := http.Client{Timeout: 35 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := c.Do(req)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	return res.StatusCode >= 200 && res.StatusCode < 300 && (out == nil || json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(out) == nil)
}
func (a *launchRunner) until(limit time.Duration, check func() bool) bool {
	end := time.Now().Add(limit)
	for a.ctx.Err() == nil && time.Now().Before(end) {
		if check() {
			return true
		}
		select {
		case <-a.ctx.Done():
			return false
		case <-time.After(2 * time.Second):
		}
	}
	return false
}

// Exact output of the trusted deploy/boat/layout adapter. A different digest
// requires interactive review, even when the window titles have not changed.
func boatLayout(project, name string) string {
	pane := func(title, cmd string) string {
		return fmt.Sprintf(`{"window_name": %q, "panes": [%q], "shell_command_before": ["export SESSION_NAME=%s"]}`, title, cmd, name)
	}
	windows := []string{pane("pi", "devx pi -c"), pane("shell", "exec bash -i")}
	if project == "devx" {
		windows = append(windows, pane("services", `devx web --config "$HOME/.devx-worker/preview.yaml"`))
	}
	data := fmt.Sprintf(`{"session_name": %q, "start_directory": "/home/user/project/.worktrees/%s", "windows": [%s]}`, name, name, strings.Join(windows, ", "))
	sum := sha256.Sum256([]byte(data))
	return hex.EncodeToString(sum[:])
}
func (p *pilotServer) runLaunch(j launchRecord) {
	end := time.Unix(j.View.Created, 0).Add(15 * time.Minute)
	ctx, cancel := context.WithDeadline(context.Background(), end)
	defer cancel()
	a := &launchRunner{p, j, ctx, ownerSession{ID: managed.Random(), End: end}}
	v := &a.View
	fail := func(message string) { a.stage("failed", message) }
	if v.Stage == "sending" {
		a.receipt()
		return
	}
	if ctx.Err() != nil {
		fail("Startup expired. Check the session before retrying.")
		return
	}
	if v.Stage == "creating" {
		fail("Worktree creation interrupted. Check sessions before retrying.")
		return
	}
	if v.Stage == "queued" && j.Allocation != "" {
		if !a.until(time.Minute, func() bool {
			_, err := p.boatCall(ctx, "start", boatRequest{Request: j.Allocation, Project: v.Project})
			return err == nil
		}) {
			fail("VM creation unconfirmed. Check Boat before retrying.")
			return
		}
	}
	if v.Session == "" {
		if !a.stage("enrolling", "") {
			return
		}
		var token string
		a.until(10*time.Minute, func() bool {
			state, err := p.boatCall(ctx, "state", boatRequest{})
			if err != nil {
				return false
			}
			for _, l := range state.Leases {
				if l.Worker == v.Worker {
					if l.State == "creating" || l.State == "installing" {
						return false
					}
					if !l.active() || l.Project != v.Project {
						return true
					}
					token = a.grant("create", map[string]string{"Worker": v.Worker, "Project": v.Project, "Name": v.Name, "Model": a.Model, "Agent": "pi"})
					return token != ""
				}
			}
			return true
		})
		if token == "" {
			fail("Worker unavailable. Check VM status.")
			return
		}
		if !a.stage("creating", "") {
			return
		}
		var created struct{ ID string }
		if !a.call(token, "create", struct{}{}, &created) || !strings.HasPrefix(created.ID, v.Worker+"~si_") || !directory.ValidID.MatchString(strings.TrimPrefix(created.ID, v.Worker+"~")) {
			fail("Worktree not confirmed. Check sessions before retrying.")
			return
		}
		v.Session = created.ID
		if a.Prompt == "" {
			a.stage("created", "")
			return
		}
		if !a.stage("layout", "") {
			return
		}
	}
	query := "?name=" + url.QueryEscape(v.Name)
	if v.Stage == "layout" {
		var plan struct {
			Full struct {
				Layout      string
				AutoApprove bool
			}
		}
		if !a.until(100*time.Second, func() bool { return a.call(a.chatGrant(), "resume-plan"+query, nil, &plan) }) || plan.Full.AutoApprove || plan.Full.Layout != boatLayout(v.Project, v.Name) {
			fail("Startup needs review. Open the session. No prompt sent.")
			return
		}
		token := a.grant("resume-full", map[string]string{"ID": v.Session, "Layout": plan.Full.Layout})
		if token == "" {
			fail("Worker unavailable. No prompt sent.")
			return
		}
		if !a.stage("starting", "") {
			return
		}
		// On a lost response, discover the running Pi instead of replaying tmux.
		a.call(token, "resume-full", struct{}{}, nil)
	}
	var binding struct {
		Instance string
		Session  string `json:"session_id"`
	}
	if !a.until(100*time.Second, func() bool {
		token := a.chatGrant()
		var tabs struct {
			Windows []struct {
				Name  string
				Index int
			}
		}
		if !a.call(token, "windows"+query, nil, &tabs) {
			return false
		}
		for _, win := range tabs.Windows {
			if win.Name != "pi" {
				continue
			}
			var chat struct {
				Available bool
				Binding   struct {
					Instance string
					Session  string `json:"session_id"`
				}
				Snapshot struct {
					State    string
					Messages []json.RawMessage
					ReadOnly bool `json:"read_only"`
					Waiting  any
				}
			}
			a.Query = query + "&window=" + strconv.Itoa(win.Index)
			if !a.call(token, "pi-chat"+a.Query, nil, &chat) || !chat.Available {
				continue
			}
			if len(chat.Snapshot.Messages) > 0 || chat.Snapshot.ReadOnly {
				return true
			}
			if chat.Snapshot.State != "idle" || chat.Snapshot.Waiting != nil && chat.Snapshot.Waiting != false {
				return false
			}
			binding = chat.Binding
			return true
		}
		return false
	}) || binding.Instance == "" || binding.Session == "" {
		fail("No empty, ready Pi chat found. No prompt sent.")
		return
	}
	token := a.chatGrant()
	if token == "" {
		fail("Pi disconnected. No prompt sent.")
		return
	}
	a.Instance = binding.Instance
	cmd := map[string]string{"action": "send", "text": a.Prompt, "instance": binding.Instance, "session_id": binding.Session, "request_id": a.Command}
	if !a.stage("sending", "") {
		return
	}
	var receipt launchReceipt
	if a.call(token, "pi-chat/commands"+a.Query, cmd, &receipt) && a.finishReceipt(receipt) {
		return
	}
	a.receipt()
}
func (a *launchRunner) chatGrant() string {
	return a.grant("grant", map[string]string{"ID": a.View.Session})
}

type launchReceipt struct {
	ID    string `json:"request_id"`
	State string
}

func (a *launchRunner) finishReceipt(r launchReceipt) bool {
	if r.ID != a.Command {
		return false
	}
	switch r.State {
	case "accepted":
		a.stage("sent", "")
	case "rejected":
		a.stage("failed", "Pi rejected the prompt.")
	default:
		return false
	}
	return true
}
func (a *launchRunner) receipt() {
	if !a.until(90*time.Second, func() bool {
		var r launchReceipt
		return a.call(a.chatGrant(), "pi-chat/commands"+a.Query+"&instance="+url.QueryEscape(a.Instance)+"&request_id="+a.Command, nil, &r) && a.finishReceipt(r)
	}) {
		a.stage("uncertain", "Delivery unconfirmed. Check the conversation before sending again.")
	}
}
