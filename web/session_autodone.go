package web

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jfox85/devx/config"
	"github.com/jfox85/devx/session"
)

// autoDoneEvery is how often the server files finished sessions, when
// auto_done is turned on. The first run waits a little after start so it
// does not compete with the first page load.
var (
	autoDoneEvery = 6 * time.Hour
	autoDoneFirst = 2 * time.Minute
	// autoDoneLookup finds pull requests for the background run; a test seam.
	autoDoneLookup session.PRLookup = session.GitHubPRs
)

// handleKeepSession reopens a session DevX filed by itself and keeps it out
// of automatic filing, in one write.
func handleKeepSession(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name query param required"})
		return
	}
	if !requireValidSession(w, name) {
		return
	}
	if err := session.KeepSession(name); err != nil {
		writeSessionStateError(w, fmt.Errorf("keep: %w", err))
		return
	}
	invalidateSessionListCache()
	w.WriteHeader(http.StatusNoContent)
}

// handleAutoDone turns automatic filing off (DELETE, "keep this session") or
// back on (POST) for one session.
func handleAutoDone(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name query param required"})
		return
	}
	if !requireValidSession(w, name) {
		return
	}
	if err := session.SetAutoDone(name, r.Method != http.MethodDelete); err != nil {
		writeSessionStateError(w, fmt.Errorf("auto-done: %w", err))
		return
	}
	invalidateSessionListCache()
	w.WriteHeader(http.StatusNoContent)
}

// ownerSetting reads a setting from the owner's config file, or its DEVX_
// environment variable, but never from a project's .devx/config.yaml.
func ownerSetting(key string) string {
	if v := os.Getenv("DEVX_" + strings.ToUpper(key)); v != "" {
		return v
	}
	return config.OwnerConfig().GetString(key)
}

// autoDoneMode reads the auto_done setting, from the owner's config only (a
// project's would turn filing on for every project): "on" files sessions, "dry-run"
// only logs what it would file, anything else is off.
func autoDoneMode() string {
	switch mode := strings.ToLower(strings.TrimSpace(ownerSetting("auto_done"))); mode {
	case "on", "true", "yes":
		return "on"
	case "dry-run":
		return mode
	}
	return ""
}

// runAutoDone runs automatic filing once if it is turned on, and returns how
// many sessions it filed. lookup finds pull request states; nil skips them.
func (s *Server) runAutoDone(ctx context.Context, lookup session.PRLookup) int {
	mode := autoDoneMode()
	if mode == "" {
		return 0
	}
	idleDays := 7
	if days, err := strconv.Atoi(ownerSetting("auto_done_idle_days")); err == nil {
		idleDays = days
	}
	if idleDays < 0 {
		idleDays = 0
	}
	results, err := session.RunAutoDone(ctx, session.AutoDoneOptions{
		IdleAfter: time.Duration(idleDays) * 24 * time.Hour,
		LookupPRs: lookup,
		DryRun:    mode == "dry-run",
		Warn:      func(msg string) { log.Printf("auto-done: %s", msg) },
	})
	if err != nil {
		log.Printf("auto-done: %v", err)
	}
	filed := 0
	for _, r := range results {
		if r.Filed {
			filed++
			log.Printf("auto-done: filed %s (%s)", r.Name, r.Reason)
			runDoneCommand(ctx, r.Name, r.DoneAt)
		} else {
			log.Printf("auto-done (dry run): would file %s (%s)", r.Name, r.Reason)
		}
	}
	if filed > 0 {
		invalidateSessionListCache()
		if s.hub != nil {
			s.hub.broadcastEvent("flag", `{"flagged":false}`)
		}
	}
	return filed
}

// doneCommandDelay is how long Mark done waits before running done_command,
// so an Undo inside the undo window means it never runs.
var doneCommandDelay = undoWindow + time.Second

// doneCommands tracks done_command runs started by the web server, so a
// shutdown can cancel the ones still waiting out the undo window and stop
// the ones running.
var doneCommands = &doneCommandRunner{}

type doneCommandRunner struct {
	mu      sync.Mutex
	ctx     context.Context
	cancel  context.CancelFunc
	timers  map[*time.Timer]struct{}
	running *sync.WaitGroup
	// stopped is set by a shutdown and cleared by the next start; a Mark
	// done still in flight during shutdown schedules nothing.
	stopped bool
}

// start allows runs again after a stop, with a fresh context and wait group.
func (r *doneCommandRunner) start() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ctx == nil || r.ctx.Err() != nil {
		r.ctx, r.cancel = context.WithCancel(context.Background())
		r.timers = map[*time.Timer]struct{}{}
		r.running = &sync.WaitGroup{}
	}
	r.stopped = false
}

// schedule runs done_command for a filing once it can no longer be undone.
func (r *doneCommandRunner) schedule(name string, doneAt time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stopped {
		log.Printf("done_command for %s skipped: the server is stopping", name)
		return
	}
	if r.ctx == nil {
		r.ctx, r.cancel = context.WithCancel(context.Background())
		r.timers = map[*time.Timer]struct{}{}
		r.running = &sync.WaitGroup{}
	}
	ctx, running := r.ctx, r.running
	var timer *time.Timer
	running.Add(1)
	timer = time.AfterFunc(doneCommandDelay, func() {
		defer running.Done()
		r.mu.Lock()
		delete(r.timers, timer)
		r.mu.Unlock()
		runDoneCommand(ctx, name, doneAt)
	})
	r.timers[timer] = struct{}{}
}

// stop cancels running commands, drops scheduled ones and refuses new ones
// until the next start. It returns the wait group of this generation.
func (r *doneCommandRunner) stop() *sync.WaitGroup {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stopped = true
	if r.cancel != nil {
		r.cancel()
	}
	running := r.running
	for timer := range r.timers {
		if timer.Stop() {
			running.Done()
		}
	}
	r.timers = map[*time.Timer]struct{}{}
	return running
}

// waitDoneCommands waits for a generation's running commands to end, or until ctx
// expires.
func waitDoneCommands(ctx context.Context, running *sync.WaitGroup) {
	if running == nil {
		return
	}
	done := make(chan struct{})
	go func() { running.Wait(); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// scheduleDoneCommand runs done_command for a filing once it can no longer
// be undone.
func scheduleDoneCommand(name string, doneAt time.Time) {
	doneCommands.schedule(name, doneAt)
}

// runDoneCommand runs done_command for the filing at doneAt if it still
// stands, and logs the outcome.
func runDoneCommand(ctx context.Context, name string, doneAt time.Time) {
	ran, out, err := session.RunDoneCommandIfStillDone(ctx, name, doneAt)
	switch {
	case err != nil:
		log.Printf("done_command for %s: %v: %s", name, err, out)
	case ran:
		log.Printf("done_command for %s finished", name)
	}
}

// autoDoneLoop runs automatic filing on a timer until ctx ends.
func (s *Server) autoDoneLoop(ctx context.Context) {
	timer := time.NewTimer(autoDoneFirst)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		s.runAutoDone(ctx, autoDoneLookup)
		timer.Reset(autoDoneEvery)
	}
}
