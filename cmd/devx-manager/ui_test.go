package main

import (
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jfox85/devx/internal/directory"
	"github.com/jfox85/devx/internal/fleet"
)

func TestReadOnlyUI(t *testing.T) {
	reg, err := fleet.Open(filepath.Join(t.TempDir(), "registry.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reg.Close() }()
	viewer := strings.Repeat("v", 64)
	owner := strings.Repeat("o", 64)
	worker := strings.Repeat("w", 64)
	api, err := reg.Handler(fleet.Access{OwnerToken: owner, ViewerToken: viewer, Workers: []fleet.WorkerKey{{ID: "mac", Token: worker}}})
	if err != nil {
		t.Fatal(err)
	}
	files := fstest.MapFS{"index.html": {Data: []byte(`<html lang="en">`)}, "access.json": {Data: []byte("secret")}, "assets/index.js": {Data: []byte("app")}}
	if _, err = withUI(api, files, fleet.Access{}); err == nil {
		t.Fatal("accepted empty password")
	}
	handler, err := withUI(api, files, fleet.Access{ViewerToken: viewer})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path, password string
		status         int
		contains       string
	}{
		{"/", "", 401, ""}, {"/", owner, 401, ""}, {"/assets/index.js", worker, 401, ""}, {"/api/directory", "", 401, ""},
		{"/", viewer, 200, "data-directory"}, {"/assets/index.js", viewer, 200, "app"}, {"/api/directory?limit=100", viewer, 200, `"sessions":[]`},
		{"/access.json", viewer, 404, ""}, {"/api/sessions", viewer, 404, ""}, {"/v1/sessions", viewer, 401, ""},
	} {
		req := httptest.NewRequest("GET", tc.path, nil)
		req.SetBasicAuth("devx", tc.password)
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != tc.status || !strings.Contains(res.Body.String(), tc.contains) || strings.Contains(res.Body.String(), viewer) {
			t.Errorf("%s: %d %s", tc.path, res.Code, res.Body)
		}
	}
	req := httptest.NewRequest("POST", "/v1/worker/heartbeat", strings.NewReader(`{"generation":1}`))
	req.Header.Set("Authorization", "Bearer "+viewer)
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	if res.Code != 403 {
		t.Fatalf("viewer write: %d", res.Code)
	}
}

func TestDispatcherUI(t *testing.T) {
	reg, err := fleet.Open(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reg.Close() }()
	spec := directory.JobSpec{Worker: "mac", Project: "demo", Agent: "pi", Profile: strings.Repeat("c", 64), Revision: strings.Repeat("a", 40), Services: "project", ID: "unique-test-id-12345", Deadline: time.Now().Add(time.Hour)}
	access := fleet.Access{ViewerToken: strings.Repeat("v", 40), OwnerToken: strings.Repeat("o", 40), DispatchToken: strings.Repeat("d", 40), JobKey: strings.Repeat("0", 64), Workers: []fleet.WorkerKey{{ID: "mac", Token: strings.Repeat("w", 40)}}, Runners: map[string]string{"mac": strings.Repeat("r", 40)}, Launches: []directory.Launch{spec.Launch()}}
	api, err := reg.Handler(access)
	if err != nil {
		t.Fatal(err)
	}
	h, err := withUI(api, fstest.MapFS{"index.html": {Data: []byte(`<html lang="en">`)}}, access)
	if err != nil {
		t.Fatal(err)
	}
	check := func(user, token string, header bool, want int) {
		t.Helper()
		b, _ := json.Marshal(directory.Submission{JobSpec: spec, Prompt: "sensitive"})
		req := httptest.NewRequest("POST", "/api/jobs", strings.NewReader(string(b)))
		req.SetBasicAuth(user, token)
		if header {
			req.Header.Set("X-DevX-Dispatch", "1")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != want || strings.Contains(w.Body.String(), "sensitive") {
			t.Fatalf("%d != %d", w.Code, want)
		}
	}
	check("devx", access.ViewerToken, true, 403)
	check("dispatcher", access.DispatchToken, false, 403)
	check("dispatcher", access.DispatchToken, true, 200)
	spec.Project = "denied"
	check("dispatcher", access.DispatchToken, true, 400)
}
