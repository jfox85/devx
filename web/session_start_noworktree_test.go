package web

import (
	"os"
	"testing"

	"github.com/jfox85/devx/config"
	"github.com/jfox85/devx/session"
)

// A removed session can leave its state folder behind; create refuses it, so
// a name picked from a prompt must avoid it.
func TestALeftoverStateFolderCountsAsATakenNameInANoWorktreeProject(t *testing.T) {
	setupEmptySessionStoreForTest(t)
	registry, err := config.LoadProjectRegistry()
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.AddProject("scratch", &config.Project{Name: "Scratch", Path: t.TempDir(), NoWorktree: true}); err != nil {
		t.Fatal(err)
	}
	dir, err := session.NoWorktreeStateDir("tidy-up")
	if err != nil {
		t.Fatal(err)
	}
	if sessionBranchTaken("scratch", "tidy-up") {
		t.Fatal("a free name is reported taken")
	}
	if err := os.MkdirAll(dir+"/.artifacts", 0o700); err != nil {
		t.Fatal(err)
	}
	if !sessionBranchTaken("scratch", "tidy-up") {
		t.Fatal("the leftover state folder was not noticed")
	}
}
