package web

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/jfox85/devx/config"
	"github.com/jfox85/devx/session"
	"github.com/spf13/viper"
)

// Prompt-first start: the owner types what they want, DevX names the session
// from the prompt, creates it, starts the agent and sends the prompt.
//
// The name (branch, worktree, tmux session) comes from the prompt's own words
// so the session can be created at once. A model-written title replaces the
// display name a moment later, when session_title_model is configured.

type startSessionRequest struct {
	Prompt  string `json:"prompt"`
	Name    string `json:"name"`
	Project string `json:"project"`
	Target  string `json:"target"`
	Agent   string `json:"agent"`
	Yolo    bool   `json:"yolo"`
	Model   string `json:"model"`
	Effort  string `json:"effort"`
	// Title names the session instead of the prompt's first words.
	Title string `json:"title"`
	// Handoff names the artifact this prompt came from, if any.
	Handoff *handoffRef `json:"handoff"`
	startFiles
}

// First-prompt states reported by GET /api/sessions/start-status.
const (
	firstPromptStarting = "starting" // the session or its agent is still coming up
	firstPromptSent     = "sent"     // the agent accepted the prompt
	firstPromptManual   = "manual"   // DevX cannot send to this agent; the owner sends it
	firstPromptFailed   = "failed"   // the agent never accepted it; the owner sends it
	// firstPromptSkipped: the session already had a conversation by the time
	// its agent was ready, so sending the prompt would have repeated it.
	firstPromptSkipped = "skipped"
)

type firstPrompt struct {
	mu      sync.Mutex
	State   string
	Message string
	// Files are where the agent can read the files that came with the prompt.
	// A prompt handed back to the owner names them.
	Files []string
}

func (p *firstPrompt) setFiles(files []string) {
	p.mu.Lock()
	p.Files = files
	p.mu.Unlock()
}

func (p *firstPrompt) set(state, message string) {
	p.mu.Lock()
	p.State, p.Message = state, message
	p.mu.Unlock()
}

// setIfStarting sets the state only while the start has not settled.
func (p *firstPrompt) setIfStarting(state, message string) {
	p.mu.Lock()
	if p.State == firstPromptStarting {
		p.State, p.Message = state, message
	}
	p.mu.Unlock()
}

var (
	firstPrompts sync.Map // session name -> *firstPrompt

	// Test seams.
	runSessionCreate   = runSelfWithProgress
	firstPromptPoll    = 500 * time.Millisecond
	firstPromptTimeout = 90 * time.Second
	// firstPromptSettle is how long to wait for the agent to confirm a prompt
	// it has taken but not yet acknowledged.
	firstPromptSettle = 15 * time.Second
	generateTitle     = generateSessionTitle
	branchTaken       = sessionBranchTaken
	runPrefetchOrigin = session.PrefetchOrigin
	prefetchInFlight  sync.Map // projectPath -> struct{}

	// maxConcurrentStarts caps how many prompt-first starts run at once. Each
	// one creates a worktree and starts an agent, so a runaway client must not
	// be able to queue them without limit.
	maxConcurrentStarts int32 = 8
	activeStarts        atomic.Int32
)

// startTracker counts a server's prompt-first starts that are still running,
// so Shutdown (and tests) can wait for them. It is a counter with a channel
// rather than a sync.WaitGroup because a wait can be abandoned when its
// deadline passes, and a WaitGroup must not be added to while such a wait is
// still outstanding.
type startTracker struct {
	mu   sync.Mutex
	n    int
	idle chan struct{} // closed when n returns to zero
}

func (t *startTracker) add() {
	t.mu.Lock()
	if t.n == 0 {
		t.idle = make(chan struct{})
	}
	t.n++
	t.mu.Unlock()
}

func (t *startTracker) done() {
	t.mu.Lock()
	if t.n--; t.n == 0 {
		close(t.idle)
	}
	t.mu.Unlock()
}

// wait returns when no start is running, or when ctx ends.
func (t *startTracker) wait(ctx context.Context) {
	t.mu.Lock()
	n, idle := t.n, t.idle
	t.mu.Unlock()
	if n == 0 {
		return
	}
	select {
	case <-idle:
	case <-ctx.Done():
	}
}

// startStoppedMessage is what a start reports when the server shut down first.
const startStoppedMessage = "DevX stopped before the agent was ready. Your prompt is in the composer, ready to send."

// errStartsStopped is returned for a start requested while the server is
// shutting down.
var errStartsStopped = errors.New("the server is shutting down")

// beginStart returns the context for a new prompt-first start and counts it
// as running, or fails when the server is stopping.
func (s *Server) beginStart() (context.Context, error) {
	s.startMu.Lock()
	defer s.startMu.Unlock()
	if s.startsStopped {
		return nil, errStartsStopped
	}
	if s.startCtx == nil {
		s.startCtx, s.startStop = context.WithCancel(context.Background())
	}
	s.starts.add()
	return s.startCtx, nil
}

// cancelStarts tells pending starts to stop and refuses new ones. Shutdown
// calls it first, so starts stop even if closing connections uses up the
// whole deadline.
func (s *Server) cancelStarts() {
	s.startMu.Lock()
	defer s.startMu.Unlock()
	s.startsStopped = true
	if s.startStop != nil {
		s.startStop()
	}
	s.startCtx, s.startStop = nil, nil
}

// waitStarts waits for pending starts to stop, or for ctx. A start that is
// still creating its worktree is not waited for: that step runs as a separate
// process with its own time limit, and the start ends as soon as it returns.
func (s *Server) waitStarts(ctx context.Context) {
	s.agentWaits.wait(ctx)
}

// resumeStarts accepts starts again after a Shutdown, for a server that is
// started a second time.
func (s *Server) resumeStarts() {
	s.startMu.Lock()
	s.startsStopped = false
	s.startMu.Unlock()
}

// guardStart keeps a bug in a background start from taking the server down.
func guardStart(what string, state *firstPrompt) {
	if r := recover(); r != nil {
		logWebError("prompt-first start: %s panicked: %v", what, r)
		if state != nil {
			state.setIfStarting(firstPromptFailed, "DevX hit an internal error while starting this session. Your prompt is in the composer, ready to send.")
		}
	}
}

// sleepCtx waits for d and reports false if ctx ended first.
func sleepCtx(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// agentAcceptsPrompts reports whether DevX can hand a prompt to this agent
// through its chat bridge. Other agents get the prompt as a composer draft.
func agentAcceptsPrompts(agent string) bool {
	return agent == "" || agent == config.DefaultAgentName || agent == "agy-chat"
}

// sessionBranchTaken reports whether a session called name would land on
// something that already exists in the project: a local branch, a branch on
// origin or a worktree directory. With no project it looks where `devx session
// create` would: the registered project containing the server's directory, or
// that directory itself. When it cannot tell, it says no and leaves the
// decision to `session create --new-branch-only`, which fails rather than reuse.
func sessionBranchTaken(project, name string) bool {
	path, noWorktree := startProjectPath(project)
	if noWorktree {
		inUse, err := session.NoWorktreeNameInUse(name)
		return err == nil && inUse
	}
	if path == "" {
		return false
	}
	inUse, err := session.NameInUse(path, name)
	return err == nil && inUse
}

// startProjectPath is where a session of project would be created, and
// whether that is a no-worktree project (which has no branches to check).
func startProjectPath(project string) (path string, noWorktree bool) {
	registry, err := config.LoadProjectRegistry()
	if err != nil {
		return "", false
	}
	if project != "" {
		p, err := registry.GetProject(project)
		if err != nil || p == nil {
			return "", false
		}
		return p.Path, p.NoWorktree
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", false
	}
	if _, p := registry.FindProjectForDir(cwd); p != nil {
		return p.Path, p.NoWorktree
	}
	return cwd, false
}

func (s *Server) handleStartSession(w http.ResponseWriter, r *http.Request) {
	if !sameOriginRequest(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "same-origin request required"})
		return
	}
	var req startSessionRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, startRequestMaxBytes)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	prompt := strings.TrimSpace(req.Prompt)
	if prompt == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "a prompt is required"})
		return
	}
	if len(prompt) > piChatMaxText || !utf8.ValidString(prompt) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "prompt is too long"})
		return
	}
	if !validPiChatAttachments(piChatCommand{Images: req.Images, Attachments: req.Attachments}) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "an attached file is too large or not a supported type"})
		return
	}
	if !isValidSessionTarget(req.Target) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid session target"})
		return
	}
	if req.Agent != "" {
		if _, _, err := config.AgentCommand(req.Agent, req.Yolo); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
	}
	if !checkStartModel(w, &req.Model, &req.Agent, req.Project) || !checkStartEffort(w, &req.Effort, req.Model, req.Agent) {
		return
	}
	store, err := session.LoadSessions()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not read session store"})
		return
	}
	taken := func(name string) bool {
		if store.Sessions[name] != nil {
			return true
		}
		if v, creating := sessionCreateJobs.Load(name); creating {
			// A failed create frees its name for a retry, unless it failed
			// because the name is in use: create fetches before it checks, so
			// it can see a branch this server's own check cannot.
			if job := v.(*sessionCreateJob); !job.failed() || nameInUseError(job.Err) {
				return true
			}
		}
		return nameRefused(req.Project, name) || branchTaken(req.Project, name)
	}
	name := strings.TrimSpace(req.Name)
	derived := name == ""
	if !derived {
		if !session.IsValidSessionName(name) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid session name"})
			return
		}
		if store.Sessions[name] != nil {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "a session with that name already exists"})
			return
		}
	}
	if activeStarts.Add(1) > maxConcurrentStarts {
		activeStarts.Add(-1)
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "too many sessions are starting; try again in a moment"})
		return
	}
	// The slot belongs to this request until a start takes it over. Giving it
	// back in a defer covers every way out, including a panic.
	launched := false
	defer func() {
		if !launched {
			activeStarts.Add(-1)
		}
	}()
	title, nameSource := session.TitleFromPrompt(prompt), prompt
	if given := strings.Join(strings.Fields(req.Title), " "); given != "" && session.IsValidDisplayName(given) {
		title, nameSource = given, given
	} else {
		req.Title = ""
	}
	base := session.NameFromPrompt(nameSource, viper.GetString("session_name_prefix"))
	// Another request can take a derived name between the check and the
	// launch; the create job is the reservation, so pick again when it is lost.
	for attempt := 0; attempt < 20 && !launched; attempt++ {
		if derived {
			name = session.UniqueName(base, taken)
		}
		var err error
		if launched, err = s.launchStart(name, title, prompt, req, derived); err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "DevX is shutting down; try again in a moment"})
			return
		}
		if !derived {
			break
		}
	}
	if !launched {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "session creation already in progress"})
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"name": name, "display_name": title, "status": "creating"})
}

// refusedNames remembers, per project, names that create refused as already
// in use. A finished create job is dropped after a minute, but the branch is
// still there: without this a later start of the same prompt would derive
// the same name and fail again. Kept for a day; a server restart forgets.
var refusedNames sync.Map // project + "\x00" + name -> time.Time

const refusedNameFor = 24 * time.Hour

func nameRefused(project, name string) bool {
	at, ok := refusedNames.Load(project + "\x00" + name)
	return ok && time.Since(at.(time.Time)) < refusedNameFor
}

// nameInUseError reports whether a create failed because --new-branch-only
// found the name already in use.
func nameInUseError(err error) bool {
	return err != nil && strings.Contains(err.Error(), session.NameInUseMessage)
}

// launchStart reserves name with a create job and runs the rest of the start
// in the background. It reports false when the name is already being created,
// and an error when the server is shutting down.
func (s *Server) launchStart(name, title, prompt string, req startSessionRequest, derived bool) (bool, error) {
	ctx, err := s.beginStart()
	if err != nil {
		return false, err
	}
	state := &firstPrompt{State: firstPromptStarting}
	// registered is closed once the state is stored, so a creation that fails
	// at once cannot report before the entry exists.
	registered := make(chan struct{})
	// A name DevX picked must be a branch nobody else made: starting an agent
	// on an existing branch would run it on code the owner never chose. So
	// must one an agent suggested in a handoff.
	create := createSessionRequest{Name: name, Project: req.Project, Target: req.Target, Agent: req.Agent, Yolo: req.Yolo, Model: req.Model, Effort: req.Effort, NewBranchOnly: derived || req.Handoff != nil}
	started := startSessionCreateJob(create, title, func(createErr error) {
		defer s.starts.done()
		defer activeStarts.Add(-1)
		<-registered
		// The state outlives the start for a while so a slow browser can still read it.
		defer time.AfterFunc(10*time.Minute, func() { firstPrompts.CompareAndDelete(name, state) })
		defer guardStart("first prompt for "+name, state)
		if createErr != nil {
			if derived && nameInUseError(createErr) {
				refusedNames.Store(req.Project+"\x00"+name, time.Now())
			}
			// The session may exist half-made. Either way the prompt was not
			// sent, and the owner must hear that rather than see nothing.
			state.set(firstPromptFailed, "The session could not be set up: "+createErrorMessage(createErr))
			s.notifySessionChanged(name)
			return
		}
		s.linkHandoff(req.Handoff, name)
		if saved, err := req.save(name); err != nil {
			// The agent still gets the files with the prompt; only a prompt
			// handed back would miss them, and the page says so.
			logWebError("prompt-first start: could not save files for %s: %v", name, err)
		} else {
			state.setFiles(saved)
		}
		s.notifySessionChanged(name)
		if ctx.Err() != nil {
			// The server stopped while the session was being created.
			state.set(firstPromptFailed, startStoppedMessage)
			return
		}
		s.agentWaits.add()
		defer s.agentWaits.done()
		s.starts.add()
		s.agentWaits.add()
		go func() {
			defer s.starts.done()
			defer s.agentWaits.done()
			defer guardStart("title for "+name, nil)
			if req.Title == "" {
				s.retitleSession(ctx, name, title, prompt)
			}
		}()
		s.sendFirstPrompt(ctx, name, prompt, req.startFiles, state)
		s.notifySessionChanged(name)
	})
	if !started {
		s.starts.done()
		return false, nil
	}
	firstPrompts.Store(name, state)
	close(registered)
	return true, nil
}

func handleStartStatus(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if !requireValidSession(w, name) {
		return
	}
	v, ok := firstPrompts.Load(name)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "no first prompt for this session"})
		return
	}
	p := v.(*firstPrompt)
	p.mu.Lock()
	defer p.mu.Unlock()
	body := map[string]any{"name": name, "state": p.State, "message": p.Message}
	if len(p.Files) > 0 {
		body["files"] = p.Files
	}
	writeJSON(w, http.StatusOK, body)
}

// handlePrefetchProject starts a speculative, singleflight-deduplicated
// `git fetch origin --prune` in the background when the user opens the New
// Session modal or selects a project, so origin is already fresh when they
// submit their prompt.
func handlePrefetchProject(w http.ResponseWriter, r *http.Request) {
	if !sameOriginRequest(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "same-origin request required"})
		return
	}
	alias := strings.TrimSpace(r.URL.Query().Get("project"))
	registry, err := config.LoadProjectRegistry()
	if err != nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	var proj *config.Project
	if alias != "" {
		proj, _ = registry.GetProject(alias)
	} else if cwd, err := os.Getwd(); err == nil {
		_, proj = registry.FindProjectForDir(cwd)
	}
	if proj == nil || proj.Path == "" || proj.NoWorktree || !proj.StartsFromOrigin() {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if _, loaded := prefetchInFlight.LoadOrStore(proj.Path, struct{}{}); !loaded {
		path, branch := proj.Path, proj.DefaultBranch
		go func() {
			defer prefetchInFlight.Delete(path)
			_ = runPrefetchOrigin(path, branch, 20*time.Second)
		}()
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "prefetching"})
}

// notifyWindowsChanged asks any browser viewing name to refresh its tmux
// windows and Pi Chat discovery immediately (avoiding the 15s background poll).
func (s *Server) notifyWindowsChanged(name string) {
	if s == nil || s.hub == nil {
		return
	}
	payload, _ := json.Marshal(map[string]any{"session": name})
	s.hub.broadcastEvent("windows", string(payload))
}

// notifySessionChanged asks open browsers to reload their session list.
func (s *Server) notifySessionChanged(name string) {
	invalidateSessionListCache()
	if s == nil || s.hub == nil {
		return
	}
	payload, _ := json.Marshal(map[string]any{"session": name, "flagged": false})
	s.hub.broadcastEvent("flag", string(payload))
}

// sendFirstPrompt starts the session's tmux windows, waits for its agent to
// come up and hands it the prompt. It never sends twice: once delivery is
// uncertain it stops and leaves the prompt with the owner.
func (s *Server) sendFirstPrompt(ctx context.Context, name, prompt string, files startFiles, state *firstPrompt) {
	if ctx.Err() != nil {
		state.set(firstPromptFailed, startStoppedMessage)
		return
	}
	store, err := session.LoadSessions()
	if err != nil || store.Sessions[name] == nil {
		state.set(firstPromptFailed, "The session was created but could not be read back.")
		return
	}
	sess := store.Sessions[name]
	if !agentAcceptsPrompts(sess.Agent) {
		state.set(firstPromptManual, "DevX cannot send a first prompt to this agent yet. It is in the composer, ready to send.")
		return
	}
	// "/" runs a command and "!" runs a shell line in the agent's own input
	// box. DevX never types those for the owner.
	if strings.HasPrefix(prompt, "/") || strings.HasPrefix(prompt, "!") {
		state.set(firstPromptManual, "Prompts that start with / or ! are commands. It is in the composer, ready to send.")
		return
	}
	if err := s.terminal.EnsureTmux(name); err != nil {
		state.set(firstPromptFailed, "The agent could not be started: "+err.Error()+". Your prompt is in the composer, ready to send.")
		return
	}
	s.notifyWindowsChanged(name)
	startedAt := time.Now()
	deadline := startedAt.Add(firstPromptTimeout)
	noCommands, noImages := 0, 0
	history := promptHistory{}
	for time.Now().Before(deadline) {
		outcome := tryFirstPrompt(ctx, name, prompt, files, history)
		// The agent may still be loading its model at the first refusal.
		if outcome == promptImagesRefused {
			if noImages++; noImages < 3 {
				outcome = promptNotReady
			}
		} else {
			noImages = 0
		}
		// A bridge that answers 404 to a command has no command route. A few
		// in a row is the answer, not something to keep posting the prompt at.
		if outcome == promptNoCommands {
			if noCommands++; noCommands < 3 {
				outcome = promptNotReady
			}
		} else {
			noCommands = 0
		}
		switch outcome {
		case promptSent:
			// The agent's hooks report the turn. DevX does not mark it working
			// itself: without hooks nothing would ever clear that mark.
			state.set(firstPromptSent, "")
			s.notifyWindowsChanged(name)
			return
		case promptUncertain:
			state.set(firstPromptFailed, "DevX could not confirm the agent received the prompt. Check the session before sending it again.")
			s.notifyWindowsChanged(name)
			return
		case promptAlreadySent:
			state.set(firstPromptSkipped, "This prompt was already in the session when its agent was ready, so DevX did not send it again.")
			s.notifyWindowsChanged(name)
			return
		case promptEarlierConversation:
			state.set(firstPromptManual, "The agent reopened an earlier conversation, so DevX did not send into it. Your prompt is in the composer, ready to send.")
			s.notifyWindowsChanged(name)
			return
		case promptImagesRefused:
			state.set(firstPromptFailed, "The selected model does not accept images. Your prompt is in the composer; switch the model before sending it.")
			s.notifyWindowsChanged(name)
			return
		case promptNoCommands:
			state.set(firstPromptManual, "This agent cannot take a prompt from DevX. It is in the composer, ready to send.")
			return
		}
		pollDelay := firstPromptPoll
		if elapsed := time.Since(startedAt); elapsed < 3*time.Second && pollDelay > 100*time.Millisecond {
			pollDelay = 100 * time.Millisecond
		} else if elapsed < 10*time.Second && pollDelay > 250*time.Millisecond {
			pollDelay = 250 * time.Millisecond
		}
		if !sleepCtx(ctx, pollDelay) {
			state.set(firstPromptFailed, startStoppedMessage)
			return
		}
	}
	state.set(firstPromptFailed, "The agent did not come up in time. Your prompt is in the composer, ready to send.")
}

// What one attempt to hand over the first prompt found.
type promptAttempt int

const (
	promptNotReady            promptAttempt = iota // no idle agent yet; try again
	promptSent                                     // the agent took it
	promptUncertain                                // it may have arrived; never retry
	promptAlreadySent                              // this prompt is already in the chat
	promptEarlierConversation                      // the chat holds other user messages
	promptNoCommands                               // the bridge has no command route
	promptImagesRefused                            // the agent's model takes no images
)

// tryFirstPrompt looks for an idle agent chat in any of the session's windows
// and sends the prompt to it.
// history records, per window, the user messages that were already in the
// chat the first time DevX looked. Those are an earlier conversation the agent
// reopened, never the owner sending this prompt just now.
type promptHistory map[string]map[string]bool

func tryFirstPrompt(ctx context.Context, name, prompt string, files startFiles, history promptHistory) promptAttempt {
	out, err := execTmuxOutput("list-windows", "-t", "="+name, "-F", "#{window_index}")
	if err != nil {
		return promptNotReady
	}
	// A window whose bridge has no command route is skipped; another window
	// may still take the prompt.
	noCommands := false
	for _, window := range strings.Fields(string(out)) {
		if _, err := strconv.Atoi(window); err != nil {
			continue
		}
		reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		conn, err := connectPiChat(reqCtx, name, window)
		if err != nil {
			cancel()
			continue
		}
		snapshot, err := conn.snapshot(reqCtx)
		if err != nil || snapshot.ReadOnly || conn.registry.ReadOnly {
			cancel()
			continue
		}
		// A new session's chat has no user message. One that was there at the
		// first look is an earlier conversation the agent reopened, even if it
		// is this same prompt (a derived name repeats after the old session is
		// removed): the prompt goes back to the owner rather than into that
		// context. This prompt arriving after the first look is the owner
		// sending it while DevX waited; sending again would repeat it.
		firstLook := history[window] == nil
		if firstLook {
			history[window] = map[string]bool{}
		}
		earlier := false
		for _, message := range snapshot.Messages {
			if message.Role != "user" {
				continue
			}
			if firstLook {
				history[window][message.ID] = true
			}
			if !history[window][message.ID] && strings.TrimSpace(message.Text) == prompt {
				cancel()
				return promptAlreadySent
			}
			earlier = true
		}
		if earlier {
			cancel()
			return promptEarlierConversation
		}
		if snapshot.State != "idle" || len(snapshot.Queue) > 0 {
			cancel()
			continue
		}
		command := piChatCommand{Instance: conn.registry.Instance, SessionID: conn.registry.SessionID, RequestID: newRequestID(), Action: "send", Text: prompt, Images: files.Images, Attachments: files.Attachments}
		data, _ := json.Marshal(command)
		var receipt piChatReceipt
		status, err := conn.request(reqCtx, "POST", "/commands", data, &receipt)
		cancel()
		if err == nil && status == http.StatusNotFound {
			// The bridge has no command route, so nothing was delivered.
			noCommands = true
			continue
		}
		if err != nil || receipt.RequestID != command.RequestID {
			return promptUncertain
		}
		receipt = settleFirstPrompt(ctx, conn, receipt)
		switch receipt.State {
		case "accepted":
			return promptSent
		case "rejected":
			// Both chat bridges word it this way.
			if len(files.Images) > 0 && strings.Contains(receipt.Error, "does not accept images") {
				return promptImagesRefused
			}
			// The agent is still starting or busy. Nothing was queued, so a
			// later attempt with a new request id is safe.
			return promptNotReady
		default:
			return promptUncertain
		}
	}
	if noCommands {
		return promptNoCommands
	}
	return promptNotReady
}

// settleFirstPrompt returns the final receipt of a sent prompt. The bridge
// records a prompt as "unknown" when it hands it to the agent and settles it
// to "accepted" once the agent has taken it, so an "unknown" answer is looked
// up again by its request id. The prompt itself is never sent a second time.
func settleFirstPrompt(ctx context.Context, conn *piChatConnection, receipt piChatReceipt) piChatReceipt {
	deadline := time.Now().Add(firstPromptSettle)
	poll := firstPromptPoll
	if poll > 100*time.Millisecond {
		poll = 100 * time.Millisecond
	}
	for receipt.State == "unknown" && time.Now().Before(deadline) {
		if !sleepCtx(ctx, poll) {
			break
		}
		reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		var latest piChatReceipt
		status, err := conn.request(reqCtx, "GET", "/commands?request_id="+receipt.RequestID, nil, &latest)
		cancel()
		if err != nil || status == 404 || latest.RequestID != receipt.RequestID || !validPiChatReceipt(latest) {
			continue
		}
		receipt = latest
	}
	return receipt
}

func newRequestID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(fmt.Sprintf("crypto/rand failed: %v", err))
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// retitleSession replaces the prompt-derived display name with a model-written
// title, unless the owner has renamed the session in the meantime.
func (s *Server) retitleSession(ctx context.Context, name, current, prompt string) {
	title, ok := generateTitle(ctx, prompt)
	if !ok || title == current {
		return
	}
	if changed, err := session.ReplaceDisplayName(name, current, title); err == nil && changed {
		s.notifySessionChanged(name)
	}
}

const sessionTitleInstruction = "Write a 3 to 6 word title for a coding session that starts with the request below. " +
	"Reply with the title only: no quotes, no punctuation at the end, no explanation.\n\nRequest:\n"

// generateSessionTitle asks a small model for a short title. It runs Pi once
// with no tools, no extensions and no project files, so the request text can
// only ever produce a line of text. It is off unless session_title_model is set.
// Both settings come from the owner's config: a project's must not choose a
// program this server runs.
func generateSessionTitle(parent context.Context, prompt string) (string, bool) {
	model := strings.TrimSpace(ownerSetting("session_title_model"))
	if model == "" || strings.HasPrefix(model, "-") {
		return "", false
	}
	bin := config.OwnerConfig().GetString("pi_mcp.pi_command")
	if bin == "" {
		bin = "pi"
	}
	if runes := []rune(prompt); len(runes) > 2000 {
		prompt = string(runes[:2000])
	}
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "-p", "--no-session", "--no-extensions", "--no-mcp", "--no-tools",
		"--no-skills", "--no-context-files", "--no-prompt-templates", "--model", model)
	cmd.Dir = os.TempDir()
	cmd.Stdin = strings.NewReader(sessionTitleInstruction + prompt)
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return "", false
	}
	return session.CleanModelTitle(out.String())
}
