//go:build !windows

package session

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jfox85/devx/config"
	"github.com/spf13/viper"
)

func doneCommandSession(t *testing.T) *Session {
	t.Helper()
	setupTempHome(t)
	setOwnerConfig(t, "")
	project := t.TempDir()
	worktree := t.TempDir()
	return &Session{Name: "feat", Branch: "jf-feat", Path: worktree, ProjectPath: project, ProjectAlias: "app", DoneReason: "PR merged", Ports: map[string]int{"ui": 4100}}
}

// setOwnerConfig writes the owner's config file, the only place
// done_command is read from.
func setOwnerConfig(t *testing.T, yaml string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	config.SetOwnerConfigPath(path)
	t.Cleanup(func() { config.SetOwnerConfigPath("") })
}

func setDoneCommand(t *testing.T, command string) {
	t.Helper()
	setOwnerConfig(t, "done_command: "+strconv.Quote(command)+"\n")
}

func TestDoneCommandRunsInTheWorktreeWithTheSessionEnvironment(t *testing.T) {
	sess := doneCommandSession(t)
	setDoneCommand(t, `printf '%s|%s|%s|%s|%s' "$PWD" "$SESSION_NAME" "$SESSION_BRANCH" "$UI_PORT" "$DEVX_DONE_REASON" > done.out`)
	ran, out, err := RunDoneCommand(context.Background(), sess)
	if err != nil || !ran {
		t.Fatalf("ran=%v err=%v out=%q", ran, err, out)
	}
	got, err := os.ReadFile(filepath.Join(sess.Path, "done.out"))
	if err != nil {
		t.Fatal(err)
	}
	wantDir, _ := filepath.EvalSymlinks(sess.Path)
	parts := strings.Split(string(got), "|")
	if gotDir, _ := filepath.EvalSymlinks(parts[0]); gotDir != wantDir || strings.Join(parts[1:], "|") != "feat|jf-feat|4100|PR merged" {
		t.Fatalf("command saw %q", got)
	}
}

func TestTheOwnersPerProjectDoneCommandWinsAndARepositoryCannotSetOne(t *testing.T) {
	sess := doneCommandSession(t)
	// A cloned repository's own config must not choose what DevX runs.
	if err := os.MkdirAll(filepath.Join(sess.ProjectPath, ".devx"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sess.ProjectPath, ".devx", "config.yaml"), []byte("done_command: echo repo > which\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	viper.Set("done_command", "echo viper > which")
	t.Cleanup(func() { setDoneCommand(t, "") })
	if ran, _, _ := RunDoneCommand(context.Background(), sess); ran {
		t.Fatal("a command from project config or the merged viper config ran")
	}
	setOwnerConfig(t, "done_command: echo global > which\ndone_commands:\n  app: echo project > which\n")
	if ran, _, err := RunDoneCommand(context.Background(), sess); !ran || err != nil {
		t.Fatalf("ran=%v err=%v", ran, err)
	}
	if got, _ := os.ReadFile(filepath.Join(sess.Path, "which")); strings.TrimSpace(string(got)) != "project" {
		t.Fatalf("ran the %q command", got)
	}
	other := *sess
	other.ProjectAlias = "other"
	if _, _, err := RunDoneCommand(context.Background(), &other); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(sess.Path, "which")); strings.TrimSpace(string(got)) != "global" {
		t.Fatalf("another project ran %q", got)
	}
}

func TestDoneCommandIsSkippedWhenThereIsNothingToRunOrNowhereToRunIt(t *testing.T) {
	sess := doneCommandSession(t)
	if ran, _, err := RunDoneCommand(context.Background(), sess); ran || err != nil {
		t.Fatalf("no command configured: ran=%v err=%v", ran, err)
	}
	setDoneCommand(t, "touch marker")
	gone := *sess
	gone.Path = filepath.Join(t.TempDir(), "missing")
	if ran, _, err := RunDoneCommand(context.Background(), &gone); ran || err != nil {
		t.Fatalf("missing worktree: ran=%v err=%v", ran, err)
	}
	local := *sess
	local.LocalOnly = &LocalOnlyMeta{}
	if ran, _, _ := RunDoneCommand(context.Background(), &local); ran {
		t.Fatal("a local-only session has no worktree of its own to clean")
	}
}

func TestAFailingOrSlowDoneCommandIsReportedWithItsOutput(t *testing.T) {
	sess := doneCommandSession(t)
	setDoneCommand(t, "echo disk still full >&2; exit 3")
	ran, out, err := RunDoneCommand(context.Background(), sess)
	if !ran || err == nil || !strings.Contains(out, "disk still full") {
		t.Fatalf("ran=%v err=%v out=%q", ran, err, out)
	}
	// The shell's children are stopped too, not left running.
	setDoneCommand(t, "sleep 30 & echo $! > child.pid; wait")
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, _, err := RunDoneCommand(ctx, sess); err == nil || time.Since(start) > 3*time.Second {
		t.Fatalf("a slow command must be stopped: err=%v after %v", err, time.Since(start))
	}
	pidText, _ := os.ReadFile(filepath.Join(sess.Path, "child.pid"))
	pid, err := strconv.Atoi(strings.TrimSpace(string(pidText)))
	if err != nil {
		t.Fatalf("child pid %q", pidText)
	}
	deadline := time.Now().Add(2 * time.Second)
	for processAlive(pid) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if processAlive(pid) {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		t.Fatal("the command's child kept running")
	}
}

func TestTheDoneCommandRunsOnlyIfTheSameFilingStillStands(t *testing.T) {
	sess := doneCommandSession(t)
	setDoneCommand(t, "echo ran >> ran.log")
	store := &SessionStore{Sessions: map[string]*Session{"feat": sess}, NumberedSlots: map[int]string{}}
	if err := store.Overwrite(); err != nil {
		t.Fatal(err)
	}
	state, err := FileDone("feat")
	if err != nil {
		t.Fatal(err)
	}
	runs := func() int {
		b, _ := os.ReadFile(filepath.Join(sess.Path, "ran.log"))
		return strings.Count(string(b), "ran")
	}

	// Undone, then filed again: the first filing no longer stands.
	if _, err := UndoDone("feat", state); err != nil {
		t.Fatal(err)
	}
	if ran, _, err := RunDoneCommandIfStillDone(context.Background(), "feat", state.DoneAt); ran || err != nil || runs() != 0 {
		t.Fatalf("after undo: ran=%v err=%v runs=%d", ran, err, runs())
	}
	time.Sleep(2 * time.Millisecond)
	again, err := FileDone("feat")
	if err != nil {
		t.Fatal(err)
	}
	if ran, _, _ := RunDoneCommandIfStillDone(context.Background(), "feat", state.DoneAt); ran {
		t.Fatal("an older filing must not run the command for a newer one")
	}
	if ran, _, err := RunDoneCommandIfStillDone(context.Background(), "feat", again.DoneAt); !ran || err != nil || runs() != 1 {
		t.Fatalf("standing filing: ran=%v err=%v runs=%d", ran, err, runs())
	}
	// Reopened by a new flag: no run.
	if _, err := FlagAttention("feat", "new question?", "pi", AttentionKindQuestion); err != nil {
		t.Fatal(err)
	}
	if ran, _, _ := RunDoneCommandIfStillDone(context.Background(), "feat", again.DoneAt); ran {
		t.Fatal("a reopened session must not run the done command")
	}
	if ran, _, err := RunDoneCommandIfStillDone(context.Background(), "missing", again.DoneAt); ran || err != nil {
		t.Fatalf("missing session: ran=%v err=%v", ran, err)
	}
}
