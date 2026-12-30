package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/jfox85/devx/internal/directory"
	"github.com/jfox85/devx/internal/fleet"
	"github.com/jfox85/devx/internal/managed"
)

type pilotConfig struct {
	Manager, Owner, BoatSocket string
	Seed                       []byte
	Workers                    map[string]managed.Endpoint
	// AgentToken lets DevX's MCP server start Boat jobs (see agent_api.go).
	// Empty turns that off. AgentMaxVMs caps the VMs agents hold at once and
	// AgentMaxDaily the VMs they start in 24 hours.
	AgentToken    string
	AgentMaxVMs   int
	AgentMaxDaily int
}
type ownerSession struct {
	ID  string
	End time.Time
}
type pilotSubscriber struct {
	ch      chan string
	loginID string
	end     time.Time
}

type pilotServer struct {
	launches *launchQueue
	pilotConfig
	registry     *fleet.Registry
	api          http.Handler
	access       fleet.Access
	key          ed25519.PrivateKey
	mu           sync.Mutex
	epoch        string
	users        map[string]ownerSession
	revoked      map[string]time.Time
	beats        map[string]time.Time
	catalogs     map[string]managed.Catalog
	projects     map[string][]string
	terminals    map[string]bool
	resume       map[string]string
	sidebar      map[string]map[string]managed.SidebarState
	availability map[string]map[string]string
	sseMu        sync.Mutex
	sseSeq       atomic.Uint64
	subscribers  map[*pilotSubscriber]struct{}
}

const cookieName = "__Secure-devx_pilot"

func withPilot(next http.Handler, access fleet.Access, dir string, assets fs.FS, registries ...*fleet.Registry) (http.Handler, error) {
	file := filepath.Join(dir, "pilot.json")
	info, err := os.Lstat(file)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("pilot.json must be private")
	}
	data, err := os.ReadFile(file)
	var cfg pilotConfig
	if err != nil || json.Unmarshal(data, &cfg) != nil || len(cfg.Seed) != ed25519.SeedSize || cfg.Owner == "" || !managed.Origin(cfg.Manager) {
		return nil, errors.New("invalid pilot configuration")
	}
	for id, ep := range cfg.Workers {
		if access.Origins[id] == "" || !managed.Origin(ep.Origin) || !directory.ValidID.MatchString(ep.Enrollment) {
			return nil, errors.New("invalid pilot worker")
		}
	}
	p := &pilotServer{pilotConfig: cfg, api: next, access: access, key: ed25519.NewKeyFromSeed(cfg.Seed), epoch: managed.Random(), users: map[string]ownerSession{}, revoked: map[string]time.Time{}, beats: map[string]time.Time{}, resume: map[string]string{}, projects: map[string][]string{}, terminals: map[string]bool{}, sidebar: map[string]map[string]managed.SidebarState{}, availability: map[string]map[string]string{}, subscribers: map[*pilotSubscriber]struct{}{}}
	mux := http.NewServeMux()
	if len(registries) > 0 {
		p.registry = registries[0]
		if p.registry != nil {
			p.registry.OnChange = func(string) { p.emitEvent("directory", "sessions") }
		}
	}
	if p.BoatSocket != "" {
		if err := p.loadLaunches(dir); err != nil {
			return nil, err
		}
		if err := p.agentRoutes(mux); err != nil {
			return nil, err
		}
		mux.HandleFunc("/pilot/relay/", p.relay)
		mux.HandleFunc("POST /v1/worker/", func(w http.ResponseWriter, r *http.Request) {
			if boatID.MatchString(r.Header.Get("X-DevX-Worker")) {
				p.boatReport(w, r)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
	mux.Handle("/", next)
	mux.Handle("/pilot/", http.StripPrefix("/pilot", pilotStaticHandler(assets)))
	mux.HandleFunc("POST /pilot/heartbeat", p.heartbeat)
	mux.HandleFunc("/pilot/api/", p.owner)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/pilot/") {
			h := w.Header()
			if strings.HasPrefix(r.URL.Path, "/pilot/api/") || strings.HasPrefix(r.URL.Path, "/pilot/relay/") || r.URL.Path == "/pilot/heartbeat" {
				h.Set("Cache-Control", "no-store")
			}
			h.Set("Referrer-Policy", "no-referrer")
			h.Set("X-Content-Type-Options", "nosniff")
			origins := ""
			for _, ep := range p.Workers {
				origins += " " + ep.Origin + " wss://" + strings.TrimPrefix(ep.Origin, "https://")
			}
			h.Set("Content-Security-Policy", "default-src 'self'; media-src 'self' blob:; connect-src 'self' blob:"+origins+"; frame-ancestors 'none'; frame-src 'none'; object-src 'none'; base-uri 'none'; form-action 'none'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; font-src 'self' data:")
		}
		mux.ServeHTTP(w, r)
	}), nil
}

func isPilotNoStoreStaticPath(path string) bool {
	return path == "sw.js" || path == "index.html" || strings.HasSuffix(path, ".webmanifest")
}

func pilotETagMatches(headerVal, etag string) bool {
	if headerVal == "" || etag == "" {
		return false
	}
	target := strings.TrimPrefix(strings.TrimSpace(etag), "W/")
	for _, part := range strings.Split(headerVal, ",") {
		cand := strings.TrimSpace(part)
		if cand == "*" {
			return true
		}
		if strings.TrimPrefix(cand, "W/") == target {
			return true
		}
	}
	return false
}

func buildPilotStaticETags(fsys fs.FS) map[string]string {
	etags := make(map[string]string)
	_ = fs.WalkDir(fsys, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || isPilotNoStoreStaticPath(path) {
			return nil
		}
		data, readErr := fs.ReadFile(fsys, path)
		if readErr != nil {
			return nil
		}
		sum := sha256.Sum256(data)
		etags[path] = fmt.Sprintf(`W/"%x"`, sum[:8])
		return nil
	})
	return etags
}

func pilotStaticHandler(assets fs.FS) http.Handler {
	fileServer := http.FileServerFS(assets)
	etags := buildPilotStaticETags(assets)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/")
		if path == "" {
			path = "index.html"
		}
		f, err := assets.Open(path)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		_ = f.Close()
		h := w.Header()
		if strings.HasSuffix(path, ".webmanifest") {
			h.Set("Content-Type", "application/manifest+json")
			h.Set("Cache-Control", "no-store")
		} else if isPilotNoStoreStaticPath(path) {
			h.Set("Cache-Control", "no-store")
		} else if (strings.HasPrefix(path, "assets/") || strings.HasPrefix(path, "fonts/")) && !strings.HasSuffix(path, "/") {
			h.Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			h.Set("Cache-Control", "public, max-age=86400")
		}
		if etag := etags[path]; etag != "" {
			h.Set("ETag", etag)
			if (r.Method == http.MethodGet || r.Method == http.MethodHead) && pilotETagMatches(r.Header.Get("If-None-Match"), etag) {
				w.WriteHeader(http.StatusNotModified)
				return
			}
		}
		fileServer.ServeHTTP(w, r)
	})
}

func writePilotJSONWithETag(w http.ResponseWriter, r *http.Request, v any) {
	data, err := json.Marshal(v)
	if err != nil {
		http.Error(w, "encoding failed", http.StatusInternalServerError)
		return
	}
	sum := sha256.Sum256(data)
	etag := fmt.Sprintf(`W/"%x"`, sum[:8])
	h := w.Header()
	h.Set("ETag", etag)
	h.Set("Cache-Control", "private, no-cache")
	if (r.Method == http.MethodGet || r.Method == http.MethodHead) && pilotETagMatches(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	h.Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (p *pilotServer) emitEvent(event, reason string) {
	p.sseMu.Lock()
	defer p.sseMu.Unlock()
	if len(p.subscribers) == 0 {
		return
	}
	id := p.sseSeq.Add(1)
	wire := fmt.Sprintf("event: %s\nid: %d\ndata: {\"reason\":%q}\n\n", event, id, reason)
	for sub := range p.subscribers {
		select {
		case sub.ch <- wire:
		default:
		}
	}
}

func (p *pilotServer) closeLoginStreams(loginID string) {
	p.sseMu.Lock()
	defer p.sseMu.Unlock()
	for sub := range p.subscribers {
		if sub.loginID == loginID {
			delete(p.subscribers, sub)
			close(sub.ch)
		}
	}
}

func (p *pilotServer) events(w http.ResponseWriter, r *http.Request, u ownerSession) {
	if !time.Now().Before(u.End) {
		http.Error(w, "sign in", http.StatusUnauthorized)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unavailable", http.StatusInternalServerError)
		return
	}

	sub := &pilotSubscriber{ch: make(chan string, 16), loginID: u.ID, end: u.End}
	p.sseMu.Lock()
	if p.subscribers == nil {
		p.subscribers = map[*pilotSubscriber]struct{}{}
	}
	p.subscribers[sub] = struct{}{}
	curSeq := p.sseSeq.Load()
	p.sseMu.Unlock()
	defer func() {
		p.sseMu.Lock()
		delete(p.subscribers, sub)
		p.sseMu.Unlock()
	}()
	// Logout records p.revoked before calling closeLoginStreams, so checking
	// revocation after registration closes the login/events race without
	// nesting p.mu inside p.sseMu.
	p.mu.Lock()
	_, revoked := p.revoked[u.ID]
	p.mu.Unlock()
	if revoked || !time.Now().Before(u.End) {
		http.Error(w, "sign in", http.StatusUnauthorized)
		return
	}

	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")

	fmt.Fprintf(w, "retry: 2000\n\nevent: ready\nid: %d\ndata: {\"seq\":%d}\n\n", curSeq, curSeq)
	flusher.Flush()

	keepalive := time.NewTicker(15 * time.Second)
	defer keepalive.Stop()
	expiry := time.NewTimer(time.Until(u.End))
	defer expiry.Stop()

	for {
		select {
		case msg, open := <-sub.ch:
			if !open {
				return
			}
			if _, err := fmt.Fprint(w, msg); err != nil {
				return
			}
			flusher.Flush()
		case <-keepalive.C:
			if _, err := fmt.Fprint(w, ": keepalive\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case <-expiry.C:
			return
		case <-r.Context().Done():
			return
		}
	}
}

func result(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
func (p *pilotServer) heartbeat(w http.ResponseWriter, r *http.Request) {
	id := r.Header.Get("X-DevX-Worker")
	ep, ok := p.Workers[id]
	var authorized bool
	if !ok && boatID.MatchString(id) {
		l := p.lease(r.Context(), id)
		ok = l.Worker != ""
		ep.Enrollment = id
		authorized = ok && subtle.ConstantTimeCompare([]byte("Bearer "+l.Token), []byte(r.Header.Get("Authorization"))) == 1
	}
	for _, wk := range p.access.Workers {
		if wk.ID == id && subtle.ConstantTimeCompare([]byte("Bearer "+wk.Token), []byte(r.Header.Get("Authorization"))) == 1 {
			authorized = true
		}
	}
	var beat managed.Heartbeat
	if !ok || !authorized || json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&beat) != nil || beat.Enrollment != ep.Enrollment {
		http.Error(w, "denied", 403)
		return
	}
	now := time.Now()
	p.mu.Lock()
	prevOnline := !p.beats[id].IsZero() && now.Sub(p.beats[id]) <= 75*time.Second
	prevTerm := p.terminals[id]
	prevResume := p.resume[id]
	prevProjects := append([]string(nil), p.projects[id]...)
	prevAvail := p.availability[id]
	prevSidebar := p.sidebar[id]
	delete(p.beats, id)
	delete(p.resume, id)
	delete(p.terminals, id)
	delete(p.projects, id)
	delete(p.catalogs, id)
	delete(p.availability, id)
	delete(p.sidebar, id)
	var newOnline, newTerm bool
	var newResume string
	var newProjects []string
	var newAvail map[string]string
	var newSidebar map[string]managed.SidebarState
	if beat.Version == managed.Version && strings.Join(beat.Features, ",") == "chat,events,artifacts,probe" {
		p.beats[id] = now
		p.terminals[id] = beat.Terminal
		newOnline = true
		newTerm = beat.Terminal
		if directory.ValidToken.MatchString(beat.ResumeEpoch) {
			p.resume[id] = beat.ResumeEpoch
			newResume = beat.ResumeEpoch
			if p.catalogs == nil {
				p.catalogs = map[string]managed.Catalog{}
			}
			p.catalogs[id] = beat.Catalog
			for _, alias := range beat.Projects {
				if directory.ValidID.MatchString(alias) {
					p.projects[id] = append(p.projects[id], alias)
					newProjects = append(newProjects, alias)
				}
			}
		}
		p.availability[id] = beat.Availability
		p.sidebar[id] = beat.Sidebar
		newAvail = beat.Availability
		newSidebar = beat.Sidebar
	}
	changed := prevOnline != newOnline ||
		prevTerm != newTerm ||
		prevResume != newResume ||
		!reflect.DeepEqual(prevProjects, newProjects) ||
		!reflect.DeepEqual(prevAvail, newAvail) ||
		!reflect.DeepEqual(prevSidebar, newSidebar)
	status := managed.Status{Epoch: p.epoch}
	for id, end := range p.revoked {
		if now.Before(end) {
			status.Revoked = append(status.Revoked, id)
		} else {
			delete(p.revoked, id)
		}
	}
	p.mu.Unlock()
	if changed {
		p.emitEvent("directory", "heartbeat")
		if boatID.MatchString(id) {
			p.emitEvent("boats", "heartbeat")
		}
	}
	result(w, status)
}

// Only for a loopback listener behind Tailscale Serve. A viewer password,
// forwarded login claim from another identity or a cross-site POST is insufficient.
func (p *pilotServer) owner(w http.ResponseWriter, r *http.Request) {
	if len(r.Header.Values("Tailscale-User-Login")) != 1 || r.Header.Get("Tailscale-User-Login") != p.Owner ||
		(r.Method != http.MethodGet && (r.Method != http.MethodPost || r.Header.Get("Origin") != p.Manager || r.Header.Get("X-DevX-Pilot") != "1")) {
		http.Error(w, "owner access required", 403)
		return
	}
	var token string
	if c, err := r.Cookie(cookieName); err == nil {
		token = c.Value
	}
	now := time.Now()
	login := func() (ownerSession, bool) {
		p.mu.Lock()
		defer p.mu.Unlock()
		for k, u := range p.users {
			if !now.Before(u.End) {
				delete(p.users, k)
			}
		}
		u, ok := p.users[token]
		if r.Method == "POST" && r.URL.Path == "/pilot/api/login" && !ok {
			if len(p.users) >= 128 {
				return u, false
			}
			token = managed.Random()
			u = ownerSession{ID: managed.Random(), End: now.Add(7 * 24 * time.Hour)}
			p.users[token] = u
			http.SetCookie(w, &http.Cookie{Name: cookieName, Value: token, Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode, Path: "/pilot/", Expires: u.End})
			return u, true
		}
		if r.Method == "POST" && r.URL.Path == "/pilot/api/logout" && ok {
			delete(p.users, token)
			p.revoked[u.ID] = now.Add(managed.Lifetime)
			http.SetCookie(w, &http.Cookie{Name: cookieName, Secure: true, HttpOnly: true, Path: "/pilot/", MaxAge: -1})
		}
		return u, ok
	}
	u, ok := login()
	if !ok {
		http.Error(w, "sign in", 401)
		return
	}
	if r.Method == "POST" && r.URL.Path == "/pilot/api/logout" {
		p.closeLoginStreams(u.ID)
	}
	if !p.noteOwnerUse(w, r) {
		return
	}
	switch r.Method + " " + r.URL.Path {
	case "POST /pilot/api/login", "GET /pilot/api/me", "POST /pilot/api/logout":
		result(w, map[string]bool{"ok": true})
	case "GET /pilot/api/events":
		p.events(w, r, u)
	case "GET /pilot/api/bootstrap":
		p.bootstrap(w, r)
	case "GET /pilot/api/boat/jobs", "POST /pilot/api/boat/jobs":
		p.launchAPI(w, r)
	case "GET /pilot/api/boat/state", "POST /pilot/api/boat/start", "POST /pilot/api/boat/stop", "POST /pilot/api/boat/pause", "POST /pilot/api/boat/resume":
		p.boats(w, r)
	case "GET /pilot/api/launch-options":
		p.launchOptions(w)
	case "GET /pilot/api/projects":
		p.listProjects(w)
	case "POST /pilot/api/create":
		p.issueCreate(w, r, u)
	case "GET /pilot/api/directory":
		p.ownerDirectory(w, r)
	case "POST /pilot/api/sidebar", "POST /pilot/api/grant", "POST /pilot/api/terminal", "POST /pilot/api/resume", "POST /pilot/api/resume-full":
		p.issue(w, r, u)
	default:
		http.NotFound(w, r)
	}
}
func (p *pilotServer) directory(w http.ResponseWriter, r *http.Request, suffix string) {
	req := r.Clone(r.Context())
	req.Method = "GET"
	req.URL.Path = "/v1/sessions" + suffix
	req.URL.RawPath = ""
	req.Header = make(http.Header)
	req.Header.Set("Authorization", "Bearer "+p.access.ViewerToken)
	p.api.ServeHTTP(w, req)
}
func (p *pilotServer) issue(w http.ResponseWriter, r *http.Request, u ownerSession) {
	var body struct{ ID, Layout, Action string }
	if r.URL.RawQuery != "" || json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&body) != nil {
		http.Error(w, "invalid request", 400)
		return
	}
	worker, sid, ok := strings.Cut(body.ID, "~")
	ep, origin, known := p.endpoint(r, worker)
	if !ok || !known || !directory.ValidID.MatchString(sid) {
		http.Error(w, "unsupported worker", 409)
		return
	}
	var s directory.Session
	scope := "chat"
	if sid == managed.Probe {
		scope = managed.Probe
	} else {
		rec := httptest.NewRecorder()
		p.directory(rec, r, "/"+body.ID)
		if rec.Code != 200 || json.NewDecoder(bytes.NewReader(rec.Body.Bytes())).Decode(&s) != nil || s.ID != body.ID {
			http.Error(w, "no matching session", 404)
			return
		}
		if !s.Online {
			http.Error(w, "worker offline", 503)
			return
		}
	}
	p.mu.Lock()
	beat := p.beats[worker]
	boot := p.resume[worker]
	meta := p.sidebar[worker][sid]
	canTerminal := p.terminals[worker] && sid != managed.Probe
	p.mu.Unlock()
	if time.Since(beat) > 75*time.Second {
		http.Error(w, "compatible worker unavailable", 409)
		return
	}
	now := time.Now()
	expiry := now.Add(managed.Lifetime)
	canResume := boot != "" && (s.Agent == "pi" || s.Agent == "agy-chat")
	if r.URL.Path == "/pilot/api/resume" || r.URL.Path == "/pilot/api/resume-full" {
		if !canResume {
			http.Error(w, "resume unavailable", 409)
			return
		}
		scope = managed.Resume
		expiry = now.Add(managed.ResumeLifetime)
	}
	if r.URL.Path == "/pilot/api/sidebar" {
		if !meta.Editable || boot == "" || !managed.ValidAction(body.Action) || (body.Action == "delete" && !meta.Deletable) {
			http.Error(w, "unsupported action", 403)
			return
		}
		scope = managed.Sidebar
		expiry = now.Add(managed.ResumeLifetime)
	}
	if u.End.Before(expiry) {
		expiry = u.End
	}
	g := managed.Grant{RegisteredClaims: jwt.RegisteredClaims{Issuer: p.Manager, Subject: sid, Audience: jwt.ClaimStrings{worker}, IssuedAt: jwt.NewNumericDate(now), ExpiresAt: jwt.NewNumericDate(expiry), ID: managed.Random()}, WorkerOrigin: ep.Origin, Enrollment: ep.Enrollment, Scope: scope, Epoch: p.epoch, Login: u.ID}
	if scope == managed.Sidebar {
		g.ResumeEpoch = boot
		g.Name = s.Name
		g.Action = body.Action
	}
	if r.URL.Path == "/pilot/api/terminal" {
		if !canTerminal {
			http.Error(w, "terminal unavailable", 409)
			return
		}
		g.Scope = managed.Terminal
		g.Name = s.Name
	}
	if scope == managed.Resume {
		if r.URL.Path == "/pilot/api/resume-full" {
			if !directory.ValidToken.MatchString(body.Layout) {
				http.Error(w, "missing layout", 400)
				return
			}
			g.Layout = body.Layout
			g.Scope = managed.FullResume
		}
		g.ResumeEpoch = boot
		g.Name = s.Name
		g.Agent = s.Agent
	}
	signed, err := g.Sign(p.key)
	if err != nil {
		http.Error(w, "signing unavailable", 500)
		return
	}
	result(w, map[string]any{"token": signed, "origin": origin, "expires": expiry.Unix(), "session": s, "canResume": canResume, "canTerminal": canTerminal, "sidebar": meta})
}

func (p *pilotServer) bootstrap(w http.ResponseWriter, r *http.Request) {
	eventsSeq := p.sseSeq.Load()
	dirReq := r.Clone(r.Context())
	q := dirReq.URL.Query()
	if q.Get("limit") == "" {
		q.Set("limit", "100")
	}
	dirReq.URL.RawQuery = q.Encode()
	dir, _ := p.directoryPayload(dirReq)
	var boats any = []boatLeaseView{}
	if p.BoatSocket != "" {
		if rows, err := p.boatStatePayload(r.Context(), "state", boatRequest{}); err == nil {
			boats = rows
		}
	}
	writePilotJSONWithETag(w, r, map[string]any{
		"protocol":   1,
		"ok":         true,
		"events_seq": eventsSeq,
		"directory":  dir,
		"boats":      boats,
	})
}

func (p *pilotServer) directoryPayload(r *http.Request) (any, int) {
	rec := httptest.NewRecorder()
	p.directory(rec, r, "")
	if rec.Code != 200 {
		return nil, rec.Code
	}
	var page directory.Page
	if json.Unmarshal(rec.Body.Bytes(), &page) != nil {
		return nil, 503
	}
	if p.BoatSocket != "" {
		state, err := p.boatCall(r.Context(), "state", boatRequest{})
		live := map[string]bool{}
		saved := map[string]bool{}
		for _, l := range state.Leases {
			saved[l.Worker] = l.State == "paused" || l.State == "resuming" || l.State == "resume-failed" || l.State == "stopping"
			if l.active() {
				live[l.Worker] = true
			}
		}
		kept := page.Sessions[:0]
		for _, s := range page.Sessions {
			if boatID.MatchString(s.Worker) {
				if !live[s.Worker] && !saved[s.Worker] && err == nil {
					continue
				}
				s.Origin = p.Manager
				s.Online = s.Online && live[s.Worker]
			}
			kept = append(kept, s)
		}
		page.Sessions = kept
	}
	hints := map[string]string{}
	sidebar := map[string]managed.SidebarState{}
	p.mu.Lock()
	for _, row := range page.Sessions {
		if !row.Online || time.Since(p.beats[row.Worker]) > 75*time.Second {
			continue
		}
		if meta, ok := p.sidebar[row.Worker][row.SessionID]; ok {
			sidebar[row.ID] = meta
		}
		switch state := p.availability[row.Worker][row.SessionID]; state {
		case "chat", "stopped", "terminal":
			hints[row.ID] = state
		}
	}
	p.mu.Unlock()
	return struct {
		directory.Page
		Availability map[string]string               `json:"availability"`
		Sidebar      map[string]managed.SidebarState `json:"sidebar,omitempty"`
	}{page, hints, sidebar}, 200
}

// Only attach hints to records already visible through the directory. Never
// let a heartbeat create a row, select an origin or describe another worker.
func (p *pilotServer) ownerDirectory(w http.ResponseWriter, r *http.Request) {
	payload, code := p.directoryPayload(r)
	if code != 200 {
		http.Error(w, "directory unavailable", code)
		return
	}
	writePilotJSONWithETag(w, r, payload)
}
