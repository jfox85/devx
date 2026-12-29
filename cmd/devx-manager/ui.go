package main

import (
	"bytes"
	"crypto/subtle"
	"errors"
	"io/fs"
	"net/http"
	"strings"
)

// withUI serves the existing DevX build in directory-only mode. No DevX
// runtime, local API, terminal or worker is linked into this binary.
func withUI(api http.Handler, assets fs.FS, viewer string) (http.Handler, error) {
	if viewer == "" {
		return nil, errors.New("-ui-dir requires a separate viewer_token")
	}
	index, err := fs.ReadFile(assets, "index.html")
	if err != nil {
		return nil, err
	}
	if !bytes.Contains(index, []byte("<html ")) {
		return nil, errors.New("expected DevX Web index.html")
	}
	index = bytes.Replace(index, []byte("<html "), []byte("<html data-directory "), 1)
	files := http.FileServerFS(assets)
	mux := http.NewServeMux()
	mux.Handle("GET /v1/", api)
	mux.Handle("POST /v1/", api)
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "DENY")
		user, password, ok := r.BasicAuth()
		if !ok || user != "devx" || subtle.ConstantTimeCompare([]byte(password), []byte(viewer)) != 1 {
			// Only a visit to the legacy dashboard should open a native
			// password dialog. A subresource challenge blocks all tab input,
			// including the independently authenticated pilot on this origin.
			if r.URL.Path == "/" && (r.Header.Get("Sec-Fetch-Dest") == "document" || r.Header.Get("Sec-Fetch-Dest") == "") {
				w.Header().Set("WWW-Authenticate", `Basic realm="DevX sessions"`)
			}
			http.Error(w, "unauthorized", 401)
			return
		}
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write(index)
		case "/api/directory":
			req := r.Clone(r.Context())
			req.URL.Path = "/v1/sessions"
			req.URL.RawPath = ""
			req.Header.Set("Authorization", "Bearer "+viewer)
			api.ServeHTTP(w, req)
		case "/devx.svg", "/devx-icon-180.png", "/devx-icon-192.png", "/devx-icon-512.png", "/manifest.webmanifest", "/nerd-font.css":
			files.ServeHTTP(w, r)
		default:
			if (strings.HasPrefix(r.URL.Path, "/assets/") || strings.HasPrefix(r.URL.Path, "/fonts/")) && !strings.HasSuffix(r.URL.Path, "/") {
				w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
				files.ServeHTTP(w, r)
				return
			}
			http.NotFound(w, r)
		}
	})
	return mux, nil
}
