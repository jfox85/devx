package web

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func readSSEFrame(t *testing.T, reader *bufio.Reader) (event, data string) {
	t.Helper()
	var lines []string
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("read SSE frame: %v", err)
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			break
		}
		lines = append(lines, line)
	}
	var dataParts []string
	for _, l := range lines {
		if strings.HasPrefix(l, "event:") {
			event = strings.TrimSpace(strings.TrimPrefix(l, "event:"))
		} else if strings.HasPrefix(l, "data:") {
			dataParts = append(dataParts, strings.TrimSpace(strings.TrimPrefix(l, "data:")))
		}
	}
	return event, strings.Join(dataParts, "\n")
}

func TestPiChatProbeOmitsSnapshot(t *testing.T) {
	f := setupPiChat(t)
	w := piChatRequest(t, "GET", f.target("/api/pi-chat")+"&probe=1", "")
	if w.Code != 200 {
		t.Fatalf("unexpected %d %s", w.Code, w.Body)
	}
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["available"] != true || body["binding"] == nil {
		t.Fatalf("expected available binding: %#v", body)
	}
	if _, hasSnap := body["snapshot"]; hasSnap {
		t.Fatalf("probe=1 should omit snapshot: %#v", body)
	}
}

func TestTrimSnapshotMessagesAnchorsOnPersistedMessage(t *testing.T) {
	msgs := make([]piChatMessage, 0, 20)
	for i := 0; i < 10; i++ {
		msgs = append(msgs, piChatMessage{ID: fmt.Sprintf("p%d", i), Role: "assistant", Text: "ok"})
	}
	// Put live/tool messages right at the 10-from-end boundary (index 10, 11).
	msgs = append(msgs,
		piChatMessage{ID: "tool:call1", Role: "tool", Text: "out"},
		piChatMessage{ID: "live:1", Role: "assistant", Text: "partial", Streaming: true},
	)
	for i := 12; i < 20; i++ {
		msgs = append(msgs, piChatMessage{ID: fmt.Sprintf("p%d", i), Role: "user", Text: "hi"})
	}
	snap := piChatSnapshot{Instance: "launch-a", SessionID: "pi-session-a", Messages: msgs}
	trimmed := trimSnapshotMessages(snap, 10)
	if !trimmed.HistoryHasMore || !trimmed.Truncated {
		t.Fatalf("expected HistoryHasMore and Truncated: %#v", trimmed)
	}
	if trimmed.HistoryCursor != "p12" || trimmed.Messages[0].ID != "p12" || len(trimmed.Messages) != 8 {
		t.Fatalf("expected cut anchored at p12, got cursor=%q first=%q len=%d", trimmed.HistoryCursor, trimmed.Messages[0].ID, len(trimmed.Messages))
	}
}

func TestPiChatSinceRevisionAndDeltaStream(t *testing.T) {
	f := setupPiChat(t)
	longQuestion := strings.Repeat("ask ", 80)
	longPrefix := strings.Repeat("word ", 80)
	f.snapshot.Store(`{"instance":"launch-a","session_id":"pi-session-a","revision":1,"state":"running","model":"faux","messages":[{"id":"u1","role":"user","text":"` + longQuestion + `"},{"id":"a1","role":"assistant","text":"` + longPrefix + `","streaming":true}]}`)

	server := httptest.NewServer(piChatMux())
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	url := server.URL + f.target("/api/pi-chat/events") + "&instance=launch-a&since_revision=1&since_session_id=pi-session-a&delta=1"
	req, _ := http.NewRequestWithContext(ctx, "GET", url, nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	reader := bufio.NewReader(res.Body)

	// Matching since_revision emits event: ready instead of re-sending snapshot.
	ev, data := readSSEFrame(t, reader)
	if ev != "ready" || !strings.Contains(data, `"revision":1`) {
		t.Fatalf("expected ready rev 1, got ev=%q data=%q", ev, data)
	}

	// Streaming text append emits event: delta with append_text.
	f.snapshot.Store(`{"instance":"launch-a","session_id":"pi-session-a","revision":2,"state":"running","model":"faux","messages":[{"id":"u1","role":"user","text":"` + longQuestion + `"},{"id":"a1","role":"assistant","text":"` + longPrefix + `more","streaming":true}]}`)
	ev, data = readSSEFrame(t, reader)
	if ev != "delta" {
		t.Fatalf("expected delta, got ev=%q data=%q", ev, data)
	}
	var d piChatDelta
	if err := json.Unmarshal([]byte(data), &d); err != nil {
		t.Fatal(err)
	}
	if d.BaseRevision != 1 || d.Revision != 2 || d.AppendText == nil || d.AppendText.ID != "a1" || d.AppendText.Chunk != "more" {
		t.Fatalf("unexpected append delta: %#v", d)
	}

	// New message emits upsert_messages + message_ids.
	f.snapshot.Store(`{"instance":"launch-a","session_id":"pi-session-a","revision":3,"state":"idle","model":"faux","messages":[{"id":"u1","role":"user","text":"` + longQuestion + `"},{"id":"a1","role":"assistant","text":"` + longPrefix + `more"},{"id":"u2","role":"user","text":"followup"}]}`)
	ev, data = readSSEFrame(t, reader)
	if ev != "delta" {
		t.Fatalf("expected delta for new msg, got ev=%q data=%q", ev, data)
	}
	d = piChatDelta{}
	if err := json.Unmarshal([]byte(data), &d); err != nil {
		t.Fatal(err)
	}
	if len(d.MessageIDs) != 3 || len(d.UpsertMessages) != 2 {
		t.Fatalf("expected 3 message_ids and 2 upserts (a1 streaming->false + u2), got %#v", d)
	}

	// history_generation bump forces full snapshot.
	f.snapshot.Store(`{"instance":"launch-a","session_id":"pi-session-a","history_generation":1,"revision":4,"state":"idle","model":"faux","messages":[{"id":"u3","role":"user","text":"new branch"}]}`)
	ev, data = readSSEFrame(t, reader)
	if ev != "snapshot" || !strings.Contains(data, "new branch") {
		t.Fatalf("expected snapshot after history_generation change, got ev=%q data=%q", ev, data)
	}
}

func TestPiChatSinceRevisionMismatchSendsFullSnapshot(t *testing.T) {
	f := setupPiChat(t)
	server := httptest.NewServer(piChatMux())
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	url := server.URL + f.target("/api/pi-chat/events") + "&instance=launch-a&since_revision=99&since_session_id=pi-session-a&delta=1"
	req, _ := http.NewRequestWithContext(ctx, "GET", url, nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	ev, data := readSSEFrame(t, bufio.NewReader(res.Body))
	if ev != "snapshot" || !strings.Contains(data, "hello") {
		t.Fatalf("expected snapshot on mismatch, got ev=%q data=%q", ev, data)
	}
}

func startLongPollPiChatFixture(t *testing.T, waitHandler func(w http.ResponseWriter, r *http.Request), snap *atomic.Value, sessionID *atomic.Value, agent string) *piChatFixture {
	t.Helper()
	f := setupPiChat(t)
	if agent != "" {
		f.registry.Agent = agent
	}
	sockFile, err := os.CreateTemp("/tmp", "devx-pi-chat-*.sock")
	if err != nil {
		t.Fatal(err)
	}
	sock := sockFile.Name()
	sockFile.Close()
	os.Remove(sock)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(sock, 0600); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /snapshot", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(snap.Load().(string)))
	})
	mux.HandleFunc("GET /wait", waitHandler)
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close(); _ = ln.Close(); _ = os.Remove(sock) })
	f.registry.Socket = sock
	if sessionID != nil {
		f.registry.SessionID = sessionID.Load().(string)
	}
	f.writeRegistry(t)
	return f
}

func TestPiChatEventsLongPollWakeTimeoutAndOffline(t *testing.T) {
	oldWait := piChatWaitDuration
	piChatWaitDuration = 150 * time.Millisecond
	t.Cleanup(func() { piChatWaitDuration = oldWait })

	var snap atomic.Value
	snap.Store(`{"instance":"launch-a","session_id":"pi-session-a","revision":1,"state":"idle","model":"faux","messages":[{"id":"m1","role":"user","text":"one"}]}`)
	notify := make(chan struct{}, 1)
	var waitCalls atomic.Int32
	f := startLongPollPiChatFixture(t, func(w http.ResponseWriter, r *http.Request) {
		waitCalls.Add(1)
		since, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
		if since < 2 {
			select {
			case <-notify:
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(snap.Load().(string)))
				return
			case <-time.After(150 * time.Millisecond):
				w.WriteHeader(http.StatusNoContent)
				return
			case <-r.Context().Done():
				return
			}
		}
		select {
		case <-time.After(150 * time.Millisecond):
			w.WriteHeader(http.StatusNoContent)
		case <-r.Context().Done():
		}
	}, &snap, nil, "")

	server := httptest.NewServer(piChatMux())
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+f.target("/api/pi-chat/events")+"&instance=launch-a", nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	reader := bufio.NewReader(res.Body)
	if ev, data := readSSEFrame(t, reader); ev != "snapshot" || !strings.Contains(data, `"revision":1`) {
		t.Fatalf("expected initial rev 1, got %q %q", ev, data)
	}

	// Push update wakes /wait immediately (<100ms).
	start := time.Now()
	snap.Store(`{"instance":"launch-a","session_id":"pi-session-a","revision":2,"state":"idle","model":"faux","messages":[{"id":"m1","role":"user","text":"two"}]}`)
	notify <- struct{}{}
	if ev, data := readSSEFrame(t, reader); ev != "snapshot" || !strings.Contains(data, `"revision":2`) {
		t.Fatalf("expected pushed rev 2, got %q %q", ev, data)
	}
	if time.Since(start) >= 120*time.Millisecond {
		t.Fatalf("expected immediate /wait wake, took %v", time.Since(start))
	}

	// Delete registry; after next 204 timeout, server verifies binding and sends offline.
	if err := os.Remove(filepath.Join(f.sess.Path, ".devx", "pi-chat", "42.json")); err != nil {
		t.Fatal(err)
	}
	if ev, _ := readSSEFrame(t, reader); ev != "offline" {
		t.Fatalf("expected offline after registry removal, got %q", ev)
	}
	if waitCalls.Load() < 2 {
		t.Fatalf("expected /wait to be used, got %d calls", waitCalls.Load())
	}
}

func TestPiChatEventsLongPoll404FallbackAndAgySwitch(t *testing.T) {
	// 1) 404 from /wait falls back smoothly to 250ms polling.
	var snap atomic.Value
	snap.Store(`{"instance":"launch-a","session_id":"pi-session-a","revision":1,"state":"idle","model":"faux","messages":[{"id":"m1","role":"user","text":"one"}]}`)
	var waitCalls atomic.Int32
	f := startLongPollPiChatFixture(t, func(w http.ResponseWriter, r *http.Request) {
		waitCalls.Add(1)
		http.NotFound(w, r)
	}, &snap, nil, "")
	srv := httptest.NewServer(piChatMux())
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+f.target("/api/pi-chat/events")+"&instance=launch-a", nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	reader := bufio.NewReader(res.Body)
	_, _ = readSSEFrame(t, reader)
	snap.Store(`{"instance":"launch-a","session_id":"pi-session-a","revision":2,"state":"idle","model":"faux","messages":[{"id":"m1","role":"user","text":"two"}]}`)
	if ev, data := readSSEFrame(t, reader); ev != "snapshot" || !strings.Contains(data, `"revision":2`) {
		t.Fatalf("expected fallback poll rev 2, got %q %q", ev, data)
	}
	if waitCalls.Load() != 1 {
		t.Fatalf("expected exactly one /wait probe before falling back, got %d", waitCalls.Load())
	}
	cancel()

	// 2) agy /new conversation switch while /wait returns 409 re-reads registry and stays alive.
	var agySnap atomic.Value
	var agySID atomic.Value
	agySID.Store("pi-session-a")
	agySnap.Store(`{"agent":"agy","instance":"launch-a","session_id":"pi-session-a","revision":1,"state":"idle","model":"faux","messages":[{"id":"m1","role":"user","text":"old"}]}`)
	var agyRef *piChatFixture
	var switched atomic.Bool
	agyRef = startLongPollPiChatFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if switched.CompareAndSwap(false, true) {
			agySID.Store("pi-session-b")
			agySnap.Store(`{"agent":"agy","instance":"launch-a","session_id":"pi-session-b","revision":2,"state":"idle","model":"faux","messages":[{"id":"m2","role":"user","text":"new"}]}`)
			agyRef.registry.SessionID = "pi-session-b"
			agyRef.writeRegistry(t)
			w.WriteHeader(http.StatusConflict)
			return
		}
		time.Sleep(150 * time.Millisecond)
		w.WriteHeader(http.StatusNoContent)
	}, &agySnap, &agySID, "agy")
	ctx2, cancel2 := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel2()
	req2, _ := http.NewRequestWithContext(ctx2, http.MethodGet, srv.URL+agyRef.target("/api/pi-chat/events")+"&instance=launch-a", nil)
	res2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	defer res2.Body.Close()
	r2 := bufio.NewReader(res2.Body)
	if ev, data := readSSEFrame(t, r2); ev != "snapshot" || !strings.Contains(data, "old") {
		t.Fatalf("expected initial agy snapshot, got %q %q", ev, data)
	}
	if ev, data := readSSEFrame(t, r2); ev != "snapshot" || !strings.Contains(data, "pi-session-b") {
		t.Fatalf("expected switched agy snapshot, got %q %q", ev, data)
	}
}

func TestPiChatEventsLongPollErrorPacesRetries(t *testing.T) {
	var snap atomic.Value
	snap.Store(`{"instance":"launch-a","session_id":"pi-session-a","revision":1,"state":"idle","model":"faux","messages":[{"id":"m1","role":"user","text":"one"}]}`)
	var waitCalls atomic.Int32
	f := startLongPollPiChatFixture(t, func(w http.ResponseWriter, r *http.Request) {
		waitCalls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}, &snap, nil, "")
	srv := httptest.NewServer(piChatMux())
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+f.target("/api/pi-chat/events")+"&instance=launch-a", nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	reader := bufio.NewReader(res.Body)
	if ev, data := readSSEFrame(t, reader); ev != "snapshot" || !strings.Contains(data, `"revision":1`) {
		t.Fatalf("expected initial rev 1, got %q %q", ev, data)
	}
	time.Sleep(350 * time.Millisecond)
	cancel()
	if calls := waitCalls.Load(); calls == 0 || calls > 3 {
		t.Fatalf("expected /wait error retries to be paced (1..3 in 350ms), got %d", calls)
	}
}

func TestPiChatEventsFallbackThrottlesTmuxRevalidation(t *testing.T) {
	invalidatePiChatSessionsCache()
	t.Cleanup(invalidatePiChatSessionsCache)

	var snap atomic.Value
	snap.Store(`{"instance":"launch-a","session_id":"pi-session-a","revision":1,"state":"idle","model":"faux","messages":[{"id":"m1","role":"user","text":"one"}]}`)
	f := startLongPollPiChatFixture(t, func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}, &snap, nil, "")

	var tmuxCalls atomic.Int32
	oldOut := execTmuxOutput
	execTmuxOutput = func(args ...string) ([]byte, error) {
		tmuxCalls.Add(1)
		return oldOut(args...)
	}
	t.Cleanup(func() { execTmuxOutput = oldOut })

	srv := httptest.NewServer(piChatMux())
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+f.target("/api/pi-chat/events")+"&instance=launch-a", nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	reader := bufio.NewReader(res.Body)
	if ev, data := readSSEFrame(t, reader); ev != "snapshot" || !strings.Contains(data, `"revision":1`) {
		t.Fatalf("expected initial rev 1, got %q %q", ev, data)
	}
	// Stream snapshot update within ~250ms while tmux revalidation stays throttled to 1s.
	time.Sleep(150 * time.Millisecond)
	snap.Store(`{"instance":"launch-a","session_id":"pi-session-a","revision":2,"state":"idle","model":"faux","messages":[{"id":"m1","role":"user","text":"two"}]}`)
	if ev, data := readSSEFrame(t, reader); ev != "snapshot" || !strings.Contains(data, `"revision":2`) {
		t.Fatalf("expected rev 2, got %q %q", ev, data)
	}
	time.Sleep(450 * time.Millisecond)
	if calls := tmuxCalls.Load(); calls > 2 {
		t.Fatalf("expected tmux revalidation throttled during fallback polling (<=2 calls in ~700ms), got %d", calls)
	}

	// Removing registry still transitions to offline on the next 1s revalidation.
	if err := os.Remove(filepath.Join(f.sess.Path, ".devx", "pi-chat", "42.json")); err != nil {
		t.Fatal(err)
	}
	if ev, _ := readSSEFrame(t, reader); ev != "offline" {
		t.Fatalf("expected offline after registry removal, got %q", ev)
	}
}
