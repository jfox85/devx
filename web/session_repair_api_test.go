package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"testing"

	"github.com/jfox85/devx/session"
)

var builtDevx struct {
	once sync.Once
	path string
	err  error
}

// useBuiltDevx points runSelf at a devx built from this tree: the repair
// routes run devx subcommands, and the test binary cannot run them.
func useBuiltDevx(t *testing.T) {
	t.Helper()
	builtDevx.once.Do(func() {
		dir, err := os.MkdirTemp("", "devx-cli-")
		if err != nil {
			builtDevx.err = err
			return
		}
		builtDevx.path = filepath.Join(dir, "devx")
		if runtime.GOOS == "windows" {
			builtDevx.path += ".exe" // Windows only runs files with an extension
		}
		cmd := exec.Command("go", "build", "-o", builtDevx.path, "github.com/jfox85/devx")
		if out, err := cmd.CombinedOutput(); err != nil {
			builtDevx.err = fmt.Errorf("%v: %s", err, out)
		}
	})
	if builtDevx.err != nil {
		t.Fatalf("building devx: %v", builtDevx.err)
	}
	t.Setenv("DEVX_CLI_BINARY", builtDevx.path)
	t.Setenv("DEVX_WEB_SECRET_TOKEN", "")
	t.Setenv("DEVX_DISABLE_CADDY", "true")
}

func repairGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// seedRepair makes a repo whose branch "s1" has a commit not on main, and a
// session s1 whose worktree is gone.
func seedRepair(t *testing.T) (*http.ServeMux, string) {
	t.Helper()
	repo := t.TempDir()
	repairGit(t, repo, "init", "-q", "-b", "main")
	repairGit(t, repo, "config", "user.email", "t@t")
	repairGit(t, repo, "config", "user.name", "t")
	for _, f := range []string{"a", "b"} {
		if f == "b" {
			repairGit(t, repo, "checkout", "-qb", "s1")
		}
		if err := os.WriteFile(filepath.Join(repo, f), []byte(f), 0o644); err != nil {
			t.Fatal(err)
		}
		repairGit(t, repo, "add", ".")
		repairGit(t, repo, "commit", "-qm", f)
	}
	repairGit(t, repo, "checkout", "-q", "main")
	useBuiltDevx(t)
	mux := seedStateSession(t, func(s *session.Session) {
		s.Branch, s.ProjectPath, s.Path = "s1", repo, filepath.Join(t.TempDir(), "gone")
	})
	return mux, repo
}

func TestRepairReportsWhatIsLeftOfAMissingWorktree(t *testing.T) {
	mux, _ := seedRepair(t)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/sessions/repair?name=s1", nil))
	var body map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	if w.Code != http.StatusOK || body["kind"] != "unmerged_branch" || body["ahead"] != float64(1) {
		t.Fatalf("diagnose = %d %v", w.Code, body)
	}
	// A healthy session has nothing to repair.
	healthy := seedStateSession(t, nil)
	w = httptest.NewRecorder()
	healthy.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/sessions/repair?name=s1", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("healthy = %d %s", w.Code, w.Body.String())
	}
}

func TestRestoreBringsTheWorktreeBackAndUpdatesTheSession(t *testing.T) {
	mux, repo := seedRepair(t)
	if code, _ := postJSON(t, mux, http.MethodPost, "/api/sessions/repair?name=s1&action=bogus"); code != http.StatusBadRequest {
		t.Fatalf("unknown action = %d", code)
	}
	// Unmerged work: removing without saying so is refused.
	if code, _ := postJSON(t, mux, http.MethodPost, "/api/sessions/repair?name=s1&action=remove"); code != http.StatusConflict {
		t.Fatalf("remove without discard = %d", code)
	}
	code, body := postJSON(t, mux, http.MethodPost, "/api/sessions/repair?name=s1&action=restore")
	if code != http.StatusNoContent {
		t.Fatalf("restore = %d %v", code, body)
	}
	want := filepath.Join(repo, ".worktrees", "s1")
	if got := storedSession(t).Path; got != want {
		t.Fatalf("path = %s, want %s", got, want)
	}
	for _, f := range []string{"b", ".tmuxp.yaml"} {
		if _, err := os.Stat(filepath.Join(want, f)); err != nil {
			t.Fatalf("%s missing from the restored worktree: %v", f, err)
		}
	}
	if listed := listedSession(t, mux); listed["path"] != want && listed["path"] != nil {
		t.Fatalf("list still shows the old path: %v", listed["path"])
	}
}

func TestOpeningASessionWithoutItsWorktreeSaysSo(t *testing.T) {
	_, _ = seedRepair(t)
	srv := &Server{terminal: &terminalService{
		ttyd:       newTtydManager(),
		loadStore:  session.LoadSessions,
		ensureTmux: func(string, *session.Session) error { t.Fatal("tmux must not be tried"); return nil },
	}}
	_, err := srv.terminal.EnsureReady("s1", terminalStartOpen)
	w := httptest.NewRecorder()
	writeTerminalError(w, err)
	var body map[string]string
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	if w.Code != http.StatusConflict || body["code"] != "worktree_missing" {
		t.Fatalf("open = %d %v", w.Code, body)
	}
}

func TestRemoveFromTheWebTakesTheSessionOutOnlyWhileItIsStillMissing(t *testing.T) {
	mux, _ := seedRepair(t)
	// With work left it needs discard=1; then it goes.
	if code, body := postJSON(t, mux, http.MethodPost, "/api/sessions/repair?name=s1&action=remove&discard=1"); code != http.StatusNoContent {
		t.Fatalf("remove = %d %v", code, body)
	}
	store, _ := session.LoadSessions()
	if _, ok := store.Sessions["s1"]; ok {
		t.Fatal("s1 should be removed")
	}
}
