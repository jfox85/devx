package web

import (
	"context"
	"net/http"
	"time"
)

func (s *Server) usagePayload() any {
	poller := s.currentPoller()
	if poller == nil {
		return nil
	}
	return poller.Current()
}

func (s *Server) handleBootstrap(w http.ResponseWriter, r *http.Request) {
	sessionPayload, status, err := buildSessionListPayload()
	if err != nil {
		writeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}

	asks, err := pendingAsksPayload()
	if err != nil {
		asks = nil
	}
	if asks == nil {
		// Ensure JSON array rather than null.
		writeJSONWithETag(w, r, http.StatusOK, s.composeBootstrap(r.Context(), sessionPayload, []any{}))
		return
	}
	writeJSONWithETag(w, r, http.StatusOK, s.composeBootstrap(r.Context(), sessionPayload, asks))
}

func (s *Server) composeBootstrap(ctx context.Context, sessionPayload map[string]any, asks any) map[string]any {
	resp := map[string]any{
		"protocol":      1,
		"settings":      s.settingsPayload(),
		"sessions":      sessionPayload["sessions"],
		"stale_summary": sessionPayload["stale_summary"],
		"usage":         s.usagePayload(),
		"pending_asks":  asks,
	}
	if s.Worker != nil && s.Worker.CanView() {
		dirCtx, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
		defer cancel()
		if page, err := s.directoryPage(dirCtx, ""); err == nil {
			resp["directory"] = page
		}
	}
	return resp
}
