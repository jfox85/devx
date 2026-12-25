package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jfox85/devx/config"
	"github.com/jfox85/devx/session"
)

func TestTidyAPIPreviewsThenTidies(t *testing.T) {
	setupEmptySessionStoreForTest(t)
	bare, work := t.TempDir(), t.TempDir()
	git := func(dir string, args ...string) {
		t.Helper()
		c := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
		c.Dir = dir
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git(bare, "init", "--bare")
	git(work, "init", "-b", "main")
	git(work, "config", "user.name", "t")
	git(work, "config", "user.email", "t@example.com")
	git(work, "commit", "--allow-empty", "-m", "one")
	git(work, "remote", "add", "origin", bare)
	git(work, "push", "origin", "main")
	stray := filepath.Join(work, "debug.log")
	if err := os.WriteFile(stray, []byte("noise"), 0o644); err != nil {
		t.Fatal(err)
	}
	registry, err := config.LoadProjectRegistry()
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.AddProject("p", &config.Project{Name: "P", Path: work, DefaultBranch: "main"}); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	registerAPIRoutes(mux)
	call := func(method, url, body, origin string, into any) int {
		t.Helper()
		r := httptest.NewRequest(method, url, strings.NewReader(body))
		r.Header.Set("Origin", origin)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if err := json.Unmarshal(w.Body.Bytes(), into); err != nil {
			t.Fatalf("%s: %v", w.Body, err)
		}
		return w.Code
	}

	var got struct {
		Needed bool
		Plan   session.TidyPlan
	}
	if code := call("GET", "/api/projects/tidy?project=p", "", "", &got); code != 200 || !got.Needed || len(got.Plan.Save) != 1 {
		t.Fatalf("%d %+v", code, got)
	}
	var fail map[string]string
	good := `{"project":"p","in_use_ok":true,"token":"` + got.Plan.Token + `"}`
	for want, req := range map[int][2]string{
		http.StatusForbidden:  {good, "https://evil.example"},
		http.StatusBadRequest: {`{"project":"p"}`, "http://example.com"},
		http.StatusConflict:   {`{"project":"p","in_use_ok":true,"token":"old"}`, "http://example.com"},
		http.StatusNotFound:   {`{"project":"nope","token":"x"}`, "http://example.com"},
	} {
		if code := call("POST", "/api/projects/tidy", req[0], req[1], &fail); code != want {
			t.Errorf("%s from %s: %d, want %d", req[0], req[1], code, want)
		}
	}
	if _, err := os.Stat(stray); err != nil {
		t.Fatal("a refused request changed the folder")
	}
	var res session.TidyResult
	if code := call("POST", "/api/projects/tidy", good, "http://example.com", &res); code != 200 || len(res.Branches) != 1 || res.ReviewPrompt == "" {
		t.Fatalf("%d %+v", code, res)
	}
	if _, err := os.Stat(stray); !os.IsNotExist(err) {
		t.Error("the stray file is still there")
	}
}
