package web

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/jfox85/devx/internal/reporter"
	"github.com/jfox85/devx/pichat"
	"github.com/jfox85/devx/session"
	"github.com/jfox85/devx/target"
	"github.com/jfox85/devx/usage"
	"github.com/spf13/viper"
)

// Server is the devx web HTTP server
type Server struct {
	// Worker is optional and must be set before Start.
	Worker           *reporter.Worker
	piChatRuntimeDir string
	token            string
	port             int
	bind             string
	server           *http.Server
	ttyd             *ttydManager
	terminal         *terminalService
	hub              *sseHub
	gatepostCfg      target.GatepostRuntimeConfig

	// OnListening, if set, runs once the port is bound and before serving.
	// devx web uses it to record its PID only after it owns the port.
	OnListening func()

	// terminalWritesExempt disables the terminal write rate limiter for this
	// server. Set only by the desktop PrivateServer, where ordinary typing is
	// forwarded over HTTP rather than the ttyd websocket and would otherwise be
	// throttled as if it were abuse. Origin and body-size checks still apply.
	terminalWritesExempt bool

	// bgMu guards every field below: the validated usage config and the
	// currently-running poller's lifecycle handles.
	bgMu sync.Mutex
	// askBroadcastMu serializes reading pending asks and broadcasting SSE
	// updates so concurrent state changes cannot arrive out of order.
	askBroadcastMu sync.Mutex
	// usageOpts is set by ConfigureUsage once opts are validated (Enabled and a
	// buildable Redline client); nil means usage is disabled or was never
	// successfully configured. startBackground builds a fresh usage.Poller from
	// it on every start.
	usageOpts *UsageOptions
	// usage is the poller currently backing GET /api/usage and the refresh
	// endpoint; nil until startBackground runs. A fresh instance is built on
	// every startBackground call because usage.Poller.Start panics if called
	// twice on the same instance, which a Stop→Start cycle would otherwise hit.
	usage       *usage.Poller
	usageCancel context.CancelFunc
	usageDone   <-chan struct{}
	// autoDoneCancel stops the automatic filing loop; autoDoneDone closes
	// when it has stopped.
	autoDoneCancel context.CancelFunc
	autoDoneDone   chan struct{}
	// autoDoneLast is the most recent loop's done channel, kept after a
	// shutdown that stopped waiting, so the next loop waits for it to end.
	autoDoneLast chan struct{}
	// doneCommandsRunning is the done_command generation a shutdown stopped,
	// for waitBackground to wait on.
	doneCommandsRunning *sync.WaitGroup

	// Prompt-first starts run in the background. startMu guards their shared
	// context, which Shutdown cancels and a later Start replaces.
	startMu       sync.Mutex
	startCtx      context.Context
	startStop     context.CancelFunc
	startsStopped bool
	// starts counts every start still running; agentWaits counts only those
	// past creating the session, which is what Shutdown waits for.
	starts     startTracker
	agentWaits startTracker
}

// New creates a new Server. token must be non-empty.
func New(token string, port int, gatepostCfg target.GatepostRuntimeConfig) (*Server, error) {
	return NewWithBind(token, port, "", gatepostCfg)
}

// NewWithBind creates a new Server bound to the given address. bind defaults to
// loopback (127.0.0.1) when empty. Binding to 0.0.0.0 is only intended for
// running devx web inside a container where Docker port publishing requires it;
// it must not be used to expose plain HTTP directly on an untrusted network.
func NewWithBind(token string, port int, bind string, gatepostCfg target.GatepostRuntimeConfig) (*Server, error) {
	if token == "" {
		return nil, fmt.Errorf("web_secret_token must be set in config to use devx web")
	}
	if bind == "" {
		bind = "127.0.0.1"
	}
	// Always (re)configure: an empty config must reset to the loopback-only
	// default rather than inherit trust widened by a previous server instance
	// (trustedProxyNets is package state shared with the websocket upgrader).
	if err := configureTrustedProxies(strings.Split(viper.GetString("web_trusted_proxies"), ",")); err != nil {
		return nil, err
	}
	ttyd := newTtydManager()
	return &Server{token: token, port: port, bind: bind, ttyd: ttyd, terminal: newTerminalService(ttyd), hub: newSSEHub(), gatepostCfg: gatepostCfg}, nil
}

// EnablePiChatRuntimeUpdates opts the authoritative CLI server into runtime
// publishing. Private desktop servers remain consumers, including older builds.
func (s *Server) EnablePiChatRuntimeUpdates(dir string) { s.piChatRuntimeDir = dir }

// Start begins listening and serving.
func (s *Server) Start() error {
	mux := http.NewServeMux()
	s.registerRoutes(mux)

	// Bind to loopback by default — devx web is a local developer tool and must
	// not be reachable from the network over plain HTTP. NewWithBind allows
	// 0.0.0.0 for in-container use where Docker port publishing (and Caddy/CF
	// fronting) require it.
	s.server = &http.Server{
		Addr:    fmt.Sprintf("%s:%d", s.bind, s.port),
		Handler: GzipMiddleware(authMiddleware(s.token, mux)),
	}

	ln, err := net.Listen("tcp", s.server.Addr)
	if err != nil {
		return fmt.Errorf("failed to listen on port %d: %w", s.port, err)
	}
	if s.piChatRuntimeDir != "" {
		release, publishErr := pichat.ActivateRuntime(s.piChatRuntimeDir)
		if publishErr != nil {
			logWebError("Pi Chat runtime updates unavailable: %v", publishErr)
		} else {
			defer release()
		}
	}
	if s.Worker != nil {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go s.Worker.Run(ctx)
	}
	s.startBackground()
	if s.OnListening != nil {
		s.OnListening()
	}

	fmt.Printf("devx web listening on http://%s:%d\n", s.bind, s.port)
	return s.server.Serve(ln)
}

// Shutdown gracefully stops the server. The poller is cancelled first, the
// HTTP server is shut down second, and only then does Shutdown wait for the
// poller's goroutine to exit — so a slow in-flight Redline poll cannot eat into
// ctx's deadline before the HTTP server even starts closing connections
// (desktop passes a 3s deadline here).
func (s *Server) Shutdown(ctx context.Context) error {
	s.cancelBackground()
	s.cancelStarts()
	var httpErr error
	if s.server != nil {
		httpErr = s.server.Shutdown(ctx)
	}
	s.waitBackground(ctx)
	s.waitStarts(ctx)
	return httpErr
}

// authMiddleware enforces token auth on all /api/* and /terminal/* routes.
// Non-API/terminal routes (static assets, login) pass through unauthenticated.
func authMiddleware(token string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		needsAuth := strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/terminal/") || strings.HasPrefix(r.URL.Path, "/uploads/") || strings.HasPrefix(r.URL.Path, "/sessions/")
		if !needsAuth || r.URL.Path == "/api/login" {
			next.ServeHTTP(w, r)
			return
		}

		// Check Authorization: Bearer <token> (constant-time to prevent timing attacks)
		bearer := []byte("Bearer " + token)
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), bearer) == 1 {
			next.ServeHTTP(w, r)
			return
		}

		// Check session cookie (constant-time). Cookie-authenticated unsafe methods
		// must include a same-origin Origin header; this prevents a page on another
		// localhost origin from using ambient cookies to mutate DevX state.
		if cookie, err := r.Cookie("devx_token"); err == nil {
			if subtle.ConstantTimeCompare([]byte(cookie.Value), []byte(token)) == 1 {
				if isUnsafeMethod(r.Method) && !originMatchesHost(r) {
					writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden origin"})
					return
				}
				if strings.HasPrefix(r.URL.Path, "/terminal/") && !isWebSocketUpgrade(r) && !requestProvenanceMatchesHost(r) {
					writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden origin"})
					return
				}
				next.ServeHTTP(w, r)
				return
			}
		}

		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
	})
}

func isWebSocketUpgrade(r *http.Request) bool {
	return strings.EqualFold(r.Header.Get("Upgrade"), "websocket")
}

func isUnsafeMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

// trustedProxyNets holds the peer networks whose forwarded headers
// (X-Forwarded-Host, X-Forwarded-Proto) are honored. Default: loopback only —
// devx's proxies (Caddy, cloudflared) normally run on the same machine.
// Topologies where the proxy peer is not loopback (e.g. the containerized
// dogfooding setup, where Docker port publishing makes the peer the bridge
// gateway) must opt in explicitly via the web_trusted_proxies config
// (comma-separated CIDRs). Connections from peers outside these networks
// never get forwarded-header trust: they fall back to r.Host only.
var trustedProxyNets = defaultTrustedProxyNets()

func defaultTrustedProxyNets() []*net.IPNet {
	var nets []*net.IPNet
	for _, cidr := range []string{"127.0.0.0/8", "::1/128"} {
		_, n, err := net.ParseCIDR(cidr)
		if err == nil {
			nets = append(nets, n)
		}
	}
	return nets
}

// configureTrustedProxies extends the default loopback trust with the given
// CIDRs. Invalid entries are rejected so a typo fails loudly at startup
// rather than silently widening or narrowing trust.
func configureTrustedProxies(cidrs []string) error {
	nets := defaultTrustedProxyNets()
	for _, c := range cidrs {
		c = strings.TrimSpace(c)
		if c == "" {
			continue
		}
		_, n, err := net.ParseCIDR(c)
		if err != nil {
			return fmt.Errorf("invalid web_trusted_proxies entry %q: %w", c, err)
		}
		nets = append(nets, n)
	}
	trustedProxyNets = nets
	return nil
}

// trustedProxyRequest reports whether the request's direct peer is a trusted
// reverse proxy, i.e. whether forwarded headers may be honored.
func trustedProxyRequest(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	for _, n := range trustedProxyNets {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// requestIsHTTPS reports whether the client-facing connection used HTTPS:
// either the backend terminated TLS itself, or a trusted proxy forwarded the
// original scheme in X-Forwarded-Proto.
func requestIsHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	if !trustedProxyRequest(r) {
		return false
	}
	xfp := r.Header.Get("X-Forwarded-Proto")
	if first, _, found := strings.Cut(xfp, ","); found {
		xfp = first
	}
	return strings.TrimSpace(xfp) == "https"
}

// effectiveHosts returns the host values that count as "same origin" for this
// request. It always includes r.Host, and additionally includes
// X-Forwarded-Host when the request arrives from a trusted proxy. devx sits
// behind a trusted reverse proxy (Caddy, and Cloudflare's tunnel) that
// rewrites the upstream Host header to "localhost" so dev servers accept the
// request, while forwarding the original external hostname in
// X-Forwarded-Host. Without honoring it, the browser's Origin/Referer (the
// real external host) never matches r.Host ("localhost"), which broke
// same-origin checks for terminal/WebSocket requests reached via Caddy or the
// Cloudflare tunnel.
func effectiveHosts(r *http.Request) []string {
	hosts := []string{r.Host}
	if xfh := r.Header.Get("X-Forwarded-Host"); xfh != "" && trustedProxyRequest(r) {
		// X-Forwarded-Host may be a comma-separated list; the first value is the
		// original client-facing host.
		if first, _, found := strings.Cut(xfh, ","); found {
			xfh = first
		}
		hosts = append(hosts, strings.TrimSpace(xfh))
	}
	return hosts
}

func originMatchesHost(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return false
	}
	for _, h := range effectiveHosts(r) {
		if origin == "http://"+h || origin == "https://"+h {
			return true
		}
	}
	return false
}

func requestProvenanceMatchesHost(r *http.Request) bool {
	if originMatchesHost(r) {
		return true
	}
	if r.Header.Get("Sec-Fetch-Site") == "same-origin" {
		return true
	}
	if ref := r.Header.Get("Referer"); ref != "" {
		if u, err := url.Parse(ref); err == nil && (u.Scheme == "http" || u.Scheme == "https") {
			for _, h := range effectiveHosts(r) {
				if u.Host == h {
					return true
				}
			}
		}
	}
	return false
}

func (s *Server) registerRoutes(mux *http.ServeMux) {
	// API routes registered in api.go
	registerAPIRoutesWithHub(mux, s.hub)
	registerArtifactRoutesWithHub(mux, s.hub)
	registerShareRoutes(mux)
	// Flag routes require access to the SSE hub — registered as Server methods.
	// Session name passed as query param (?name=...) so names containing
	// slashes (branch-style names) are handled correctly.
	// Prompt-first start needs the terminal service (to start the agent) and
	// the SSE hub (to refresh the list as the session comes up).
	mux.HandleFunc("GET /api/bootstrap", s.handleBootstrap)
	mux.HandleFunc("POST /api/sessions/open", s.handleOpenSession)
	mux.HandleFunc("POST /api/sessions/start", s.handleStartSession)
	mux.HandleFunc("POST /api/sessions/flag", s.handleFlagSession)
	mux.HandleFunc("DELETE /api/sessions/flag", s.handleUnflagSession)
	// SSE-only broadcast for CLI notify path (metadata already written by CLI).
	mux.HandleFunc("POST /api/sessions/flag-notify", s.handleFlagNotify)
	// SSE event stream — auth covered by /api/ prefix in authMiddleware.
	mux.HandleFunc("GET /api/events", s.hub.handleEvents)
	mux.HandleFunc("POST /api/artifacts/notify", s.handleArtifactNotify)
	mux.HandleFunc("POST /api/asks/approve", s.handleAskApprove)
	mux.HandleFunc("POST /api/asks/deny", s.handleAskDeny)
	mux.HandleFunc("POST /api/asks/notify", s.handleAskNotify)
	mux.HandleFunc("POST /api/terminal/prewarm", s.handleTerminalPrewarm)
	mux.HandleFunc("GET /api/terminal/status", s.handleTerminalStatus)
	mux.HandleFunc("POST /api/terminal/send-input", s.handleTerminalSendInput)
	mux.HandleFunc("POST /api/terminal/activity", s.handleTerminalActivity)
	mux.HandleFunc("POST /api/terminal/activity-receipt", s.handleTerminalActivityReceipt)
	mux.HandleFunc("POST /api/sessions/activity", s.handleSessionActivity)
	// Provider usage — served from the poller's cache, so it needs s.
	mux.HandleFunc("GET /api/usage", s.handleUsage)
	mux.HandleFunc("POST /api/usage/refresh", s.handleUsageRefresh)
	// Settings reports usage_enabled from the server's real configured state —
	// needs s rather than re-reading viper (see handleSettings).
	mux.HandleFunc("GET /api/settings", s.handleSettings)
	if s.Worker != nil && s.Worker.CanView() {
		mux.HandleFunc("GET /api/directory", s.handleDirectory)
		mux.HandleFunc("POST /api/directory/remove", s.handleDirectoryRemove)
	}
	// Remote show — uploads a file and broadcasts to all SSE clients.
	mux.HandleFunc("POST /api/show", s.handleShow)
	// Unmatched API paths must 404 rather than fall through to the SPA
	// catch-all, which would answer any method with index.html and a 200 —
	// letting clients of removed endpoints treat the call as a success.
	// Every registered /api/ route is more specific, so this only catches misses.
	mux.HandleFunc("/api/", handleAPINotFound)
	// Static SPA served from embedded FS (registered in embed.go)
	registerStaticRoutes(mux)
	// Catch-all for /terminal/* — handles both iframe HTTP requests and WebSocket upgrades.
	// Auth is enforced by authMiddleware (covers the /terminal/ prefix).
	mux.HandleFunc("/terminal/", s.handleTerminalProxy)
}

func handleAPINotFound(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
}

// handleTerminalProxy handles all /terminal/* traffic.
// WebSocket upgrade requests are proxied via gorilla/websocket.
// Plain HTTP requests (iframe asset loads) are reverse-proxied via httputil.
//
// Session name resolution uses two strategies:
//  1. Parse the %2F-encoded session name from RawPath (initial iframe/WS request
//     from Terminal.svelte, which uses encodeURIComponent on the session name).
//  2. Prefix-match against active ttyd sessions (subsequent asset requests from
//     ttyd's own HTML, which uses decoded slashes in asset hrefs).
func (s *Server) handleTerminalProxy(w http.ResponseWriter, r *http.Request) {
	sessionName, port, err := s.resolveTerminalSession(r)
	if err != nil {
		writeTerminalPageError(w, r, err)
		return
	}
	if sessionName == "" {
		http.Error(w, "missing or unknown session", http.StatusNotFound)
		return
	}

	if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		attempt := r.URL.Query().Get("devx_attempt")
		if !validTerminalAttempt(attempt) {
			attempt = ""
		}
		proxyWebSocket(w, r, port, r.URL.Path, func() func() {
			s.ttyd.clientConnected(sessionName, attempt)
			return func() { s.ttyd.clientDisconnected(sessionName, attempt) }
		})
		return
	}

	proxyHTTP(w, r, port)
}

// resolveTerminalSession determines the session name and ttyd port for a /terminal/* request.
func (s *Server) resolveTerminalSession(r *http.Request) (sessionName string, port int, err error) {
	name, port, err := s.terminal.ProxyTarget(r)
	if err != nil || name == "" {
		return name, port, err
	}
	if sess, loadErr := s.loadGatepostSession(name); loadErr == nil && sess != nil {
		go target.ReprovisionGatepostSecrets(sess.Target.Gatepost, s.gatepostCfg)
	}
	return name, port, nil
}

// loadGatepostSession loads a session by name and returns it only if it's a
// Gatepost session with control metadata.
func (s *Server) loadGatepostSession(name string) (*session.Session, error) {
	store, err := session.LoadSessions()
	if err != nil {
		return nil, err
	}
	sess, ok := store.Sessions[name]
	if !ok || !sess.Target.Gatepost.Enabled {
		return nil, nil
	}
	return sess, nil
}

type terminalPrewarmRequest struct {
	Session string `json:"session"`
}

// terminalGuard screens a terminal write: same-origin, within the rate budget
// (unless this server is exempt), and body size clamped.
//
// The rate limiter blunts abuse of an endpoint that can reach a remote-facing
// daemon. It is skipped for the desktop private server because ordinary typing
// there is relayed over HTTP rather than the ttyd websocket: the SPA is on the
// wails:// origin (the only origin exposing native Wails bindings) while the
// terminal iframe is on the private loopback origin (ttyd websockets cannot
// traverse the Wails asset-server proxy). Those origins cannot be merged, so
// WKWebView never hands keyboard focus to the frame. Throttling that transport
// counts a human typing as abuse, and the private server is a per-launch,
// loopback-only surface with an in-memory token, so the limiter buys nothing.
//
// Origin and body-size checks are unconditional and apply to every server.
func (s *Server) terminalGuard(w http.ResponseWriter, r *http.Request, maxBytes int64) bool {
	if !sameOriginRequest(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden origin"})
		return false
	}
	if !s.terminalWritesExempt && !terminalWrites.allow(rateLimitKey(r), time.Now()) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "rate limit exceeded"})
		return false
	}
	if maxBytes > 0 {
		r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	}
	return true
}

func (s *Server) handleTerminalPrewarm(w http.ResponseWriter, r *http.Request) {
	if !s.terminalGuard(w, r, 8<<10) {
		return
	}
	var req terminalPrewarmRequest
	if !handleDecodeJSON(w, r, &req) {
		return
	}
	status, err := s.terminal.EnsureReady(req.Session, terminalStartPrewarm)
	if err != nil {
		writeTerminalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (s *Server) handleTerminalStatus(w http.ResponseWriter, r *http.Request) {
	status, err := s.terminal.Status(r.URL.Query().Get("session"))
	if err != nil {
		writeTerminalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func validTerminalAttempt(attempt string) bool {
	if len(attempt) < 16 || len(attempt) > 128 {
		return false
	}
	for _, r := range attempt {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			continue
		}
		return false
	}
	return true
}

func (s *Server) handleTerminalActivity(w http.ResponseWriter, r *http.Request) {
	if !s.terminalGuard(w, r, 8<<10) {
		return
	}
	var req struct {
		Session string `json:"session"`
		Attempt string `json:"attempt"`
	}
	if !handleDecodeJSON(w, r, &req) {
		return
	}
	if !validTerminalAttempt(req.Attempt) || !s.ttyd.hasActiveAttempt(req.Session, req.Attempt) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "terminal frame is not active"})
		return
	}
	store, err := session.LoadSessions()
	if err != nil {
		logWebError("load sessions for activity: %v", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to load sessions"})
		return
	}
	if _, err := store.MarkActive(req.Session, time.Now()); err != nil {
		if errors.Is(err, session.ErrSessionNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "session not found"})
			return
		}
		logWebError("mark session %q active: %v", req.Session, err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to record activity"})
		return
	}
	invalidateSessionListCache()
	writeJSON(w, http.StatusOK, map[string]bool{"recorded": true})
}

func (s *Server) handleTerminalActivityReceipt(w http.ResponseWriter, r *http.Request) {
	if !s.terminalGuard(w, r, 8<<10) {
		return
	}
	var req struct {
		Session string `json:"session"`
		Attempt string `json:"attempt"`
	}
	if !handleDecodeJSON(w, r, &req) {
		return
	}
	if !validTerminalAttempt(req.Attempt) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "terminal frame is not active"})
		return
	}
	receipt, ok := s.ttyd.issueActivityReceipt(req.Session, req.Attempt, time.Now())
	if !ok {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "terminal frame is not active"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"receipt": receipt})
}

func (s *Server) handleSessionActivity(w http.ResponseWriter, r *http.Request) {
	if !s.terminalGuard(w, r, 8<<10) {
		return
	}
	var req struct {
		Session string `json:"session"`
		Receipt string `json:"receipt"`
	}
	if !handleDecodeJSON(w, r, &req) {
		return
	}
	now := time.Now()
	issued, ok := s.ttyd.reserveActivityReceipt(req.Session, req.Receipt, now)
	if !ok {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "terminal activity receipt is invalid or expired"})
		return
	}
	store, err := session.LoadSessions()
	if err != nil {
		s.ttyd.restoreActivityReceipt(req.Receipt, issued, time.Now())
		logWebError("load sessions for activity: %v", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to load sessions"})
		return
	}
	if _, err := store.MarkActive(req.Session, time.Now()); err != nil {
		if errors.Is(err, session.ErrSessionNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "session not found"})
			return
		}
		s.ttyd.restoreActivityReceipt(req.Receipt, issued, time.Now())
		logWebError("mark session %q active: %v", req.Session, err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to record activity"})
		return
	}
	invalidateSessionListCache()
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleTerminalSendInput(w http.ResponseWriter, r *http.Request) {
	if !s.terminalGuard(w, r, terminalSendInputMaxBytes+1024) {
		return
	}
	var req struct {
		Session string `json:"session"`
		Text    string `json:"text"`
		Submit  bool   `json:"submit"`
		Mode    string `json:"mode"`
	}
	if !handleDecodeJSON(w, r, &req) {
		return
	}
	if err := s.terminal.SendInput(req.Session, terminalInput{Text: req.Text, Submit: req.Submit, Mode: req.Mode}); err != nil {
		writeTerminalError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// logWebError writes a timestamped error to ~/.devx/web.log for debugging
// issues that occur in the web server goroutine (whose stderr the TUI captures).
func logWebError(format string, args ...any) {
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	dir := home + "/.devx"
	if err := os.MkdirAll(dir, 0755); err != nil {
		return
	}
	f, err := os.OpenFile(dir+"/web.log", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, time.Now().Format(time.RFC3339)+" web: "+format+"\n", args...)
}
