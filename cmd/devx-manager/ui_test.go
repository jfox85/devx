package main

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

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
	if _, err = withUI(api, files, ""); err == nil {
		t.Fatal("accepted empty password")
	}
	handler, err := withUI(api, files, viewer)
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

func TestLegacyChallengeOnlyForDashboard(t *testing.T) {
	h, err := withUI(http.NotFoundHandler(), fstest.MapFS{"index.html": {Data: []byte("<html lang=en>")}}, "viewer")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path, dest string
		prompt     bool
	}{
		{"/", "document", true}, {"/", "empty", false}, {"/favicon.ico", "image", false}, {"/api/directory", "empty", false},
	} {
		r := httptest.NewRequest("GET", tc.path, nil)
		r.Header.Set("Sec-Fetch-Dest", tc.dest)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 401 || (w.Header().Get("WWW-Authenticate") != "") != tc.prompt {
			t.Errorf("unexpected challenge for %s %s", tc.path, tc.dest)
		}
	}
}
