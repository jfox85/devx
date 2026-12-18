package web

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPiChatFilePreview(t *testing.T) {
	f := setupPiChat(t)
	brain := t.TempDir()
	old := agyBrainDir
	agyBrainDir = func() string { return brain }
	t.Cleanup(func() { agyBrainDir = old })

	worktree := f.sess.Path
	write := func(path, body string) string {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	plan := write(filepath.Join(worktree, "docs", "plan.md"), "# Plan")
	secret := write(filepath.Join(worktree, ".env.md"), "TOKEN=1")
	outside := write(filepath.Join(t.TempDir(), "outside.md"), "nope")
	link := filepath.Join(worktree, "docs", "link.md")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	walk := write(filepath.Join(brain, "pi-session-a", "walkthrough.md"), "# Walkthrough")
	other := write(filepath.Join(brain, "another-conversation", "plan.md"), "other")
	binary := write(filepath.Join(worktree, "tool.bin"), "x")

	get := func(path string) (int, string, string) {
		w := piChatRequest(t, "GET", f.target("/api/pi-chat/file")+"&instance=launch-a&path="+url.QueryEscape(path), "")
		return w.Code, w.Body.String(), w.Header().Get("Content-Security-Policy")
	}
	if code, body, csp := get(plan); code != 200 || body != "# Plan" || !strings.HasPrefix(csp, "sandbox") {
		t.Fatalf("worktree file: %d %q csp=%q", code, body, csp)
	}
	for name, path := range map[string]string{"hidden": secret, "outside": outside, "symlink escape": link, "relative": "docs/plan.md", "traversal": worktree + "/docs/../../outside.md"} {
		if code, body, _ := get(path); code != 404 {
			t.Fatalf("%s must be refused: %d %s", name, code, body)
		}
	}
	if code, _, _ := get(binary); code != 415 {
		t.Fatalf("unknown type must be refused: %d", code)
	}
	// A Pi chat never reads agy's conversation folders.
	if code, _, _ := get(walk); code != 404 {
		t.Fatalf("Pi chat read the agy folder: %d", code)
	}
	f.registry.Agent = "agy"
	f.writeRegistry(t)
	f.snapshot.Store(`{"agent":"agy","instance":"launch-a","session_id":"pi-session-a","revision":1,"state":"idle","model":"agy/m","messages":[]}`)
	if code, body, _ := get(walk); code != 200 || body != "# Walkthrough" {
		t.Fatalf("agy conversation file: %d %q", code, body)
	}
	if code, _, _ := get(other); code != 404 {
		t.Fatalf("another conversation's folder must be refused: %d", code)
	}
	w := piChatRequest(t, "GET", f.target("/api/pi-chat/file")+"&instance=other-instance&path="+url.QueryEscape(plan), "")
	if w.Code != 409 {
		t.Fatalf("stale instance must be refused: %d", w.Code)
	}
}
