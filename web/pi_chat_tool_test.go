package web

import (
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/jfox85/devx/session"
)

func TestSummarizeToolMessagesAndDeltaSafety(t *testing.T) {
	piChatToolCache = newToolOutputCache(piChatToolCacheMaxEntries, piChatToolCacheMaxBytes)

	shortTool := strings.Repeat("a", piChatToolSummaryThreshold)
	longTool := "line1\nline2\n" + strings.Repeat("é", 200)
	snap := piChatSnapshot{
		Instance:          "inst-1",
		SessionID:         "sess-1",
		Revision:          3,
		HistoryGeneration: 2,
		State:             "idle",
		Messages: []piChatMessage{
			{ID: "u1", Role: "user", Text: strings.Repeat("u", 400)},
			{ID: "tool:short", Role: "tool", Name: "read", Text: shortTool},
			{ID: "tool:long", Role: "tool", Name: "bash", Text: longTool},
			{ID: "tool:utf8", Role: "tool", Name: "cat", Text: strings.Repeat("🚀", 80)},
		},
	}

	got := summarizeToolMessages(snap)
	if got.Truncated {
		t.Fatal("summarization must not set snapshot.Truncated")
	}
	if got.Messages[0].TextOmitted || got.Messages[0].Text != snap.Messages[0].Text {
		t.Fatal("user message should not be summarized")
	}
	if got.Messages[1].TextOmitted || got.Messages[1].Text != shortTool {
		t.Fatal("tool message at threshold should not be summarized")
	}
	if !got.Messages[2].TextOmitted || got.Messages[2].TextBytes != len(longTool) {
		t.Fatalf("expected long tool message summarized with byte count %d, got %+v", len(longTool), got.Messages[2])
	}
	if got.Messages[2].Text != "line1\nline2" {
		t.Fatalf("expected 2-line preview, got %q", got.Messages[2].Text)
	}
	if !utf8.ValidString(got.Messages[3].Text) || len(got.Messages[3].Text) > piChatToolPreviewBytes {
		t.Fatalf("expected valid UTF-8 preview <= %d bytes, got len=%d valid=%v", piChatToolPreviewBytes, len(got.Messages[3].Text), utf8.ValidString(got.Messages[3].Text))
	}

	// Full text cached for completed tool messages.
	if cached, ok := piChatToolCache.get(toolCacheKey("inst-1", "sess-1", 2, "tool:long")); !ok || cached.text != longTool {
		t.Fatalf("expected cached full output, ok=%v", ok)
	}

	// Streaming update evicts stale cached output and does not re-cache.
	streamingSnap := snap
	streamingSnap.Messages = []piChatMessage{{ID: "tool:long", Role: "tool", Name: "bash", Text: strings.Repeat("s", 400), Streaming: true}}
	_ = summarizeToolMessages(streamingSnap)
	if _, ok := piChatToolCache.get(toolCacheKey("inst-1", "sess-1", 2, "tool:long")); ok {
		t.Fatal("streaming tool message must evict stale cache entry and not be cached")
	}

	// canAppendLastMessage refuses summarized messages.
	prev := []piChatMessage{{ID: "tool:long", Role: "tool", Text: "line1", TextOmitted: true, TextBytes: 400}}
	next := []piChatMessage{{ID: "tool:long", Role: "tool", Text: "line1\nline2", TextOmitted: true, TextBytes: 500}}
	if canAppendLastMessage(prev, next) {
		t.Fatal("canAppendLastMessage must return false for summarized tool messages")
	}
}

func TestHandlePiChatToolOutputResolutionAndFallback(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix-domain socket fixture")
	}
	invalidatePiChatSessionsCache()
	piChatToolCache = newToolOutputCache(piChatToolCacheMaxEntries, piChatToolCacheMaxBytes)

	sess := setupArtifactAPITest(t)
	sess.InstanceID = "test-instance"
	sess.CreatedAt = time.Now().UTC()
	store := &session.SessionStore{Sessions: map[string]*session.Session{sess.Name: sess}}
	if err := store.Overwrite(); err != nil {
		t.Fatal(err)
	}

	file, err := os.CreateTemp("/tmp", "devx-pi-chat-*.sock")
	if err != nil {
		t.Fatal(err)
	}
	socket := file.Name()
	file.Close()
	os.Remove(socket)
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}

	longSnap := strings.Repeat("live-output-", 40)
	longBridge := strings.Repeat("bridge-history-", 40)
	longCached := strings.Repeat("cached-output-", 40)
	piChatToolCache.put(toolCacheKey("inst-1", "sess-1", 1, "tool:cached"), cachedToolOutput{text: longCached})

	currentSnap := piChatSnapshot{
		Instance:          "inst-1",
		SessionID:         "sess-1",
		Revision:          5,
		HistoryGeneration: 1,
		State:             "idle",
		HistoryCursor:     "tool:snap",
		HistoryHasMore:    true,
		Messages: []piChatMessage{
			{ID: "tool:snap", Role: "tool", Name: "bash", Text: longSnap},
		},
	}

	var toolEndpoint404 atomic.Bool
	var historyHits atomic.Int32
	var lastHistoryBefore atomic.Value
	token := "private-token-abcdefghijklmnopqrstuvwxyz"
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			http.Error(w, "bad token", 401)
			return
		}
		switch r.URL.Path {
		case "/snapshot":
			_ = json.NewEncoder(w).Encode(currentSnap)
		case "/tool-output":
			if toolEndpoint404.Load() {
				http.NotFound(w, r)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"instance":           "inst-1",
				"session_id":         "sess-1",
				"history_generation": 1,
				"outputs": map[string]any{
					"tool:old": map[string]any{"text": longBridge},
				},
			})
		case "/history":
			historyHits.Add(1)
			lastHistoryBefore.Store(r.URL.Query().Get("before"))
			msgs := []piChatMessage{{ID: "tool:old", Role: "tool", Name: "bash", Text: longBridge}}
			if r.URL.Query().Get("before") == "deep-cursor" {
				msgs = []piChatMessage{{ID: "tool:deep", Role: "tool", Name: "bash", Text: longBridge}}
			}
			_ = json.NewEncoder(w).Encode(piChatHistoryPage{
				Instance:          "inst-1",
				SessionID:         "sess-1",
				HistoryGeneration: 1,
				Messages:          msgs,
				Before:            "tool:old",
				HasMore:           false,
			})
		default:
			http.NotFound(w, r)
		}
	})}
	go func() {
		if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			t.Errorf("serve bridge fixture: %v", err)
		}
	}()
	t.Cleanup(func() { server.Close(); os.Remove(socket) })

	regDir := filepath.Join(sess.Path, ".devx", "pi-chat")
	if err := os.MkdirAll(regDir, 0700); err != nil {
		t.Fatal(err)
	}
	reg := piChatRegistry{
		Protocol:         1,
		Instance:         "inst-1",
		SessionID:        "sess-1",
		PaneID:           "%42",
		PID:              os.Getpid(),
		Socket:           socket,
		Token:            token,
		Worktree:         sess.Path,
		SessionInstance:  sess.InstanceID,
		SessionCreatedAt: sess.CreatedAt.Format(time.RFC3339Nano),
	}
	data, _ := json.Marshal(reg)
	if err := os.WriteFile(filepath.Join(regDir, "42.json"), data, 0600); err != nil {
		t.Fatal(err)
	}

	oldOutput, oldRun := execTmuxOutput, execTmuxRun
	execTmuxRun = func(args ...string) error { return errors.New("no web group") }
	execTmuxOutput = func(args ...string) ([]byte, error) { return []byte("%42\t@7\t0"), nil }
	t.Cleanup(func() { execTmuxOutput, execTmuxRun = oldOutput, oldRun })

	mux := http.NewServeMux()
	registerPiChatRoutes(mux)

	// Snapshot + cache + bridge /tool-output.
	target := "/api/pi-chat/tool-output?name=" + sess.Name + "&window=0&instance=inst-1&message_id=tool:snap&message_id=tool:cached&message_id=tool:old"
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, target, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp struct {
		Outputs map[string]piChatToolOutputItem `json:"outputs"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Outputs["tool:snap"].Text != longSnap || resp.Outputs["tool:cached"].Text != longCached || resp.Outputs["tool:old"].Text != longBridge {
		t.Fatalf("unexpected outputs: %+v", resp.Outputs)
	}

	// Fallback to /history when bridge returns 404 on /tool-output.
	piChatToolCache.del(toolCacheKey("inst-1", "sess-1", 1, "tool:old"))
	toolEndpoint404.Store(true)
	target2 := "/api/pi-chat/tool-output?name=" + sess.Name + "&window=0&instance=inst-1&message_id=tool:old"
	w2 := httptest.NewRecorder()
	mux.ServeHTTP(w2, httptest.NewRequest(http.MethodGet, target2, nil))
	if w2.Code != http.StatusOK || historyHits.Load() == 0 {
		t.Fatalf("expected /history fallback 200 with hits>0, got code=%d hits=%d body=%s", w2.Code, historyHits.Load(), w2.Body.String())
	}
	var resp2 struct {
		Outputs map[string]piChatToolOutputItem `json:"outputs"`
	}
	if err := json.Unmarshal(w2.Body.Bytes(), &resp2); err != nil || resp2.Outputs["tool:old"].Text != longBridge {
		t.Fatalf("unexpected fallback output: err=%v resp=%+v", err, resp2)
	}

	// Explicit before cursor guides legacy /history fallback beyond snap.HistoryCursor.
	targetDeep := "/api/pi-chat/tool-output?name=" + sess.Name + "&window=0&instance=inst-1&before=deep-cursor&message_id=tool:deep"
	wDeep := httptest.NewRecorder()
	mux.ServeHTTP(wDeep, httptest.NewRequest(http.MethodGet, targetDeep, nil))
	if wDeep.Code != http.StatusOK || lastHistoryBefore.Load() != "deep-cursor" {
		t.Fatalf("expected before=deep-cursor fallback, got code=%d before=%v body=%s", wDeep.Code, lastHistoryBefore.Load(), wDeep.Body.String())
	}
	var respDeep struct {
		Outputs map[string]piChatToolOutputItem `json:"outputs"`
	}
	if err := json.Unmarshal(wDeep.Body.Bytes(), &respDeep); err != nil || respDeep.Outputs["tool:deep"].Text != longBridge {
		t.Fatalf("unexpected deep fallback output: err=%v resp=%+v", err, respDeep)
	}

	// Managed routes expose GET /api/pi-chat/tool-output.
	if managedRoutes["GET /api/pi-chat/tool-output"] == nil {
		t.Fatal("managedRoutes must expose GET /api/pi-chat/tool-output")
	}

	// Discovery with tool_summary=1 summarizes long tool output.
	wDisc := httptest.NewRecorder()
	mux.ServeHTTP(wDisc, httptest.NewRequest(http.MethodGet, "/api/pi-chat?name="+sess.Name+"&window=0&tool_summary=1", nil))
	var disc struct {
		Snapshot piChatSnapshot `json:"snapshot"`
	}
	if err := json.Unmarshal(wDisc.Body.Bytes(), &disc); err != nil || !disc.Snapshot.Messages[0].TextOmitted {
		t.Fatalf("expected summarized discovery snapshot, err=%v snap=%+v", err, disc.Snapshot)
	}
}
