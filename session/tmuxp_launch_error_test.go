package session

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// stubTmux puts fake tmux and tmuxp programs first in PATH. The fake tmux has
// a session while the "alive" file exists; tmuxp runs the given script body.
func stubTmux(t *testing.T, tmuxpBody string) (worktree, alive string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell stubs need a POSIX shell")
	}
	bin, worktree := t.TempDir(), t.TempDir()
	alive = filepath.Join(bin, "alive")
	tmux := `case "$1" in
has-session) test -e "` + alive + `" ;;
kill-session) rm -f "` + alive + `" ;;
esac`
	for name, body := range map[string]string{"tmux": tmux, "tmuxp": "ALIVE='" + alive + "'\n" + tmuxpBody} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("DEVX_USE_TMUXP", "1")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+"/usr/bin"+string(os.PathListSeparator)+"/bin")
	if err := os.WriteFile(filepath.Join(worktree, ".tmuxp.yaml"), []byte("windows:\n- window_name: a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return worktree, alive
}

const outOfTerminalsOutput = `printf '\033[32m[Loading]\033[0m /w/.tmuxp.yaml\n'
cat <<'EOF'
Traceback (most recent call last):
  File "/lib/tmuxp/cli/load.py", line 581, in command_load
    load_workspace(
  File "/lib/libtmux/server.py", line 574, in new_session
    raise exc.LibTmuxException(proc.stderr)
libtmux.exc.LibTmuxException: ['create window failed: fork failed: Device not configured']
EOF
exit 1`

// tmuxp creates windows one by one, so terminals can run out halfway. The
// half-made session must go: the next open would take it for a working one
// with its agent window missing.
func TestEnsureTmuxSessionRemovesAHalfMadeSession(t *testing.T) {
	worktree, alive := stubTmux(t, `touch "$ALIVE"`+"\n"+strings.Replace(outOfTerminalsOutput, "in new_session", "in new_window", 1))
	if err := EnsureTmuxSession("demo", worktree); !errors.Is(err, ErrOutOfTerminals) {
		t.Fatalf("err = %v, want ErrOutOfTerminals", err)
	}
	if _, err := os.Stat(alive); !os.IsNotExist(err) {
		t.Fatal("the half-made session was left running")
	}
}

// When tmux could not even make the session, this load owns nothing. One that
// is there now was made by another DevX process a moment later.
func TestEnsureTmuxSessionLeavesASessionMadeAfterItsOwnFailed(t *testing.T) {
	worktree, alive := stubTmux(t, `touch "$ALIVE"`+"\n"+outOfTerminalsOutput)
	if err := EnsureTmuxSession("demo", worktree); !errors.Is(err, ErrOutOfTerminals) {
		t.Fatalf("err = %v, want ErrOutOfTerminals", err)
	}
	if _, err := os.Stat(alive); err != nil {
		t.Fatal("killed a session this load did not make")
	}
}

// tmuxp prints the worktree path too; its words are not traceback frames.
func TestAddedToOwnSessionReadsOnlyTracebackFrames(t *testing.T) {
	inNewSession := "[Loading] /w/in split view/in new_window/.tmuxp.yaml\n  File \"/w/in split/server.py\", line 574, in new_session\n"
	if addedToOwnSession.MatchString(inNewSession) {
		t.Error("a path was taken for a frame")
	}
	for _, frame := range []string{"new_window", "split", "split_window"} {
		if !addedToOwnSession.MatchString("Traceback\n  File \"/lib/x.py\", line 9, in " + frame + "\n    raise\n") {
			t.Errorf("missed frame %s", frame)
		}
	}
}

func TestContainerSessionRunningOutOfTerminalsIsCleanedUp(t *testing.T) {
	worktree, alive := stubTmux(t, "")
	t.Setenv("HOME", t.TempDir())
	bin := filepath.Dir(alive)
	for name, body := range map[string]string{
		"docker": `case "$*" in *State.Running*) echo true ;; *) echo "` + worktree + `" ;; esac`,
		"tmux": `case "$1" in
has-session) test -e "` + alive + `" ;;
new-session) touch "` + alive + `" ;;
new-window) echo "create window failed: fork failed: Device not configured"; exit 1 ;;
kill-session) rm -f "` + alive + `" ;;
esac`,
	} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	yaml := "windows:\n- window_name: a\n  panes:\n  - shell_command: [ls]\n- window_name: b\n  panes:\n  - shell_command: [ls]\n"
	if err := os.WriteFile(filepath.Join(worktree, ".tmuxp.yaml"), []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := EnsureTmuxSessionInContainer("demo", "box", &Session{Name: "demo", Path: worktree}); !errors.Is(err, ErrOutOfTerminals) {
		t.Fatalf("err = %v, want ErrOutOfTerminals", err)
	}
	if _, err := os.Stat(alive); !os.IsNotExist(err) {
		t.Fatal("the half-made session was left running")
	}
}

// A load can also fail because another process just made the same session.
func TestEnsureTmuxSessionLeavesASessionSomeoneElseMade(t *testing.T) {
	worktree, alive := stubTmux(t, `touch "$ALIVE"; echo "duplicate session: demo"; exit 1`)
	err := EnsureTmuxSession("demo", worktree)
	if err == nil || !strings.Contains(err.Error(), "duplicate session: demo") {
		t.Fatalf("err = %v, want tmuxp's own reason", err)
	}
	if _, err := os.Stat(alive); err != nil {
		t.Fatal("killed a session this load did not make")
	}
}

func TestEnsureTmuxSessionExplainsRunningOutOfTerminals(t *testing.T) {
	worktree, _ := stubTmux(t, outOfTerminalsOutput)
	err := EnsureTmuxSession("demo", worktree)
	if !errors.Is(err, ErrOutOfTerminals) {
		t.Fatalf("err = %v, want ErrOutOfTerminals", err)
	}
	for _, noise := range []string{"Traceback", "File \"", "\x1b", "\n"} {
		if strings.Contains(err.Error(), noise) {
			t.Errorf("message has %q in it: %s", noise, err)
		}
	}
}

// Some exceptions say what is wrong on their first line and end in a caret or
// a heading, so the last line alone is no reason.
func TestEnsureTmuxSessionGivesTheWholeReasonForAFailedLoad(t *testing.T) {
	const frames = "Traceback (most recent call last):\n  File \"/lib/tmuxp/cli/load.py\", line 308, in load_workspace\n    raw = read(\n          ^^^^^\n"
	tests := []struct{ name, output, want string }{
		{"bad YAML", frames + "yaml.scanner.ScannerError: mapping values are not allowed here\n  in \"<unicode string>\", line 3, column 7:\n      a: b: c\n          ^\n",
			`yaml.scanner.ScannerError: mapping values are not allowed here in "<unicode string>", line 3, column 7: a: b: c ^`},
		{"failed before_script", frames + "tmuxp.exc.BeforeLoadScriptError: before_script failed with returncode 1.\ncommand: /usr/bin/false\nError output:\n\n",
			"tmuxp.exc.BeforeLoadScriptError: before_script failed with returncode 1. command: /usr/bin/false Error output:"},
		// tmuxp asks what to do about the first error, and nobody is there to answer.
		{"a second error while asking about the first", "Error loading workspace. (k)ill, (a)ttach, (d)etach? [k]: " + frames + "tmuxp.exc.TmuxpException: the cause\n\nDuring handling of the above exception, another exception occurred:\n\n" + frames + "EOFError: EOF when reading a line\n",
			"tmuxp.exc.TmuxpException: the cause"},
		// Python can hold back stdout, so the progress line may come last.
		{"progress after the traceback", frames + "ValueError: bad size\n\x1b[32m[Loading] \x1b[0m\x1b[34m/w/.tmuxp.yaml\x1b[0m\n", "ValueError: bad size"},
		{"very long", strings.Repeat("é", 5000) + "\n", strings.Repeat("é", 300) + "…"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			worktree, _ := stubTmux(t, "cat <<'EOF'\n"+tt.output+"EOF\nexit 1")
			err := EnsureTmuxSession("demo", worktree)
			if want := "failed to load tmuxp session: exit status 1: " + tt.want; err == nil || err.Error() != want {
				t.Errorf("err  = %v\nwant = %s", err, want)
			}
		})
	}
}
