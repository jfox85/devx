package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jfox85/devx/session"
)

func seedStateSession(t *testing.T, mutate func(*session.Session)) *http.ServeMux {
	t.Helper()
	setupEmptySessionStoreForTest(t)
	created := time.Date(2026, time.August, 18, 12, 0, 0, 0, time.UTC)
	sess := &session.Session{Name: "s1", Branch: "main", Path: t.TempDir(), CreatedAt: created, UpdatedAt: created}
	if mutate != nil {
		mutate(sess)
	}
	store := &session.SessionStore{Sessions: map[string]*session.Session{"s1": sess}, NumberedSlots: map[int]string{}}
	if err := store.Overwrite(); err != nil {
		t.Fatal(err)
	}
	invalidateSessionListCache()
	mux := http.NewServeMux()
	registerAPIRoutes(mux)
	// Read the list once so it is cached. A handler that changes a session and
	// forgets to drop the cache then serves the old record, and its test fails.
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/sessions", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("priming the list cache: %d %s", w.Code, w.Body.String())
	}
	return mux
}

func storedSession(t *testing.T) *session.Session {
	t.Helper()
	store, err := session.LoadSessions()
	if err != nil {
		t.Fatal(err)
	}
	return store.Sessions["s1"]
}

// listedSession reads the session through the list route. It does not clear
// the list cache: a handler that forgets to do so after a write fails here.
func listedSession(t *testing.T, mux *http.ServeMux) map[string]any {
	t.Helper()
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/sessions", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("list status = %d: %s", w.Code, w.Body.String())
	}
	var body struct {
		Sessions []map[string]any `json:"sessions"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Sessions) != 1 {
		t.Fatalf("listed %d sessions, want 1", len(body.Sessions))
	}
	return body.Sessions[0]
}

func TestSeenRouteClearsAFinishedTurnAndKeepsAQuestion(t *testing.T) {
	mux := seedStateSession(t, nil)
	seen := func() bool {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/sessions/seen?name=s1", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("seen status = %d: %s", w.Code, w.Body.String())
		}
		var body map[string]bool
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return body["still_flagged"]
	}

	if err := session.SetAttention("s1", "Pi is waiting for your input", "manual", ""); err != nil {
		t.Fatal(err)
	}
	if got := listedSession(t, mux); got["attention_kind"] != "turn_finished" || got["attention_flag"] != true {
		t.Fatalf("list should report the finished turn: %v", got)
	}
	if seen() || storedSession(t).AttentionFlag {
		t.Fatal("opening should clear a finished turn")
	}

	if err := session.SetAttention("s1", "Rebase onto main first?", "manual", session.AttentionKindQuestion); err != nil {
		t.Fatal(err)
	}
	if !seen() || !storedSession(t).AttentionFlag {
		t.Fatal("opening should keep a question flagged")
	}
	got := listedSession(t, mux)
	if got["attention_kind"] != "question" || got["attention_seen"] != true || got["attention_reason"] != "Rebase onto main first?" {
		t.Fatalf("list should report the seen question: %v", got)
	}
}

func TestDoneRoutesFileAndReopenWithoutCountingAsActivity(t *testing.T) {
	mux := seedStateSession(t, func(s *session.Session) { s.Pinned = true })
	before := storedSession(t)

	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/sessions/done?name=s1", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("done status = %d: %s", w.Code, w.Body.String())
	}
	got := storedSession(t)
	if got.DoneAt.IsZero() || got.Pinned || !got.UpdatedAt.Equal(before.UpdatedAt) || got.Path != before.Path {
		t.Fatalf("done should set done_at and unpin without touching activity or the worktree: %+v", got)
	}
	if listed := listedSession(t, mux); listed["done_at"] == nil || listed["pinned"] != false {
		t.Fatalf("list should report done: %v", listed)
	}

	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodDelete, "/api/sessions/done?name=s1", nil))
	if w.Code != http.StatusNoContent {
		t.Fatalf("reopen status = %d: %s", w.Code, w.Body.String())
	}
	if !storedSession(t).DoneAt.IsZero() {
		t.Fatal("reopen should clear done_at")
	}
	if listed := listedSession(t, mux); listed["done_at"] != nil {
		t.Fatalf("list should no longer report done: %v", listed)
	}
}

func TestListReportsWorkingAndAgentCreatedState(t *testing.T) {
	mux := seedStateSession(t, func(s *session.Session) {
		s.LocalOnly = &session.LocalOnlyMeta{Owner: "pi-mcp", AgentID: "a1"}
	})
	if got := listedSession(t, mux); got["agent_created"] != true || got["working_since"] != nil {
		t.Fatalf("want agent_created and not working: %v", got)
	}
	if err := session.SetAgentWorking("s1", true); err != nil {
		t.Fatal(err)
	}
	if got := listedSession(t, mux); got["working_since"] == nil {
		t.Fatalf("want working_since after a turn starts: %v", got)
	}
	if err := session.SetAttention("s1", "agy stopped with an error", "agy", ""); err != nil {
		t.Fatal(err)
	}
	got := listedSession(t, mux)
	if got["working_since"] != nil || got["attention_kind"] != "error" {
		t.Fatalf("an error should end working and report its kind: %v", got)
	}
}

func TestSessionStateRoutesValidateNameAndMissingSession(t *testing.T) {
	mux := seedStateSession(t, nil)
	for _, tc := range []struct {
		method, path string
		want         int
	}{
		{http.MethodPost, "/api/sessions/done", http.StatusBadRequest},
		{http.MethodPost, "/api/sessions/done?name=missing", http.StatusNotFound},
		{http.MethodDelete, "/api/sessions/done?name=missing", http.StatusNotFound},
		{http.MethodPost, "/api/sessions/seen", http.StatusBadRequest},
		{http.MethodPost, "/api/sessions/seen?name=missing", http.StatusNotFound},
		{http.MethodPost, "/api/sessions/seen?name=..%2Fx", http.StatusBadRequest},
	} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
		if w.Code != tc.want {
			t.Errorf("%s %s status = %d, want %d: %s", tc.method, tc.path, w.Code, tc.want, w.Body.String())
		}
	}
}
