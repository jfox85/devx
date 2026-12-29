package web

import (
	"context"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/jfox85/devx/config"
	"github.com/jfox85/devx/internal/directory"
	"github.com/jfox85/devx/internal/managed"
	"github.com/jfox85/devx/session"
)

// Catalog discovery may start local CLIs. Keep it off the heartbeat path.
func (a *accessServer) refreshCatalog(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for {
		c := managed.Catalog{Pi: sessionModels("pi")}
		if a.AllowAgyChat {
			c.Agy = sessionModels("agy-chat")
			c.AllowYolo = a.AllowAgentYolo
		}
		a.mu.Lock()
		a.catalog = c
		a.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
func (a *accessServer) launchCatalog() managed.Catalog {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.catalog
}

func (a *accessServer) createProjects() []string {
	if !a.AllowResume || len(a.CreateProjects) == 0 {
		return nil
	}
	registry, err := config.LoadProjectRegistry()
	if err != nil {
		return nil
	}
	var aliases []string
	for alias, policy := range a.CreateProjects {
		p := registry.Projects[alias]
		if directory.ValidID.MatchString(alias) && p != nil && !p.NoWorktree && filepath.IsAbs(policy.Path) && policy.Path == p.Path {
			aliases = append(aliases, alias)
		}
	}
	slices.Sort(aliases)
	return aliases
}

func (a *accessServer) create(w http.ResponseWriter, r *http.Request, g managed.Grant) {
	if g.Agent == "" {
		g.Agent = "pi"
	}
	if !a.launchCatalog().Allows(g.Agent, g.Model, g.Yolo) || r.Method != "POST" || r.URL.Path != "/api/create" || r.URL.RawQuery != "" || r.ContentLength != 0 || !slices.Contains(a.createProjects(), g.Project) || !session.IsValidSessionName(g.Name) || strings.HasSuffix(g.Name, "-web") {
		http.Error(w, "unsupported creation", 403)
		return
	}
	if !a.claimResume(g) {
		http.Error(w, "expired or busy", 409)
		return
	}
	defer func() { a.mu.Lock(); delete(a.starting, g.Subject); a.mu.Unlock() }()
	policy := a.CreateProjects[g.Project]
	st, err := session.LoadSessions()
	if err != nil {
		http.Error(w, "worker unavailable", 503)
		return
	}
	if st.Sessions[g.Name] != nil {
		http.Error(w, "already exists", 409)
		return
	}
	ctx := r.Context()
	// Do not attach to an existing branch or launch unreviewed startup commands.
	args := []string{"session", "create", g.Name, "--project", g.Project, "--new-branch-only", "--no-tmux", "--agent", g.Agent, "--target", "host"}
	if g.Model != "" {
		args = append(args, "--model", g.Model)
	}
	if g.Yolo {
		args = append(args, "--yolo")
	}
	cmd := exec.CommandContext(ctx, "devx", args...)
	cmd.Dir = policy.Path
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if cmd.Run() != nil {
		http.Error(w, "check branch and worker", 422)
		return
	}
	st, err = session.LoadSessions()
	if err != nil {
		http.Error(w, "check worker", 503)
		return
	}
	s := st.Sessions[g.Name]
	if s == nil || s.Name != g.Name || s.Agent != g.Agent || s.AgentYolo != g.Yolo || s.IsLocalOnly() || s.IsContainerized() || s.ProjectPath != policy.Path || s.InstanceID == "" || s.Path != filepath.Join(policy.Path, ".worktrees", g.Name) {
		http.Error(w, "unexpected worktree", 422)
		return
	}
	// Optional owner-installed layout adapter for host-specific paths. No
	// executable name or arbitrary arguments come from the browser.
	if path := policy.PrepareLayout; path != "" {
		if !filepath.IsAbs(path) || exec.CommandContext(ctx, path, g.Name).Run() != nil {
			http.Error(w, "layout failed", 424)
			return
		}
	}
	writeJSON(w, 201, map[string]string{"id": a.Worker + "~" + s.InstanceID})
}
