package reporter

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jfox85/devx/internal/directory"
	"github.com/jfox85/devx/internal/fleet"
)

type fixtureLauncher struct {
	starts int
	result string
}

func (f *fixtureLauncher) Validate(context.Context, directory.JobSpec) bool { return true }
func (f *fixtureLauncher) Start(context.Context, directory.Claim) string    { f.starts++; return f.result }
func (f *fixtureLauncher) Status(context.Context, string) string            { return "sent" }

func TestWorkerDoesNotRepeatAmbiguousLaunch(t *testing.T) {
	reg, err := fleet.Open(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reg.Close() }()
	owner := strings.Repeat("a", 64)
	runner := strings.Repeat("b", 64)
	h, err := reg.Handler(fleet.Access{OwnerToken: owner, Workers: []fleet.WorkerKey{{ID: "mac", Token: strings.Repeat("c", 64)}}, Runners: map[string]string{"mac": runner}, JobKey: strings.Repeat("df", 32)})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	defer srv.Close()
	spec := directory.JobSpec{Worker: "mac", ID: "test-start-123456", Project: "demo", Agent: "pi", Revision: strings.Repeat("a", 40), Profile: strings.Repeat("0", 64), Services: "project", Deadline: time.Now().Add(time.Hour)}
	worker := &Worker{cfg: config{ID: "mac", Manager: srv.URL, Token: owner, ViewerToken: owner, RunnerToken: runner, Launches: []directory.Launch{spec.Launch()}}}
	dir := t.TempDir()
	launcher := &fixtureLauncher{result: "uncertain"}
	for i, expected := range []string{"uncertain", "failed", "sent"} {
		spec.ID += "a"
		if i == 1 {
			spec.Project = "unapproved"
		} else {
			spec.Project = "demo"
		}
		if i == 2 {
			launcher.result = "accepted"
		}
		var job directory.Job
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		if err = worker.exchange(ctx, "/v1/jobs", directory.Submission{JobSpec: spec, Prompt: "private test"}, &job); err != nil {
			t.Fatal(err)
		}
		var c directory.Claim
		if code, err := worker.postJob(ctx, "claim", struct{}{}, &c); code != 200 || err != nil {
			t.Fatal(code, err)
		}
		worker.launch(ctx, dir, launcher, c)
		for {
			if err = worker.exchange(ctx, "/v1/jobs/"+spec.ID, nil, &job); err != nil {
				t.Fatal(err)
			}
			if job.State == expected {
				break
			}
			if ctx.Err() != nil {
				t.Fatal(job.State)
			}
			time.Sleep(10 * time.Millisecond)
		}
		if i == 0 {
			worker.launch(ctx, dir, launcher, c)
			if err = worker.resume(ctx, dir); err != nil {
				t.Fatal(err)
			}
			if launcher.starts != 1 {
				t.Fatal("replayed uncertain launch")
			}
		}
	}
	if launcher.starts != 2 {
		t.Fatal("unexpected launches", launcher.starts)
	}
}

func TestRunnerTokenNotUsedForReporting(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer runner" || r.Header.Get("X-DevX-Worker") != "mac" {
			t.Error("wrong credential")
		}
		w.WriteHeader(409)
	}))
	defer srv.Close()
	worker := &Worker{cfg: config{ID: "mac", Manager: srv.URL, RunnerToken: "runner", Token: "reporter"}}
	if code, err := worker.update(t.Context(), "job", directory.Transition{Action: "begin", Fence: 1}); code != 409 || !errors.Is(err, errUnavailable) {
		t.Fatal(code, err)
	}
}
