package web

import (
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/jfox85/devx/config"
	"github.com/jfox85/devx/internal/managed"
)

func TestManagedCreatePinnedAndSingleUse(t *testing.T) {
	s := setupArtifactAPITest(t)
	dir := filepath.Dir(s.Path)
	reg := config.ProjectRegistry{Projects: map[string]*config.Project{
		"test": {Path: dir}, "changed": {Path: dir}, "shared": {Path: dir, NoWorktree: true}, "hidden": {Path: dir},
	}}
	if err := reg.Save(); err != nil {
		t.Fatal(err)
	}
	a := &accessServer{Config: managed.Config{AllowResume: true, CreateProjects: map[string]managed.CreateProject{"test": {Path: dir}, "changed": {Path: s.Path}, "shared": {Path: dir}}}, status: managed.Status{Epoch: "current"}, resumeEpoch: "boot", used: map[string]time.Time{}, starting: map[string]bool{}}
	if aliases := a.createProjects(); len(aliases) != 1 || aliases[0] != "test" {
		t.Fatal(aliases)
	}
	g := managed.Grant{RegisteredClaims: jwt.RegisteredClaims{ID: "once", Subject: managed.Create, ExpiresAt: jwt.NewNumericDate(time.Now().Add(20 * time.Second))}, Scope: managed.Create, Name: "already-used", Epoch: "current", Project: "test", ResumeEpoch: "boot"}
	call := func(path string, want int) {
		t.Helper()
		w := httptest.NewRecorder()
		a.create(w, httptest.NewRequest("POST", path, nil), g)
		if w.Code != want {
			t.Fatalf("got %d want %d", w.Code, want)
		}
	}
	call("/api/resume", 403)
	call("/api/create?override=1", 403)
	g.Project = "hidden"
	call("/api/create", 403)
	g.Project = "test"
	g.ResumeEpoch = "old"
	call("/api/create", 409)
	g.ResumeEpoch = "boot"
	// No real devx binary is invoked in this fixture.
	t.Setenv("PATH", t.TempDir())
	call("/api/create", 422)
	call("/api/create", 409)
}
