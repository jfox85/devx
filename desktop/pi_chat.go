package main

// Pi Chat has a deliberately narrow native transport. WKWebView's custom
// scheme can lose POST bodies and cannot reliably carry long-lived SSE. Calls
// stay on the launch's private loopback server; the API token never crosses
// into JavaScript and the server still validates every session/pane binding.
import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jfox85/devx/session"
)

const nativePiChatBodyLimit = 32 << 20 // Allows JSON escaping of the bounded transcript.
const nativePiChatCommandLimit = 5 << 20
const nativePiChatEventName = "devx:pi-chat"

var nativePiChatID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// Match the web history cursor contract without widening launch identities.
var nativePiChatHistoryCursor = regexp.MustCompile(`^[A-Za-z0-9_:|.\-]{1,256}$`)
var nativePiChatRequestID = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// NativePiChatRequest selects a fixed operation, never an arbitrary URL.
type NativePiChatRequest struct {
	SessionID         string `json:"session_id,omitempty"`
	HistoryGeneration int64  `json:"history_generation,omitempty"`
	MessageID         string `json:"message_id,omitempty"`
	ImageIndex        int    `json:"index,omitempty"`
	Operation         string `json:"operation"`
	Session           string `json:"session"`
	Window            int    `json:"window"`
	Instance          string `json:"instance,omitempty"`
	RequestID         string `json:"request_id,omitempty"`
	Payload           string `json:"payload,omitempty"`
	Before            string `json:"before,omitempty"`
	Limit             int    `json:"limit,omitempty"`
}
type NativePiChatResponse struct {
	Status int    `json:"status"`
	Body   string `json:"body"`
}
type NativePiChatEvent struct {
	ID   string `json:"id"`
	Type string `json:"type"`
	Data string `json:"data"`
}

func nativePiChatURL(addr string, arg NativePiChatRequest) (string, string, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || host != "127.0.0.1" || port == "" {
		return "", "", fmt.Errorf("invalid private server address")
	}
	if !session.IsValidSessionName(arg.Session) || arg.Window < 0 {
		return "", "", fmt.Errorf("invalid Pi chat target")
	}
	query := url.Values{"name": {arg.Session}, "window": {strconv.Itoa(arg.Window)}}
	path, method := "", "GET"
	switch arg.Operation {
	case "windows":
		path = "/api/windows"
	case "discover":
		path = "/api/pi-chat"
	case "capabilities", "history":
		path = "/api/pi-chat/" + arg.Operation
		if !nativePiChatID.MatchString(arg.Instance) {
			return "", "", fmt.Errorf("invalid Pi connection")
		}
		query.Set("instance", arg.Instance)
		if arg.Operation == "history" {
			limit := arg.Limit
			if limit == 0 {
				limit = 50
			}
			if limit < 1 || limit > 100 || (arg.Before != "" && !nativePiChatHistoryCursor.MatchString(arg.Before)) {
				return "", "", fmt.Errorf("invalid Pi history cursor")
			}
			query.Set("limit", strconv.Itoa(limit))
			if arg.Before != "" {
				query.Set("before", arg.Before)
			}
		}
	case "image":
		if !nativePiChatID.MatchString(arg.Instance) || !nativePiChatID.MatchString(arg.SessionID) || !regexp.MustCompile(`^[A-Za-z0-9:._-]{1,256}$`).MatchString(arg.MessageID) || arg.ImageIndex < 0 || arg.ImageIndex > 7 || arg.HistoryGeneration < 0 || arg.HistoryGeneration > 9007199254740991 {
			return "", "", fmt.Errorf("invalid Pi image target")
		}
		path = "/api/pi-chat/image"
		query.Set("instance", arg.Instance)
		query.Set("session_id", arg.SessionID)
		query.Set("message_id", arg.MessageID)
		query.Set("history_generation", strconv.FormatInt(arg.HistoryGeneration, 10))
		query.Set("index", strconv.Itoa(arg.ImageIndex))
	case "command":
		path = "/api/pi-chat/commands"
		method = "POST"
		if len(arg.Payload) == 0 || len(arg.Payload) > nativePiChatCommandLimit || !json.Valid([]byte(arg.Payload)) {
			return "", "", fmt.Errorf("invalid Pi command JSON")
		}
	case "receipt":
		path = "/api/pi-chat/commands"
		if !nativePiChatID.MatchString(arg.Instance) || !nativePiChatRequestID.MatchString(arg.RequestID) {
			return "", "", fmt.Errorf("invalid Pi receipt target")
		}
		query.Set("instance", arg.Instance)
		query.Set("request_id", arg.RequestID)
	case "events":
		path = "/api/pi-chat/events"
		if !nativePiChatID.MatchString(arg.Instance) {
			return "", "", fmt.Errorf("invalid Pi stream target")
		}
		query.Set("instance", arg.Instance)
	default:
		return "", "", fmt.Errorf("unsupported Pi chat operation")
	}
	return "http://" + addr + path + "?" + query.Encode(), method, nil
}
func nativePiChatClient() *http.Client {
	// Do not honor proxy environment variables or follow redirects with the
	// private API credential, even if a handler is accidentally reconfigured.
	return &http.Client{Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true, ResponseHeaderTimeout: 6 * time.Second}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}
func nativePiChatHTTPRequest(ctx context.Context, addr, token string, arg NativePiChatRequest) (*http.Request, error) {
	endpoint, method, err := nativePiChatURL(addr, arg)
	if err != nil {
		return nil, err
	}
	var body io.Reader
	if method == "POST" {
		body = strings.NewReader(arg.Payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return nil, fmt.Errorf("invalid Pi chat request")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if method == "POST" {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "http://"+addr)
	}
	return req, nil
}
func requestNativePiChat(ctx context.Context, addr, token string, arg NativePiChatRequest) (NativePiChatResponse, error) {
	if arg.Operation == "events" {
		return NativePiChatResponse{}, fmt.Errorf("use the Pi stream subscription")
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	req, err := nativePiChatHTTPRequest(ctx, addr, token, arg)
	if err != nil {
		return NativePiChatResponse{}, err
	}
	client := nativePiChatClient()
	defer client.CloseIdleConnections()
	res, err := client.Do(req)
	if err != nil {
		return NativePiChatResponse{}, fmt.Errorf("Pi chat request failed")
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, nativePiChatBodyLimit+1))
	if err != nil || len(body) > nativePiChatBodyLimit {
		return NativePiChatResponse{}, fmt.Errorf("Pi chat response incomplete or too large")
	}
	return NativePiChatResponse{Status: res.StatusCode, Body: string(body)}, nil
}

// PiChatRequest is the only native HTTP-like binding. Its operation allowlist
// deliberately excludes arbitrary paths, headers, hosts and session files.
func (h *Host) PiChatRequest(arg NativePiChatRequest) (NativePiChatResponse, error) {
	if h.server == nil || h.ctx == nil {
		return NativePiChatResponse{}, fmt.Errorf("desktop host not ready")
	}
	return requestNativePiChat(h.ctx, h.server.Addr(), h.server.Token(), arg)
}

// All stream state belongs to the Host so leaving a view or shutting down the
// app cancels the actual HTTP request, not just its JavaScript listener.
type nativePiChatSubscription struct{ cancel context.CancelFunc }
type nativePiChatTransport struct {
	mu            sync.Mutex
	subscriptions map[string]*nativePiChatSubscription
}

func (t *nativePiChatTransport) subscribe(ctx context.Context, addr, token, id string, arg NativePiChatRequest, emit func(NativePiChatEvent)) error {
	if !nativePiChatID.MatchString(id) {
		return fmt.Errorf("invalid Pi subscription id")
	}
	arg.Operation = "events"
	ctx, cancel := context.WithCancel(ctx)
	req, err := nativePiChatHTTPRequest(ctx, addr, token, arg)
	if err != nil {
		cancel()
		return err
	}
	subscription := &nativePiChatSubscription{cancel: cancel}
	t.mu.Lock()
	if t.subscriptions == nil {
		t.subscriptions = make(map[string]*nativePiChatSubscription)
	}
	if len(t.subscriptions) >= 4 || t.subscriptions[id] != nil {
		t.mu.Unlock()
		cancel()
		return fmt.Errorf("Pi subscription limit reached or id in use")
	}
	t.subscriptions[id] = subscription
	t.mu.Unlock()
	send := func(kind, data string) {
		t.mu.Lock()
		current := t.subscriptions[id] == subscription
		t.mu.Unlock()
		if current && ctx.Err() == nil {
			emit(NativePiChatEvent{ID: id, Type: kind, Data: data})
		}
	}
	go func() {
		defer cancel()
		defer func() {
			t.mu.Lock()
			if t.subscriptions[id] == subscription {
				delete(t.subscriptions, id)
			}
			t.mu.Unlock()
		}()
		client := nativePiChatClient()
		defer client.CloseIdleConnections()
		res, err := client.Do(req)
		if err != nil {
			send("error", `{"error":"Pi stream disconnected"}`)
			return
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
			send("error", `{"error":"Pi stream unavailable"}`)
			return
		}
		offline := false
		err = readNativePiChatEvents(ctx, res.Body, func(kind, data string) {
			if kind == "offline" {
				offline = true
			}
			send(kind, data)
		})
		if !offline && ctx.Err() == nil {
			_ = err
			send("error", `{"error":"Pi stream ended; reconnect to refresh"}`)
		}
	}()
	return nil
}
func (t *nativePiChatTransport) unsubscribe(id string) {
	t.mu.Lock()
	subscription := t.subscriptions[id]
	delete(t.subscriptions, id)
	t.mu.Unlock()
	if subscription != nil {
		subscription.cancel()
	}
}
func (t *nativePiChatTransport) shutdown() {
	t.mu.Lock()
	subscriptions := t.subscriptions
	t.subscriptions = nil
	t.mu.Unlock()
	for _, subscription := range subscriptions {
		subscription.cancel()
	}
}
func readNativePiChatEvents(ctx context.Context, body io.Reader, emit func(string, string)) error {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 64<<10), nativePiChatBodyLimit)
	kind := ""
	var data strings.Builder
	for scanner.Scan() {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		line := scanner.Text()
		if line == "" {
			if data.Len() > 0 && (kind == "snapshot" || kind == "offline") {
				emit(kind, strings.TrimSuffix(data.String(), "\n"))
			}
			kind = ""
			data.Reset()
			continue
		}
		if strings.HasPrefix(line, "event:") {
			kind = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		}
		if strings.HasPrefix(line, "data:") {
			value := strings.TrimPrefix(line, "data:")
			value = strings.TrimPrefix(value, " ")
			if data.Len()+len(value)+1 > nativePiChatBodyLimit {
				return fmt.Errorf("Pi stream event too large")
			}
			data.WriteString(value)
			data.WriteByte('\n')
		}
	}
	return scanner.Err()
}
func (h *Host) PiChatSubscribe(id, sessionName string, window int, instance string) error {
	if h.server == nil || h.ctx == nil {
		return fmt.Errorf("desktop host not ready")
	}
	return h.piChat.subscribe(h.ctx, h.server.Addr(), h.server.Token(), id, NativePiChatRequest{Session: sessionName, Window: window, Instance: instance}, func(event NativePiChatEvent) {
		data, _ := json.Marshal(event)
		h.dispatchEvent(nativePiChatEventName, string(data))
	})
}
func (h *Host) PiChatUnsubscribe(id string) { h.piChat.unsubscribe(id) }
