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

	// Hashed assets get immutable cache header and ETag / 304.
	entries, err := embeddedFS.ReadDir("dist/assets")
	if err != nil || len(entries) == 0 {
		t.Fatalf("expected dist/assets entries, err=%v", err)
	}
	assetPath := "/assets/" + entries[0].Name()
	aw := get(assetPath)
	if aw.Code != http.StatusOK || aw.Header().Get("Cache-Control") != "public, max-age=31536000, immutable" || aw.Header().Get("ETag") == "" {
		t.Fatalf("%s: expected immutable + ETag, got %d %v", assetPath, aw.Code, aw.Header())
	}
	r304 := httptest.NewRequest(http.MethodGet, assetPath, nil)
	r304.Header.Set("If-None-Match", aw.Header().Get("ETag"))
	w304 := httptest.NewRecorder()
	mux.ServeHTTP(w304, r304)
	if w304.Code != http.StatusNotModified {
		t.Fatalf("%s: expected 304, got %d", assetPath, w304.Code)
	}

	// Versioned WOFF2 fonts get immutable cache header, ETag / 304, and missing fonts 404.
	fontPath := "/fonts/HackNerdFontMono-latin.v1.woff2"
	fw := get(fontPath)
	if fw.Code != http.StatusOK || fw.Header().Get("Cache-Control") != "public, max-age=31536000, immutable" || fw.Header().Get("ETag") == "" {
		t.Fatalf("%s: expected immutable + ETag, got %d %v", fontPath, fw.Code, fw.Header())
	}
	fr304 := httptest.NewRequest(http.MethodGet, fontPath, nil)
	fr304.Header.Set("If-None-Match", fw.Header().Get("ETag"))
	fw304 := httptest.NewRecorder()
	mux.ServeHTTP(fw304, fr304)
	if fw304.Code != http.StatusNotModified {
		t.Fatalf("%s: expected 304, got %d", fontPath, fw304.Code)
	}
	if w := get("/fonts/missing.woff2"); w.Code != http.StatusNotFound {
		t.Errorf("missing font returned %d", w.Code)
	}
}
