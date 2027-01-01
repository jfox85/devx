package web

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jfox85/devx/config"
)

func TestHandlePrefetchProjectDeduplicatesInFlight(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	projectDir := t.TempDir()
	reg, err := config.LoadProjectRegistry()
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.AddProject("demo", &config.Project{Name: "Demo", Path: projectDir, DefaultBranch: "main"}); err != nil {
		t.Fatal(err)
	}

	origPrefetch := runPrefetchOrigin
	t.Cleanup(func() { runPrefetchOrigin = origPrefetch })

	var calls atomic.Int32
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	done := make(chan struct{})
	runPrefetchOrigin = func(repoPath, branch string, timeout time.Duration) error {
		calls.Add(1)
		started <- struct{}{}
		<-release
		close(done)
		return nil
	}

	req1 := httptest.NewRequest(http.MethodPost, "/api/projects/prefetch?project=demo", nil)
	req1.Header.Set("Authorization", "Bearer test")
	rec1 := httptest.NewRecorder()
	handlePrefetchProject(rec1, req1)
	if rec1.Code != http.StatusAccepted {
		t.Fatalf("first prefetch status = %d, want 202", rec1.Code)
	}

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("prefetch goroutine did not start")
	}

	// Second concurrent request for the same project must coalesce without
	// launching a duplicate fetch.
	req2 := httptest.NewRequest(http.MethodPost, "/api/projects/prefetch?project=demo", nil)
	req2.Header.Set("Authorization", "Bearer test")
	rec2 := httptest.NewRecorder()
	handlePrefetchProject(rec2, req2)
	if rec2.Code != http.StatusAccepted {
		t.Fatalf("second prefetch status = %d, want 202", rec2.Code)
	}

	close(release)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("prefetch goroutine did not finish")
	}
	if got := calls.Load(); got != 1 {
		t.Errorf("expected 1 coalesced prefetch call, got %d", got)
	}
}

func TestHandlePrefetchProjectSkipsNoWorktreeAndUnknown(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	reg, err := config.LoadProjectRegistry()
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.AddProject("plain", &config.Project{Name: "Plain", Path: t.TempDir(), NoWorktree: true}); err != nil {
		t.Fatal(err)
	}

	for _, alias := range []string{"plain", "missing"} {
		req := httptest.NewRequest(http.MethodPost, "/api/projects/prefetch?project="+alias, nil)
		req.Header.Set("Authorization", "Bearer test")
		rec := httptest.NewRecorder()
		handlePrefetchProject(rec, req)
		if rec.Code != http.StatusNoContent {
			t.Errorf("%s: status = %d, want 204", alias, rec.Code)
		}
	}
}
