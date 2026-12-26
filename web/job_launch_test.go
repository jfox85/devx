package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jfox85/devx/internal/directory"
)

func TestJobStartReceiptAndLostResponse(t *testing.T) {
	var starts atomic.Int32
	spec := directory.JobSpec{ID: "new-job-123456789", Project: "demo", Revision: strings.Repeat("d", 40), Agent: "pi"}
	claim := directory.Claim{Job: directory.Job{JobSpec: spec}, Prompt: "fixture"}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer local" {
			t.Error("missing local auth")
		}
		if r.Method == "GET" {
			if r.URL.Query().Get("name") != spec.SessionName() {
				t.Error("wrong session")
			}
			writeJSON(w, 200, map[string]string{"name": spec.SessionName(), "state": "skipped"})
			return
		}
		var start startSessionRequest
		if json.NewDecoder(r.Body).Decode(&start) != nil || start.Name != spec.SessionName() || start.Revision != spec.Revision || start.Prompt != "fixture" || start.Yolo || start.Target != "host" {
			t.Error("wrong launch")
		}
		switch starts.Add(1) {
		case 1:
			writeJSON(w, 429, map[string]string{"error": "busy"})
		case 2:
			writeJSON(w, 202, map[string]string{"name": spec.SessionName()})
		default:
			w.WriteHeader(202)
		}
	}))
	defer api.Close()
	l := newLocalLauncher(1, "local")
	l.origin = api.URL
	for _, want := range []string{"busy", "accepted", "uncertain"} {
		if got := l.Start(t.Context(), claim); got != want {
			t.Fatal(got)
		}
	}
	if starts.Load() != 3 || l.Status(t.Context(), spec.SessionName()) != "skipped" {
		t.Fatal("retried or marked skipped as sent")
	}
}

func TestManagedStartUsesOnePinnedWorktreeAndOnePrompt(t *testing.T) {
	f := setupStart(t, nil)
	api := httptest.NewServer(authMiddleware("local", f.mux))
	defer api.Close()
	l := newLocalLauncher(1, "local")
	l.origin = api.URL
	spec := directory.JobSpec{ID: "new-job-123456789", Project: "alpha", Revision: strings.Repeat("d", 40), Agent: "pi"}
	c := directory.Claim{Job: directory.Job{JobSpec: spec}, Prompt: "fixture prompt"}
	if got := l.Start(t.Context(), c); got != "accepted" {
		t.Fatal(got)
	}
	f.waitFor(t, "prompt receipt", func() bool { return l.Status(t.Context(), spec.SessionName()) == "sent" })
	if got := l.Start(t.Context(), c); got != "rejected" {
		t.Fatal("duplicate start", got)
	}
	args := strings.Join(f.lastArgs.Load().([]string), " ")
	for _, arg := range []string{"--new-branch-only", "--base-commit=" + spec.Revision, "--project alpha", "--agent pi", "-- " + spec.SessionName()} {
		if !strings.Contains(args, arg) {
			t.Fatal("missing argument", arg)
		}
	}
	if f.creates.Load() != 1 || f.tmux.Load() != 1 || f.chat.calls.Load() != 1 {
		t.Fatal("unexpected duplicate start or delivery")
	}
}
