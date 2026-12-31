package web

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jfox85/devx/artifact"
	"github.com/jfox85/devx/session"
	"github.com/jfox85/devx/target"
)

func newTestServerForAPI(t *testing.T) (*Server, *http.ServeMux) {
	t.Helper()
	s, err := New("test-secret-token", 0, target.GatepostRuntimeConfig{})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	s.registerRoutes(mux)
	return s, mux
}

func TestBootstrapEndpointAndETag(t *testing.T) {
	setupEmptySessionStoreForTest(t)
	invalidateSessionListCache()
	store := &session.SessionStore{Sessions: map[string]*session.Session{
		"s1": {Name: "s1", Branch: "main", Path: t.TempDir(), CreatedAt: time.Now(), UpdatedAt: time.Now()},
	}, NumberedSlots: map[int]string{}}
	if err := store.Overwrite(); err != nil {
		t.Fatal(err)
	}

	_, mux := newTestServerForAPI(t)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/bootstrap", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var body struct {
		Protocol     int              `json:"protocol"`
		Settings     map[string]any   `json:"settings"`
		Sessions     []map[string]any `json:"sessions"`
		StaleSummary map[string]any   `json:"stale_summary"`
		PendingAsks  []any            `json:"pending_asks"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Protocol != 1 || body.Settings == nil || len(body.Sessions) != 1 || body.PendingAsks == nil {
		t.Fatalf("unexpected bootstrap payload: %#v", body)
	}
	if _, hasStatuses := body.StaleSummary["statuses"]; hasStatuses {
		t.Fatalf("bootstrap stale_summary should omit statuses: %#v", body.StaleSummary)
	}
	etag := w.Header().Get("ETag")
	if etag == "" {
		t.Fatal("expected ETag on /api/bootstrap")
	}
	req2 := httptest.NewRequest(http.MethodGet, "/api/bootstrap", nil)
	req2.Header.Set("If-None-Match", etag)
	w2 := httptest.NewRecorder()
	mux.ServeHTTP(w2, req2)
	if w2.Code != http.StatusNotModified {
		t.Fatalf("expected 304 on /api/bootstrap, got %d", w2.Code)
	}
}

func TestOpenSessionPiChatCapabilitiesAndAck(t *testing.T) {
	f := setupPiChat(t)
	f.sess.AttentionFlag = true
	f.sess.AttentionKind = session.AttentionKindTurnFinished
	f.sess.AttentionReason = "done"
	f.sess.AttentionTime = time.Now().UTC()
	store := &session.SessionStore{Sessions: map[string]*session.Session{f.sess.Name: f.sess}}
	if err := store.Overwrite(); err != nil {
		t.Fatal(err)
	}

	added, err := artifact.Add(f.sess, artifact.AddOptions{
		Source:      "-",
		Destination: "older.txt",
		ID:          "older",
		Title:       "Older artifact",
		Reader:      strings.NewReader("old"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := artifact.Add(f.sess, artifact.AddOptions{
		Source:      "-",
		Destination: "newer.txt",
		ID:          "newer",
		Title:       "Newer artifact",
		Reader:      strings.NewReader("new"),
	}); err != nil {
		t.Fatal(err)
	}
	// Backdate the first artifact so newest-first ordering is deterministic.
	manifest, err := artifact.LoadManifest(f.sess)
	if err != nil {
		t.Fatal(err)
	}
	for i := range manifest.Artifacts {
		if manifest.Artifacts[i].ID == added.ID {
			manifest.Artifacts[i].Created = time.Now().UTC().Add(-time.Hour)
		} else {
			manifest.Artifacts[i].Created = time.Now().UTC()
		}
	}
	if err := artifact.SaveManifest(f.sess, manifest); err != nil {
		t.Fatal(err)
	}

	oldOut := execTmuxOutput
	oldRun := execTmuxRun
	execTmuxRun = func(args ...string) error { return nil }
	execTmuxOutput = func(args ...string) ([]byte, error) {
		if len(args) > 0 && args[0] == "list-windows" {
			return []byte("0\tpi\t1\n"), nil
		}
		return []byte("%42\t@7\t0"), nil
	}
	t.Cleanup(func() { execTmuxOutput, execTmuxRun = oldOut, oldRun })

	_, mux := newTestServerForAPI(t)
	w := httptest.NewRecorder()
	body := `{"name":"` + f.sess.Name + `","ack_attention":true,"include_artifacts":true,"include_capabilities":true,"max_messages":40}`
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/sessions/open", bytes.NewBufferString(body)))
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp struct {
		Protocol     int              `json:"protocol"`
		Acked        bool             `json:"attention_acknowledged"`
		Windows      []windowInfo     `json:"windows"`
		ActiveWindow int              `json:"active_window"`
		PiChat       map[string]any   `json:"pi_chat"`
		Capabilities map[string]any   `json:"capabilities"`
		Artifacts    []map[string]any `json:"artifacts"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Protocol != 1 || !resp.Acked || len(resp.Windows) != 1 || resp.ActiveWindow != 0 {
		t.Fatalf("unexpected open response: %#v", resp)
	}
	if resp.PiChat["available"] != true || resp.Capabilities == nil || len(resp.Artifacts) != 2 {
		t.Fatalf("expected pi_chat, capabilities, 2 artifacts: %#v", resp)
	}
	if resp.Artifacts[0]["id"] != "newer" || resp.Artifacts[1]["id"] != "older" {
		t.Fatalf("expected newest-first artifacts, got %#v", resp.Artifacts)
	}
}

func TestOpenSessionMissingWorktreeReturnsRepair(t *testing.T) {
	setupEmptySessionStoreForTest(t)
	gone := filepath.Join(t.TempDir(), "missing-wt")
	store := &session.SessionStore{Sessions: map[string]*session.Session{
		"gone": {Name: "gone", Branch: "main", Path: gone, CreatedAt: time.Now(), UpdatedAt: time.Now()},
	}, NumberedSlots: map[int]string{}}
	if err := store.Overwrite(); err != nil {
		t.Fatal(err)
	}
	// Ensure tmux check reports no running session.
	oldRun := execTmuxRun
	execTmuxRun = func(args ...string) error { return os.ErrNotExist }
	t.Cleanup(func() { execTmuxRun = oldRun })

	_, mux := newTestServerForAPI(t)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/sessions/open", bytes.NewBufferString(`{"name":"gone"}`)))
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"repair"`) || !strings.Contains(w.Body.String(), `"available":false`) {
		t.Fatalf("expected repair diagnosis: %s", w.Body.String())
	}
}

func TestTerminalActivitySingleStep(t *testing.T) {
	setupEmptySessionStoreForTest(t)
	store := &session.SessionStore{Sessions: map[string]*session.Session{
		"s1": {Name: "s1", Branch: "main", Path: t.TempDir(), CreatedAt: time.Now(), UpdatedAt: time.Now()},
	}, NumberedSlots: map[int]string{}}
	if err := store.Overwrite(); err != nil {
		t.Fatal(err)
	}
	s, _ := newTestServerForAPI(t)
	const attempt = "attempt-1234567890"
	body := `{"session":"s1","attempt":"` + attempt + `"}`

	// Inactive attempt -> 409.
	w := serveServerRequest(t, s, http.MethodPost, "/api/terminal/activity", bytes.NewBufferString(body), true)
	if w.Code != http.StatusConflict {
		t.Fatalf("expected 409 for inactive attempt, got %d: %s", w.Code, w.Body.String())
	}

	// Register live attempt on ttyd manager -> 200.
	s.ttyd.sessions["s1"] = &ttydInstance{activeAttempt: map[string]int{attempt: 1}}
	w = serveServerRequest(t, s, http.MethodPost, "/api/terminal/activity", bytes.NewBufferString(body), true)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"recorded":true`) {
		t.Fatalf("expected 200 recorded=true, got %d: %s", w.Code, w.Body.String())
	}
}

func TestOpenSessionRejectsCrossOriginCookieAndGET(t *testing.T) {
	setupEmptySessionStoreForTest(t)
	store := &session.SessionStore{Sessions: map[string]*session.Session{
		"s1": {Name: "s1", Branch: "main", Path: t.TempDir(), CreatedAt: time.Now(), UpdatedAt: time.Now()},
	}, NumberedSlots: map[int]string{}}
	if err := store.Overwrite(); err != nil {
		t.Fatal(err)
	}
	oldOut := execTmuxOutput
	execTmuxOutput = func(args ...string) ([]byte, error) { return []byte("0\tpi\t1\n"), nil }
	t.Cleanup(func() { execTmuxOutput = oldOut })

	s, mux := newTestServerForAPI(t)
	handler := authMiddleware(s.token, mux)

	// GET must be rejected (404 via /api/ catch-all) so cookies cannot trigger side effects on GET.
	reqGet := httptest.NewRequest(http.MethodGet, "http://localhost:7777/api/sessions/open?name=s1", nil)
	reqGet.Host = "localhost:7777"
	reqGet.AddCookie(&http.Cookie{Name: "devx_token", Value: s.token})
	wGet := httptest.NewRecorder()
	handler.ServeHTTP(wGet, reqGet)
	if wGet.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for GET /api/sessions/open, got %d: %s", wGet.Code, wGet.Body.String())
	}

	// Cookie-authenticated POST without matching Origin must be rejected (403).
	for _, origin := range []string{"", "http://localhost:9999"} {
		req := httptest.NewRequest(http.MethodPost, "http://localhost:7777/api/sessions/open", bytes.NewBufferString(`{"name":"s1"}`))
		req.Host = "localhost:7777"
		req.AddCookie(&http.Cookie{Name: "devx_token", Value: s.token})
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for Origin=%q, got %d: %s", origin, w.Code, w.Body.String())
		}
	}

	// Cookie-authenticated POST with matching Origin must succeed (200).
	reqOK := httptest.NewRequest(http.MethodPost, "http://localhost:7777/api/sessions/open", bytes.NewBufferString(`{"name":"s1"}`))
	reqOK.Host = "localhost:7777"
	reqOK.Header.Set("Origin", "http://localhost:7777")
	reqOK.AddCookie(&http.Cookie{Name: "devx_token", Value: s.token})
	wOK := httptest.NewRecorder()
	handler.ServeHTTP(wOK, reqOK)
	if wOK.Code != http.StatusOK {
		t.Fatalf("expected 200 for same-origin POST /api/sessions/open, got %d: %s", wOK.Code, wOK.Body.String())
	}
}

func TestAsksPendingETagAndNotifySSE(t *testing.T) {
	setupEmptySessionStoreForTest(t)
	s, mux := newTestServerForAPI(t)

	// GET /api/asks/pending returns ETag and 304 on If-None-Match.
	w1 := httptest.NewRecorder()
	mux.ServeHTTP(w1, httptest.NewRequest(http.MethodGet, "/api/asks/pending", nil))
	if w1.Code != http.StatusOK || w1.Header().Get("ETag") == "" {
		t.Fatalf("expected 200 + ETag, got %d %v", w1.Code, w1.Header())
	}
	req304 := httptest.NewRequest(http.MethodGet, "/api/asks/pending", nil)
	req304.Header.Set("If-None-Match", w1.Header().Get("ETag"))
	w304 := httptest.NewRecorder()
	mux.ServeHTTP(w304, req304)
	if w304.Code != http.StatusNotModified {
		t.Fatalf("expected 304, got %d", w304.Code)
	}

	// POST /api/asks/notify pushes event: ask to SSE subscribers.
	ts := httptest.NewServer(mux)
	defer ts.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	sseReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/events", nil)
	sseRes, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatal(err)
	}
	defer sseRes.Body.Close()
	reader := bufio.NewReader(sseRes.Body)
	// Wait until subscriber is registered in hub.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		s.hub.mu.Lock()
		n := len(s.hub.clients)
		s.hub.mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	notifyW := httptest.NewRecorder()
	mux.ServeHTTP(notifyW, httptest.NewRequest(http.MethodPost, "/api/asks/notify", nil))
	if notifyW.Code != http.StatusOK {
		t.Fatalf("notify returned %d: %s", notifyW.Code, notifyW.Body.String())
	}
	for {
		ev, data := readSSEFrame(t, reader)
		if ev == "ask" {
			if !strings.Contains(data, `"requests"`) {
				t.Fatalf("unexpected ask SSE payload: %s", data)
			}
			return
		}
	}
}
