package session

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"text/template"
	"time"
)

// No-worktree sessions belong to projects registered with no_worktree. They
// create no git worktree, branch, ports, routes or .envrc: the session simply
// runs Pi in the project directory (WorkDir), which every session of the
// project shares. Each session keeps its DevX files (.tmuxp.yaml, artifacts,
// Pi Chat registry) in a private state directory (Path) so concurrent
// sessions never collide, and removal deletes only that state directory.

// IsNoWorktree reports whether the session runs in a shared project
// directory instead of its own git worktree.
func (s *Session) IsNoWorktree() bool { return s != nil && s.WorkDir != "" }

// WorkingDir is the directory the session's commands run in: the shared
// project directory for no-worktree sessions, otherwise the worktree.
func (s *Session) WorkingDir() string {
	if s.IsNoWorktree() {
		return s.WorkDir
	}
	return s.Path
}

// NoWorktreeStateRoot is the parent of every no-worktree session's state dir.
func NoWorktreeStateRoot() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "share", "devx", "sessions"), nil
}

// NoWorktreeStateDir returns the state directory for a session name. Names
// may contain "/", which is encoded so each session gets exactly one flat
// directory: removing "a" can then never touch the state of "a/b".
func NoWorktreeStateDir(name string) (string, error) {
	if !IsValidSessionName(name) {
		return "", fmt.Errorf("invalid session name %q", name)
	}
	root, err := NoWorktreeStateRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, strings.ReplaceAll(name, "/", "%2F")), nil
}

// PrepareNoWorktreeStateDir creates (or, with reuse, reuses) the session's
// state dir and refuses symlinks, so later writes and removal stay inside the
// state root. Without reuse a leftover non-empty state dir is refused, so a
// new session never inherits (or later deletes) an old session's artifacts.
func PrepareNoWorktreeStateDir(name string, reuse bool) (string, error) {
	dir, err := NoWorktreeStateDir(name)
	if err != nil {
		return "", err
	}
	if !reuse {
		if entries, err := os.ReadDir(dir); err == nil && len(entries) > 0 {
			return "", fmt.Errorf("state dir %s of a previous session %q %s, or remove or move it first", dir, name, NameInUseMessage)
		}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create session state dir: %w", err)
	}
	if err := checkNoWorktreeStateDir(name, dir); err != nil {
		return "", err
	}
	return dir, nil
}

// NoWorktreeNameInUse reports whether a previous session called name left
// files in its state dir, which a new session would be refused.
func NoWorktreeNameInUse(name string) (bool, error) {
	dir, err := NoWorktreeStateDir(name)
	if err != nil {
		return false, err
	}
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return false, nil
	}
	return len(entries) > 0, err
}

// checkNoWorktreeStateDir verifies dir is exactly the canonical state dir of
// name and that neither it nor the state root is a symlink.
func checkNoWorktreeStateDir(name, dir string) error {
	want, err := NoWorktreeStateDir(name)
	if err != nil {
		return err
	}
	if filepath.Clean(dir) != want {
		return fmt.Errorf("refusing to use %q as state dir of session %q (expected %q)", dir, name, want)
	}
	for _, p := range []string{filepath.Dir(want), want} {
		info, err := os.Lstat(p)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return fmt.Errorf("refusing to use %q: not a plain directory", p)
		}
	}
	return nil
}

// RemoveNoWorktreeState deletes the session's private state directory. It
// never touches WorkDir and refuses any path other than the canonical state
// dir for the session's name.
func RemoveNoWorktreeState(sess *Session) error {
	if !sess.IsNoWorktree() {
		return fmt.Errorf("session %q is not a no-worktree session", sess.Name)
	}
	if _, err := os.Lstat(sess.Path); os.IsNotExist(err) {
		return nil
	}
	if err := checkNoWorktreeStateDir(sess.Name, sess.Path); err != nil {
		return err
	}
	if filepath.Clean(sess.Path) == filepath.Clean(sess.WorkDir) {
		return fmt.Errorf("refusing to remove %q: it is the session work dir", sess.Path)
	}
	return os.RemoveAll(sess.Path)
}

// AddNoWorktreeSession records a no-worktree session.
func (s *SessionStore) AddNoWorktreeSession(name, stateDir, workDir, projectAlias, projectPath string) error {
	return s.Mutate(func(fresh *SessionStore) error {
		if _, exists := fresh.Sessions[name]; exists {
			return fmt.Errorf("session %s already exists", name)
		}
		now := time.Now()
		fresh.Sessions[name] = &Session{
			Name:         name,
			ProjectAlias: projectAlias,
			ProjectPath:  projectPath,
			Path:         stateDir,
			WorkDir:      workDir,
			Ports:        map[string]int{},
			Routes:       map[string]string{},
			CreatedAt:    now,
			UpdatedAt:    now,
			InstanceID:   NewInstanceID(),
		}
		return nil
	})
}

// noWorktreeTmuxpTemplate starts Pi with a Pi session id bound to this DevX
// session instance: each session gets its own conversation, and restarting
// the tmux session (reboot, `devx session recover`) resumes it.
const noWorktreeTmuxpTemplate = `session_name: {{q .Name}}
start_directory: {{q .WorkDir}}
options:
  mouse: {{defaultTmuxMouse}}
  history-limit: {{defaultTmuxHistoryLimit}}
windows:
  - window_name: pi
    shell_command_before:
      - {{q (printf "cd %s" (sh .WorkDir))}}
      - {{q (printf "export SESSION_NAME=%s" (sh .Name))}}
    panes:
      - {{q (printf "devx pi --session-id %s" (sh .PiSessionID))}}
  - window_name: shell
    shell_command_before:
      - {{q (printf "cd %s" (sh .WorkDir))}}
      - {{q (printf "export SESSION_NAME=%s" (sh .Name))}}
    panes:
      - ""
`

// NoWorktreePiSessionID is the Pi session id used for a session instance.
func NoWorktreePiSessionID(instanceID string) string { return "devx-" + instanceID }

// GenerateNoWorktreeTmuxpConfig writes the session's .tmuxp.yaml into its
// state dir. Project and global session templates are deliberately not used:
// they assume a worktree with services.
func GenerateNoWorktreeTmuxpConfig(sess *Session) error {
	if !sess.IsNoWorktree() {
		return fmt.Errorf("session %q is not a no-worktree session", sess.Name)
	}
	if sess.InstanceID == "" {
		return fmt.Errorf("session %q has no instance id", sess.Name)
	}
	tmpl, err := template.New("tmuxp").Funcs(template.FuncMap{
		"q":                       yamlQuote,
		"sh":                      shellQuote,
		"defaultTmuxMouse":        func() string { return DefaultTmuxMouse },
		"defaultTmuxHistoryLimit": func() int { return DefaultTmuxHistoryLimit },
	}).Parse(noWorktreeTmuxpTemplate)
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	data := struct{ Name, WorkDir, PiSessionID string }{sess.Name, sess.WorkDir, NoWorktreePiSessionID(sess.InstanceID)}
	if err := tmpl.Execute(&buf, data); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(sess.Path, ".tmuxp.yaml"), buf.Bytes(), 0o600)
}

// shellQuote single-quotes s for POSIX shells.
func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
