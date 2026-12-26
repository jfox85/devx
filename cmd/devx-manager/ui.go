package main

import (
	"bytes"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"slices"
	"strings"

	"github.com/jfox85/devx/internal/directory"
	"github.com/jfox85/devx/internal/fleet"
)

// withUI serves the existing DevX build in directory-only mode. No DevX
// runtime, local API, terminal or worker is linked into this binary.
func withUI(api http.Handler, assets fs.FS, access fleet.Access) (http.Handler, error) {
	viewer := access.ViewerToken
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
	// The UI exposes only the configured launch choices. It never sends a
	// manager API credential to the browser.
	dispatch := func(r *http.Request) bool {
		user, password, ok := r.BasicAuth()
		return ok && user == "dispatcher" && access.DispatchToken != "" && subtle.ConstantTimeCompare([]byte(password), []byte(access.DispatchToken)) == 1
	}
	if access.DispatchToken != "" {
		proxy := func(path string) http.HandlerFunc {
			return func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Cache-Control", "no-store")
				if !dispatch(r) || r.Header.Get("X-DevX-Dispatch") != "1" {
					http.Error(w, "dispatcher required", 403)
					return
				}
				if path == "options" {
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(access.Launches)
					return
				}
				if path == "cancel" {
					id := r.PathValue("id")
					if !directory.ValidID.MatchString(id) {
						http.Error(w, "invalid ID", 400)
						return
					}
					pathCopy := "/v1/jobs/" + id + "/cancel"
					proxyJob(w, r, api, access.OwnerToken, pathCopy)
					return
				}
				if r.Method == "POST" {
					var job directory.Submission
					dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512<<10))
					dec.DisallowUnknownFields()
					if dec.Decode(&job) != nil || dec.Decode(new(any)) != io.EOF || !slices.Contains(access.Launches, job.Launch()) {
						http.Error(w, "unapproved launch", 400)
						return
					}
					data, err := json.Marshal(job)
					if err != nil {
						http.Error(w, "invalid job", 400)
						return
					}
					r.Body = io.NopCloser(bytes.NewReader(data))
				}
				proxyJob(w, r, api, access.OwnerToken, path)
			}
		}
		mux.HandleFunc("GET /api/jobs/options", proxy("options"))
		mux.HandleFunc("GET /api/jobs", proxy("/v1/jobs"))
		mux.HandleFunc("POST /api/jobs", proxy("/v1/jobs"))
		mux.HandleFunc("POST /api/jobs/{id}/cancel", proxy("cancel"))
	}
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "DENY")
		user, password, ok := r.BasicAuth()
		if !dispatch(r) && (!ok || user != "devx" || subtle.ConstantTimeCompare([]byte(password), []byte(viewer)) != 1) {
			w.Header().Set("WWW-Authenticate", `Basic realm="DevX sessions"`)
			http.Error(w, "unauthorized", 401)
			return
		}
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			page := index
			if dispatch(r) {
				page = bytes.Replace(index, []byte("<html data-directory "), []byte("<html data-directory data-dispatch "), 1)
			}
			_, _ = w.Write(page)
		case "/api/directory":
			req := r.Clone(r.Context())
			req.URL.Path = "/v1/sessions"
			req.URL.RawPath = ""
			req.Header.Set("Authorization", "Bearer "+viewer)
			api.ServeHTTP(w, req)
		case "/devx.svg", "/devx-icon-180.png", "/devx-icon-192.png", "/devx-icon-512.png", "/manifest.webmanifest", "/HackNerdFontMono-Regular.ttf", "/nerd-font.css":
			files.ServeHTTP(w, r)
		default:
			if strings.HasPrefix(r.URL.Path, "/assets/") && !strings.HasSuffix(r.URL.Path, "/") {
				files.ServeHTTP(w, r)
				return
			}
			http.NotFound(w, r)
		}
	})
	return mux, nil
}

func proxyJob(w http.ResponseWriter, r *http.Request, api http.Handler, owner, path string) {
	req := r.Clone(r.Context())
	req.URL.Path = path
	req.URL.RawPath = ""
	req.Header.Set("Authorization", "Bearer "+owner)
	api.ServeHTTP(w, req)
}
