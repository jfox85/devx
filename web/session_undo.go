package web

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/jfox85/devx/session"
)

// Mark done and Dismiss are one click with no confirmation, so each returns a
// short-lived token that takes the click back. The browser offers it for five
// seconds; the server keeps it a little longer to allow for a slow request.

var undoWindow = 15 * time.Second

const maxPendingUndos = 256

// What an undo token takes back.
const (
	undoDone = iota
	undoDismiss
	undoSnooze
)

type pendingUndo struct {
	name    string
	action  int
	state   session.UndoState
	expires time.Time
}

var pendingUndos = struct {
	sync.Mutex
	items map[string]pendingUndo
}{items: map[string]pendingUndo{}}

// offerUndo stores state and returns its token, or "" when there is nothing to undo.
func offerUndo(name string, action int, state session.UndoState) string {
	if !state.Changed {
		return ""
	}
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return ""
	}
	token := hex.EncodeToString(raw[:])
	now := time.Now()
	pendingUndos.Lock()
	defer pendingUndos.Unlock()
	// Only the latest action on a session can be undone: an older snapshot
	// restored over a newer change would bring back state that is gone.
	for key, item := range pendingUndos.items {
		if !item.expires.After(now) || item.name == name {
			delete(pendingUndos.items, key)
		}
	}
	if len(pendingUndos.items) >= maxPendingUndos {
		return ""
	}
	pendingUndos.items[token] = pendingUndo{name: name, action: action, state: state, expires: now.Add(undoWindow)}
	return token
}

// takeUndo removes and returns the undo for token if it is live and belongs to name.
func takeUndo(name, token string) (pendingUndo, bool) {
	pendingUndos.Lock()
	defer pendingUndos.Unlock()
	item, ok := pendingUndos.items[token]
	if !ok || item.name != name {
		return pendingUndo{}, false
	}
	delete(pendingUndos.items, token)
	return item, item.expires.After(time.Now())
}

func writeUndoOffer(w http.ResponseWriter, token string) {
	writeUndoOfferWith(w, token, map[string]any{})
}

func writeUndoOfferWith(w http.ResponseWriter, token string, body map[string]any) {
	if token != "" {
		body["undo"] = token
		body["undo_seconds"] = 5
	}
	writeJSON(w, http.StatusOK, body)
}

// handleDismissSession clears a session's flag at the owner's request.
func handleDismissSession(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name query param required"})
		return
	}
	if !requireValidSession(w, name) {
		return
	}
	state, err := session.DismissAttention(name)
	if err != nil {
		writeSessionStateError(w, fmt.Errorf("dismiss: %w", err))
		return
	}
	invalidateSessionListCache()
	writeUndoOffer(w, offerUndo(name, undoDismiss, state))
}

// handleUndoSession takes back a Mark done, a Dismiss or a Snooze. restored is false
// when the session has moved on since (a new turn, a newer flag), in which
// case nothing is changed.
func handleUndoSession(w http.ResponseWriter, r *http.Request) {
	name, token := r.URL.Query().Get("name"), r.URL.Query().Get("token")
	if name == "" || token == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name and token query params required"})
		return
	}
	if !requireValidSession(w, name) {
		return
	}
	item, ok := takeUndo(name, token)
	if !ok {
		writeJSON(w, http.StatusGone, map[string]string{"error": "this can no longer be undone"})
		return
	}
	var restored bool
	var err error
	switch item.action {
	case undoDismiss:
		restored, err = session.UndoDismiss(name, item.state)
	case undoSnooze:
		restored, err = session.UndoSnooze(name, item.state)
	default:
		restored, err = session.UndoDone(name, item.state)
	}
	if err != nil {
		writeSessionStateError(w, fmt.Errorf("undo: %w", err))
		return
	}
	invalidateSessionListCache()
	writeJSON(w, http.StatusOK, map[string]bool{"restored": restored})
}
