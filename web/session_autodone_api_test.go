package web

import (
	"context"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jfox85/devx/session"
)

func TestListReportsWhyASessionWasFiledAndWhetherItMayBe(t *testing.T) {
	mux := seedStateSession(t, func(s *session.Session) {
		s.DoneAt, s.DoneReason = time.Now(), "PR merged"
	})
	listed := listedSession(t, mux)
	if listed["done_reason"] != "PR merged" || listed["auto_done"] != true {
		t.Fatalf("listed done_reason=%v auto_done=%v", listed["done_reason"], listed["auto_done"])
	}
	// Keep it: reopened and off the automatic list, in one request.
	if code, body := postJSON(t, mux, http.MethodPost, "/api/sessions/keep?name=s1"); code != http.StatusNoContent {
		t.Fatalf("keep = %d %v", code, body)
	}
	got := storedSession(t)
	if got.AutoDone != session.AutoDoneNever || !got.DoneAt.IsZero() || got.DoneReason != "" {
		t.Fatalf("kept: %+v", got)
	}
	if listed := listedSession(t, mux); listed["auto_done"] != false || listed["done_at"] != nil {
		t.Fatalf("list after keep: auto_done=%v done_at=%v", listed["auto_done"], listed["done_at"])
	}
	if code, _ := postJSON(t, mux, http.MethodPost, "/api/sessions/keep?name=missing"); code != http.StatusNotFound {
		t.Fatalf("keep missing = %d", code)
	}
	if code, _ := postJSON(t, mux, http.MethodDelete, "/api/sessions/auto-done?name=s1"); code != http.StatusNoContent {
		t.Fatalf("never = %d", code)
	}
	if code, _ := postJSON(t, mux, http.MethodPost, "/api/sessions/auto-done?name=s1"); code != http.StatusNoContent {
		t.Fatalf("allow = %d", code)
	}
	if storedSession(t).AutoDone != "" {
		t.Fatal("POST must allow automatic filing again")
	}
	if code, _ := postJSON(t, mux, http.MethodPost, "/api/sessions/auto-done?name=missing"); code != http.StatusNotFound {
		t.Fatalf("missing session = %d", code)
	}
}

func TestTheServerFilesFinishedSessionsOnlyWhenTurnedOn(t *testing.T) {
	seedStateSession(t, func(s *session.Session) {
		old := time.Now().Add(-10 * 24 * time.Hour)
		s.CreatedAt, s.UpdatedAt = old, old
	})
	srv := &Server{}

	setOwnerYAML(t, "")
	if n := srv.runAutoDone(context.Background(), nil); n != 0 || !storedSession(t).DoneAt.IsZero() {
		t.Fatal("auto-done must be off by default")
	}
	setOwnerYAML(t, "auto_done: 'on'\n")
	if n := srv.runAutoDone(context.Background(), nil); n != 1 || storedSession(t).DoneReason != "No activity for 10 days" {
		t.Fatalf("filed %d, reason %q", n, storedSession(t).DoneReason)
	}
}

func TestShutdownStopsAnAutoDoneRunAndAStartAfterItRunsOnlyOneLoop(t *testing.T) {
	seedStateSession(t, nil)
	setOwnerYAML(t, "auto_done: 'on'\n")
	oldFirst, oldLookup := autoDoneFirst, autoDoneLookup
	t.Cleanup(func() { autoDoneFirst, autoDoneLookup = oldFirst, oldLookup })
	autoDoneFirst = 0
	var running atomic.Int32
	entered := make(chan struct{}, 4)
	autoDoneLookup = func(ctx context.Context, _ string) (map[string]session.PRInfo, error) {
		running.Add(1)
		defer running.Add(-1)
		entered <- struct{}{}
		<-ctx.Done() // a slow gh call, until cancelled
		return nil, ctx.Err()
	}
	store, _ := session.LoadSessions()
	if err := store.UpdateSession("s1", func(s *session.Session) { s.ProjectPath = t.TempDir() }); err != nil {
		t.Fatal(err)
	}

	srv := &Server{}
	srv.startBackground()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("the first run did not start")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	srv.stopBackground(ctx)
	if running.Load() != 0 {
		t.Fatal("shutdown returned while a run was still calling gh")
	}
	srv.startBackground()
	<-entered
	time.Sleep(50 * time.Millisecond)
	if n := running.Load(); n != 1 {
		t.Fatalf("%d runs at once after a restart", n)
	}
	srv.stopBackground(ctx)
}

func TestARestartWaitsForARunThatOutlivedShutdown(t *testing.T) {
	seedStateSession(t, nil)
	setOwnerYAML(t, "auto_done: 'on'\n")
	oldFirst, oldLookup := autoDoneFirst, autoDoneLookup
	t.Cleanup(func() { autoDoneFirst, autoDoneLookup = oldFirst, oldLookup })
	autoDoneFirst = 0
	var running, most atomic.Int32
	release := make(chan struct{})
	entered := make(chan struct{}, 4)
	autoDoneLookup = func(context.Context, string) (map[string]session.PRInfo, error) {
		n := running.Add(1)
		defer running.Add(-1)
		for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
		}
		entered <- struct{}{}
		<-release // ignores cancellation, like a stuck child process
		return nil, nil
	}
	store, _ := session.LoadSessions()
	if err := store.UpdateSession("s1", func(s *session.Session) { s.ProjectPath = t.TempDir() }); err != nil {
		t.Fatal(err)
	}
	srv := &Server{}
	srv.startBackground()
	<-entered
	short, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	srv.stopBackground(short) // gives up waiting
	srv.startBackground()
	time.Sleep(100 * time.Millisecond)
	if most.Load() != 1 {
		t.Fatalf("%d runs at once", most.Load())
	}
	close(release)
	select {
	case <-entered: // the new loop runs once the old one is gone
	case <-time.After(3 * time.Second):
		t.Fatal("the restarted loop never ran")
	}
	ctx, cancel2 := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel2()
	srv.stopBackground(ctx)
}
