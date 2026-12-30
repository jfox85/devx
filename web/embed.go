package web

import (
	"crypto/sha256"
	"embed"
	"fmt"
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

func isNoStoreStaticPath(path string) bool {
	return path == "sw.js" || path == "index.html" || strings.HasSuffix(path, ".webmanifest")
}

func buildStaticETags(fsys fs.FS) map[string]string {
	etags := make(map[string]string)
	_ = fs.WalkDir(fsys, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || isNoStoreStaticPath(path) {
			return nil
		}
		data, readErr := fs.ReadFile(fsys, path)
		if readErr != nil {
			return nil
		}
		sum := sha256.Sum256(data)
		etags[path] = fmt.Sprintf(`"%x"`, sum[:8])
		return nil
	})
	return etags
}

// spaHandler serves files from the embedded FS and falls back to index.html
// for client-side routes. Missing assets should never return HTML.
func spaHandler(fsys fs.FS) http.Handler {
	fileServer := http.FileServer(http.FS(fsys))
	etags := buildStaticETags(fsys)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Derive the FS-relative path (strip leading slash).
		path := strings.TrimPrefix(r.URL.Path, "/")
		if path == "" {
			path = "index.html"
		}

		f, err := fsys.Open(path)
		if err != nil {
			if strings.HasPrefix(path, "assets/") || strings.HasPrefix(path, "fonts/") {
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
		} else if isNoStoreStaticPath(path) {
			// PWA shell files should update immediately, especially through Cloudflare.
			w.Header().Set("Cache-Control", "no-store")
		} else if (strings.HasPrefix(path, "assets/") || strings.HasPrefix(path, "fonts/")) && !strings.HasSuffix(path, "/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "public, max-age=86400")
		}
		if etag := etags[path]; etag != "" {
			w.Header().Set("ETag", etag)
			if (r.Method == http.MethodGet || r.Method == http.MethodHead) && etagMatches(r.Header.Get("If-None-Match"), etag) {
				w.WriteHeader(http.StatusNotModified)
				return
			}
		}
		fileServer.ServeHTTP(w, r)
	})
}
