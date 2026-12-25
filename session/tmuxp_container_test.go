package session

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestStripDockerWrap_NoWrap(t *testing.T) {
	cmd := "cd /workspace && pi -c"
	result := stripDockerWrap(cmd)
	if result != cmd {
		t.Errorf("stripDockerWrap(%q) = %q, want original", cmd, result)
	}
}

func TestStripDockerWrap_SingleWrap(t *testing.T) {
	cmd := `docker exec -it mycontainer bash -lc 'cd /workspace && pi -c'`
	result := stripDockerWrap(cmd)
	if result != "cd /workspace && pi -c" {
		t.Errorf("stripDockerWrap = %q, want %q", result, "cd /workspace && pi -c")
	}
}

func TestStripDockerWrap_DoubleWrap(t *testing.T) {
	inner := "cd /workspace && pi -c"
	doubleWrap := `docker exec -it c1 bash -lc 'docker exec -it c1 bash -lc '"'"'cd /workspace && pi -c'"'"''`
	result := stripDockerWrap(doubleWrap)
	if result != inner {
		t.Errorf("stripDockerWrap(double) = %q, want %q", result, inner)
	}
}

func TestStripDockerWrap_GuardWrap(t *testing.T) {
	guardWrapped := `bash -c 'while true; do state=$(docker inspect ...) ; docker exec -it c1 bash -lc 'echo hello'; read -r; done'`
	result := stripDockerWrap(guardWrapped)
	if result != "echo hello" {
		t.Errorf("stripDockerWrap(guard) = %q, want %q", result, "echo hello")
	}
}

func TestUnescapeBashSingleQuote(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"hello'", "hello"},
		{`hello'"'"'world'`, "hello'world"},
		{"simple", "simple"},
	}
	for _, tt := range tests {
		got := unescapeBashSingleQuote(tt.input)
		if got != tt.want {
			t.Errorf("unescapeBashSingleQuote(%q) = %q, want %q", tt.input, got, tt.want)
		}
	}
}

func TestWriteGuardScript(t *testing.T) {
	dir := t.TempDir()
	path, err := writeGuardScript(dir, "test-container", "w0-p0",
		[]string{"cd /workspace", "export FOO=bar"},
		"pi -c")
	if err != nil {
		t.Fatal(err)
	}

	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s := string(content)

	if !strings.Contains(s, "test-container") {
		t.Error("script should reference container name")
	}
	if !strings.Contains(s, "docker exec -it") {
		t.Error("script should use docker exec -it")
	}
	if !strings.Contains(s, "pi -c") {
		t.Error("script should contain the pane command")
	}
	if !strings.Contains(s, "cd /workspace") {
		t.Error("script should contain before commands")
	}
	if !strings.Contains(s, "while true") {
		t.Error("script should loop for reconnection")
	}
	if !strings.Contains(s, "not running") {
		t.Error("script should check container state")
	}
	if !strings.HasPrefix(s, "#!/bin/bash") {
		t.Error("script should have bash shebang")
	}
}

func TestHostTmuxDir(t *testing.T) {
	dir := hostTmuxDir("claude/magical-darwin-3GRgz")
	if !strings.Contains(dir, ".devx") || !strings.Contains(dir, "tmux") {
		t.Errorf("unexpected dir: %s", dir)
	}
	base := dir[strings.LastIndex(dir, "/")+1:]
	if strings.Contains(base, "/") {
		t.Error("directory name should not contain /")
	}
}

func TestCollectStrings(t *testing.T) {
	tests := []struct {
		input    interface{}
		expected []string
	}{
		{"single", []string{"single"}},
		{[]interface{}{"a", "b"}, []string{"a", "b"}},
		{nil, nil},
		{42, nil},
	}
	for _, tt := range tests {
		result := collectStrings(tt.input)
		if len(result) != len(tt.expected) {
			t.Errorf("collectStrings(%v) = %v, want %v", tt.input, result, tt.expected)
			continue
		}
		for i := range result {
			if result[i] != tt.expected[i] {
				t.Errorf("collectStrings(%v)[%d] = %q, want %q", tt.input, i, result[i], tt.expected[i])
			}
		}
	}
}

func TestPinnedPiContainerProcess(t *testing.T) {
	sess := &Session{Path: "/host/worktree", InstanceID: "instance-a", CreatedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), Target: TargetMeta{ContainerID: strings.Repeat("a", 64)}}
	canonical := "docker exec -it --workdir /workspace --env TMUX_PANE=%42 --env DEVX_PI_CHAT_DIR=/tmp/devx-pi-chat-registry --env DEVX_PI_CHAT_WORKTREE=/host/worktree --env DEVX_PI_CHAT_CONTAINER_ID=" + sess.Target.ContainerID + " --env DEVX_PI_CHAT_SESSION_INSTANCE=instance-a --env DEVX_PI_CHAT_SESSION_CREATED_AT=2026-01-01T00:00:00Z " + sess.Target.ContainerID + " pi -e /workspace/.devx/pi-chat/bridge-container.mjs --continue"
	for _, tc := range []struct {
		name, command string
		want          bool
	}{
		{"canonical", canonical, true}, {"absolute-docker", "/usr/local/bin/" + canonical, true},
		{"host-echo", "echo " + canonical, false}, {"shell", "bash -c " + canonical, false},
		{"wrong-container", strings.ReplaceAll(canonical, sess.Target.ContainerID, strings.Repeat("b", 64)), false},
		{"wrong-instance", strings.ReplaceAll(canonical, "instance-a", "instance-b"), false},
		{"wrong-pane", strings.ReplaceAll(canonical, "%42", "%43"), false},
		{"substring-container", strings.ReplaceAll(canonical, sess.Target.ContainerID, sess.Target.ContainerID+"f"), false},
		{"missing-extension", strings.ReplaceAll(canonical, "-e /workspace/.devx/pi-chat/bridge-container.mjs", ""), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := isPinnedPiDockerExec(tc.command, sess, "%42"); got != tc.want {
				t.Fatalf("classification %v want %v", got, tc.want)
			}
		})
	}
	read := func(pid string) (string, []string) {
		switch pid {
		case "1":
			return "bash", []string{"2"}
		case "2":
			return "/usr/local/bin/devx pi --continue", []string{"3"}
		case "3":
			return canonical, nil
		}
		return "", nil
	}
	if !paneContainerProcess("1", "old-name", sess, "%42", read) {
		t.Fatal("nested host wrapper not accepted")
	}
	bad := func(pid string) (string, []string) {
		command, children := read(pid)
		if pid == "2" {
			command = "bash -c echo"
		}
		return command, children
	}
	if paneContainerProcess("1", "old-name", sess, "%42", bad) {
		t.Fatal("arbitrary intermediate host shell accepted")
	}
	direct := func(string) (string, []string) { return canonical, nil }
	if !paneContainerProcess("1", "old-name", sess, "%42", direct) {
		t.Fatal("direct docker pane not accepted")
	}
}

func TestExplicitPiContainerGuard(t *testing.T) {
	old := resolveContainerDevx
	resolveContainerDevx = func() (string, error) { return "/trusted/devx", nil }
	defer func() { resolveContainerDevx = old }()
	sess := &Session{Name: "my-session", Path: "/host/worktree"}
	path, err := writeGuardScript(t.TempDir(), "container", "pi", []string{"cd /workspace", "export SESSION_NAME=my-session"}, "devx pi -c", sess)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	script := string(data)
	if !strings.Contains(script, "'/trusted/devx' pi '-c'") || !strings.Contains(script, "cd '/host/worktree'") || strings.Contains(script, "docker exec -it") {
		t.Fatalf("wrong host wrapper script: %s", script)
	}
	for _, before := range [][]string{{"export TOKEN=custom"}, {"cd /workspace/subdir"}, {"echo host"}} {
		if _, err := writeGuardScript(t.TempDir(), "container", "pi", before, "devx pi --continue", sess); err == nil {
			t.Fatal("unsupported prelude silently dropped")
		}
	}
	if _, err := writeGuardScript(t.TempDir(), "container", "pi", nil, "devx pi -c && echo bad", sess); err == nil {
		t.Fatal("shell operators in host wrapper accepted")
	}
}

func TestContainerProcessLegacyAndGuardClassification(t *testing.T) {
	read := func(string) (string, []string) {
		return "/usr/local/bin/docker exec -it old-name bash -lc service", nil
	}
	if !paneContainerProcess("1", "old-name", nil, "", read) {
		t.Fatal("ordinary legacy TUI rejected")
	}
	for _, command := range []string{"echo docker exec -it old-name bash", "docker exec -it old-name-other bash"} {
		if paneContainerProcess("1", "old-name", nil, "", func(string) (string, []string) { return command, nil }) {
			t.Fatalf("unsafe command accepted: %s", command)
		}
	}
	dir := filepath.Join(t.TempDir(), "guard")
	guard := filepath.Join(dir, "w0-p0.sh")
	if !isContainerGuard("bash "+guard, dir) {
		t.Fatal("real guard rejected")
	}
	spacedDir := dir + " with spaces"
	if !isContainerGuard("bash "+filepath.Join(spacedDir, "w0-p0.sh"), spacedDir) {
		t.Fatal("guard path with spaces rejected")
	}
	for _, command := range []string{"echo " + guard, "bash -c echo " + guard, "bash " + filepath.Join(dir+"-other", "w0-p0.sh")} {
		if isContainerGuard(command, dir) {
			t.Fatalf("guard substring accepted: %s", command)
		}
	}
}

func TestEnsurePinnedNativePiDoesNotRecreateExistingContainerSession(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture executes POSIX shell stubs for docker, tmux, ps and pgrep")
	}
	dir := t.TempDir()
	sess := &Session{Path: "/host/worktree", InstanceID: "instance-a", CreatedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), Target: TargetMeta{ContainerID: strings.Repeat("a", 64)}}
	canonical := "docker exec -it --workdir /workspace --env TMUX_PANE=%42 --env DEVX_PI_CHAT_DIR=/tmp/devx-pi-chat-registry --env DEVX_PI_CHAT_WORKTREE=" + sess.Path + " --env DEVX_PI_CHAT_CONTAINER_ID=" + sess.Target.ContainerID + " --env DEVX_PI_CHAT_SESSION_INSTANCE=" + sess.InstanceID + " --env DEVX_PI_CHAT_SESSION_CREATED_AT=" + sess.CreatedAt.Format(time.RFC3339Nano) + " " + sess.Target.ContainerID + " pi -e /workspace/.devx/pi-chat/bridge-container.mjs --continue"
	scripts := map[string]string{
		"docker": "#!/bin/bash\nprintf 'true\\n'\n",
		"tmux":   "#!/bin/bash\ncase \"$1\" in has-session) exit 0;; list-panes) printf '111\\t%%42\\n';; kill-session) touch " + containerShellQuote(filepath.Join(dir, "killed")) + ";; *) exit 1;; esac\n",
		"ps":     "#!/bin/bash\ncase \"$4\" in 111) printf 'bash\\n';;112) printf '/trusted/devx pi --continue\\n';;113) printf '%s\\n' " + containerShellQuote(canonical) + ";;esac\n",
		"pgrep":  "#!/bin/bash\ncase \"$2\" in 111) printf '112\\n';;112) printf '113\\n';;*) exit 1;;esac\n",
	}
	for name, script := range scripts {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := EnsureTmuxSessionInContainer("test-session", "old-name", sess); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "killed")); !os.IsNotExist(err) {
		t.Fatal("native Pi caused existing container session to be killed")
	}
}

func TestWriteGuardScriptRunsPlainAgyInContainers(t *testing.T) {
	for cmd, want := range map[string]string{
		"devx agy -c":      "( agy -c )",
		"devx agy chat -c": "( agy -c )",
		"devx agy chat -c --dangerously-skip-permissions": "( agy -c --dangerously-skip-permissions )",
		"devx agy chat": "( agy )",
	} {
		path, err := writeGuardScript(t.TempDir(), "container", "w", []string{"cd /workspace"}, cmd)
		if err != nil {
			t.Fatalf("%s: %v", cmd, err)
		}
		data, _ := os.ReadFile(path)
		if !strings.Contains(string(data), want) || strings.Contains(string(data), "devx agy") {
			t.Errorf("%s: guard script should run %q, got:\n%s", cmd, want, data)
		}
	}
}
