package web

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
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
