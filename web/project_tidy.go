package web

import (
	"errors"
	"net/http"

	"github.com/jfox85/devx/config"
	"github.com/jfox85/devx/session"
)

// tidyTarget looks up a project and the files that must stay in its folder.
func tidyTarget(w http.ResponseWriter, alias string) (*config.Project, []string, bool) {
	registry, err := config.LoadProjectRegistry()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not read the project list"})
		return nil, nil, false
	}
	project, err := registry.GetProject(alias)
	if err != nil || project == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "project not found"})
		return nil, nil, false
	}
	bootstrap, err := config.ProjectBootstrapFiles(project.Path)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return nil, nil, false
	}
	return project, bootstrap, true
}

func handleTidyPlan(w http.ResponseWriter, r *http.Request) {
	project, bootstrap, ok := tidyTarget(w, r.URL.Query().Get("project"))
	if !ok {
		return
	}
	if project.NoWorktree {
		writeJSON(w, http.StatusOK, map[string]any{"needed": false, "plan": nil})
		return
	}
	plan, err := session.PlanTidy(project.Path, project.DefaultBranch, bootstrap)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"needed": plan.Needed(), "plan": plan})
}

func handleTidy(w http.ResponseWriter, r *http.Request) {
	if !sameOriginRequest(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "same-origin request required"})
		return
	}
	var req struct {
		Project    string `json:"project"`
		Token      string `json:"token"`
		InUseOK    bool   `json:"in_use_ok"`
		IgnoreKept bool   `json:"ignore_kept"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
	if !handleDecodeJSON(w, r, &req) {
		return
	}
	if req.Token == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "a preview token is required"})
		return
	}
	project, bootstrap, ok := tidyTarget(w, req.Project)
	if !ok {
		return
	}
	if project.NoWorktree {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "sessions of this project run in its folder, so it is never tidied"})
		return
	}
	res, err := session.Tidy(project.Path, project.DefaultBranch, bootstrap, session.TidyOptions{Token: req.Token, InUseOK: req.InUseOK, IgnoreKept: req.IgnoreKept})
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, session.ErrTidyRefused) {
			status = http.StatusConflict
		}
		writeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, res)
}
