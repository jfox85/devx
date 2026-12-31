package web

import (
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"

	"github.com/jfox85/devx/caddy"
	"github.com/jfox85/devx/internal/managed"
	"github.com/jfox85/devx/session"
)

// Route credentials travel directly from the worker to the owner, never in a heartbeat.
type previewRoute struct {
	Port int
	URL  string
}

func (a *accessServer) serviceLinks(s *session.Session) map[string]string {
	links := map[string]string{}
	add := func(key string) {
		if host := caddy.BuildExternalHostname(s.Name, key, s.ProjectAlias, a.ExternalDomain); host != "" {
			links[key] = "https://" + host
		}
	}
	for k := range s.Ports {
		add(k)
	}
	for k := range s.Routes {
		add(k)
	}
	if a.PreviewFile != "" {
		st, err := os.Lstat(a.PreviewFile)
		if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 {
			return links
		}
		b, err := os.ReadFile(a.PreviewFile)
		var routes map[string]map[string]previewRoute
		if err != nil || json.Unmarshal(b, &routes) != nil {
			return links
		}
		for k, v := range routes[s.InstanceID] {
			u, err := url.Parse(v.URL)
			if v.Port > 0 && s.Ports[k] == v.Port && err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil {
				links[k] = u.String()
			}
		}
	}
	return links
}

func sidebarValues(s *session.Session) map[string]any {
	return map[string]any{"display_name": s.Label(), "pinned": s.Pinned, "done_at": timePtr(s.EffectiveDoneAt()), "snoozed_until": snoozePtr(s, time.Now()), "attention_flag": s.AttentionFlag, "attention_at": timePtr(s.AttentionTime.UTC()), "attention_seen": s.AttentionSeen(), "attention_kind": s.EffectiveAttentionKind()}
}

func (a *accessServer) details(w http.ResponseWriter, s *session.Session, status bool) {
	out := sidebarValues(s)
	links := a.serviceLinks(s)
	out["external_routes"] = links
	// A listener check is not an HTTP health check. Only probe the session's
	// assigned loopback ports, on demand, never a URL supplied by the client.
	listening := map[string]bool{}
	if !s.IsContainerized() {
		deadline := time.Now().Add(700 * time.Millisecond)
		for key := range links {
			port := s.Ports[key]
			if port < 1 || port > 65535 || time.Now().After(deadline) {
				continue
			}
			conn, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(port), 150*time.Millisecond)
			listening[key] = err == nil
			if err == nil {
				conn.Close()
			}
		}
	}
	out["listening"] = listening
	if status {
		count, _, unseen := artifactCountAndFocus(s)
		out["artifact_count"] = count
		out["target_type"] = s.TargetType()
		out["status"] = session.DeriveSessionStatus(s, session.AnalyzeStaleSession(s, 0), count, unseen)
		if at, ok := s.ActivityAt(); ok {
			out["activity_at"] = at
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, out)
}

func (a *accessServer) sidebarAction(w http.ResponseWriter, r *http.Request, g managed.Grant) {
	if !a.AllowSidebar || r.Method != "POST" || r.URL.Path != "/api/sidebar" || r.URL.RawQuery != "" || !managed.ValidAction(g.Action) || !session.IsValidSessionName(g.Name) {
		http.Error(w, "unsupported action", 403)
		return
	}
	var in struct{ Value string }
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&in) != nil {
		http.Error(w, "invalid request", 400)
		return
	}
	if !a.claimResume(g) {
		http.Error(w, "busy or expired", 409)
		return
	}
	defer func() { a.mu.Lock(); delete(a.starting, g.Subject); a.mu.Unlock() }()
	store, err := session.LoadSessions()
	if err != nil {
		http.Error(w, "unavailable", 503)
		return
	}
	s := store.Sessions[g.Name]
	if s == nil || s.IsLocalOnly() || s.InstanceID != g.Subject {
		http.Error(w, "session replaced", 410)
		return
	}
	ref := session.SessionRef{Name: g.Name, InstanceID: g.Subject}
	var state session.UndoState
	var restored bool
	var operation int
	key := g.Subject
	switch g.Action {
	case "delete":
		if !filepath.IsAbs(a.RemovalBinary) || s.IsNoWorktree() || s.IsContainerized() || in.Value != s.Name {
			http.Error(w, "unsupported deletion", 403)
			return
		}
		if exec.CommandContext(r.Context(), a.RemovalBinary, "session", "rm", "--force", "--expected-instance", g.Subject, "--", g.Name).Run() != nil {
			http.Error(w, "check worker before retrying", 422)
			return
		}
		remaining, loadErr := session.LoadSessions()
		writeJSON(w, 200, map[string]bool{"deleted": true, "empty": loadErr == nil && remaining != nil && len(remaining.Sessions) == 0})
		return
	case "pin", "unpin":
		err = ref.SetPin(g.Action == "pin")
	case "rename":
		err = ref.SetDisplayName(in.Value)
	case "done":
		state, err = ref.FileDone()
		operation = undoDone
	case "reopen":
		err = ref.SetDone(false)
	case "seen":
		at, parseErr := time.Parse(time.RFC3339Nano, in.Value)
		if parseErr != nil || at.IsZero() {
			http.Error(w, "invalid attention time", 400)
			return
		}
		_, err = ref.AcknowledgeAttention(at)
	case "dismiss":
		state, err = ref.DismissAttention()
		operation = undoDismiss
	case "wake":
		err = ref.Wake()
	case "snooze":
		var until time.Time
		until, err = time.Parse(time.RFC3339, in.Value)
		if err == nil {
			state, err = ref.SnoozeUndoable(until)
			operation = undoSnooze
		}
	case "undo":
		item, ok := takeUndo(key, in.Value)
		if !ok {
			http.Error(w, "undo expired", 410)
			return
		}
		switch item.action {
		case undoDone:
			restored, err = ref.UndoDone(item.state)
		case undoSnooze:
			restored, err = ref.UndoSnooze(item.state)
		case undoDismiss:
			restored, err = ref.UndoDismiss(item.state)
		}
	}
	if err != nil {
		http.Error(w, "action unavailable", 422)
		return
	}
	fresh, err := session.LoadSessions()
	if err != nil || fresh.Sessions[g.Name] == nil || fresh.Sessions[g.Name].InstanceID != g.Subject {
		http.Error(w, "session changed", 410)
		return
	}
	writeUndoOfferWith(w, offerUndo(key, operation, state), map[string]any{"session": sidebarValues(fresh.Sessions[g.Name]), "restored": restored})
}
