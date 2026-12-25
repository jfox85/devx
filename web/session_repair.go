package web

import (
	"errors"
	"net/http"

	"github.com/jfox85/devx/session"
)

// errWorktreeMissing marks a terminal open refused because the session's
// worktree folder is gone; the web shows the repair panel for it.
var errWorktreeMissing = errors.New("worktree missing")

// handleRepairSession reports what is left of a session whose worktree is
// gone (GET), or fixes it (POST ?action=restore|remove):
//
//   - restore recreates the worktree from the session's branch, local or on
//     origin, and points the session at it.
//   - remove deletes the session; a fully merged local branch goes too.
//
// A session that still has its worktree has nothing to repair (404).
func handleRepairSession(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name query param required"})
		return
	}
	if !requireValidSession(w, name) {
		return
	}
	store, err := session.LoadSessions()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	sess, ok := store.GetSession(name)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "session not found"})
		return
	}
	diag, missing := session.DiagnoseMissingWorktree(sess)
	if !missing {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "nothing to repair: the worktree folder is there, or its tmux session is running"})
		return
	}
	if r.Method == http.MethodGet {
		writeJSON(w, http.StatusOK, diag)
		return
	}
	// Both run as the CLI, which loads the record afresh and re-checks it,
	// so a change since this request's look is never undone.
	var args []string
	switch r.URL.Query().Get("action") {
	case "restore":
		args = []string{"session", "restore", "--", name}
	case "remove":
		if diag.Kind != session.MissingNothingLeft && r.URL.Query().Get("discard") != "1" {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "this session may still have work in git; confirm removing only the session record"})
			return
		}
		// --if-missing: refuse if the worktree came back or tmux is running.
		args = []string{"session", "rm", "--force", "--if-missing", "--", name}
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "action must be restore or remove"})
		return
	}
	if err := runSelf(args...); err != nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	}
	invalidateSessionListCache()
	w.WriteHeader(http.StatusNoContent)
}
