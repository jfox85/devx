package web

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"

	artifactpkg "github.com/jfox85/devx/artifact"
	"github.com/jfox85/devx/session"
)

type directOpenRequest struct {
	Name                string `json:"name"`
	PreferredWindow     *int   `json:"preferred_window,omitempty"`
	MaxMessages         int    `json:"max_messages,omitempty"`
	AckAttention        bool   `json:"ack_attention,omitempty"`
	IncludeCapabilities bool   `json:"include_capabilities,omitempty"`
	IncludeArtifacts    bool   `json:"include_artifacts,omitempty"`
	ToolSummary         bool   `json:"tool_summary,omitempty"`
}

func (s *Server) handleOpenSession(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var in directOpenRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil || dec.Decode(&struct{}{}) != io.EOF || in.Name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request"})
		return
	}
	name := in.Name
	if !requireValidSession(w, name) {
		return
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

	resp := map[string]any{
		"protocol": 1,
		"session":  name,
	}

	if in.AckAttention && sess.AttentionFlag {
		stillFlagged, ackErr := session.AcknowledgeAttention(name)
		if ackErr == nil {
			invalidateSessionListCache()
			resp["attention_acknowledged"] = true
			resp["still_flagged"] = stillFlagged
		}
	}

	if diag, missing := session.DiagnoseMissingWorktree(sess); missing {
		resp["repair"] = diag
		resp["windows"] = []windowInfo{}
		resp["pi_chat"] = map[string]bool{"available": false}
		writeJSON(w, http.StatusOK, resp)
		return
	}

	windows := listSessionWindows(name)
	if in.PreferredWindow != nil && *in.PreferredWindow >= 0 {
		prefIdx := *in.PreferredWindow
		for _, win := range windows {
			if win.Index == prefIdx {
				if !win.Active {
					if execTmuxRun("select-window", "-t", exactTmuxWindowTarget(name, strconv.Itoa(prefIdx))) == nil {
						for i := range windows {
							windows[i].Active = windows[i].Index == prefIdx
						}
					}
				}
				break
			}
		}
	}
	resp["windows"] = windows

	maxMessages := 0
	if in.MaxMessages > 0 {
		maxMessages = parsePiChatMaxMessages(strconv.Itoa(in.MaxMessages))
	}
	includeCaps := in.IncludeCapabilities
	includeArtifacts := in.IncludeArtifacts

	activeIdx := -1
	for _, win := range windows {
		if win.Active {
			activeIdx = win.Index
			break
		}
	}

	piChatResp := map[string]any{"available": false}
	if activeIdx >= 0 {
		resp["active_window"] = activeIdx
		if conn, connErr := connectPiChat(r.Context(), name, strconv.Itoa(activeIdx)); connErr == nil {
			if snapshot, snapErr := conn.snapshot(r.Context()); snapErr == nil {
				if maxMessages > 0 {
					snapshot = trimSnapshotMessages(snapshot, maxMessages)
				}
				if in.ToolSummary {
					snapshot = summarizeToolMessages(snapshot)
				}
				piChatResp = map[string]any{
					"available": true,
					"binding":   conn.binding,
					"snapshot":  snapshot,
				}
				if includeCaps {
					var catalog piChatCapabilities
					if _, capErr := conn.request(r.Context(), "GET", "/capabilities", nil, &catalog); capErr == nil &&
						catalog.Instance == conn.registry.Instance &&
						catalog.SessionID == conn.registry.SessionID &&
						len(catalog.Commands) <= 1000 &&
						len(catalog.Models) <= 1000 {
						resp["capabilities"] = catalog
					}
				}
			}
		}
	}
	resp["pi_chat"] = piChatResp

	if piChatResp["available"] == false && s.terminal != nil {
		go func() {
			_, _ = s.terminal.EnsureReady(name, terminalStartPrewarm)
		}()
	}

	if includeArtifacts {
		if manifest, mErr := artifactpkg.LoadManifest(sess); mErr == nil {
			items := artifactpkg.Filter(manifest.Artifacts, artifactpkg.FilterOptions{})
			resp["artifacts"] = artifactpkg.WithComputedFields(sess.Name, items)
		} else {
			resp["artifacts"] = []artifactpkg.ListItem{}
		}
	}

	writeJSON(w, http.StatusOK, resp)
}

type managedOpenRequest struct {
	Name                string `json:"name"`
	Window              *int   `json:"window,omitempty"`
	MaxMessages         int    `json:"max_messages,omitempty"`
	IncludeCapabilities bool   `json:"include_capabilities,omitempty"`
	IncludeArtifacts    bool   `json:"include_artifacts,omitempty"`
	ToolSummary         bool   `json:"tool_summary,omitempty"`
}

func (a *accessServer) handleSessionOpen(w http.ResponseWriter, r *http.Request) {
	var in managedOpenRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil || dec.Decode(&struct{}{}) != io.EOF || in.Name == "" || !session.IsValidSessionName(in.Name) {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	store, err := session.LoadSessions()
	if err != nil {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
		return
	}
	sess := store.Sessions[in.Name]
	if sess == nil || !permitted(r.Context(), sess) {
		http.Error(w, "instance unavailable", http.StatusGone)
		return
	}

	resp := map[string]any{
		"protocol": 1,
		"pi_chat":  map[string]any{"available": false},
	}

	var probeOrder []int
	var winCount int
	if a.AllowTerminal && terminalEligible(sess) {
		if wins, wErr := terminalWindows(r.Context(), in.Name); wErr == nil {
			if wins == nil {
				wins = []terminalWindow{}
			}
			resp["windows"] = wins
			winCount = len(wins)
			probeOrder = orderedTerminalWindows(wins, in.Window)
		}
	}
	if _, set := resp["windows"]; !set {
		wins := listSessionWindows(in.Name)
		resp["windows"] = wins
		winCount = len(wins)
		probeOrder = orderedWindowInfos(wins, in.Window)
	}

	if winCount == 0 && a.AllowResume {
		if resumeArgs(sess) == nil {
			resp["resume_plan"] = map[string]bool{"supported": false}
		} else {
			plan, _ := a.layout(sess)
			resp["resume_plan"] = map[string]any{"supported": true, "full": plan}
		}
	}

	maxMessages := 0
	if in.MaxMessages > 0 {
		maxMessages = parsePiChatMaxMessages(strconv.Itoa(in.MaxMessages))
	}

	selectedWindow := -1
	if in.Window != nil {
		selectedWindow = *in.Window
	} else if len(probeOrder) > 0 {
		selectedWindow = probeOrder[0]
	}

	for _, winIdx := range probeOrder {
		conn, connErr := connectPiChat(r.Context(), in.Name, strconv.Itoa(winIdx))
		if connErr != nil {
			continue
		}
		snapshot, snapErr := conn.snapshot(r.Context())
		if snapErr != nil {
			continue
		}
		if maxMessages > 0 {
			snapshot = trimSnapshotMessages(snapshot, maxMessages)
		}
		if in.ToolSummary {
			snapshot = summarizeToolMessages(snapshot)
		}
		selectedWindow = winIdx
		resp["pi_chat"] = map[string]any{
			"available": true,
			"binding":   conn.binding,
			"snapshot":  snapshot,
		}
		if in.IncludeCapabilities {
			var catalog piChatCapabilities
			if _, capErr := conn.request(r.Context(), "GET", "/capabilities", nil, &catalog); capErr == nil &&
				catalog.Instance == conn.registry.Instance &&
				catalog.SessionID == conn.registry.SessionID &&
				len(catalog.Commands) <= 1000 &&
				len(catalog.Models) <= 1000 {
				resp["capabilities"] = catalog
			}
		}
		break
	}
	if selectedWindow >= 0 {
		resp["selected_window"] = selectedWindow
	}

	if in.IncludeArtifacts {
		if manifest, mErr := artifactpkg.LoadManifest(sess); mErr == nil {
			items := artifactpkg.Filter(manifest.Artifacts, artifactpkg.FilterOptions{})
			resp["artifacts"] = artifactpkg.WithComputedFields(sess.Name, items)
		} else {
			resp["artifacts"] = []artifactpkg.ListItem{}
		}
	}

	writeJSON(w, http.StatusOK, resp)
}

func orderedWindowInfos(wins []windowInfo, preferred *int) []int {
	if preferred != nil {
		for _, w := range wins {
			if w.Index == *preferred {
				return []int{*preferred}
			}
		}
		return nil
	}
	out := make([]int, 0, len(wins))
	for _, w := range wins {
		if w.Active {
			out = append(out, w.Index)
		}
	}
	for _, w := range wins {
		if !w.Active {
			out = append(out, w.Index)
		}
	}
	return out
}

func orderedTerminalWindows(wins []terminalWindow, preferred *int) []int {
	infos := make([]windowInfo, len(wins))
	for i, w := range wins {
		infos[i] = w.windowInfo
	}
	return orderedWindowInfos(infos, preferred)
}
