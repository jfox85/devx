package web

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log"
	"mime"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jfox85/devx/ask"
	"github.com/jfox85/devx/caddy"
	"github.com/jfox85/devx/cloudflare"
	"github.com/jfox85/devx/config"
	"github.com/jfox85/devx/internal/directory"
	"github.com/jfox85/devx/internal/reporter"
	"github.com/jfox85/devx/session"
	"github.com/jfox85/devx/web/imagepolicy"
	"github.com/spf13/viper"
)

func registerAPIRoutes(mux *http.ServeMux) {
	registerAPIRoutesWithHub(mux, nil)
}

func registerAPIRoutesWithHub(mux *http.ServeMux, hub *sseHub) {
	registerPiChatRoutes(mux)
	mux.HandleFunc("GET /api/agent-library/file", handleLibraryFile)
	mux.HandleFunc("GET /api/health", handleHealth)
	mux.HandleFunc("GET /api/dictation/live", handleDictation)
	mux.HandleFunc("POST /api/login", handleLogin)
	mux.HandleFunc("GET /api/sessions", handleListSessions)
	mux.HandleFunc("GET /api/sessions/stale", handleStaleSessions)
	mux.HandleFunc("POST /api/sessions", handleCreateSession)
	mux.HandleFunc("GET /api/sessions/create-status", handleSessionCreateStatus)
	mux.HandleFunc("GET /api/sessions/start-status", handleStartStatus)
	mux.HandleFunc("DELETE /api/sessions", handleDeleteSession)
	mux.HandleFunc("DELETE /api/sessions/stale-clean", handleDeleteStaleCleanSessions)
	// Session name passed as query param (?name=...) to avoid path-segment
	// splitting on session names that contain slashes.
	mux.HandleFunc("GET /api/windows", handleListWindows)
	mux.HandleFunc("GET /api/active-pane", handleActivePane)
	mux.HandleFunc("GET /api/pane-content", handlePaneContent)
	mux.HandleFunc("GET /api/pane-content.txt", handlePaneContentText)
	mux.HandleFunc("GET /api/pane-content/view", handlePaneContentView)
	mux.HandleFunc("GET /api/projects", handleListProjects)
	mux.HandleFunc("POST /api/projects/prefetch", handlePrefetchProject)
	mux.HandleFunc("POST /api/projects/guess", handleGuessProject)
	mux.HandleFunc("GET /api/projects/tidy", handleTidyPlan)
	mux.HandleFunc("POST /api/projects/tidy", handleTidy)
	mux.HandleFunc("GET /api/asks/pending", handleAskPending)
	mux.HandleFunc("POST /api/switch-window", func(w http.ResponseWriter, r *http.Request) {
		handleSwitchWindowWithHub(w, r, hub)
	})
	mux.HandleFunc("POST /api/send-keys", handleSendKeys)
	mux.HandleFunc("POST /api/refresh", handleRefreshTerminal)
	mux.HandleFunc("POST /api/upload-image", handleUploadImage)
	mux.HandleFunc("POST /api/sessions/rename", handleRenameSession)
	mux.HandleFunc("GET /api/sessions/review", handleGetSessionReview)
	mux.HandleFunc("POST /api/sessions/review", handleReviewSession)
	mux.HandleFunc("POST /api/sessions/reviewed", handleMarkSessionReviewed)
	mux.HandleFunc("POST /api/sessions/pin", handlePinSession)
	mux.HandleFunc("DELETE /api/sessions/pin", handlePinSession)
	mux.HandleFunc("POST /api/sessions/done", handleDoneSession)
	mux.HandleFunc("DELETE /api/sessions/done", handleDoneSession)
	mux.HandleFunc("POST /api/sessions/seen", handleSeenSession)
	mux.HandleFunc("POST /api/sessions/dismiss", handleDismissSession)
	mux.HandleFunc("POST /api/sessions/keep", handleKeepSession)
	mux.HandleFunc("GET /api/models", handleListModels)
	mux.HandleFunc("GET /api/sessions/repair", handleRepairSession)
	mux.HandleFunc("POST /api/sessions/repair", handleRepairSession)
	mux.HandleFunc("POST /api/sessions/auto-done", handleAutoDone)
	mux.HandleFunc("DELETE /api/sessions/auto-done", handleAutoDone)
	mux.HandleFunc("POST /api/sessions/auto-resume", handleAutoResume)
	mux.HandleFunc("DELETE /api/sessions/auto-resume", handleAutoResume)
	mux.HandleFunc("POST /api/sessions/snooze", handleSnoozeSession)
	mux.HandleFunc("DELETE /api/sessions/snooze", handleSnoozeSession)
	mux.HandleFunc("POST /api/sessions/undo", handleUndoSession)
	mux.HandleFunc("GET /api/gatepost/logs", handleGatepostLogsRedirect)
	// Reverse-proxy the per-session Gatepost Logs UI so it is reachable wherever
	// the devx web UI is (Caddy / Cloudflare tunnel), with the token injected
	// server-side. Catch-all so branch-style session names (with slashes) work.
	mux.HandleFunc(gatepostLogsPathPrefix, handleGatepostLogsProxy)
	// Serve uploaded files — auth enforced via /uploads/ prefix in authMiddleware.
	mux.HandleFunc("GET /uploads/", handleServeUpload)
}

var execTmuxOutput = func(args ...string) ([]byte, error) {
	return exec.Command("tmux", args...).Output()
}

var execTmuxRun = func(args ...string) error {
	return exec.Command("tmux", args...).Run()
}

var markSessionReviewed = session.MarkReviewed

const sessionListCacheTTL = 10 * time.Second
const fullStaleScanCacheTTL = 30 * time.Second

var sessionListCache = struct {
	sync.Mutex
	key     string
	expires time.Time
	payload map[string]any
}{}

var fullStaleScanCache = struct {
	sync.Mutex
	key     string
	expires time.Time
	payload map[string]any
}{}

func getCachedSessionList(key string) (map[string]any, bool) {
	sessionListCache.Lock()
	defer sessionListCache.Unlock()
	if key == sessionListCache.key && time.Now().Before(sessionListCache.expires) && sessionListCache.payload != nil {
		return sessionListCache.payload, true
	}
	return nil, false
}

func setCachedSessionList(key string, payload map[string]any) {
	sessionListCache.Lock()
	defer sessionListCache.Unlock()
	sessionListCache.key = key
	sessionListCache.payload = payload
	sessionListCache.expires = time.Now().Add(sessionListCacheTTL)
}

func invalidateSessionListCache() {
	sessionListCache.Lock()
	sessionListCache.key = ""
	sessionListCache.expires = time.Time{}
	sessionListCache.payload = nil
	sessionListCache.Unlock()

	fullStaleScanCache.Lock()
	fullStaleScanCache.key = ""
	fullStaleScanCache.expires = time.Time{}
	fullStaleScanCache.payload = nil
	fullStaleScanCache.Unlock()

	invalidatePiChatSessionsCache()
}

func getCachedFullStaleScan(key string) (map[string]any, bool) {
	fullStaleScanCache.Lock()
	defer fullStaleScanCache.Unlock()
	if key == fullStaleScanCache.key && time.Now().Before(fullStaleScanCache.expires) && fullStaleScanCache.payload != nil {
		return fullStaleScanCache.payload, true
	}
	return nil, false
}

func computeCachedFullStaleScan(key string, compute func() (map[string]any, error)) (map[string]any, error) {
	fullStaleScanCache.Lock()
	defer fullStaleScanCache.Unlock()
	if key == fullStaleScanCache.key && time.Now().Before(fullStaleScanCache.expires) && fullStaleScanCache.payload != nil {
		return fullStaleScanCache.payload, nil
	}
	payload, err := compute()
	if err != nil {
		return nil, err
	}
	fullStaleScanCache.key = key
	fullStaleScanCache.payload = payload
	fullStaleScanCache.expires = time.Now().Add(fullStaleScanCacheTTL)
	return payload, nil
}

var paneContentViewTmpl = template.Must(template.New("pane-content-view").Parse(`<!doctype html>
<html>
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1, viewport-fit=cover">
  <title>devx pane output</title>
  <style>
    body{margin:0;background:#020617;color:#e5eefc;font-family:ui-monospace,SFMono-Regular,Menlo,monospace}
    header{position:sticky;top:0;background:#0f172a;border-bottom:1px solid #1e293b;padding:12px 14px}
    h1{margin:0;font-size:18px}
    p{margin:4px 0 0;color:#94a3b8;font-size:12px}
    pre{margin:0;padding:14px;font-size:14px;line-height:1.45;white-space:pre;overflow:auto;-webkit-overflow-scrolling:touch}
  </style>
</head>
<body>
  <header>
    <h1>Full Output</h1>
    <p>Session: {{.Name}} · Target: {{.Target}}</p>
  </header>
  <pre id="pane-output">{{.Content}}</pre>
  <script>(function(){function scrollToBottom(){window.scrollTo(0, document.documentElement.scrollHeight || document.body.scrollHeight);}if(document.readyState==='complete'){scrollToBottom();}else{window.addEventListener('load', scrollToBottom, {once:true});}requestAnimationFrame(scrollToBottom);setTimeout(scrollToBottom, 50);})();</script>
</body>
</html>`))

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v) // cannot change status after WriteHeader
}

func handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

type loginRequest struct {
	Token string `json:"token"`
}

// handleSettings reports usage_enabled from the server's actual configured
// state (s.usageOpts, set by ConfigureUsage), not by independently re-reading
// viper: the two could otherwise disagree, e.g. after ConfigureUsage rejected
// a bad Redline URL and left usage disabled while viper still says enabled.
func (s *Server) settingsPayload() map[string]any {
	defaultTarget := viper.GetString("target")
	if defaultTarget == "" {
		defaultTarget = "host"
	}
	agents := []map[string]any{}
	for _, agent := range config.SortedAgents() {
		agents = append(agents, map[string]any{"name": agent.Name, "label": agent.Label, "command": agent.Command, "yolo": agent.YoloCommand != ""})
	}
	defaultAgent := config.ResolveAgentName("", "")
	if config.Agents()[defaultAgent].Command == "" {
		defaultAgent = config.DefaultAgentName
	}
	settings := map[string]any{
		"artifact_trigger_key":   viper.GetString("artifact_trigger_key"),
		"default_session_target": defaultTarget,
		"agents":                 agents,
		"default_agent":          defaultAgent,
		"dictation_enabled":      dictationKey() != "",
		"project_guess_enabled":  projectGuessKey() != "",
		"usage_enabled":          s.usageEnabled(),
		"usage_dashboard_url":    s.usageDashboardURL(),
	}
	if s.Worker != nil {
		settings["worker_id"] = s.Worker.ID()
		settings["directory_enabled"] = s.Worker.CanView()
	}
	return settings
}

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	writeJSONWithETag(w, r, http.StatusOK, s.settingsPayload())
}

// directoryPage reads one page of the directory without the offline sessions
// the owner removed from this machine's list.
func (s *Server) directoryPage(ctx context.Context, cursor string) (directory.Page, error) {
	page, err := s.Worker.Page(ctx, cursor)
	if err != nil {
		return page, err
	}
	removed, err := config.LoadRemovedRemote()
	if err != nil {
		// Showing too much is better than losing the directory.
		log.Printf("removed sessions: %v", err)
	}
	kept := page.Sessions[:0]
	for _, row := range page.Sessions {
		// A worker that reported again after the removal is back in use.
		if seen, ok := removed[row.ID]; ok && !row.Online && !row.LastSeen.After(seen) {
			continue
		}
		kept = append(kept, row)
	}
	page.Sessions = kept
	return page, nil
}

func (s *Server) handleDirectory(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	page, err := s.directoryPage(r.Context(), r.URL.Query().Get("cursor"))
	if err != nil {
		http.Error(w, "directory unavailable", http.StatusBadGateway)
		return
	}
	writeJSON(w, 200, page)
}

// handleDirectoryRemove drops offline sessions of other workers from this
// machine's list. The worker, its VM and any snapshot are left alone.
func (s *Server) handleDirectoryRemove(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Sessions map[string]time.Time `json:"sessions"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body) != nil || len(body.Sessions) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid sessions"})
		return
	}
	for id, seen := range body.Sessions {
		worker, sid, ok := strings.Cut(id, "~")
		if !ok || seen.IsZero() || !directory.ValidID.MatchString(worker) || !directory.ValidID.MatchString(sid) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid sessions"})
			return
		}
	}
	if err := config.RemoveRemote(body.Sessions); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func pendingAsksPayload() ([]*ask.Request, error) {
	reqs, err := ask.NewStore().Pending()
	if err != nil {
		return nil, err
	}
	if reqs == nil {
		reqs = []*ask.Request{}
	}
	return reqs, nil
}

func handleAskPending(w http.ResponseWriter, r *http.Request) {
	reqs, err := pendingAsksPayload()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSONWithETag(w, r, http.StatusOK, map[string]any{"requests": reqs})
}

type askActionRequest struct {
	ID     string `json:"id"`
	Always bool   `json:"always"`
}

func (s *Server) broadcastPendingAsks() {
	s.askBroadcastMu.Lock()
	defer s.askBroadcastMu.Unlock()
	reqs, err := pendingAsksPayload()
	if err != nil {
		return
	}
	payload, _ := json.Marshal(map[string]any{"requests": reqs})
	s.hub.broadcastEvent("ask", string(payload))
}

func (s *Server) handleAskNotify(w http.ResponseWriter, r *http.Request) {
	s.broadcastPendingAsks()
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleAskApprove(w http.ResponseWriter, r *http.Request) {
	var body askActionRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.ID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "id is required"})
		return
	}
	store := ask.NewStore()
	var req *ask.Request
	var err error
	if body.Always {
		req, err = store.ApproveAlwaysAndExecute(context.Background(), body.ID, ask.Policy{})
	} else {
		req, err = store.ApproveAndExecute(context.Background(), body.ID, ask.Policy{})
	}
	s.broadcastPendingAsks()
	if err != nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, req)
}

func (s *Server) handleAskDeny(w http.ResponseWriter, r *http.Request) {
	var body askActionRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.ID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "id is required"})
		return
	}
	store := ask.NewStore()
	req, err := store.Deny(body.ID)
	s.broadcastPendingAsks()
	if err != nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, req)
}

func defaultStaleDays() int {
	days := viper.GetInt("stale_sessions.threshold_days")
	if days <= 0 || days > session.MaxStaleThresholdDays {
		days = 14
	}
	return days
}

func parseStaleDays(raw string) (int, error) {
	if raw == "" {
		return defaultStaleDays(), nil
	}
	days, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("days must be a positive integer")
	}
	if _, err := session.StaleThresholdDuration(days); err != nil {
		return 0, err
	}
	return days, nil
}

func webStaleThreshold(days int) (time.Duration, error) {
	if days <= 0 {
		days = defaultStaleDays()
	}
	return session.StaleThresholdDuration(days)
}

func handleLogin(w http.ResponseWriter, r *http.Request) {
	var req loginRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}

	expectedToken := viper.GetString("web_secret_token")
	if expectedToken == "" {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "web auth is not configured"})
		return
	}
	if req.Token == "" || subtle.ConstantTimeCompare([]byte(req.Token), []byte(expectedToken)) != 1 {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid token"})
		return
	}

	http.SetCookie(w, &http.Cookie{
		Name:     "devx_token",
		Value:    req.Token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		// Secure when the login arrived over HTTPS (direct TLS, or via a trusted
		// proxy that set X-Forwarded-Proto). Plain-HTTP localhost logins still
		// work: browsers permit httpOnly cookies on localhost without Secure.
		Secure: requestIsHTTPS(r),
		MaxAge: 30 * 24 * 60 * 60, // 30 days — survive browser restarts
	})
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// sessionResponse is the JSON shape returned for each session.
type gatepostResponse struct {
	Enabled             bool     `json:"enabled"`
	Runtime             string   `json:"runtime,omitempty"`
	LogsURL             string   `json:"logs_url,omitempty"`
	Bypass              bool     `json:"bypass,omitempty"`
	ProviderMode        string   `json:"provider_mode,omitempty"`
	RegisteredProviders []string `json:"registered_providers,omitempty"`
	ProviderWarnings    []string `json:"provider_warnings,omitempty"`
}

type sessionResponse struct {
	InstanceID          string                       `json:"instance_id,omitempty"`
	Name                string                       `json:"name"`
	DisplayName         string                       `json:"display_name,omitempty"`
	Branch              string                       `json:"branch"`
	ProjectAlias        string                       `json:"project_alias,omitempty"`
	Ports               map[string]int               `json:"ports"`
	Routes              map[string]string            `json:"routes"`
	ExternalRoutes      map[string]string            `json:"external_routes,omitempty"`
	LocalOnly           bool                         `json:"local_only,omitempty"`
	TargetType          string                       `json:"target_type"`
	AttentionFlag       bool                         `json:"attention_flag"`
	AttentionKind       string                       `json:"attention_kind,omitempty"`
	AttentionReason     string                       `json:"attention_reason,omitempty"`
	AttentionAt         *time.Time                   `json:"attention_at,omitempty"`
	AttentionSeen       bool                         `json:"attention_seen,omitempty"`
	WorkingSince        *time.Time                   `json:"working_since,omitempty"`
	DoneAt              *time.Time                   `json:"done_at,omitempty"`
	DoneReason          string                       `json:"done_reason,omitempty"`
	AutoDone            bool                         `json:"auto_done"`
	SnoozedUntil        *time.Time                   `json:"snoozed_until,omitempty"`
	QuotaResumeAt       *time.Time                   `json:"quota_resume_at,omitempty"`
	AutoResume          bool                         `json:"auto_resume"`
	AgentCreated        bool                         `json:"agent_created,omitempty"`
	HandoffFrom         string                       `json:"handoff_from,omitempty"`
	Pinned              bool                         `json:"pinned"`
	ActivityAt          *time.Time                   `json:"activity_at,omitempty"`
	LastOpenedAt        *time.Time                   `json:"last_opened_at,omitempty"`
	ArtifactCount       int                          `json:"artifact_count"`
	FocusedArtifactID   string                       `json:"focused_artifact_id,omitempty"`
	UnseenArtifactCount int                          `json:"unseen_artifact_count,omitempty"`
	Gatepost            *gatepostResponse            `json:"gatepost,omitempty"`
	Stale               session.StaleStatus          `json:"stale"`
	Status              session.SessionStatusSummary `json:"status"`
}

func buildSessionResponse(sess *session.Session) sessionResponse {
	count, focused, unseen := artifactCountAndFocus(sess)
	return buildSessionResponseWithArtifacts(sess, count, focused, unseen)
}

func buildSessionResponseWithArtifacts(sess *session.Session, artifactCount int, focusedArtifactID string, unseenArtifactCount int) sessionResponse {
	externalDomain := viper.GetString("external_domain")
	externalRoutes := make(map[string]string)
	if externalDomain != "" && !sess.IsLocalOnly() {
		// Prefer tunnel URLs for every service the UI can display. Some older
		// sessions have stored Caddy routes whose service labels are not present
		// in Ports (or vice versa), so derive external hostnames from both sets.
		for svc := range sess.Routes {
			h := caddy.BuildExternalHostname(sess.Name, svc, sess.ProjectAlias, externalDomain)
			if h != "" {
				externalRoutes[svc] = h
			}
		}
		for svc := range sess.Ports {
			h := caddy.BuildExternalHostname(sess.Name, svc, sess.ProjectAlias, externalDomain)
			if h != "" {
				externalRoutes[svc] = h
			}
		}
	}
	var activityAt *time.Time
	if activity, ok := sess.ActivityAt(); ok {
		activityAt = &activity
	}
	var lastOpenedAt *time.Time
	if !sess.LastAttached.IsZero() {
		lastOpened := sess.LastAttached
		lastOpenedAt = &lastOpened
	}
	var gatepost *gatepostResponse
	if sess.Target.Gatepost.Enabled {
		logsURL := ""
		if sess.Target.Gatepost.LogsURL != "" {
			// Point at the same-origin reverse proxy so the Logs UI works through
			// Caddy / the Cloudflare tunnel and on other devices.
			logsURL = gatepostLogsProxyURL(sess.Name)
		}
		gatepost = &gatepostResponse{Enabled: true, Runtime: sess.Target.Gatepost.Runtime, LogsURL: logsURL, Bypass: sess.Target.Gatepost.Bypass, ProviderMode: sess.Target.Gatepost.ProviderMode, RegisteredProviders: sess.Target.Gatepost.RegisteredProviders, ProviderWarnings: sess.Target.Gatepost.ProviderWarnings}
	}
	return sessionResponse{
		Name:                sess.Name,
		DisplayName:         sess.DisplayName,
		Branch:              sess.Branch,
		ProjectAlias:        sess.ProjectAlias,
		Ports:               sessionPortsForResponse(sess),
		Routes:              sessionRoutesForResponse(sess),
		ExternalRoutes:      externalRoutes,
		LocalOnly:           sess.IsLocalOnly(),
		TargetType:          sess.TargetType(),
		AttentionFlag:       sess.AttentionFlag,
		AttentionKind:       sess.EffectiveAttentionKind(),
		AttentionReason:     attentionReasonForResponse(sess),
		AttentionAt:         timePtr(attentionTimeForResponse(sess)),
		AttentionSeen:       sess.AttentionSeen(),
		WorkingSince:        timePtr(sess.EffectiveWorkingSince()),
		DoneAt:              timePtr(sess.EffectiveDoneAt()),
		DoneReason:          doneReason(sess),
		AutoDone:            sess.AutoDone != session.AutoDoneNever,
		SnoozedUntil:        snoozePtr(sess, time.Now()),
		QuotaResumeAt:       quotaResumePtr(sess, time.Now()),
		AutoResume:          sess.AutoResume != session.AutoResumeNever,
		AgentCreated:        sess.IsLocalOnly(),
		HandoffFrom:         sess.HandoffFrom,
		Pinned:              sess.Pinned,
		ActivityAt:          activityAt,
		LastOpenedAt:        lastOpenedAt,
		ArtifactCount:       artifactCount,
		FocusedArtifactID:   focusedArtifactID,
		UnseenArtifactCount: unseenArtifactCount,
		Gatepost:            gatepost,
	}
}

// snoozePtr reports a snooze only while it is in force, so the client never
// has to compare it with its own clock to decide whether a session is hidden.
func snoozePtr(sess *session.Session, now time.Time) *time.Time {
	if !sess.SnoozedAt(now) {
		return nil
	}
	return timePtr(sess.SnoozedUntil)
}

func timePtr(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

func attentionReasonForResponse(sess *session.Session) string {
	if !sess.AttentionFlag {
		return ""
	}
	return sess.AttentionReason
}

func attentionTimeForResponse(sess *session.Session) time.Time {
	if !sess.AttentionFlag {
		return time.Time{}
	}
	return sess.AttentionTime
}

func handleGatepostLogsRedirect(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("session")
	if name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "session query param required"})
		return
	}
	store, err := session.LoadSessions()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	sess, ok := store.GetSession(name)
	if !ok || !sess.Target.Gatepost.Enabled || sess.Target.Gatepost.LogsURL == "" {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "gatepost logs not found"})
		return
	}
	// Redirect to the same-origin reverse proxy. This keeps the Logs UI
	// reachable through Caddy / the Cloudflare tunnel (and on other devices)
	// without publishing the per-session logs port or leaking the access token
	// into the browser URL — the proxy injects the token server-side.
	http.Redirect(w, r, gatepostLogsProxyURL(sess.Name), http.StatusFound)
}

type staleSummaryCounts struct {
	ThresholdDays int `json:"threshold_days"`
	Total         int `json:"total"`
	Active        int `json:"active"`
	Clean         int `json:"clean"`
	NeedsReview   int `json:"needs_review"`
	Broken        int `json:"broken"`
}

func buildSessionListPayload() (map[string]any, int, error) {
	cacheKey := os.Getenv("HOME") + "|" + session.SessionsMetadataFingerprint() + "|" + strconv.Itoa(defaultStaleDays())
	if payload, ok := getCachedSessionList(cacheKey); ok {
		return payload, http.StatusOK, nil
	}

	store, err := session.LoadSessions()
	if err != nil {
		return nil, http.StatusInternalServerError, err
	}

	threshold, err := webStaleThreshold(defaultStaleDays())
	if err != nil {
		return nil, http.StatusBadRequest, err
	}
	summary := session.AnalyzeStaleSessionsWithOptions(store, session.FastStaleAnalysisOptions(threshold))
	staleByName := make(map[string]session.StaleStatus, len(summary.Statuses))
	for _, status := range summary.Statuses {
		staleByName[status.SessionName] = status
	}

	// Read all artifact manifests concurrently under one shared deadline, so a
	// few unreadable worktrees cost at most listManifestTimeout in total.
	reads := prefetchManifests(store.Sessions)
	deadline := time.Now().Add(listManifestTimeout)
	sessions := make([]sessionResponse, 0, len(store.Sessions))
	for name, sess := range store.Sessions {
		count, focused, unseen := artifactCountAndFocusFrom(sess, reads[name], deadline)
		resp := buildSessionResponseWithArtifacts(sess, count, focused, unseen)
		resp.InstanceID = reporter.SessionID(sess)
		resp.Stale = staleByName[sess.Name]
		resp.Status = session.DeriveSessionStatus(sess, resp.Stale, resp.ArtifactCount, resp.UnseenArtifactCount)
		sessions = append(sessions, resp)
	}
	sort.Slice(sessions, func(i, j int) bool { return sessions[i].Name < sessions[j].Name })
	counts := staleSummaryCounts{
		ThresholdDays: summary.ThresholdDays,
		Total:         summary.Total,
		Active:        summary.Active,
		Clean:         summary.Clean,
		NeedsReview:   summary.NeedsReview,
		Broken:        summary.Broken,
	}
	payload := map[string]any{"sessions": sessions, "stale_summary": counts}
	setCachedSessionList(cacheKey, payload)
	return payload, http.StatusOK, nil
}

func handleListSessions(w http.ResponseWriter, r *http.Request) {
	payload, status, err := buildSessionListPayload()
	if err != nil {
		writeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	writeJSONWithETag(w, r, status, payload)
}

func handleStaleSessions(w http.ResponseWriter, r *http.Request) {
	days, err := parseStaleDays(r.URL.Query().Get("days"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	threshold, err := webStaleThreshold(days)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	cacheKey := os.Getenv("HOME") + "|" + session.SessionsMetadataFingerprint() + "|" + strconv.Itoa(days)
	if payload, ok := getCachedFullStaleScan(cacheKey); ok {
		writeJSON(w, http.StatusOK, payload)
		return
	}
	payload, err := computeCachedFullStaleScan(cacheKey, func() (map[string]any, error) {
		store, err := session.LoadSessions()
		if err != nil {
			return nil, err
		}
		summary := session.AnalyzeStaleSessionsWithOptions(store, session.CleanupStaleAnalysisOptions(threshold))
		// Surface any previously-persisted review so the panel can show prior
		// results, but do not auto-run reviews here: reviews are explicit,
		// user-triggered actions in the panel.
		for i := range summary.Statuses {
			status := &summary.Statuses[i]
			if sess, ok := store.GetSession(status.SessionName); ok && sess.Review != nil {
				status.CleanupReview = sess.Review
			}
		}
		return map[string]any{"stale_summary": summary}, nil
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, payload)
}

type createSessionRequest struct {
	Name    string `json:"name"`
	Project string `json:"project"`
	Target  string `json:"target"`
	Agent   string `json:"agent"`
	Yolo    bool   `json:"yolo"`
	Model   string `json:"model"`
	Effort  string `json:"effort"`
	// NewBranchOnly makes the create fail rather than reuse an existing
	// branch or worktree. Set by the server for names it picked itself.
	NewBranchOnly bool `json:"-"`
}

func isValidSessionTarget(target string) bool {
	switch target {
	case "", "host", "docker", "gatepost":
		return true
	default:
		return false
	}
}

// sessionCreateJobs tracks in-progress async session creations.
var sessionCreateJobs sync.Map // name -> *sessionCreateJob

type sessionCreateJob struct {
	Name      string
	Done      chan struct{}
	Err       error
	mu        sync.Mutex
	Messages  []string // progress lines from stdout
	StartedAt time.Time
}

// failed reports whether the job has finished with an error. Err is written
// before Done is closed, so it is only read once Done is closed.
func (j *sessionCreateJob) failed() bool {
	select {
	case <-j.Done:
		return j.Err != nil
	default:
		return false
	}
}

// createErrorMessage strips the "exit status N: " prefix for a cleaner message.
func createErrorMessage(err error) string {
	msg := err.Error()
	if i := strings.Index(msg, ": "); i >= 0 && strings.HasPrefix(msg, "exit status") {
		msg = msg[i+2:]
	}
	return msg
}

func handleCreateSession(w http.ResponseWriter, r *http.Request) {
	var req createSessionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	if req.Name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name is required"})
		return
	}
	if !session.IsValidSessionName(req.Name) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid session name"})
		return
	}
	if !isValidSessionTarget(req.Target) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid session target"})
		return
	}
	if req.Agent != "" {
		if _, _, err := config.AgentCommand(req.Agent, req.Yolo); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
	}

	if !checkStartModel(w, &req.Model, &req.Agent, req.Project) || !checkStartEffort(w, &req.Effort, req.Model, req.Agent) {
		return
	}
	if !startSessionCreateJob(req, "", nil) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "session creation already in progress"})
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"name": req.Name, "status": "creating"})
}

// startSessionCreateJob creates a session in the background so long-running
// targets (e.g. Gatepost Docker) don't time out the HTTP connection. It
// reports false when a creation with this name is already running. after, if
// set, runs once creation has finished, with its error.
func startSessionCreateJob(req createSessionRequest, displayName string, after func(error)) bool {
	job := &sessionCreateJob{Name: req.Name, Done: make(chan struct{}), StartedAt: time.Now()}
	if existing, loaded := sessionCreateJobs.LoadOrStore(req.Name, job); loaded {
		// Allow a retry when the previous job failed, or is stale (>6 min,
		// covers the 5 min timeout + 60s buffer). The swap fails if another
		// request replaced it first, and that request then owns the name.
		old := existing.(*sessionCreateJob)
		if !old.failed() && time.Since(old.StartedAt) < 6*time.Minute {
			return false
		}
		if !sessionCreateJobs.CompareAndSwap(req.Name, old, job) {
			return false
		}
	}
	args := []string{"session", "create", "--no-tmux", "--skip-route-sync"}
	if displayName != "" {
		// One argument, so a title that starts with a dash is never read as a flag.
		args = append(args, "--display-name="+displayName)
	}
	if req.Project != "" {
		args = append(args, "--project", req.Project)
	}
	if req.Target != "" {
		args = append(args, "--target", req.Target)
	}
	if req.Agent != "" {
		args = append(args, "--agent", req.Agent)
	}
	if req.Yolo {
		args = append(args, "--yolo")
	}
	if req.Model != "" {
		args = append(args, "--model="+req.Model)
	}
	if req.Effort != "" {
		args = append(args, "--effort="+req.Effort)
	}
	if req.NewBranchOnly {
		args = append(args, "--new-branch-only")
	}
	args = append(args, "--", req.Name)
	go func() {
		job.Err = runSessionCreate(args, func(line string) {
			job.mu.Lock()
			if len(job.Messages) < 50 { // cap to avoid unbounded growth
				job.Messages = append(job.Messages, line)
			}
			job.mu.Unlock()
		})
		close(job.Done)
		// Keep job in map for 60s after completion so the status endpoint can
		// return the error to the browser even if it polls slightly late.
		time.AfterFunc(60*time.Second, func() { sessionCreateJobs.CompareAndDelete(req.Name, job) })
		if job.Err == nil {
			scheduleAsyncRouteSync()
		}
		if after != nil {
			after(job.Err)
		}
	}()
	return true
}

// scheduleAsyncRouteSync is a test seam; in production it triggers a coalesced
// background Caddy + Cloudflare route sync so session creation and tmux/agent
// launch do not block on reverse-proxy reloads.
var scheduleAsyncRouteSync = triggerAsyncRouteSync

var asyncRouteSyncState struct {
	mu      sync.Mutex
	running bool
	pending bool
}

func triggerAsyncRouteSync() {
	asyncRouteSyncState.mu.Lock()
	if asyncRouteSyncState.running {
		asyncRouteSyncState.pending = true
		asyncRouteSyncState.mu.Unlock()
		return
	}
	asyncRouteSyncState.running = true
	asyncRouteSyncState.mu.Unlock()

	go func() {
		for {
			syncAllRoutesBackground()
			asyncRouteSyncState.mu.Lock()
			if !asyncRouteSyncState.pending {
				asyncRouteSyncState.running = false
				asyncRouteSyncState.mu.Unlock()
				return
			}
			asyncRouteSyncState.pending = false
			asyncRouteSyncState.mu.Unlock()
		}
	}()
}

func syncAllRoutesBackground() {
	store, err := session.LoadSessions()
	if err != nil {
		logWebError("async route sync: load sessions: %v", err)
		return
	}
	registry, err := config.LoadProjectRegistry()
	if err != nil {
		logWebError("async route sync: load project registry: %v", err)
		return
	}
	infos := make(map[string]*caddy.SessionInfo, len(store.Sessions))
	for name, sess := range store.Sessions {
		info := &caddy.SessionInfo{
			Name:      name,
			Ports:     sess.Ports,
			LocalOnly: sess.IsLocalOnly(),
		}
		for alias, project := range registry.Projects {
			if sess.ProjectPath == project.Path {
				info.ProjectAlias = alias
				break
			}
		}
		infos[name] = info
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		if err := caddy.SyncRoutes(infos); err != nil {
			logWebError("async route sync: caddy: %v", err)
		}
	}()
	domain := viper.GetString("external_domain")
	tunnelID := viper.GetString("cloudflare_tunnel_id")
	if domain != "" && tunnelID != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cfgPath := viper.GetString("cloudflare_tunnel_config")
			creds := viper.GetString("cloudflare_credentials_file")
			if err := cloudflare.SyncTunnel(infos, tunnelID, creds, domain, cfgPath); err != nil {
				logWebError("async route sync: cloudflare config: %v", err)
				return
			}
			if err := cloudflare.ReloadDaemon(cfgPath, tunnelID, cloudflare.DefaultPIDPath()); err != nil {
				logWebError("async route sync: cloudflare reload: %v", err)
			}
		}()
	}
	wg.Wait()
}

func handleSessionCreateStatus(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name query param required"})
		return
	}
	v, inProgress := sessionCreateJobs.Load(name)
	if inProgress {
		job := v.(*sessionCreateJob)
		select {
		case <-job.Done:
			// just finished — fall through to session lookup below
		default:
			job.mu.Lock()
			msgs := append([]string(nil), job.Messages...)
			job.mu.Unlock()
			writeJSON(w, http.StatusAccepted, map[string]interface{}{"name": name, "status": "creating", "messages": msgs})
			return
		}
	}
	// A create can fail after the session record is written (a later setup
	// step broke). Report the failure rather than a session that looks fine.
	if inProgress {
		if job := v.(*sessionCreateJob); job.Err != nil {
			invalidateSessionListCache()
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": createErrorMessage(job.Err)})
			return
		}
	}
	store, err := session.LoadSessions()
	if err != nil || store == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "session not found"})
		return
	}
	if sess, ok := store.Sessions[name]; ok {
		invalidateSessionListCache()
		writeJSON(w, http.StatusOK, buildSessionResponse(sess))
		return
	}
	writeJSON(w, http.StatusNotFound, map[string]string{"error": "session not found"})
}

func handleDeleteSession(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name query param required"})
		return
	}
	if !requireValidSession(w, name) {
		return
	}
	// Pass --force to skip the interactive y/N prompt. runSelf has no stdin
	// connected, so Scanln blocks forever without it.
	// Use -- to separate flags from the positional name argument.
	if err := runSelf("session", "rm", "--force", "--", name); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	invalidateSessionListCache()
	w.WriteHeader(http.StatusNoContent)
}

func handleDeleteStaleCleanSessions(w http.ResponseWriter, r *http.Request) {
	days, err := parseStaleDays(r.URL.Query().Get("days"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := runSelf("session", "prune", "--force", "--days", strconv.Itoa(days)); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	invalidateSessionListCache()
	w.WriteHeader(http.StatusNoContent)
}

func handleRenameSession(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name query param required"})
		return
	}
	if !requireValidSession(w, name) {
		return
	}
	displayName := r.URL.Query().Get("display_name")
	if displayName != "" && !session.IsValidDisplayName(displayName) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid display name"})
		return
	}
	args := []string{"session", "rename"}
	if displayName == "" {
		args = append(args, "--clear", "--", name)
	} else {
		args = append(args, "--", name, displayName)
	}
	if err := runSelf(args...); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	invalidateSessionListCache()
	w.WriteHeader(http.StatusNoContent)
}

type reviewSessionRequest struct {
	Base string `json:"base"`
}

func handleGetSessionReview(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name query param required"})
		return
	}
	if !requireValidSession(w, name) {
		return
	}
	// Only serve review details for a session that still exists, so an orphaned
	// details file cannot be returned for a deleted/unknown session name.
	store, err := session.LoadSessions()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if _, ok := store.GetSession(name); !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "session not found"})
		return
	}
	if review, err := session.LoadSessionReviewDetails(name); err == nil {
		writeJSON(w, http.StatusOK, review)
		return
	} else if !errors.Is(err, os.ErrNotExist) {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to load review details: " + err.Error()})
		return
	}
	writeJSON(w, http.StatusNotFound, map[string]string{"error": "review not found"})
}

func handleReviewSession(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name query param required"})
		return
	}
	if !requireValidSession(w, name) {
		return
	}
	var req reviewSessionRequest
	if r.Body != nil && r.Body != http.NoBody {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
			return
		}
	}

	store, err := session.LoadSessions()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	sess, ok := store.GetSession(name)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "session not found"})
		return
	}
	review, err := session.ReviewSession(sess, session.ReviewOptions{BaseBranch: req.Base})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	// Persist so the result survives reloads and appears in the next stale scan.
	// A successful response implies the review was durably stored, so a
	// persistence failure must surface as an error rather than a false success.
	if err := session.PersistSessionReview(name, review); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to persist review: " + err.Error()})
		return
	}
	invalidateSessionListCache()
	writeJSON(w, http.StatusOK, review)
}

func handleMarkSessionReviewed(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name query param required"})
		return
	}
	if !requireValidSession(w, name) {
		return
	}
	if err := markSessionReviewed(name, time.Now()); err != nil {
		if errors.Is(err, session.ErrSessionNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	invalidateSessionListCache()
	writeJSON(w, http.StatusOK, map[string]string{"status": "reviewed"})
}

func handlePinSession(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name query param required"})
		return
	}
	if !requireValidSession(w, name) {
		return
	}
	store, err := session.LoadSessions()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": fmt.Errorf("load sessions: %w", err).Error()})
		return
	}
	if err := store.SetPinned(name, r.Method == http.MethodPost); err != nil {
		err = fmt.Errorf("set pinned state: %w", err)
		if errors.Is(err, session.ErrSessionNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	invalidateSessionListCache()
	w.WriteHeader(http.StatusNoContent)
}

// handleDoneSession files a session as Done (POST) or reopens it (DELETE).
func handleDoneSession(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name query param required"})
		return
	}
	if !requireValidSession(w, name) {
		return
	}
	if r.Method == http.MethodPost {
		// Filing returns a token that takes it back; see session_undo.go.
		state, err := session.FileDone(name)
		if err != nil {
			writeSessionStateError(w, fmt.Errorf("set done state: %w", err))
			return
		}
		invalidateSessionListCache()
		if state.Changed {
			scheduleDoneCommand(name, state.DoneAt)
		}
		writeUndoOffer(w, offerUndo(name, undoDone, state))
		return
	}
	if err := session.SetDone(name, false); err != nil {
		writeSessionStateError(w, fmt.Errorf("set done state: %w", err))
		return
	}
	invalidateSessionListCache()
	w.WriteHeader(http.StatusNoContent)
}

// handleSeenSession records that the owner opened a flagged session. A
// question or permission request stays flagged; anything else is cleared.
func handleSeenSession(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name query param required"})
		return
	}
	if !requireValidSession(w, name) {
		return
	}
	stillFlagged, err := session.AcknowledgeAttention(name)
	if err != nil {
		writeSessionStateError(w, fmt.Errorf("mark session seen: %w", err))
		return
	}
	invalidateSessionListCache()
	writeJSON(w, http.StatusOK, map[string]bool{"still_flagged": stillFlagged})
}

func writeSessionStateError(w http.ResponseWriter, err error) {
	if errors.Is(err, session.ErrSessionNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
}

func (s *Server) handleFlagSession(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name query param required"})
		return
	}
	if !requireValidSession(w, name) {
		return
	}
	reason := r.URL.Query().Get("reason")
	if reason == "" {
		reason = "manual"
	}
	applied, err := session.FlagAttention(name, reason, "manual", "")
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	invalidateSessionListCache()
	// An open question is kept in place of a manual note; do not announce a
	// flag that was not recorded.
	payload, _ := json.Marshal(map[string]any{
		"session": name,
		"flagged": applied,
		"reason":  reason,
	})
	s.hub.broadcastEvent("flag", string(payload))
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleUnflagSession(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name query param required"})
		return
	}
	if !requireValidSession(w, name) {
		return
	}
	if err := session.ClearAttentionFlag(name); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	invalidateSessionListCache()
	payload, _ := json.Marshal(map[string]any{
		"session": name,
		"flagged": false,
	})
	s.hub.broadcastEvent("flag", string(payload))
	w.WriteHeader(http.StatusNoContent)
}

// handleFlagNotify broadcasts a flag SSE event without touching metadata.
// Used by the CLI after it has already written metadata via session.SetAttentionFlag.
func (s *Server) handleFlagNotify(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name query param required"})
		return
	}
	if !requireValidSession(w, name) {
		return
	}
	flaggedStr := r.URL.Query().Get("flagged")
	flagged := flaggedStr != "false"
	reason := r.URL.Query().Get("reason")
	if reason == "" && flagged {
		reason = "manual"
	}
	invalidateSessionListCache()
	payload, _ := json.Marshal(map[string]any{
		"session": name,
		"flagged": flagged,
		"reason":  reason,
	})
	s.hub.broadcastEvent("flag", string(payload))
	w.WriteHeader(http.StatusNoContent)
}

// resolveWebSession returns "<name>-web" if the web-grouped session exists,
// otherwise returns name. All web-facing tmux operations should target the
// web session so that active-window state and client sizes are correct for
// the browser viewport, not a terminal client that may be attached to the
// base session.
func resolveWebSession(name string) string {
	if execTmuxRun("has-session", "-t", "="+name+"-web") == nil {
		return name + "-web"
	}
	return name
}

func exactTmuxSessionTarget(name string) string {
	return "=" + resolveWebSession(name)
}

func exactTmuxWindowTarget(name, window string) string {
	return exactTmuxSessionTarget(name) + ":" + window
}

// requireValidSession validates that name is a legal devx session name and
// returns a 400 response if it is not. Returns true if the name is valid.
func requireValidSession(w http.ResponseWriter, name string) bool {
	if !session.IsValidSessionName(name) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid session name"})
		return false
	}
	return true
}

// windowInfo is the JSON shape for a single tmux window.
type windowInfo struct {
	Index  int    `json:"index"`
	Name   string `json:"name"`
	Active bool   `json:"active"`
}

type activePaneResponse struct {
	Pane int `json:"pane"`
}

type paneContentResponse struct {
	Content string `json:"content"`
	Target  string `json:"target"`
}

const paneCaptureLines = session.DefaultTmuxHistoryLimit

var errInvalidPane = errors.New("pane must be a numeric index")
var ansiEscapePattern = regexp.MustCompile(`\x1b(?:\[[0-9;?]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\)|[@-_])`)

func stripANSI(s string) string {
	return ansiEscapePattern.ReplaceAllString(s, "")
}

func paneCaptureTarget(name, pane string) (string, error) {
	target := exactTmuxSessionTarget(name)
	if pane == "" {
		return target + ":", nil
	}
	if _, err := strconv.Atoi(pane); err != nil {
		return "", errInvalidPane
	}
	return target + ":." + pane, nil
}

func capturePaneContent(name, pane string) (paneContentResponse, error) {
	target, err := paneCaptureTarget(name, pane)
	if err != nil {
		return paneContentResponse{}, err
	}

	out, err := execTmuxOutput("capture-pane", "-t", target, "-p", "-S", fmt.Sprintf("-%d", paneCaptureLines))
	if err != nil {
		return paneContentResponse{}, err
	}

	return paneContentResponse{
		Content: strings.TrimRight(stripANSI(string(out)), "\n"),
		Target:  target,
	}, nil
}

// handleListWindows returns the tmux windows for the session given by ?name=.
// The query-param approach avoids Go ServeMux splitting session names on "/".
//
// We query the web-grouped session (<name>-web) so that #{window_active}
// reflects the window currently visible in the browser, not the terminal
// client's current window.
func listSessionWindows(name string) []windowInfo {
	// Use tab as delimiter so window names that contain spaces are preserved.
	out, err := execTmuxOutput("list-windows", "-t", exactTmuxSessionTarget(name), "-F",
		"#{window_index}\t#{window_name}\t#{window_active}")
	if err != nil {
		// tmux session not running — return empty list rather than an error.
		return []windowInfo{}
	}

	var windows []windowInfo
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 3)
		if len(parts) != 3 {
			continue
		}
		idx, _ := strconv.Atoi(parts[0])
		windows = append(windows, windowInfo{
			Index:  idx,
			Name:   parts[1],
			Active: parts[2] == "1",
		})
	}
	if windows == nil {
		windows = []windowInfo{}
	}
	return windows
}

func handleListWindows(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name query param required"})
		return
	}
	if !requireValidSession(w, name) {
		return
	}
	writeJSONWithETag(w, r, http.StatusOK, map[string]any{"windows": listSessionWindows(name)})
}

func handleActivePane(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name query param required"})
		return
	}
	if !requireValidSession(w, name) {
		return
	}

	out, err := execTmuxOutput("display-message", "-t", exactTmuxSessionTarget(name)+":", "-p", "#{pane_index}")
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to resolve active pane"})
		return
	}
	pane, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to resolve active pane"})
		return
	}
	writeJSON(w, http.StatusOK, activePaneResponse{Pane: pane})
}

// handlePaneContent captures recent scrollback from the active pane in the
// web-facing tmux session. Optional ?pane=<index> selects a specific pane in
// the active window; otherwise tmux uses the active pane for the target.
func handlePaneContent(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name query param required"})
		return
	}
	if !requireValidSession(w, name) {
		return
	}

	resp, status, err := loadPaneContentResponse(name, r.URL.Query().Get("pane"))
	if err != nil {
		writeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}

	writeJSON(w, http.StatusOK, resp)
}

func loadPaneContentResponse(name, pane string) (paneContentResponse, int, error) {
	resp, err := capturePaneContent(name, pane)
	if err == nil {
		return resp, http.StatusOK, nil
	}
	if errors.Is(err, errInvalidPane) {
		return paneContentResponse{}, http.StatusBadRequest, err
	}
	return paneContentResponse{}, http.StatusInternalServerError, fmt.Errorf("failed to capture pane content")
}

func paneContentForDisplay(w http.ResponseWriter, r *http.Request) (string, paneContentResponse, bool) {
	name := r.URL.Query().Get("name")
	if name == "" {
		http.Error(w, "name query param required", http.StatusBadRequest)
		return "", paneContentResponse{}, false
	}
	if !session.IsValidSessionName(name) {
		http.Error(w, "invalid session name", http.StatusBadRequest)
		return "", paneContentResponse{}, false
	}

	resp, status, err := loadPaneContentResponse(name, r.URL.Query().Get("pane"))
	if err != nil {
		http.Error(w, err.Error(), status)
		return "", paneContentResponse{}, false
	}

	w.Header().Set("Cache-Control", "no-store")
	return name, resp, true
}

func handlePaneContentText(w http.ResponseWriter, r *http.Request) {
	_, resp, ok := paneContentForDisplay(w, r)
	if !ok {
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = io.WriteString(w, resp.Content)
}

func handlePaneContentView(w http.ResponseWriter, r *http.Request) {
	name, resp, ok := paneContentForDisplay(w, r)
	if !ok {
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := paneContentViewTmpl.Execute(w, struct {
		Name    string
		Target  string
		Content string
	}{
		Name:    name,
		Target:  resp.Target,
		Content: resp.Content,
	}); err != nil {
		http.Error(w, "failed to render pane content", http.StatusInternalServerError)
	}
}

// handleListProjects returns the sorted list of project aliases from the
// registry, plus each project's default session target so the new-session form
// can pre-select the right type when a project is chosen. The default mirrors
// session creation: the project's .devx/config.yaml "target" if set, otherwise
// the global default.
func handleListProjects(w http.ResponseWriter, r *http.Request) {
	registry, err := config.LoadProjectRegistry()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	globalTarget := viper.GetString("target")
	aliases := make([]string, 0, len(registry.Projects))
	targets := make(map[string]string, len(registry.Projects))
	agents := make(map[string]string, len(registry.Projects))
	available := config.Agents()
	noWorktree := []string{}
	names := make(map[string]string, len(registry.Projects))
	for alias, project := range registry.Projects {
		aliases = append(aliases, alias)
		projectPath := ""
		if project != nil {
			projectPath = project.Path
			names[alias] = project.Name
		}
		// ResolveProjectTarget intentionally skips validation, so a malformed
		// project-level target could otherwise be preselected in the new-session
		// form. Fall back to the global default (then host) for invalid values.
		resolved := config.ResolveProjectTarget(projectPath, globalTarget)
		if project != nil && project.NoWorktree {
			// No-worktree sessions run only on the host.
			resolved = "host"
			noWorktree = append(noWorktree, alias)
		} else if !isValidSessionTarget(resolved) {
			resolved = config.ResolveProjectTarget("", globalTarget)
			if !isValidSessionTarget(resolved) {
				resolved = "host"
			}
		}
		targets[alias] = resolved
		projectAgent := ""
		if projectPath != "" {
			if cfg, err := config.GetProjectConfig(projectPath); err == nil && cfg != nil {
				projectAgent = cfg.DefaultAgent
			}
		}
		if name := config.ResolveAgentName("", projectAgent); available[name].Command != "" {
			agents[alias] = name
		}
		if project != nil && project.NoWorktree {
			agents[alias] = config.DefaultAgentName // the only agent it can run
		}
	}
	sort.Strings(aliases)
	sort.Strings(noWorktree)
	writeJSONWithETag(w, r, http.StatusOK, map[string]any{"projects": aliases, "targets": targets, "agents": agents, "no_worktree": noWorktree, "names": names})
}

// handleSwitchWindowWithHub runs `tmux select-window -t session:index`, which switches
// the active window for ALL clients attached to the session (including the iframe).
//
// We target the web-grouped session (<name>-web) so the switch is visible in
// the browser. Because it is a grouped session, the base session follows too.
func handleSwitchWindowWithHub(w http.ResponseWriter, r *http.Request, hub *sseHub) {
	name := r.URL.Query().Get("name")
	window := r.URL.Query().Get("window")
	if name == "" || window == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name and window required"})
		return
	}
	if !requireValidSession(w, name) {
		return
	}
	windowIdx, err := strconv.Atoi(window)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "window must be a numeric index"})
		return
	}
	if err := execTmuxRun("select-window", "-t", exactTmuxWindowTarget(name, window)); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if hub != nil {
		payload, _ := json.Marshal(map[string]any{"session": name, "window": windowIdx})
		hub.broadcastEvent("windows", string(payload))
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleRefreshTerminal forces the tmux window to match the browser viewport.
//
// In tmux grouped sessions the shared window can get stuck at the base
// session's stored size (e.g. 49x39) even after the browser's FitAddon sends
// the correct dimensions via ioctl(TIOCSWINSZ). Explicitly reading the
// client's current dimensions and calling resize-window fixes the dots/padding
// issue without relying on ioctl propagation through tmux's grouped-session
// size-recalculation logic.
func handleRefreshTerminal(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name required"})
		return
	}
	if !requireValidSession(w, name) {
		return
	}
	target := exactTmuxSessionTarget(name)
	_ = execTmuxRun("refresh-client", "-t", target)
	resizeWindowToClient(target)
	w.WriteHeader(http.StatusNoContent)
}

// resizeWindowToClient reads the most-recently-active connected client's
// dimensions for the given tmux target and explicitly resizes the window to
// match.  This works around a tmux grouped-session behaviour where the base
// session's stored size acts as a constraint, preventing ioctl TIOCSWINSZ from
// resizing the window.
//
// We use the most recently active client ("latest") rather than the largest so
// that whichever device you're currently using determines the terminal size.
// If the session is open in a large desktop browser and a small phone, the
// phone shouldn't inherit the desktop's dots-filled viewport just because the
// desktop window is bigger.
//
// Note: in tmux grouped sessions, windows are shared. resize-window changes
// the shared window size, so a terminal client also attached to the base
// session will momentarily see the web viewport's dimensions. With
// window-size=latest this self-corrects on the next terminal keystroke (tmux
// re-evaluates the most recently active client), so the tradeoff is acceptable
// compared to the alternative of leaving the web session stuck at the base
// session's stale size.
func resizeWindowToClient(target string) {
	// client_activity is a Unix timestamp; pick the client with the highest value.
	out, err := execTmuxOutput("list-clients", "-t", target, "-F", "#{client_activity} #{client_width} #{client_height}")
	if err != nil || len(out) == 0 {
		return
	}
	latestActivity := -1 // sentinel so a client with activity=0 is still selected
	var latestW, latestH int
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		parts := strings.Fields(line)
		if len(parts) != 3 {
			continue
		}
		act, err0 := strconv.Atoi(parts[0])
		cw, err1 := strconv.Atoi(parts[1])
		ch, err2 := strconv.Atoi(parts[2])
		if err0 != nil || err1 != nil || err2 != nil || cw <= 0 || ch <= 0 {
			continue
		}
		if act > latestActivity {
			latestActivity = act
			latestW = cw
			latestH = ch
		}
	}
	if latestW <= 0 || latestH <= 0 {
		return
	}
	_ = execTmuxRun("resize-window", "-t", target,
		"-x", strconv.Itoa(latestW),
		"-y", strconv.Itoa(latestH))
}

// handleSendKeys runs `tmux send-keys -t session: key`, delivering the key to the
// session's current window/pane regardless of which tmux client is active.
//
// mode=literal (query param): send the entire keys string verbatim using
// tmux's -l flag. Used for injecting file paths (which may contain spaces).
//
// mode=keys (default): split on whitespace, validate each token, and send as
// named tmux key sequences (e.g. "C-b Enter Escape").
func handleSendKeys(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	keys := r.URL.Query().Get("keys")
	if name == "" || keys == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name and keys required"})
		return
	}
	// Guard against oversized payloads before any further processing.
	if len(keys) > 4096 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "keys parameter too long"})
		return
	}
	if !requireValidSession(w, name) {
		return
	}

	// send-keys needs a pane-capable target. A bare exact session target like
	// "=name-web" fails with "can't find pane" on tmux; append ':' to target
	// the active pane in the active window for the resolved web session.
	target := exactTmuxSessionTarget(name) + ":"
	mode := r.URL.Query().Get("mode")

	if mode == "literal" {
		// Send the text verbatim — used for inserting file paths into the active pane.
		// -l disables special-key interpretation so spaces are not split by tmux.
		if err := execTmuxRun("send-keys", "-t", target, "-l", "--", keys); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}

	// Default mode: split on whitespace so callers can send multiple named keystrokes
	// (e.g. "C-b C-b"). Cap at 256 chars for named-key payloads.
	if len(keys) > 256 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "keys parameter too long"})
		return
	}
	keyList := strings.Fields(keys)
	if len(keyList) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid key sequence"})
		return
	}
	// Reject tokens starting with "-" to prevent them from being parsed as
	// tmux flags rather than key names.
	for _, key := range keyList {
		if strings.HasPrefix(key, "-") {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid key sequence"})
			return
		}
	}
	// Use resolveWebSession so keys land in the correct pane when the browser
	// and a terminal client are on different windows.
	// Use -- to ensure no key token is misinterpreted as a tmux send-keys flag.
	args := append([]string{"send-keys", "-t", target, "--"}, keyList...)
	if err := execTmuxRun(args...); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleUploadImage accepts a multipart image upload, saves it to
// ~/.devx/uploads/<session>/{hex}.ext, and returns the path as JSON.
// For Gatepost sessions the returned path uses the container mount point
// so the agent can access the file directly.
func handleUploadImage(w http.ResponseWriter, r *http.Request) {
	// Cap the raw request body before parsing to prevent disk exhaustion.
	r.Body = http.MaxBytesReader(w, r.Body, imagepolicy.MaxUploadBytes)
	if err := r.ParseMultipartForm(imagepolicy.MaxUploadBytes); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "failed to parse form"})
		return
	}

	file, _, err := r.FormFile("image")
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "image field required"})
		return
	}
	defer file.Close()

	sessionName := r.FormValue("session")
	// Reject malformed session names before they reach filepath.Join: an
	// unvalidated value (e.g. "../../...") would let the upload escape the
	// per-session uploads dir under ~/.devx/uploads. An empty session is allowed
	// (shared uploads dir); anything non-empty must be a valid session name.
	if sessionName != "" && !session.IsValidSessionName(sessionName) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid session"})
		return
	}

	destPath, ok := saveUploadedImage(w, file, sessionName)
	if !ok {
		return
	}

	// For Gatepost sessions, return the container-side path so the agent
	// can read the file from the mounted uploads directory.
	resultPath := destPath
	if sessionName != "" {
		store, _ := session.LoadSessions()
		if store != nil {
			if sess, ok := store.Sessions[sessionName]; ok && sess.Target.Gatepost.Enabled {
				resultPath = filepath.Join("/root/.devx/uploads", filepath.Base(destPath))
			}
		}
	}

	writeJSON(w, http.StatusOK, map[string]string{"path": resultPath})
}

// saveUploadedImage writes the shared or validated per-session upload.
// On failure it writes the HTTP error response.
func saveUploadedImage(w http.ResponseWriter, file io.ReadSeeker, sessionName string) (string, bool) {
	// Always sniff magic bytes to determine MIME type — never trust the
	// client-supplied Content-Type header, which is trivially spoofable.
	buf := make([]byte, 512)
	n, _ := file.Read(buf)
	ct := http.DetectContentType(buf[:n])
	// Seek back to start so io.Copy gets the full file contents.
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "seek failed"})
		return "", false
	}

	mediaType, _, err := mime.ParseMediaType(ct)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid content type"})
		return "", false
	}

	ext, ok := imagepolicy.MIMEToExt[mediaType]
	if !ok {
		writeJSON(w, http.StatusUnsupportedMediaType, map[string]string{"error": "unsupported image type: " + mediaType})
		return "", false
	}

	home, err := os.UserHomeDir()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "cannot find home dir"})
		return "", false
	}

	// Per-session upload directory so each session is isolated and Gatepost
	// containers only see their own files.
	uploadSubdir := "uploads"
	if sessionName != "" {
		uploadSubdir = filepath.Join("uploads", sessionName)
	}
	uploadDir := filepath.Join(home, ".devx", uploadSubdir)
	if err := os.MkdirAll(uploadDir, 0o700); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "cannot create upload dir"})
		return "", false
	}

	var randBytes [16]byte
	if _, err := rand.Read(randBytes[:]); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "random generation failed"})
		return "", false
	}
	filename := hex.EncodeToString(randBytes[:]) + ext
	destPath := filepath.Join(uploadDir, filename)

	dst, err := os.OpenFile(destPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "cannot create file"})
		return "", false
	}
	defer dst.Close()

	if _, err := io.Copy(dst, file); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "write failed"})
		return "", false
	}
	return destPath, true
}

// handleServeUpload serves files from ~/.devx/uploads/ by filename.
// Supports both legacy flat paths (/uploads/{file}) and per-session
// paths (/uploads/{session}/{file}). Path traversal is prevented by
// rejecting ".." segments.
func handleServeUpload(w http.ResponseWriter, r *http.Request) {
	subpath := strings.TrimPrefix(r.URL.Path, "/uploads/")
	if subpath == "" || strings.Contains(subpath, "..") {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	// Allow at most one slash (session/filename).
	parts := strings.SplitN(subpath, "/", 3)
	if len(parts) > 2 {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}

	home, err := os.UserHomeDir()
	if err != nil {
		http.Error(w, "cannot find home dir", http.StatusInternalServerError)
		return
	}
	filePath := filepath.Join(home, ".devx", "uploads", subpath)

	// Only images render. Anything else (text sent with a first prompt) is
	// plain text, so an attached HTML file never runs as a DevX page.
	if _, image := imagepolicy.ExtToMIME[strings.ToLower(filepath.Ext(filePath))]; !image {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")

	// Serve the file — http.ServeFile sets Content-Type, ETag, etc.
	http.ServeFile(w, r, filePath)
}

// handleShow accepts a multipart image upload from the CLI, saves it to
// ~/.devx/uploads/, then broadcasts its URL to all connected SSE clients.
func (s *Server) handleShow(w http.ResponseWriter, r *http.Request) {
	// Cap the raw request body before parsing.
	r.Body = http.MaxBytesReader(w, r.Body, imagepolicy.MaxUploadBytes)
	if err := r.ParseMultipartForm(imagepolicy.MaxUploadBytes); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "failed to parse form"})
		return
	}

	file, header, err := r.FormFile("image")
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "image field required"})
		return
	}
	defer file.Close()

	destPath, ok := saveUploadedImage(w, file, "")
	if !ok {
		return
	}
	uploadURL := "/uploads/" + filepath.Base(destPath)
	// Broadcast to all connected browser clients.
	payload, _ := json.Marshal(map[string]string{
		"url":  uploadURL,
		"name": header.Filename,
	})
	s.hub.broadcast(string(payload))

	writeJSON(w, http.StatusOK, map[string]string{"path": destPath, "url": uploadURL})
}

// runSelf re-invokes the devx binary with the given args.
// This reuses all existing CLI logic without duplicating it.
// TMUX and TMUX_PANE are stripped so that commands like "session create"
// don't detect they're inside tmux and skip launching the session.
func runSelf(args ...string) error {
	return runSelfWithProgress(args, nil)
}

func runSelfWithProgress(args []string, onLine func(string)) error {
	return runSelfTimeoutProgress(5*time.Minute, args, onLine)
}

func runSelfTimeoutProgress(timeout time.Duration, args []string, onLine func(string)) error {
	self, err := os.Executable()
	if err != nil {
		return fmt.Errorf("failed to find executable: %w", err)
	}
	self = runSelfExecutable(self)
	env := make([]string, 0, len(os.Environ()))
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "TMUX=") && !strings.HasPrefix(e, "TMUX_PANE=") {
			env = append(env, e)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, self, args...)
	cmd.Env = env
	cmd.Stderr = &stderr
	if onLine != nil {
		pr, pw, err := os.Pipe()
		if err == nil {
			cmd.Stdout = pw
			go func() {
				defer pr.Close()
				buf := make([]byte, 4096)
				var line []byte
				for {
					n, err := pr.Read(buf)
					for _, b := range buf[:n] {
						if b == '\n' {
							if s := strings.TrimSpace(string(line)); s != "" {
								onLine(s)
							}
							line = line[:0]
						} else {
							line = append(line, b)
						}
					}
					if err != nil {
						break
					}
				}
			}()
			defer pw.Close()
		}
	}
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("timed out after %s: %w", timeout, ctx.Err())
		}
		if stderr.Len() > 0 {
			// Take only the first line — cobra appends full usage text after the error.
			firstLine := bytes.TrimSpace(bytes.SplitN(stderr.Bytes(), []byte{'\n'}, 2)[0])
			return fmt.Errorf("%s", firstLine)
		}
		return err
	}
	return nil
}

func runSelfExecutable(current string) string {
	if override := os.Getenv("DEVX_CLI_BINARY"); override != "" {
		return override
	}
	if strings.Contains(filepath.Base(current), "devx-desktop") {
		// The desktop shell runs the same web package, but re-executing itself for
		// CLI subcommands would open a second desktop window instead of creating a
		// session. Use the real devx CLI instead.
		//
		// A CLI shipped alongside the desktop binary is strongly preferred over a
		// PATH lookup: it is built from the same source tree, so it cannot persist
		// sessions.json with an older schema. Every store mutation is a full
		// read-modify-write, so an older CLI silently drops fields it does not know
		// about (e.g. "pinned") from *every* session on any add/remove/rename.
		// Resolving from PATH is a lottery that can pick up a stale install.
		if sibling := siblingDevxCLI(current); sibling != "" {
			return sibling
		}
		if cli, err := exec.LookPath("devx"); err == nil {
			return cli
		}
	}
	return current
}

// siblingDevxCLI returns the path to a `devx` CLI installed next to the running
// desktop binary, or "" when there is none. Only a regular, executable file is
// accepted so a stray directory or dangling symlink is ignored. The file name
// and the meaning of "executable" are platform-specific (cliExecutableName,
// isExecutableFile): on Windows the CLI is devx.exe and there are no exec bits.
func siblingDevxCLI(current string) string {
	dir := filepath.Dir(current)
	if dir == "" || dir == "." {
		return ""
	}
	candidate := filepath.Join(dir, cliExecutableName)
	info, err := os.Stat(candidate)
	if err != nil || !info.Mode().IsRegular() || !isExecutableFile(candidate, info) {
		return ""
	}
	return candidate
}

// Local-only sessions never expose service links, even if a record was
// edited by hand to carry ports or routes.
func sessionPortsForResponse(sess *session.Session) map[string]int {
	if sess.IsLocalOnly() {
		return map[string]int{}
	}
	return sess.Ports
}

func sessionRoutesForResponse(sess *session.Session) map[string]string {
	if sess.IsLocalOnly() {
		return map[string]string{}
	}
	return sess.Routes
}

// doneReason is why automatic filing filed the session, while that filing
// still stands.
func doneReason(sess *session.Session) string {
	if sess.EffectiveDoneAt().IsZero() {
		return ""
	}
	return sess.DoneReason
}
