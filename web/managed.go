package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jfox85/devx/internal/directory"
	"github.com/jfox85/devx/internal/managed"
	"github.com/jfox85/devx/session"
)

type managedKey struct{}

func permitted(ctx context.Context, s *session.Session) bool {
	g, ok := ctx.Value(managedKey{}).(managed.Grant)
	return !ok || (s != nil && !s.IsLocalOnly() && s.InstanceID == g.Subject)
}

type accessServer struct {
	managed.Config
	catalog     managed.Catalog
	mu          sync.Mutex
	status      managed.Status
	streams     map[*http.Request]context.CancelFunc
	tickets     map[string]socketTicket
	slots       chan struct{}
	resumeEpoch string
	capacity    func(int) bool
	used        map[string]time.Time
	starting    map[string]bool
}

func NewManagedAccess(ctx context.Context, c managed.Config) (http.Handler, error) {
	if !managed.Origin(c.Manager) || !managed.Origin(c.Endpoint.Origin) || !directory.ValidID.MatchString(c.Worker) || !directory.ValidID.MatchString(c.Endpoint.Enrollment) || len(c.PublicKeys) == 0 || !directory.ValidToken.MatchString(c.Reporter) {
		return nil, errors.New("invalid worker configuration")
	}
	for _, k := range c.PublicKeys {
		if len(k) != 32 {
			return nil, errors.New("invalid key")
		}
	}
	a := &accessServer{Config: c, streams: make(map[*http.Request]context.CancelFunc), tickets: make(map[string]socketTicket), slots: make(chan struct{}, 32)}
	if c.AllowResume {
		a.resumeEpoch = managed.Random()
		a.capacity = terminalCapacity
		a.used = make(map[string]time.Time)
		a.starting = make(map[string]bool)
	}
	if c.AllowResume && len(c.CreateProjects) > 0 {
		go a.refreshCatalog(ctx)
	}
	go a.poll(ctx)
	return GzipMiddleware(a), nil
}
func (a *accessServer) poll(ctx context.Context) {
	client := &http.Client{Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	manager := a.Manager
	if a.HeartbeatRelay == "http://127.0.0.1:17980" {
		manager = a.HeartbeatRelay
	}
	timer := time.NewTicker(25 * time.Second)
	defer timer.Stop()
	for {
		sidebar := map[string]managed.SidebarState{}
		data, _ := json.Marshal(managed.Heartbeat{Catalog: a.launchCatalog(), Projects: a.createProjects(), Terminal: a.AllowTerminal, Sidebar: sidebar, ResumeEpoch: a.resumeEpoch, Version: managed.Version, Enrollment: a.Endpoint.Enrollment, Features: []string{"chat", "events", "artifacts", "probe"}, Availability: managedAvailability(ctx, sidebar, a.Config)})
		req, _ := http.NewRequestWithContext(ctx, "POST", manager+"/pilot/heartbeat", bytes.NewReader(data))
		req.Header.Set("Authorization", "Bearer "+a.Reporter)
		req.Header.Set("X-DevX-Worker", a.Worker)
		res, err := client.Do(req)
		if err == nil {
			var status managed.Status
			if res.StatusCode == 200 && json.NewDecoder(res.Body).Decode(&status) == nil && status.Epoch != "" {
				a.update(status)
			}
			_ = res.Body.Close()
		}
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
	}
}
func (a *accessServer) update(status managed.Status) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.status = status
	for req, cancel := range a.streams {
		g := req.Context().Value(managedKey{}).(managed.Grant)
		if !a.valid(g) {
			cancel()
		}
	}
}
func (a *accessServer) valid(g managed.Grant) bool {
	return g.Epoch == a.status.Epoch && !slices.Contains(a.status.Revoked, g.Login) && time.Now().Before(g.ExpiresAt.Time)
}
func (a *accessServer) attach(r *http.Request, g managed.Grant) (*http.Request, func(), bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.valid(g) {
		return nil, nil, false
	}
	ctx, cancel := context.WithDeadline(context.WithValue(r.Context(), managedKey{}, g), g.ExpiresAt.Time)
	req := r.WithContext(ctx)
	a.streams[req] = cancel
	return req, func() { cancel(); a.mu.Lock(); delete(a.streams, req); a.mu.Unlock() }, true
}

// Deliberately use a positive route list. No general DevX token, shell,
// arbitrary file endpoint or mutation API is available to managed browsers.
var managedRoutes = map[string]http.HandlerFunc{
	"GET /api/windows":              handleListWindows,
	"GET /api/pi-chat":              handlePiChatDiscovery,
	"GET /api/pi-chat/commands":     handlePiChatReceipt,
	"POST /api/pi-chat/commands":    handlePiChatCommand,
	"GET /api/pi-chat/image":        handlePiChatImage,
	"GET /api/pi-chat/capabilities": handlePiChatCapabilities,
	"GET /api/pi-chat/history":      handlePiChatHistory,
	"GET /api/pi-chat/tool-output":  handlePiChatToolOutput,
	"GET /api/pi-chat/events":       handlePiChatEvents,
	"GET /api/artifacts":            handleListArtifacts,
	"GET /api/artifacts/file":       handleServeArtifactByID,
}

func (a *accessServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	h.Set("Vary", "Origin")
	if len(r.Header.Values("Origin")) != 1 || r.Header.Get("Origin") != a.Manager {
		http.Error(w, "bad origin", 403)
		return
	}
	h.Set("Access-Control-Allow-Origin", a.Manager)
	h.Set("Access-Control-Expose-Headers", "X-Pi-Chat-Instance, X-Pi-Chat-Session-Id, X-Pi-Chat-History-Generation, X-Pi-Chat-Message-Id, X-Pi-Chat-Image-Index")
	if r.Method == "OPTIONS" {
		h.Set("Access-Control-Allow-Methods", "GET, POST")
		h.Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
		h.Set("Access-Control-Max-Age", "7200")
		w.WriteHeader(204)
		return
	}
	if r.Method == "GET" && (r.URL.Path == "/probe/socket" || r.URL.Path == "/api/terminal/socket") {
		a.socket(w, r)
		return
	}
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	g, err := a.Verify(token)
	if err != nil || !ok || len(r.Header.Values("Authorization")) != 1 {
		http.Error(w, "invalid access", 401)
		return
	}
	req, done, ok := a.attach(r, g)
	if !ok {
		http.Error(w, "expired access", 401)
		return
	}
	defer done()
	if g.Scope == managed.Sidebar {
		a.sidebarAction(w, req, g)
		return
	}
	if g.Scope == managed.Create {
		a.create(w, req, g)
		return
	}
	if g.Scope == managed.Resume || g.Scope == managed.FullResume {
		a.resume(w, req, g)
		return
	}
	if g.Scope == managed.Terminal {
		a.terminalRequest(w, req, g)
		return
	}
	if g.Scope == managed.Probe {
		a.probe(w, req, g)
		return
	}
	if req.Method == http.MethodPost && req.URL.Path == "/api/session/open" {
		a.handleSessionOpen(w, req)
		return
	}
	fn := managedRoutes[req.Method+" "+req.URL.Path]
	plan := req.Method == "GET" && req.URL.Path == "/api/resume-plan"
	details := req.Method == "GET" && req.URL.Path == "/api/details" && a.AllowSidebar
	if fn == nil && !plan && !details {
		http.Error(w, "unsupported operation", 403)
		return
	}
	key := "name"
	if strings.HasPrefix(req.URL.Path, "/api/artifacts") {
		key = "session"
	}
	if req.URL.Path == "/api/artifacts/file" {
		h.Set("Content-Disposition", "attachment")
	}
	store, err := session.LoadSessions()
	if err != nil {
		http.Error(w, "unavailable", 503)
		return
	}
	name := req.URL.Query().Get(key)
	if name == "" || !permitted(req.Context(), store.Sessions[name]) {
		http.Error(w, "instance unavailable", 410)
		return
	}
	if a.AllowTerminal && req.URL.Path == "/api/windows" && terminalEligible(store.Sessions[name]) {
		if windows, err := terminalWindows(req.Context(), name); err == nil {
			writeJSON(w, 200, map[string]any{"windows": windows})
			return
		}
	}
	if details {
		a.details(w, store.Sessions[name], req.URL.Query().Get("status") == "1")
		return
	}
	if plan {
		a.resumePlan(w, store.Sessions[name])
		return
	}
	fn(w, req)
}
