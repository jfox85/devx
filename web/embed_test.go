package web

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestEmbeddedApp(t *testing.T) {
	mux := http.NewServeMux()
	registerStaticRoutes(mux)
	get := func(path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.AddCookie(&http.Cookie{Name: "devx_ui", Value: "classic"})
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}
	for _, path := range []string{"/", "/some/route", "/manifest.webmanifest", "/sw.js"} {
		want := "dist" + path
		if path == "/" || path == "/some/route" {
			want = "dist/index.html"
		}
		body, err := embeddedFS.ReadFile(want)
		if err != nil {
			t.Fatal(err)
		}
		w := get(path)
		if w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), body) || w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s: expected uncached %s, got %d %v", path, want, w.Code, w.Header())
		}
	}
	if w := get("/assets/missing.js"); w.Code != http.StatusNotFound {
		t.Errorf("missing asset returned %d", w.Code)
	}
	for _, path := range []string{"/ui/classic", "/ui/new"} {
		w := get(path)
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/" || w.Header().Get("Set-Cookie") != "" {
			t.Errorf("%s: expected redirect home without cookie, got %d %v", path, w.Code, w.Header())
		}
	}
}
