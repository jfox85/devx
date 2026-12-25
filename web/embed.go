package web

import (
	"embed"
	"io/fs"
	"net/http"
	"strings"

	"github.com/spf13/viper"
)

//go:embed dist
var embeddedFS embed.FS

// The classic UI is the web app as it was before the session inbox, built
// from that commit and kept so the owner can switch back. See uiCookie.
//
//go:embed dist-classic
var embeddedClassicFS embed.FS

// uiCookie picks the web UI for a browser: "new" or "classic". Without it,
// the web_ui setting decides, and the new UI is the default.
const uiCookie = "devx_ui"

var newUI, classicUI = mustSub(embeddedFS, "dist"), mustSub(embeddedClassicFS, "dist-classic")

func mustSub(fsys fs.FS, dir string) fs.FS {
	sub, err := fs.Sub(fsys, dir)
	if err != nil {
		panic("embedded " + dir + " not found: " + err.Error())
	}
	return sub
}

func registerStaticRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /ui/{which}", handleUISwitch)
	mux.Handle("/", uiHandler())
}

// chosenUI is "classic" or "new" for this request.
func chosenUI(r *http.Request) string {
	if c, err := r.Cookie(uiCookie); err == nil && (c.Value == "classic" || c.Value == "new") {
		return c.Value
	}
	if strings.EqualFold(strings.TrimSpace(viper.GetString("web_ui")), "classic") {
		return "classic"
	}
	return "new"
}

// handleUISwitch sets the UI cookie for this browser and goes home:
// /ui/classic and /ui/new.
func handleUISwitch(w http.ResponseWriter, r *http.Request) {
	which := r.PathValue("which")
	if which != "classic" && which != "new" {
		http.NotFound(w, r)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     uiCookie,
		Value:    which,
		Path:     "/",
		MaxAge:   400 * 24 * 60 * 60,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   requestIsHTTPS(r),
	})
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// uiHandler serves the chosen UI. Hashed files under assets/ are looked up
// in both builds, so a page loaded just before a switch still finds its
// scripts; everything else comes from the chosen build.
func uiHandler() http.Handler {
	builds := map[string]http.Handler{"new": spaHandler(newUI), "classic": spaHandler(classicUI)}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		which := chosenUI(r)
		if path := strings.TrimPrefix(r.URL.Path, "/"); strings.HasPrefix(path, "assets/") {
			other := map[string]string{"new": "classic", "classic": "new"}[which]
			fsys := map[string]fs.FS{"new": newUI, "classic": classicUI}
			if _, err := fs.Stat(fsys[which], path); err != nil {
				if _, err := fs.Stat(fsys[other], path); err == nil {
					which = other
				}
			}
		}
		w.Header().Add("Vary", "Cookie")
		builds[which].ServeHTTP(w, r)
	})
}

// spaHandler serves files from the embedded FS and falls back to index.html
// for any path that doesn't map to a real file, enabling client-side routing.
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
