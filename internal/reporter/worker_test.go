//go:build !windows

package reporter

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jfox85/devx/internal/directory"
	"github.com/jfox85/devx/internal/fleet"
	"github.com/jfox85/devx/session"
)

var (
	key    = strings.Repeat("a", 64)
	viewer = strings.Repeat("b", 64)
)

func write(t *testing.T, path string, v any) {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestReporterLifecycle(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := filepath.Join(home, ".config", "devx", "sessions.json")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	reg, err := fleet.Open(filepath.Join(home, "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reg.Close() }()
	handler, err := reg.Handler(fleet.Access{OwnerToken: strings.Repeat("c", 64), ViewerToken: viewer, Workers: []fleet.WorkerKey{{ID: "mac", Token: key}}, Origins: map[string]string{"mac": "https://worker.example"}})
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var calls []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			if r.Header.Get("X-DevX-Worker") != "mac" {
				t.Error("missing worker ID")
			}
			b, _ := io.ReadAll(r.Body)
			if bytes.Contains(b, []byte("PRIVATE")) {
				t.Error("private data escaped")
			}
			r.Body = io.NopCloser(bytes.NewReader(b))
			var report directory.Report
			if err := json.Unmarshal(b, &report); err != nil {
				t.Error(err)
			}
			mu.Lock()
			calls = append(calls, report.Kind)
			mu.Unlock()
			if report.Sequence == 3 {
				// Commit but lose the response. The next snapshot must not reuse seq 3.
				handler.ServeHTTP(httptest.NewRecorder(), r)
				w.WriteHeader(502)
				return
			}
		}
		handler.ServeHTTP(w, r)
	}))
	defer server.Close()
	cfg := filepath.Join(home, "mac.json")
	write(t, cfg, config{ID: "mac", Token: key, ViewerToken: viewer, Manager: server.URL})
	worker, err := Load(cfg)
	if err != nil {
		t.Fatal(err)
	}
	s := stream{generation: 1}
	now := time.Now()
	poll := func(seconds int) error {
		return worker.sync(t.Context(), &s, now.Add(time.Duration(seconds)*time.Second))
	}
	check := func(n int) directory.Session {
		t.Helper()
		page, err := worker.Page(t.Context(), "")
		if err != nil || len(page.Sessions) != n {
			t.Fatalf("page %+v, %v", page, err)
		}
		if n > 0 {
			return page.Sessions[0]
		}
		return directory.Session{}
	}
	record := &session.Session{Name: "same", InstanceID: session.NewInstanceID(), Path: "/PRIVATE", ProjectAlias: "demo", Agent: "pi", Branch: "feature/test", CreatedAt: now, DisplayName: "PRIVATE", AttentionFlag: true, AttentionReason: "PRIVATE", Routes: map[string]string{"app": "PRIVATE"}}
	store := session.SessionStore{Sessions: map[string]*session.Session{"same": record, "PRIVATE": {Name: "PRIVATE", InstanceID: session.NewInstanceID(), LocalOnly: &session.LocalOnlyMeta{}}}}
	write(t, path, store)
	for _, sec := range []int{0, 5, 31} {
		if err := poll(sec); err != nil {
			t.Fatal(err)
		}
	}
	row := check(1)
	if row.State != "attention" || row.Activity != now.UnixMilli() || row.Origin != "https://worker.example" || row.Branch != "feature/test" || row.Agent != "pi" || row.Project != "demo" {
		t.Fatalf("%+v", row)
	}
	delete(store.Sessions, "same")
	record.Name = "renamed"
	store.Sessions[record.Name] = record
	write(t, path, store)
	if err := poll(40); err != nil || check(1).ID != row.ID {
		t.Fatal("rename failed", err)
	}
	record.InstanceID = session.NewInstanceID()
	record.Branch = "other"
	write(t, path, store)
	if poll(50) == nil {
		t.Fatal("expected lost response")
	}
	record.Branch = "third"
	write(t, path, store)
	if err := poll(60); err != nil || check(1).ID == row.ID || check(1).Branch != "third" || s.sequence != 4 {
		t.Fatal("resync failed", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if poll(70) == nil {
		t.Fatal("missing store cleared rows")
	}
	write(t, path, nil)
	if poll(80) == nil {
		t.Fatal("null store cleared rows")
	}
	check(1)
	record.LocalOnly = &session.LocalOnlyMeta{}
	write(t, path, store)
	if err := poll(90); err != nil {
		t.Fatal(err)
	}
	check(0)
	if err := poll(400); err != nil {
		t.Fatal(err)
	}
	newer := stream{generation: 2}
	if err := worker.sync(t.Context(), &newer, now); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(poll(445), errStale) {
		t.Fatal("old reporter not stopped")
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(calls, ",") != "snapshot,,delta,delta,snapshot,delta,snapshot,snapshot," {
		t.Fatalf("unexpected requests %q", calls)
	}
}

func TestConfigAndRedirects(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mac.json")
	for _, origin := range []string{"http://manager.example", "https://user@host", "https://manager.example/?secret", "http://127.0.0.1/path", "https://host#hash"} {
		write(t, path, config{ID: "mac", Manager: origin, Token: key})
		if _, err := Load(path); err == nil {
			t.Errorf("accepted %q", origin)
		}
	}
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("followed redirect") }))
	defer target.Close()
	mgr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, target.URL, 307) }))
	defer mgr.Close()
	write(t, path, config{ID: "mac", Manager: mgr.URL, Token: key})
	w, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = w.Page(t.Context(), ""); err == nil {
		t.Fatal("worker could read")
	}
	if err = w.heartbeat(t.Context(), &stream{generation: 1}, time.Now()); err == nil {
		t.Fatal("redirect accepted")
	}
	if err = os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err = Load(path); err == nil {
		t.Error("accepted public file")
	}
}
