package web

import (
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/jfox85/devx/session"
)

// handleSnoozeSession hides a session until ?until= (RFC 3339), or wakes it.
func handleSnoozeSession(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name query param required"})
		return
	}
	if !requireValidSession(w, name) {
		return
	}
	if r.Method == http.MethodDelete {
		if err := session.Wake(name); err != nil {
			writeSessionStateError(w, fmt.Errorf("wake: %w", err))
			return
		}
		invalidateSessionListCache()
		w.WriteHeader(http.StatusNoContent)
		return
	}
	until, err := time.Parse(time.RFC3339, r.URL.Query().Get("until"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "until must be an RFC 3339 time"})
		return
	}
	state, err := session.SnoozeUndoable(name, until)
	if err != nil {
		// Only a bad time is the caller's mistake; a store failure is not.
		if errors.Is(err, session.ErrInvalidSnooze) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeSessionStateError(w, fmt.Errorf("snooze: %w", err))
		return
	}
	invalidateSessionListCache()
	writeUndoOfferWith(w, offerUndo(name, undoSnooze, state), map[string]any{"snoozed_until": until.UTC().Format(time.RFC3339)})
}
