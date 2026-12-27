package web

import (
	"embed"
	"io/fs"
	"net/http"
	"strings"
)

//go:embed dist
var embeddedFS embed.FS

func registerStaticRoutes(mux *http.ServeMux) {
	dist, err := fs.Sub(embeddedFS, "dist")
	if err != nil {
		panic(err)
	}
	// Keep old UI bookmarks working without storing a browser preference.
	home := http.RedirectHandler("/", http.StatusSeeOther)
	mux.Handle("GET /ui/classic", home)
	mux.Handle("GET /ui/new", home)
	mux.Handle("/", spaHandler(dist))
}

// spaHandler serves files from the embedded FS and falls back to index.html
// for client-side routes. Missing assets should never return HTML.
func spaHandler(fsys fs.FS) http.Handler {
	fileServer := http.FileServer(http.FS(fsys))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Derive the FS-relative path (strip leading slash).
		path := strings.TrimPrefix(r.URL.Path, "/")
		if path == "" {
			path = "index.html"
		}

		f, err := fsys.Open(path)
		if err != nil {
			if strings.HasPrefix(path, "assets/") {
				http.NotFound(w, r)
				return
			}
			// File not found — serve index.html for the SPA router.
			w.Header().Set("Cache-Control", "no-store")
			r2 := r.Clone(r.Context())
			r2.URL.Path = "/"
			fileServer.ServeHTTP(w, r2)
			return
		}
		f.Close()
		if strings.HasSuffix(path, ".webmanifest") {
			w.Header().Set("Content-Type", "application/manifest+json")
			w.Header().Set("Cache-Control", "no-store")
		}
		if path == "sw.js" || path == "index.html" {
			// PWA shell files should update immediately, especially through Cloudflare.
			// Hashed JS/CSS assets can still use the default static-file behaviour.
			w.Header().Set("Cache-Control", "no-store")
		}
		fileServer.ServeHTTP(w, r)
	})
}
