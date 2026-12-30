package web

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// History cursors are projected message IDs, including tool:<provider call ID>.
// They are opaque lookup keys, never paths; provider IDs can contain | or dots.
var piChatHistoryCursor = regexp.MustCompile(`^[A-Za-z0-9_:|.\-]{1,256}$`)

type piChatImage struct {
	Type     string `json:"type"`
	MIMEType string `json:"mimeType"`
	Data     string `json:"data"`
}
type piChatTextAttachment struct {
	Name     string `json:"name"`
	MIMEType string `json:"mimeType"`
	Text     string `json:"text"`
}
type piChatQueueItem struct {
	RequestID string `json:"request_id"`
	Delivery  string `json:"delivery"`
	Text      string `json:"text"`
	Status    string `json:"status"`
}
type piChatCommandResult struct {
	Text string `json:"text,omitempty"`
}
type piChatHistoryPage struct {
	HistoryGeneration int64           `json:"history_generation"`
	Instance          string          `json:"instance"`
	SessionID         string          `json:"session_id"`
	Revision          int64           `json:"revision"`
	Messages          []piChatMessage `json:"messages"`
	Before            string          `json:"before,omitempty"`
	HasMore           bool            `json:"has_more"`
}
type piChatCommandInfo struct {
	Usage        string `json:"usage,omitempty"`
	ArgumentHint string `json:"argument_hint,omitempty"`
	Name         string `json:"name"`
	Description  string `json:"description,omitempty"`
	Source       string `json:"source"`
	Native       bool   `json:"native"`
}
type piChatModelInfo struct {
	Provider       string `json:"provider"`
	ID             string `json:"id"`
	Name           string `json:"name"`
	SupportsImages bool   `json:"supports_images"`
	// ThinkingLevels is absent for bridges that only report the current model's.
	ThinkingLevels []string `json:"thinking_levels,omitempty"`
}
type piChatCapabilities struct {
	AgentVersion      string              `json:"agent_version,omitempty"`
	Instance          string              `json:"instance"`
	SessionID         string              `json:"session_id"`
	Commands          []piChatCommandInfo `json:"commands"`
	Models            []piChatModelInfo   `json:"models"`
	ThinkingLevels    []string            `json:"thinking_levels"`
	CommandsTruncated bool                `json:"commands_truncated,omitempty"`
	ModelsTruncated   bool                `json:"models_truncated,omitempty"`
}

func validPiChatAttachments(c piChatCommand) bool {
	if len(c.Images) > 4 || len(c.Attachments) > 4 {
		return false
	}
	imageBytes, textBytes := 0, 0
	for _, image := range c.Images {
		if image.Type != "image" || len(image.Data) > 4*((1<<20)+2)/3 {
			return false
		}
		switch image.MIMEType {
		case "image/png", "image/jpeg", "image/gif", "image/webp":
		default:
			return false
		}
		data, err := base64.StdEncoding.Strict().DecodeString(image.Data)
		if err != nil || len(data) == 0 || len(data) > 1<<20 || http.DetectContentType(data) != image.MIMEType {
			return false
		}
		imageBytes += len(data)
	}
	for _, file := range c.Attachments {
		if file.Name == "" || len(file.Name) > 128 || !utf8.ValidString(file.Name) || strings.ContainsAny(file.Name, "/\\") || strings.IndexFunc(file.Name, unicode.IsControl) >= 0 || len(file.Text) > 64<<10 || !utf8.ValidString(file.Text) || strings.ContainsRune(file.Text, 0) {
			return false
		}
		switch file.MIMEType {
		case "text/plain", "text/markdown", "application/json":
		default:
			return false
		}
		textBytes += len(file.Text)
	}
	return imageBytes <= 2<<20 && textBytes <= 128<<10
}

func validPiChatCommand(c piChatCommand) bool {
	if !piChatRequestID.MatchString(c.RequestID) || !piChatStableID.MatchString(c.Instance) || !piChatStableID.MatchString(c.SessionID) || len(c.Text) > piChatMaxText || !utf8.ValidString(c.Text) {
		return false
	}
	if c.Action != "send" && (c.Delivery != "" || len(c.Images) > 0 || len(c.Attachments) > 0) {
		return false
	}
	queueAction := c.Action == "queue_update" || c.Action == "queue_remove" || c.Action == "queue_resume"
	if !queueAction && (c.QueueID != "" || c.ExpectedVersion != 0 || c.AcknowledgeUnknown) {
		return false
	}
	switch c.Action {
	case "queue_update", "queue_remove":
		if !piChatRequestID.MatchString(c.QueueID) || c.ExpectedVersion < 1 || c.ExpectedVersion > 9007199254740991 {
			return false
		}
		if c.Action == "queue_remove" {
			return c.Text == ""
		}
		return !c.AcknowledgeUnknown && !strings.HasPrefix(strings.TrimSpace(c.Text), "/")
	case "queue_resume":
		return c.QueueID == "" && c.ExpectedVersion == 0 && !c.AcknowledgeUnknown && c.Text == ""
	case "send":
		return (strings.TrimSpace(c.Text) != "" || len(c.Images) > 0 || len(c.Attachments) > 0) && (c.Delivery == "" || c.Delivery == "steer" || c.Delivery == "followUp") && validPiChatAttachments(c)
	case "stop":
		return piChatStableID.MatchString(c.RunID)
	case "command":
		return strings.HasPrefix(strings.TrimSpace(c.Text), "/") && len(strings.TrimSpace(c.Text)) > 1
	case "answer":
		if !piChatRequestID.MatchString(c.PromptID) || len(c.Value) == 0 || len(c.Value) > 6*piChatMaxText {
			return false
		}
		var value any
		if json.Unmarshal(c.Value, &value) != nil {
			return false
		}
		switch v := value.(type) {
		case nil, bool:
			return true
		case string:
			return len(v) <= piChatMaxText && utf8.ValidString(v)
		default:
			return false
		}
	case "set_model":
		return c.Provider != "" && len(c.Provider) <= 256 && c.ModelID != "" && len(c.ModelID) <= 256 && strings.IndexFunc(c.Provider+c.ModelID, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) < 0
	case "set_thinking":
		switch c.Level {
		case "off", "minimal", "low", "medium", "high", "xhigh", "max":
			return true
		}
	}
	return false
}

// Every expanded read uses the same pane/launch capability as Send. A catalog
// or history page from a replaced process must not be merged into this chat.
func piChatReadConnectionWithSnapshot(w http.ResponseWriter, r *http.Request) (*piChatConnection, piChatSnapshot, bool) {
	name, window, ok := piChatTarget(w, r)
	if !ok {
		return nil, piChatSnapshot{}, false
	}
	instance := r.URL.Query().Get("instance")
	if !piChatStableID.MatchString(instance) {
		writeJSON(w, 400, map[string]string{"error": "valid instance required"})
		return nil, piChatSnapshot{}, false
	}
	conn, err := connectPiChat(r.Context(), name, window)
	if err != nil || conn.registry.Instance != instance {
		writeJSON(w, 409, map[string]string{"error": "Pi connection changed; reconnect"})
		return nil, piChatSnapshot{}, false
	}
	snapshot, err := conn.snapshot(r.Context())
	if err != nil {
		writeJSON(w, 409, map[string]string{"error": "Pi is offline"})
		return nil, piChatSnapshot{}, false
	}
	w.Header().Set("Cache-Control", "no-store")
	return conn, snapshot, true
}

func piChatReadConnection(w http.ResponseWriter, r *http.Request) (*piChatConnection, bool) {
	conn, _, ok := piChatReadConnectionWithSnapshot(w, r)
	return conn, ok
}
func handlePiChatCapabilities(w http.ResponseWriter, r *http.Request) {
	conn, ok := piChatReadConnection(w, r)
	if !ok {
		return
	}
	var catalog piChatCapabilities
	status, err := conn.request(r.Context(), "GET", "/capabilities", nil, &catalog)
	if status == 404 {
		writeJSON(w, 404, map[string]string{"error": "Resume Pi to enable chat controls"})
		return
	}
	if err != nil || catalog.Instance != conn.registry.Instance || catalog.SessionID != conn.registry.SessionID || len(catalog.Commands) > 1000 || len(catalog.Models) > 1000 {
		writeJSON(w, 502, map[string]string{"error": "Could not load Pi controls"})
		return
	}
	writeJSON(w, 200, catalog)
}
func handlePiChatHistory(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	before := query.Get("before")
	limit := 50
	if raw := query.Get("limit"); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 1 || value > 100 {
			writeJSON(w, 400, map[string]string{"error": "history limit must be 1–100"})
			return
		}
		limit = value
	}
	if before != "" && !piChatHistoryCursor.MatchString(before) {
		writeJSON(w, 400, map[string]string{"error": "invalid history cursor"})
		return
	}
	conn, ok := piChatReadConnection(w, r)
	if !ok {
		return
	}
	params := url.Values{"limit": {strconv.Itoa(limit)}}
	if before != "" {
		params.Set("before", before)
	}
	var page piChatHistoryPage
	status, err := conn.request(r.Context(), "GET", "/history?"+params.Encode(), nil, &page)
	if status == 404 || status == 409 {
		writeJSON(w, status, map[string]string{"error": "History changed; reload this conversation"})
		return
	}
	if err != nil || page.Instance != conn.registry.Instance || page.SessionID != conn.registry.SessionID || page.Revision < 0 || len(page.Messages) > limit {
		writeJSON(w, 502, map[string]string{"error": "Could not load earlier messages"})
		return
	}
	if page.Messages == nil {
		page.Messages = []piChatMessage{}
	}
	if query.Get("tool_summary") == "1" {
		page.Messages = summarizeToolMessageSlice(page.Instance, page.SessionID, page.HistoryGeneration, page.Messages)
	}
	writeJSON(w, 200, page)
}
