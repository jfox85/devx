package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jfox85/devx/session"
)

func postJSON(t *testing.T, mux *http.ServeMux, method, target string) (int, map[string]any) {
	t.Helper()
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(method, target, nil))
	var body map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	return w.Code, body
}

func TestUndoTakesBackMarkDone(t *testing.T) {
	mux := seedStateSession(t, func(s *session.Session) { s.Pinned = true })
	if err := session.SetAttention("s1", "Rebase first?", "manual", session.AttentionKindQuestion); err != nil {
		t.Fatal(err)
	}
	code, body := postJSON(t, mux, http.MethodPost, "/api/sessions/done?name=s1")
	token, _ := body["undo"].(string)
	if code != http.StatusOK || token == "" || storedSession(t).DoneAt.IsZero() {
		t.Fatalf("done = %d %v", code, body)
	}
	code, body = postJSON(t, mux, http.MethodPost, "/api/sessions/undo?name=s1&token="+token)
	if code != http.StatusOK || body["restored"] != true {
		t.Fatalf("undo = %d %v", code, body)
	}
	got := storedSession(t)
	if !got.DoneAt.IsZero() || !got.Pinned || !got.AttentionFlag || got.AttentionReason != "Rebase first?" {
		t.Fatalf("undo did not restore the session: %+v", got)
	}
	if listed := listedSession(t, mux); listed["done_at"] != nil || listed["pinned"] != true || listed["attention_kind"] != "question" {
		t.Fatalf("list should show the restored session: %v", listed)
	}
	// A token works once.
	if code, _ = postJSON(t, mux, http.MethodPost, "/api/sessions/undo?name=s1&token="+token); code != http.StatusGone {
		t.Fatalf("second undo = %d, want 410", code)
	}
}

func TestUndoTakesBackDismiss(t *testing.T) {
	mux := seedStateSession(t, nil)
	if err := session.SetAttention("s1", "Allow git push?", "manual", session.AttentionKindPermission); err != nil {
		t.Fatal(err)
	}
	code, body := postJSON(t, mux, http.MethodPost, "/api/sessions/dismiss?name=s1")
	token, _ := body["undo"].(string)
	if code != http.StatusOK || token == "" || storedSession(t).AttentionFlag {
		t.Fatalf("dismiss = %d %v", code, body)
	}
	if code, body = postJSON(t, mux, http.MethodPost, "/api/sessions/undo?name=s1&token="+token); code != http.StatusOK || body["restored"] != true {
		t.Fatalf("undo = %d %v", code, body)
	}
	if got := storedSession(t); !got.AttentionFlag || got.EffectiveAttentionKind() != session.AttentionKindPermission {
		t.Fatalf("flag not restored: %+v", got)
	}
}

func TestUndoRefusesWhatItShouldNotTouch(t *testing.T) {
	mux := seedStateSession(t, nil)
	_, body := postJSON(t, mux, http.MethodPost, "/api/sessions/done?name=s1")
	token := body["undo"].(string)

	// A token belongs to one session.
	if code, _ := postJSON(t, mux, http.MethodPost, "/api/sessions/undo?name=other&token="+token); code != http.StatusGone {
		t.Fatalf("undo with another session's name = %d, want 410", code)
	}
	if code, _ := postJSON(t, mux, http.MethodPost, "/api/sessions/undo?name=s1&token=nope"); code != http.StatusGone {
		t.Fatalf("unknown token = %d, want 410", code)
	}
	if code, _ := postJSON(t, mux, http.MethodPost, "/api/sessions/undo?name=s1"); code != http.StatusBadRequest {
		t.Fatalf("missing token = %d, want 400", code)
	}
	// The agent started a new turn in the meantime: the session moved on, so
	// the undo reports that nothing was restored.
	if err := session.SetAgentWorking("s1", true); err != nil {
		t.Fatal(err)
	}
	code, body := postJSON(t, mux, http.MethodPost, "/api/sessions/undo?name=s1&token="+token)
	if code != http.StatusOK || body["restored"] != false {
		t.Fatalf("undo after the session moved on = %d %v", code, body)
	}
}

func TestUndoExpires(t *testing.T) {
	mux := seedStateSession(t, nil)
	old := undoWindow
	undoWindow = 20 * time.Millisecond
	t.Cleanup(func() { undoWindow = old })
	_, body := postJSON(t, mux, http.MethodPost, "/api/sessions/done?name=s1")
	token := body["undo"].(string)
	time.Sleep(40 * time.Millisecond)
	if code, _ := postJSON(t, mux, http.MethodPost, "/api/sessions/undo?name=s1&token="+token); code != http.StatusGone {
		t.Fatalf("expired undo = %d, want 410", code)
	}
	if storedSession(t).DoneAt.IsZero() {
		t.Fatal("an expired undo must leave the session filed")
	}
}

func TestDoneAndDismissWithNothingToChangeOfferNoUndo(t *testing.T) {
	mux := seedStateSession(t, nil)
	// No flag to dismiss.
	if code, body := postJSON(t, mux, http.MethodPost, "/api/sessions/dismiss?name=s1"); code != http.StatusOK || body["undo"] != nil {
		t.Fatalf("dismiss with no flag = %d %v", code, body)
	}
	postJSON(t, mux, http.MethodPost, "/api/sessions/done?name=s1")
	// Already Done.
	if code, body := postJSON(t, mux, http.MethodPost, "/api/sessions/done?name=s1"); code != http.StatusOK || body["undo"] != nil {
		t.Fatalf("done twice = %d %v", code, body)
	}
	if code, _ := postJSON(t, mux, http.MethodPost, "/api/sessions/dismiss?name=missing"); code != http.StatusNotFound {
		t.Fatalf("dismiss unknown session = %d, want 404", code)
	}
}

func TestAnOlderUndoCannotOverwriteWhatALaterActionDid(t *testing.T) {
	mux := seedStateSession(t, func(s *session.Session) {
		s.AttentionFlag, s.AttentionReason, s.AttentionKind = true, "Allow git push?", session.AttentionKindPermission
		s.AttentionTime = time.Now()
		s.AttentionKindAt = s.AttentionTime
	})
	_, first := postJSON(t, mux, http.MethodPost, "/api/sessions/dismiss?name=s1")
	// A second question arrives and is dismissed too.
	if err := session.SetAttention("s1", "Rebase first?", "manual", session.AttentionKindQuestion); err != nil {
		t.Fatal(err)
	}
	_, second := postJSON(t, mux, http.MethodPost, "/api/sessions/dismiss?name=s1")
	// Only the latest action on a session can be undone.
	if code, _ := postJSON(t, mux, http.MethodPost, "/api/sessions/undo?name=s1&token="+first["undo"].(string)); code != http.StatusGone {
		t.Fatalf("the earlier undo answered %d, want 410", code)
	}
	if storedSession(t).AttentionFlag {
		t.Fatal("the earlier undo put a flag back")
	}
	code, body := postJSON(t, mux, http.MethodPost, "/api/sessions/undo?name=s1&token="+second["undo"].(string))
	if code != http.StatusOK || body["restored"] != true || storedSession(t).AttentionReason != "Rebase first?" {
		t.Fatalf("latest undo: %d %v reason=%q", code, body, storedSession(t).AttentionReason)
	}
}
