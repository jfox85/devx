//go:build !windows

package session

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jfox85/devx/internal/tmuxfixture"
)

// A web terminal adds a "<name>-web" session grouped with the original; tmux
// then names that twin from inside the pane. A no-worktree session has only
// tmux to say who it is, so the twin must resolve to the DevX session.
func TestCurrentSessionIsFoundWhileTheWebTerminalIsOpen(t *testing.T) {
	// The guarded wrapper on PATH sends every call to a server owned by this
	// test binary, and drops TMUX and TMUX_PANE from tmux's environment.
	if w := tmuxfixture.ActiveWrapper(); w == nil || w.RealTmux == "" {
		t.Skip("tmux not available")
	}
	setupTempHome(t)
	tmux := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("tmux", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("tmux %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	work := t.TempDir()
	tmux("new-session", "-d", "-s", "scratchy", "-c", work, "sleep 120")
	t.Cleanup(func() {
		_ = exec.Command("tmux", "kill-session", "-t", "=scratchy-web").Run()
		_ = exec.Command("tmux", "kill-session", "-t", "=scratchy").Run()
	})
	pane := tmux("list-panes", "-t", "=scratchy:", "-F", "#{pane_id}")
	tmux("new-session", "-d", "-s", "scratchy-web", "-t", "=scratchy")
	if got := tmux("display-message", "-p", "-t", pane, "#{session_name}"); got != "scratchy-web" {
		t.Skipf("this tmux names the pane's session %q, so there is no twin to resolve", got)
	}

	// os.Getwd reports the resolved path; macOS temp folders are symlinks.
	otherDir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store := &SessionStore{Sessions: map[string]*Session{
		"scratchy": {Name: "scratchy", Path: t.TempDir(), WorkDir: work},
		"other":    {Name: "other", Path: otherDir},
	}, NumberedSlots: map[int]string{}}
	if err := store.Overwrite(); err != nil {
		t.Fatal(err)
	}
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(work); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(cwd) })
	t.Setenv("TMUX", "set,1,0")
	t.Setenv("TMUX_PANE", pane)
	if got := GetCurrentSessionName(); got != "scratchy" {
		t.Fatalf("current session = %q, want scratchy", got)
	}
	// Its agent works in the repositories below the shared folder, which hold
	// other sessions' worktrees. Being in one does not make it that session.
	if err := os.Chdir(store.Sessions["other"].Path); err != nil {
		t.Fatal(err)
	}
	if got := GetCurrentSessionName(); got != "scratchy" {
		t.Fatalf("inside another session's worktree: current session = %q, want scratchy", got)
	}
	// Outside tmux the folder is all there is to go by.
	t.Setenv("TMUX", "")
	t.Setenv("TMUX_PANE", "")
	if got := GetCurrentSessionName(); got != "other" {
		t.Fatalf("outside tmux: current session = %q, want other", got)
	}
}

// The shared project directory is not the session's to clean, and its state
// directory is not a worktree that can be repaired from a branch.
func TestWorktreeFeaturesLeaveNoWorktreeSessionsAlone(t *testing.T) {
	setupTempHome(t)
	setDoneCommand(t, "touch ran-here")
	work, state := t.TempDir(), t.TempDir()
	sess := &Session{Name: "s", Path: state, WorkDir: work, ProjectPath: work}
	if ran, _, err := RunDoneCommand(context.Background(), sess); ran || err != nil {
		t.Fatalf("done_command ran for a no-worktree session: ran=%v err=%v", ran, err)
	}
	gone := *sess
	gone.Path = filepath.Join(t.TempDir(), "gone")
	if _, missing := DiagnoseMissingWorktree(&gone); missing {
		t.Fatal("a no-worktree session has no worktree to be missing")
	}
	// Quiet ones are still filed: no PR lookup is needed (or possible).
	now := time.Now()
	seedAutoDone(t, "quiet", now.Add(-10*24*time.Hour), func(s *Session) { s.WorkDir = work; s.ProjectPath = work })
	lookup := func(context.Context, string) (map[string]PRInfo, error) {
		t.Fatal("asked for pull requests of a directory that is not a repository")
		return nil, nil
	}
	if r := runAutoDone(t, AutoDoneOptions{Now: now, IdleAfter: 7 * 24 * time.Hour, LookupPRs: lookup}); len(r) != 1 || r[0].Name != "quiet" {
		t.Fatalf("results = %+v", r)
	}
}
