package web

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/jfox85/devx/internal/managed"
	"github.com/jfox85/devx/session"
	"gopkg.in/yaml.v3"
)

// A grant is good once, on this worker process only. Do not hold the
// heartbeat/stream lock while reading the store or talking to tmux.
func (a *accessServer) claimResume(g managed.Grant) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.AllowResume || a.resumeEpoch == "" || g.ResumeEpoch != a.resumeEpoch || !a.valid(g) {
		return false
	}
	now := time.Now()
	for id, expiry := range a.used {
		if !now.Before(expiry) {
			delete(a.used, id)
		}
	}
	if _, used := a.used[g.ID]; used {
		return false
	}
	a.used[g.ID] = g.ExpiresAt.Time
	if a.starting[g.Subject] {
		return false
	}
	a.starting[g.Subject] = true
	return true
}

func (a *accessServer) resume(w http.ResponseWriter, r *http.Request, g managed.Grant) {
	route := "/api/resume"
	if g.Scope == managed.FullResume {
		route = "/api/resume-full"
	}
	if r.Method != "POST" || r.URL.Path != route || r.URL.RawQuery != "" || r.ContentLength != 0 {
		http.Error(w, "unsupported operation", 403)
		return
	}
	if !a.claimResume(g) {
		http.Error(w, "already requested or expired", 409)
		return
	}
	defer func() { a.mu.Lock(); delete(a.starting, g.Subject); a.mu.Unlock() }()
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	store, err := session.LoadSessions()
	if err != nil {
		http.Error(w, "unavailable", 503)
		return
	}
	s := store.Sessions[g.Name]
	if !permitted(ctx, s) || s.Name != g.Name || s.Agent != g.Agent {
		http.Error(w, "session changed", 410)
		return
	}
	args := resumeArgs(s)
	if args == nil {
		http.Error(w, "unsupported session", 422)
		return
	}
	running, err := exec.CommandContext(ctx, "tmux", "list-sessions", "-F", "#{session_name}").CombinedOutput()
	if err != nil && !strings.HasPrefix(string(running), "no server running on ") && !(strings.HasPrefix(string(running), "error connecting to ") && strings.Contains(string(running), "(No such file or directory)")) {
		http.Error(w, "tmux unavailable", 503)
		return
	}
	for _, name := range strings.Split(string(running), "\n") {
		if name == s.Name || name == s.Name+"-web" {
			http.Error(w, "already running", 409)
			return
		}
	}
	if g.Scope == managed.FullResume {
		plan, data := a.layout(s)
		if data == nil || plan.Layout != g.Layout {
			http.Error(w, "layout changed", 412)
			return
		}
		// tmuxp creates the first configured window before it removes
		// its bootstrap window, even for a single-pane template.
		if !a.capacity(max(2, plan.Panes)) {
			http.Error(w, "insufficient terminals", 507)
			return
		}
		if !a.launchLayout(ctx, s, data) {
			if exec.CommandContext(ctx, "tmux", "has-session", "-t", "="+s.Name).Run() == nil {
				http.Error(w, "incomplete layout", 424)
				return
			}
			http.Error(w, "check worker before retrying", 503)
			return
		}
		w.WriteHeader(http.StatusAccepted)
		return
	}
	if !a.capacity(1) {
		http.Error(w, "insufficient terminals", 507)
		return
	}
	// new-session without -A atomically rejects a duplicate if another
	// launcher won the race. Multiple argv entries avoid shell evaluation.
	if err := exec.CommandContext(ctx, "tmux", args...).Run(); err != nil {
		http.Error(w, "could not start session", 503)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

// Chat-only launches always use the installed wrappers with normal permissions.
func resumeArgs(s *session.Session) []string {
	if s == nil || s.IsLocalOnly() || s.IsContainerized() || s.IsNoWorktree() || s.ManagedAgent != "" || s.CreatedAt.IsZero() ||
		!session.IsValidSessionName(s.Name) || strings.Contains(s.Name, ".") || !filepath.IsAbs(s.Path) || strings.Contains(s.Path, "#") {
		return nil
	}
	if info, err := os.Lstat(s.Path); err != nil || !info.IsDir() {
		return nil
	}
	if _, err := os.Stat(filepath.Join(s.Path, ".git")); err != nil {
		return nil
	}
	devx, err := exec.LookPath("devx")
	if err != nil || !filepath.IsAbs(devx) {
		return nil
	}
	args := []string{"new-session", "-d", "-s", s.Name, "-c", s.Path, "-e", "SESSION_NAME=" + s.Name, "-n", s.Agent, devx}
	switch s.Agent {
	case "pi":
		return append(args, "pi", "--continue")
	case "agy-chat":
		return append(args, "agy", "chat", "--continue")
	}
	return nil
}

// A plan discloses only window names and counts to the owner. No pane
// commands, secrets, paths or environment values pass through the manager.
type layoutPlan struct {
	Layout      string   `json:"layout"`
	Windows     []string `json:"windows"`
	Panes       int      `json:"panes"`
	AutoApprove bool     `json:"autoApprove"`
}

func (a *accessServer) resumePlan(w http.ResponseWriter, s *session.Session) {
	if !a.AllowResume || resumeArgs(s) == nil {
		writeJSON(w, 200, map[string]bool{"supported": false})
		return
	}
	plan, _ := a.layout(s)
	writeJSON(w, 200, map[string]any{"supported": true, "full": plan})
}

func (a *accessServer) layout(s *session.Session) (*layoutPlan, []byte) {
	if !filepath.IsAbs(a.FullResumeTmuxp) {
		return nil, nil
	}
	if _, err := exec.LookPath(a.FullResumeTmuxp); err != nil {
		return nil, nil
	}
	path := filepath.Join(s.Path, ".tmuxp.yaml")
	info, err := os.Lstat(path)
	const maxLayout = 512 << 10
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxLayout {
		return nil, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, nil
	}
	defer f.Close()
	if opened, err := f.Stat(); err != nil || !os.SameFile(info, opened) {
		return nil, nil
	}
	data, err := io.ReadAll(io.LimitReader(f, maxLayout+1))
	if err != nil || len(data) > maxLayout {
		return nil, nil
	}
	var cfg struct {
		Dir     string `yaml:"start_directory"`
		Windows []struct {
			Name  string      `yaml:"window_name"`
			Panes []yaml.Node `yaml:"panes"`
		} `yaml:"windows"`
	}
	if yaml.Unmarshal(data, &cfg) != nil || len(cfg.Windows) == 0 || filepath.Clean(cfg.Dir) != filepath.Clean(s.Path) {
		return nil, nil
	}
	sum := sha256.Sum256(data)
	plan := &layoutPlan{Layout: hex.EncodeToString(sum[:]), AutoApprove: bytes.Contains(data, []byte("--dangerously-skip-permissions")) || bytes.Contains(data, []byte("--yolo"))}
	for _, win := range cfg.Windows {
		plan.Windows = append(plan.Windows, win.Name)
		plan.Panes += max(1, len(win.Panes))
	}
	return plan, data
}

func (a *accessServer) launchLayout(ctx context.Context, s *session.Session, data []byte) bool {
	// Never reopen a mutable worktree file after validating its digest.
	dir, err := os.MkdirTemp("", "devx-layout-*")
	if err != nil {
		return false
	}
	defer os.RemoveAll(dir)
	snapshot := filepath.Join(dir, "session.yaml")
	if os.WriteFile(snapshot, data, 0600) != nil {
		return false
	}
	if session.LoadDetachedLayout(ctx, a.FullResumeTmuxp, snapshot, s.Path, s.Name) != nil {
		return false
	}
	return exec.CommandContext(ctx, "tmux", "has-session", "-t", "="+s.Name).Run() == nil
}
