package web

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jfox85/devx/session"
)

func withDoneCommand(t *testing.T, delay time.Duration, extra ...string) {
	t.Helper()
	setOwnerYAML(t, "done_command: echo ran >> ran.log\n"+strings.Join(extra, ""))
	oldDelay := doneCommandDelay
	doneCommandDelay = delay
	// The runner is shared; a server start allows runs, as in production.
	doneCommands.start()
	t.Cleanup(func() { doneCommandDelay = oldDelay })
}

func ranLog(t *testing.T) string {
	b, _ := os.ReadFile(filepath.Join(storedSession(t).Path, "ran.log"))
	return string(b)
}

func TestMarkDoneRunsTheDoneCommandOnceTheUndoWindowHasPassed(t *testing.T) {
	mux := seedStateSession(t, nil)
	withDoneCommand(t, 150*time.Millisecond)
	if code, body := postJSON(t, mux, http.MethodPost, "/api/sessions/done?name=s1"); code != http.StatusOK {
		t.Fatalf("done = %d %v", code, body)
	}
	if ranLog(t) != "" {
		t.Fatal("the command must wait for the undo window")
	}
	deadline := time.Now().Add(3 * time.Second)
	for ranLog(t) == "" && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if ranLog(t) != "ran\n" {
		t.Fatalf("ran.log = %q", ranLog(t))
	}
}

func TestUndoingMarkDoneMeansTheDoneCommandNeverRuns(t *testing.T) {
	mux := seedStateSession(t, nil)
	// Long enough for a slow CI machine to undo in time.
	withDoneCommand(t, 2*time.Second)
	_, body := postJSON(t, mux, http.MethodPost, "/api/sessions/done?name=s1")
	token, _ := body["undo"].(string)
	if code, _ := postJSON(t, mux, http.MethodPost, "/api/sessions/undo?name=s1&token="+token); code != http.StatusOK {
		t.Fatalf("undo = %d", code)
	}
	time.Sleep(2500 * time.Millisecond)
	if ranLog(t) != "" || !storedSession(t).DoneAt.IsZero() {
		t.Fatalf("ran.log = %q", ranLog(t))
	}
}

func TestAutoDoneRunsTheDoneCommandForWhatItFiles(t *testing.T) {
	seedStateSession(t, func(s *session.Session) {
		old := time.Now().Add(-10 * 24 * time.Hour)
		s.CreatedAt, s.UpdatedAt = old, old
	})
	withDoneCommand(t, time.Hour, "auto_done: 'on'\n")
	if n := (&Server{}).runAutoDone(context.Background(), nil); n != 1 {
		t.Fatalf("filed %d", n)
	}
	if ranLog(t) != "ran\n" {
		t.Fatalf("ran.log = %q", ranLog(t))
	}
}

func TestShutdownCancelsDoneCommandsStillWaitingForTheUndoWindow(t *testing.T) {
	seedStateSession(t, nil)
	withDoneCommand(t, 200*time.Millisecond)
	mux := http.NewServeMux()
	registerAPIRoutes(mux)
	srv := &Server{}
	srv.startBackground()
	if code, body := postJSON(t, mux, http.MethodPost, "/api/sessions/done?name=s1"); code != http.StatusOK {
		t.Fatalf("done = %d %v", code, body)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	srv.stopBackground(ctx)
	time.Sleep(500 * time.Millisecond)
	if ranLog(t) != "" {
		t.Fatal("a done command ran after shutdown")
	}
}

func TestAMarkDoneArrivingDuringShutdownSchedulesNothingUntilTheNextStart(t *testing.T) {
	mux := seedStateSession(t, nil)
	withDoneCommand(t, 100*time.Millisecond)
	srv := &Server{}
	srv.startBackground()
	srv.cancelBackground() // shutdown has begun; in-flight requests still finish
	if code, _ := postJSON(t, mux, http.MethodPost, "/api/sessions/done?name=s1"); code != http.StatusOK {
		t.Fatalf("done = %d", code)
	}
	time.Sleep(400 * time.Millisecond)
	if ranLog(t) != "" {
		t.Fatal("a done command was scheduled after shutdown began")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	srv.waitBackground(ctx)

	// After a restart it works again.
	srv.startBackground()
	t.Cleanup(func() { srv.stopBackground(ctx) })
	if code, _ := postJSON(t, mux, http.MethodDelete, "/api/sessions/done?name=s1"); code != http.StatusNoContent {
		t.Fatalf("reopen = %d", code)
	}
	if code, _ := postJSON(t, mux, http.MethodPost, "/api/sessions/done?name=s1"); code != http.StatusOK {
		t.Fatalf("done = %d", code)
	}
	deadline := time.Now().Add(2 * time.Second)
	for ranLog(t) == "" && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if ranLog(t) != "ran\n" {
		t.Fatalf("after restart ran.log = %q", ranLog(t))
	}
}
