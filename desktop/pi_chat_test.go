package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestNativePiChatRequestPreservesBodyAndKeepsTokenNative(t *testing.T) {
	const secret = "native-only-test-token"
	payload := `{"instance":"launch","session_id":"pi-session","request_id":"11111111-1111-4111-8111-111111111111","action":"send","text":"hello"}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+secret {
			t.Error("missing native auth")
		}
		if r.URL.Path != "/api/pi-chat/commands" || r.URL.Query().Get("name") != "dev/test" || r.URL.Query().Get("window") != "2" {
			t.Errorf("wrong destination %s", r.URL.String())
		}
		if r.Method != "POST" {
			t.Error("wrong method")
		}
		data, _ := io.ReadAll(r.Body)
		if string(data) != payload {
			t.Errorf("body lost: %s", data)
		}
		if r.Header.Get("Origin") != "http://"+r.Host {
			t.Error("missing origin")
		}
		w.WriteHeader(409)
		io.WriteString(w, `{"error":"connection changed"}`)
	}))
	defer server.Close()
	response, err := requestNativePiChat(context.Background(), strings.TrimPrefix(server.URL, "http://"), secret, NativePiChatRequest{Operation: "command", Session: "dev/test", Window: 2, Payload: payload})
	if err != nil {
		t.Fatal(err)
	}
	if response.Status != 409 || response.Body != `{"error":"connection changed"}` {
		t.Fatalf("%+v", response)
	}
	data, _ := json.Marshal(response)
	if strings.Contains(string(data), secret) {
		t.Fatal("token exposed")
	}
}
func TestNativePiChatRoutesAreNarrowAndEncoded(t *testing.T) {
	for _, op := range []string{"windows", "discover", "receipt"} {
		raw, method, err := nativePiChatURL("127.0.0.1:43210", NativePiChatRequest{Operation: op, Session: "branch/name", Window: 3, Instance: "launch", RequestID: "11111111-1111-4111-8111-111111111111"})
		if err != nil {
			t.Fatal(err)
		}
		parsed, _ := url.Parse(raw)
		if parsed.Host != "127.0.0.1:43210" || parsed.Query().Get("name") != "branch/name" || method != "GET" {
			t.Fatalf("%s %s", method, raw)
		}
	}
	for _, tc := range []struct {
		addr    string
		request NativePiChatRequest
	}{
		{"example.com:80", NativePiChatRequest{Operation: "discover", Session: "work"}},
		{"127.0.0.1:80", NativePiChatRequest{Operation: "http://evil", Session: "work"}},
		{"127.0.0.1:80", NativePiChatRequest{Operation: "discover", Session: "../other"}},
		{"127.0.0.1:80", NativePiChatRequest{Operation: "discover", Session: "work", Window: -1}},
		{"127.0.0.1:80", NativePiChatRequest{Operation: "receipt", Session: "work", Instance: "valid", RequestID: "not-valid"}},
	} {
		if _, _, err := nativePiChatURL(tc.addr, tc.request); err == nil {
			t.Fatalf("accepted %+v", tc)
		}
	}
}
func TestNativePiChatDoesNotFollowRedirectOrLeakCredential(t *testing.T) {
	reached := false
	external := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reached = true }))
	defer external.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, external.URL, 302) }))
	defer server.Close()
	res, err := requestNativePiChat(context.Background(), strings.TrimPrefix(server.URL, "http://"), "private", NativePiChatRequest{Operation: "windows", Session: "work"})
	if err != nil {
		t.Fatal(err)
	}
	if reached || res.Status != 302 {
		t.Fatalf("redirect followed: %v status %d", reached, res.Status)
	}
}
func TestNativePiChatStreamCancelsAndFencesLateEvents(t *testing.T) {
	closed := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer private" {
			t.Error("missing stream authorization")
		}
		if r.URL.Path != "/api/pi-chat/events" || r.URL.Query().Get("instance") != "launch" {
			t.Error("wrong stream target")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "event: snapshot\ndata: {\"revision\":1}\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		close(closed)
	}))
	defer server.Close()
	var transport nativePiChatTransport
	events := make(chan NativePiChatEvent, 4)
	err := transport.subscribe(context.Background(), strings.TrimPrefix(server.URL, "http://"), "private", "subscription-one", NativePiChatRequest{Operation: "discover", Session: "work", Window: 0, Instance: "launch"}, func(e NativePiChatEvent) { events <- e })
	if err != nil {
		t.Fatal(err)
	}
	select {
	case event := <-events:
		if event.ID != "subscription-one" || event.Type != "snapshot" || event.Data != `{"revision":1}` {
			t.Fatalf("%+v", event)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no initial snapshot")
	}
	transport.unsubscribe("subscription-one")
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		t.Fatal("stream did not cancel")
	}
	select {
	case event := <-events:
		t.Fatalf("late event after unsubscribe %+v", event)
	case <-time.After(30 * time.Millisecond):
	}
}
func TestNativePiChatSSESupportsMultilineAndIgnoresComments(t *testing.T) {
	var events []NativePiChatEvent
	err := readNativePiChatEvents(context.Background(), strings.NewReader(": ping\n\nevent: snapshot\ndata: first\ndata: second\n\nevent: offline\ndata: {}\n\n"), func(kind, data string) { events = append(events, NativePiChatEvent{Type: kind, Data: data}) })
	if err != nil || len(events) != 2 || events[0].Data != "first\nsecond" || events[1].Type != "offline" {
		t.Fatalf("%+v %v", events, err)
	}
}

func TestNativePiChatHistoryAndCapabilitiesAreBounded(t *testing.T) {
	for _, operation := range []string{"history", "capabilities"} {
		endpoint, method, err := nativePiChatURL("127.0.0.1:43210", NativePiChatRequest{Operation: operation, Session: "work", Window: 1, Instance: "launch", Before: "entry_a", Limit: 30})
		if err != nil {
			t.Fatal(err)
		}
		parsed, _ := url.Parse(endpoint)
		if method != "GET" || parsed.Path != "/api/pi-chat/"+operation || parsed.Query().Get("instance") != "launch" {
			t.Fatalf("%s %s", method, endpoint)
		}
		if operation == "history" && (parsed.Query().Get("before") != "entry_a" || parsed.Query().Get("limit") != "30") {
			t.Fatal(endpoint)
		}
	}
	for _, arg := range []NativePiChatRequest{
		{Operation: "history", Session: "work", Instance: "launch", Limit: 101},
		{Operation: "history", Session: "work", Instance: "launch", Limit: -1},
		{Operation: "history", Session: "work", Instance: "launch", Before: "../../secret"},
		{Operation: "capabilities", Session: "work"},
	} {
		if _, _, err := nativePiChatURL("127.0.0.1:43210", arg); err == nil {
			t.Fatalf("accepted %+v", arg)
		}
	}
	payload := `{"action":"send","text":"` + strings.Repeat("x", 500<<10) + `"}`
	if _, _, err := nativePiChatURL("127.0.0.1:43210", NativePiChatRequest{Operation: "command", Session: "work", Payload: payload}); err != nil {
		t.Fatalf("attachment-capable command rejected: %v", err)
	}
	if _, _, err := nativePiChatURL("127.0.0.1:43210", NativePiChatRequest{Operation: "command", Session: "work", Payload: strings.Repeat("x", (5<<20)+1)}); err == nil {
		t.Fatal("oversize command accepted")
	}
}

func TestNativePiChatRequestCancelsStalledResponseBody(t *testing.T) {
	done := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		close(done)
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := requestNativePiChat(ctx, strings.TrimPrefix(server.URL, "http://"), "native-secret", NativePiChatRequest{Operation: "windows", Session: "work"})
	if err == nil || strings.Contains(err.Error(), "native-secret") {
		t.Fatalf("unsafe cancellation: %v", err)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("native body reader was not cancelled")
	}
}
func TestNativePiChatSubscriptionLimitAndShutdown(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer server.Close()
	var transport nativePiChatTransport
	defer transport.shutdown()
	arg := NativePiChatRequest{Session: "work", Instance: "launch"}
	subscribe := func(id string) error {
		return transport.subscribe(context.Background(), strings.TrimPrefix(server.URL, "http://"), "native-secret", id, arg, func(NativePiChatEvent) {})
	}
	for i := 0; i < 4; i++ {
		if err := subscribe(fmt.Sprintf("subscription-%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	if err := subscribe("one-too-many"); err == nil {
		t.Fatal("unbounded native streams")
	}
	if err := subscribe("subscription-0"); err == nil {
		t.Fatal("duplicate stream id accepted")
	}
	transport.shutdown()
	transport.mu.Lock()
	count := len(transport.subscriptions)
	transport.mu.Unlock()
	if count != 0 {
		t.Fatal("subscriptions survive shutdown")
	}
}

func TestNativePiChatImagesUseOnlyPinnedFixedReadRoute(t *testing.T) {
	arg := NativePiChatRequest{Operation: "image", Session: "work", Window: 1, Instance: "launch", SessionID: "pi-one", HistoryGeneration: 2, MessageID: "live:3", ImageIndex: 0}
	endpoint, method, err := nativePiChatURL("127.0.0.1:43210", arg)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(endpoint)
	if method != "GET" || u.Path != "/api/pi-chat/image" || u.Query().Get("message_id") != "live:3" || u.Query().Get("history_generation") != "2" || u.Query().Get("session_id") != "pi-one" {
		t.Fatal(endpoint)
	}
	for _, change := range []func(*NativePiChatRequest){func(v *NativePiChatRequest) { v.MessageID = "../../etc/passwd" }, func(v *NativePiChatRequest) { v.ImageIndex = 8 }, func(v *NativePiChatRequest) { v.HistoryGeneration = -1 }, func(v *NativePiChatRequest) { v.SessionID = "" }} {
		bad := arg
		change(&bad)
		if _, _, err := nativePiChatURL("127.0.0.1:43210", bad); err == nil {
			t.Fatal("unsafe image route accepted")
		}
	}
}

func TestNativePiChatHistoryToolCursorIsEncodedAndBounded(t *testing.T) {
	for _, before := range []string{"entry-a", "tool:call_123", "tool:call:provider-123", "tool:call_123|fc_456.1"} {
		endpoint, _, err := nativePiChatURL("127.0.0.1:43210", NativePiChatRequest{Operation: "history", Session: "work", Window: 1, Instance: "launch", Before: before})
		if err != nil {
			t.Fatalf("valid cursor %q: %v", before, err)
		}
		parsed, err := url.Parse(endpoint)
		if err != nil || parsed.Query().Get("before") != before || len(parsed.Query()) != 5 {
			t.Fatalf("cursor lost or escaped query fields: %s (%v)", endpoint, err)
		}
		if strings.Contains(before, ":") && !strings.Contains(parsed.RawQuery, "%3A") {
			t.Fatalf("tool cursor was not query-encoded: %s", endpoint)
		}
	}
	for _, before := range []string{"../other", "tool:../other", "tool:call?limit=100", "tool:call&limit=100", "tool:call#fragment", "tool:call%2Fother", "tool:call\nother", strings.Repeat("x", 257)} {
		if _, _, err := nativePiChatURL("127.0.0.1:43210", NativePiChatRequest{Operation: "history", Session: "work", Instance: "launch", Before: before}); err == nil {
			t.Fatalf("accepted unsafe cursor %q", before)
		}
	}
}
