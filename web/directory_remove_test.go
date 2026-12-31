//go:build !windows

package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jfox85/devx/config"
	"github.com/jfox85/devx/internal/directory"
	"github.com/jfox85/devx/internal/reporter"
)

func TestDirectoryRemove(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	seen := time.Now().Add(-time.Hour).UTC().Truncate(time.Millisecond)
	rows := []directory.Session{
		{ID: "Boat~a", Worker: "Boat", LastSeen: seen},
		{ID: "Boat~b", Worker: "Boat", LastSeen: seen},
	}
	manager := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(directory.Page{Sessions: rows})
	}))
	defer manager.Close()
	cfg := filepath.Join(home, "worker.json")
	data, _ := json.Marshal(map[string]string{"id": "mac", "manager": manager.URL, "token": strings.Repeat("a", 64), "viewer_token": strings.Repeat("b", 64)})
	if err := os.WriteFile(cfg, data, 0600); err != nil {
		t.Fatal(err)
	}
	worker, err := reporter.Load(cfg)
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Worker: worker}
	list := func() string {
		t.Helper()
		w := httptest.NewRecorder()
		s.handleDirectory(w, httptest.NewRequest("GET", "/api/directory", nil))
		var page directory.Page
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &page) != nil || page.Sessions == nil {
			t.Fatalf("directory %d %s", w.Code, w.Body)
		}
		ids := []string{}
		for _, row := range page.Sessions {
			ids = append(ids, row.ID)
		}
		// A page load reads the same list through bootstrap.
		boot, ok := s.composeBootstrap(t.Context(), map[string]any{}, nil)["directory"].(directory.Page)
		if !ok || len(boot.Sessions) != len(ids) {
			t.Fatalf("bootstrap lists %+v, directory %v", boot.Sessions, ids)
		}
		return strings.Join(ids, ",")
	}
	remove := func(body string) int {
		w := httptest.NewRecorder()
		s.handleDirectoryRemove(w, httptest.NewRequest("POST", "/api/directory/remove", strings.NewReader(body)))
		return w.Code
	}
	stamp := seen.Format(time.RFC3339Nano)
	for _, bad := range []string{`{}`, `null`, `{"sessions":{"Boat":"` + stamp + `"}}`, `{"sessions":{"../x~a":"` + stamp + `"}}`, `{"sessions":{"Boat~a":"soon"}}`} {
		if code := remove(bad); code != 400 {
			t.Errorf("%s: got %d", bad, code)
		}
	}
	if got := list(); got != "Boat~a,Boat~b" {
		t.Fatal(got)
	}
	if code := remove(`{"sessions":{"Boat~a":"` + stamp + `"}}`); code != 204 {
		t.Fatal(code)
	}
	if got := list(); got != "Boat~b" {
		t.Fatal(got)
	}
	if code := remove(`{"sessions":{"Boat~b":"` + stamp + `"}}`); code != 204 {
		t.Fatal(code)
	}
	if got := list(); got != "" {
		t.Fatal("an earlier removal was lost: " + got)
	}
	// An old tab cannot undo a later removal.
	if code := remove(`{"sessions":{"Boat~b":"` + seen.Add(-time.Hour).Format(time.RFC3339Nano) + `"}}`); code != 204 || list() != "" {
		t.Fatal("older removal replaced a newer one", code)
	}
	// Other UI state survives, and a damaged list neither hides the directory
	// nor blocks later removals.
	if err := config.SetTUISessionView("projects"); err != nil || list() != "" {
		t.Fatal(err)
	}
	state := filepath.Join(home, ".config", "devx", "ui-state.json")
	if err := os.WriteFile(state, []byte(`{"tui_session_view":"projects","removed_remote_sessions":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if got := list(); got != "Boat~a,Boat~b" {
		t.Fatal(got)
	}
	if code := remove(`{"sessions":{"Boat~a":"` + stamp + `","Boat~b":"` + stamp + `"}}`); code != 204 || list() != "" {
		t.Fatal("removal did not recover", code)
	}
	if view, err := config.LoadTUISessionView(); err != nil || view != "projects" {
		t.Fatal(view, err)
	}
	// A resumed VM reports again. Its row returns, and stays once offline.
	rows[0].LastSeen, rows[0].Online = time.Now().UTC(), true
	if got := list(); got != "Boat~a" {
		t.Fatal(got)
	}
	rows[0].Online = false
	if got := list(); got != "Boat~a" {
		t.Fatal(got)
	}
}
