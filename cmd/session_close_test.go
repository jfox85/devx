package cmd

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jfox85/devx/session"
	"github.com/spf13/viper"
)

func closeGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// seedCloseSession makes session "s1" on a pushed branch in a real worktree
// and moves the test into it. It returns the worktree path.
func seedCloseSession(t *testing.T) string {
	t.Helper()
	requireIsolatedTestEnv(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("SESSION_NAME", "")
	oldToken, oldPoll, oldGrace, oldTimeout, oldStart := viper.GetString("web_secret_token"), closePoll, closeGrace, closeTimeout, startCloseFinisher
	viper.Set("web_secret_token", "")
	viper.Set("caddy_api", "http://127.0.0.1:1")
	closePoll, closeGrace, closeTimeout = 5*time.Millisecond, 20*time.Millisecond, 5*time.Second
	startCloseFinisher = func(*session.Session, time.Time, bool) error { return nil }
	t.Cleanup(func() {
		viper.Set("web_secret_token", oldToken)
		viper.Set("caddy_api", nil)
		closePoll, closeGrace, closeTimeout, startCloseFinisher = oldPoll, oldGrace, oldTimeout, oldStart
		closeUnpushedOK, closeCancel = false, false
	})

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	remote, repo := filepath.Join(root, "remote.git"), filepath.Join(root, "repo")
	for _, dir := range []string{remote, repo} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	closeGit(t, remote, "init", "-q", "--bare")
	closeGit(t, repo, "init", "-q", "-b", "main")
	closeGit(t, repo, "commit", "-q", "--allow-empty", "-m", "one")
	closeGit(t, repo, "remote", "add", "origin", remote)
	closeGit(t, repo, "push", "-q", "origin", "main")
	wt := filepath.Join(repo, ".worktrees", "s1")
	closeGit(t, repo, "worktree", "add", "-q", "-b", "s1", wt)
	if err := (&session.SessionStore{}).Mutate(func(s *session.SessionStore) error {
		s.Sessions["s1"] = &session.Session{Name: "s1", Branch: "s1", Path: wt, ProjectPath: repo, CreatedAt: time.Now()}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	closeChdir(t, wt)
	return wt
}

// closeChdir is t.Chdir, which needs a newer Go than go.mod asks for.
func closeChdir(t *testing.T, dir string) {
	t.Helper()
	old, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(old) })
}

// commitFlagged commits local.txt, sets an index flag on it and edits it.
func commitFlagged(t *testing.T, wt, flag string) {
	t.Helper()
	path := filepath.Join(wt, "local.txt")
	if err := os.WriteFile(path, []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	closeGit(t, wt, "add", "local.txt")
	closeGit(t, wt, "commit", "-q", "-m", "local")
	closeGit(t, wt, "update-index", flag, "local.txt")
	if err := os.WriteFile(path, []byte("edited"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func runClose(t *testing.T) (string, error) {
	t.Helper()
	var out bytes.Buffer
	sessionCloseCmd.SetOut(&out)
	err := runSessionClose(sessionCloseCmd, nil)
	return out.String(), err
}

func closeRecord(t *testing.T) *session.Session {
	t.Helper()
	store, err := session.LoadSessions()
	if err != nil {
		t.Fatal(err)
	}
	return store.Sessions["s1"]
}

func TestSessionCloseRefusesToLoseWork(t *testing.T) {
	cases := map[string]struct {
		setup      func(t *testing.T, wt string)
		unpushedOK bool
		want       string // empty: accepted
	}{
		"clean and pushed": {setup: func(*testing.T, string) {}},
		"untracked file": {setup: func(t *testing.T, wt string) {
			if err := os.WriteFile(filepath.Join(wt, "new.txt"), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
		}, unpushedOK: true, want: "uncommitted or untracked"},
		"untracked file hidden by git config": {setup: func(t *testing.T, wt string) {
			closeGit(t, wt, "config", "status.showUntrackedFiles", "no")
			if err := os.WriteFile(filepath.Join(wt, "new.txt"), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
		}, want: "uncommitted or untracked"},
		"edit hidden by assume-unchanged": {setup: func(t *testing.T, wt string) {
			commitFlagged(t, wt, "--assume-unchanged")
		}, unpushedOK: true, want: "assume-unchanged or skip-worktree"},
		"edit hidden by skip-worktree": {setup: func(t *testing.T, wt string) {
			commitFlagged(t, wt, "--skip-worktree")
		}, unpushedOK: true, want: "assume-unchanged or skip-worktree"},
		"deletion hidden by assume-unchanged": {setup: func(t *testing.T, wt string) {
			commitFlagged(t, wt, "--assume-unchanged")
			if err := os.Remove(filepath.Join(wt, "local.txt")); err != nil {
				t.Fatal(err)
			}
		}, unpushedOK: true, want: "assume-unchanged or skip-worktree"},
		"checked-out submodule": {setup: func(t *testing.T, wt string) {
			remote := filepath.Join(wt, "..", "..", "..", "remote.git")
			closeGit(t, wt, "-c", "protocol.file.allow=always", "submodule", "add", "-q", "-b", "main", remote, "sub")
			closeGit(t, wt, "commit", "-q", "-m", "submodule")
		}, unpushedOK: true, want: "checked-out submodule"},
		"file left out by a sparse checkout": {setup: func(t *testing.T, wt string) {
			commitFlagged(t, wt, "--skip-worktree")
			if err := os.Remove(filepath.Join(wt, "local.txt")); err != nil {
				t.Fatal(err)
			}
		}, unpushedOK: true},
		"folder without its git link": {setup: func(t *testing.T, wt string) {
			if err := os.Remove(filepath.Join(wt, ".git")); err != nil {
				t.Fatal(err)
			}
		}, unpushedOK: true, want: "no longer a git worktree"},
		"adopted by a managed agent": {setup: func(t *testing.T, _ string) {
			if _, err := session.AdoptManagedAgent("s1", "pa_000000000001"); err != nil {
				t.Fatal(err)
			}
		}, want: "managed-agent"},
		"unpushed commit": {setup: func(t *testing.T, wt string) {
			closeGit(t, wt, "commit", "-q", "--allow-empty", "-m", "two")
		}, want: "1 commit(s) that no remote has"},
		"unpushed commit accepted": {setup: func(t *testing.T, wt string) {
			closeGit(t, wt, "commit", "-q", "--allow-empty", "-m", "two")
		}, unpushedOK: true},
		"detached commit is never accepted": {setup: func(t *testing.T, wt string) {
			closeGit(t, wt, "checkout", "-q", "--detach")
			closeGit(t, wt, "commit", "-q", "--allow-empty", "-m", "two")
		}, unpushedOK: true, want: "detached HEAD"},
		"handoff waiting": {setup: func(t *testing.T, _ string) {
			if err := session.FlagHandoff("s1", "Side task"); err != nil {
				t.Fatal(err)
			}
		}, want: "handoff or review"},
		"another session's name": {setup: func(t *testing.T, _ string) {
			t.Setenv("SESSION_NAME", "other")
		}, want: "unclear which session"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			wt := seedCloseSession(t)
			c.setup(t, wt)
			closeUnpushedOK = c.unpushedOK
			_, err := runClose(t)
			if c.want == "" {
				if err != nil || closeRecord(t).CloseRequestedAt.IsZero() {
					t.Fatalf("not accepted: err=%v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want %q", err, c.want)
			}
			if !closeRecord(t).CloseRequestedAt.IsZero() {
				t.Fatal("a refused close was recorded")
			}
		})
	}
}

func TestSessionCloseRemovesOnlyAfterTheTurnEnds(t *testing.T) {
	wt := seedCloseSession(t)
	if err := session.SetAgentWorking("s1", true); err != nil {
		t.Fatal(err)
	}
	if _, err := runClose(t); err != nil {
		t.Fatal(err)
	}
	repo := closeRecord(t).ProjectPath
	at := closeRecord(t).CloseRequestedAt
	closeChdir(t, repo)
	done := make(chan error, 1)
	go func() { done <- finishSessionClose("s1", at, false) }()
	select {
	case err := <-done:
		t.Fatalf("finished while the agent was working: %v", err)
	case <-time.After(150 * time.Millisecond):
	}
	if err := session.SetAttention("s1", "Pi finished", "manual", session.AttentionKindTurnFinished); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if closeRecord(t) != nil {
		t.Fatal("session record kept")
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Fatalf("worktree kept: %v", err)
	}
	closeGit(t, repo, "rev-parse", "--verify", "refs/heads/s1") // the branch stays
}

func TestSessionCloseIsCancelledByNewerEvents(t *testing.T) {
	for name, event := range map[string]func() error{
		"new turn": func() error { return session.SetAgentWorking("s1", true) },
		"question": func() error {
			return session.SetAttention("s1", "Which one?", "manual", session.AttentionKindQuestion)
		},
		"error that was already looked at": func() error {
			if err := session.SetAttention("s1", "Pi stopped with an error", "manual", session.AttentionKindError); err != nil {
				return err
			}
			_, err := session.AcknowledgeAttention("s1")
			return err
		},
		"--cancel": func() error { _, err := session.CancelClose("s1"); return err },
	} {
		t.Run(name, func(t *testing.T) {
			wt := seedCloseSession(t)
			if _, err := runClose(t); err != nil {
				t.Fatal(err)
			}
			at := closeRecord(t).CloseRequestedAt
			if err := event(); err != nil {
				t.Fatal(err)
			}
			if err := finishSessionClose("s1", at, false); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(wt); err != nil || closeRecord(t) == nil {
				t.Fatalf("session removed: %v", err)
			}
		})
	}
}

// EndClose is the last step before removal: whichever of it and a cancel comes
// first wins, and an old request never touches the one that replaced it.
func TestEndCloseSettlesRacesWithCancelAndNewRequests(t *testing.T) {
	seedCloseSession(t)
	request := func() time.Time {
		t.Helper()
		at, err := session.RequestClose("s1")
		if err != nil {
			t.Fatal(err)
		}
		return at
	}
	end := func(at time.Time, want bool) {
		t.Helper()
		if stood, err := session.EndClose("s1", at); err != nil || stood != want {
			t.Fatalf("stood=%v err=%v, want %v", stood, err, want)
		}
	}

	at := request()
	if cancelled, _ := session.CancelClose("s1"); !cancelled {
		t.Fatal("nothing cancelled")
	}
	end(at, false)

	at = request()
	if err := session.SetAgentWorking("s1", true); err != nil {
		t.Fatal(err)
	}
	end(at, false)

	at = request()
	end(at, true)
	if cancelled, _ := session.CancelClose("s1"); cancelled {
		t.Fatal("cancel claimed success after removal began")
	}

	old := request()
	time.Sleep(time.Millisecond)
	newer := request()
	if err := finishSessionClose("s1", old, false); err != nil {
		t.Fatal(err)
	}
	if sess := closeRecord(t); sess == nil || !sess.CloseRequestedAt.Equal(newer) || sess.AttentionFlag {
		t.Fatalf("the old request changed the newer one: %+v", sess)
	}
}

func TestSessionCloseKeepsAndFlagsASessionItCannotRemove(t *testing.T) {
	wt := seedCloseSession(t)
	if _, err := runClose(t); err != nil {
		t.Fatal(err)
	}
	at := closeRecord(t).CloseRequestedAt
	parent := filepath.Dir(wt)
	if err := os.Chmod(parent, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(parent, 0o755) })
	if os.Mkdir(filepath.Join(parent, "probe"), 0o755) == nil {
		t.Skip("folder permissions are not enforced here (root or Windows)")
	}
	if err := finishSessionClose("s1", at, false); err == nil {
		t.Fatal("reported success with the worktree still there")
	}
	if sess := closeRecord(t); sess == nil || !strings.Contains(sess.AttentionReason, "failed to remove git worktree") {
		t.Fatalf("owner not told: %+v", sess)
	}
}

// The cleanup command runs after the close is committed, so a file it writes
// stands in for anything written while the session shuts down.
func TestSessionCloseKeepsWorkWrittenDuringShutdown(t *testing.T) {
	wt := seedCloseSession(t)
	viper.Set("cleanup_command", "echo x > late.txt")
	t.Cleanup(func() { viper.Set("cleanup_command", "") })
	if _, err := runClose(t); err != nil {
		t.Fatal(err)
	}
	if err := finishSessionClose("s1", closeRecord(t).CloseRequestedAt, false); err == nil {
		t.Fatal("deleted work written during shutdown")
	}
	if _, err := os.Stat(filepath.Join(wt, "late.txt")); err != nil {
		t.Fatal(err)
	}
	if sess := closeRecord(t); sess == nil || !strings.Contains(sess.AttentionReason, "uncommitted or untracked") {
		t.Fatalf("owner not told: %+v", sess)
	}
}

func TestSessionCloseFlagsWorkThatAppearedLater(t *testing.T) {
	wt := seedCloseSession(t)
	if _, err := runClose(t); err != nil {
		t.Fatal(err)
	}
	at := closeRecord(t).CloseRequestedAt
	if err := os.WriteFile(filepath.Join(wt, "late.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := finishSessionClose("s1", at, false); err == nil {
		t.Fatal("closed with new untracked work")
	}
	sess := closeRecord(t)
	if sess == nil || !sess.AttentionFlag || !strings.Contains(sess.AttentionReason, "Could not close session") {
		t.Fatalf("owner not told: %+v", sess)
	}
}
