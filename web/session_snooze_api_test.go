package web

import (
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/jfox85/devx/session"
)

func TestSnoozeRouteHidesASessionUntilATimeAndWakeBringsItBack(t *testing.T) {
	mux := seedStateSession(t, nil)
	before := storedSession(t)
	until := time.Now().Add(3 * time.Hour).UTC().Truncate(time.Second)

	code, body := postJSON(t, mux, http.MethodPost, "/api/sessions/snooze?name=s1&until="+url.QueryEscape(until.Format(time.RFC3339)))
	if code != http.StatusOK || body["snoozed_until"] != until.Format(time.RFC3339) {
		t.Fatalf("snooze = %d %v", code, body)
	}
	got := storedSession(t)
	if !got.SnoozedUntil.Equal(until) || !got.UpdatedAt.Equal(before.UpdatedAt) {
		t.Fatalf("stored until=%v updated=%v", got.SnoozedUntil, got.UpdatedAt)
	}
	if listed := listedSession(t, mux); listed["snoozed_until"] != until.Format(time.RFC3339) {
		t.Fatalf("list should report the snooze: %v", listed["snoozed_until"])
	}

	if code, _ = postJSON(t, mux, http.MethodDelete, "/api/sessions/snooze?name=s1"); code != http.StatusNoContent {
		t.Fatalf("wake = %d", code)
	}
	if listed := listedSession(t, mux); listed["snoozed_until"] != nil {
		t.Fatalf("list should no longer report a snooze: %v", listed["snoozed_until"])
	}
}

func TestListDropsASnoozeThatHasPassed(t *testing.T) {
	mux := seedStateSession(t, func(s *session.Session) { s.SnoozedUntil = time.Now().Add(-time.Minute) })
	if listed := listedSession(t, mux); listed["snoozed_until"] != nil {
		t.Fatalf("an expired snooze must not be reported: %v", listed["snoozed_until"])
	}
}

func TestSnoozeRouteRejectsBadTimes(t *testing.T) {
	mux := seedStateSession(t, nil)
	for name, target := range map[string]string{
		"missing":     "/api/sessions/snooze?name=s1",
		"not a time":  "/api/sessions/snooze?name=s1&until=tomorrow",
		"in the past": "/api/sessions/snooze?name=s1&until=" + url.QueryEscape(time.Now().Add(-time.Hour).Format(time.RFC3339)),
		"too far":     "/api/sessions/snooze?name=s1&until=" + url.QueryEscape(time.Now().Add(800*24*time.Hour).Format(time.RFC3339)),
	} {
		if code, body := postJSON(t, mux, http.MethodPost, target); code != http.StatusBadRequest {
			t.Errorf("%s: %d %v", name, code, body)
		}
	}
	if !storedSession(t).SnoozedUntil.IsZero() {
		t.Fatal("a rejected request must not snooze the session")
	}
	future := url.QueryEscape(time.Now().Add(time.Hour).Format(time.RFC3339))
	if code, _ := postJSON(t, mux, http.MethodPost, "/api/sessions/snooze?name=missing&until="+future); code != http.StatusNotFound {
		t.Fatalf("unknown session = %d, want 404", code)
	}
}

func TestUndoTakesBackASnoozeIncludingOneOfADoneSession(t *testing.T) {
	mux := seedStateSession(t, nil)
	if err := session.SetDone("s1", true); err != nil {
		t.Fatal(err)
	}
	until := url.QueryEscape(time.Now().Add(time.Hour).Format(time.RFC3339))
	code, body := postJSON(t, mux, http.MethodPost, "/api/sessions/snooze?name=s1&until="+until)
	token, _ := body["undo"].(string)
	if code != http.StatusOK || token == "" || listedSession(t, mux)["done_at"] != nil {
		t.Fatalf("snooze = %d %v", code, body)
	}
	if code, body = postJSON(t, mux, http.MethodPost, "/api/sessions/undo?name=s1&token="+token); code != http.StatusOK || body["restored"] != true {
		t.Fatalf("undo = %d %v", code, body)
	}
	listed := listedSession(t, mux)
	if listed["done_at"] == nil || listed["snoozed_until"] != nil {
		t.Fatalf("undo should file the session again: done=%v snoozed=%v", listed["done_at"], listed["snoozed_until"])
	}
}
