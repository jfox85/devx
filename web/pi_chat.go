package web

// Pi chat is a second view of an opt-in interactive Pi, never another Pi
// process. Capability is proved by the selected pane and its private socket;
// a window title or foreground process name alone never enables this API.
import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jfox85/devx/config"
	"github.com/jfox85/devx/internal/managed"
	"github.com/jfox85/devx/session"
)

const piChatMaxSnapshot = 4 << 20
const piChatMaxText = 64 << 10

var piChatStableID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
var piChatRequestID = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
var piChatPaneID = regexp.MustCompile(`^%[0-9]+$`)
var piChatWindowID = regexp.MustCompile(`^@[0-9]+$`)
var piChatSocket = regexp.MustCompile(`^/tmp/devx-pi-chat-[A-Za-z0-9_-]+\.sock$`)

type piChatRegistry struct {
	// Agent is "" for Pi (the extension bridge) or "agy" (the ACP bridge run by
	// devx agy chat). Both serve the same snapshot/command protocol.
	Agent            string `json:"agent,omitempty"`
	Protocol         int    `json:"protocol"`
	Instance         string `json:"instance"`
	SessionID        string `json:"session_id"`
	PaneID           string `json:"pane_id"`
	PID              int    `json:"pid"`
	Socket           string `json:"socket"`
	Token            string `json:"token"`
	Worktree         string `json:"worktree"`
	SessionInstance  string `json:"session_instance"`
	SessionCreatedAt string `json:"session_created_at"`
	ReadOnly         bool   `json:"read_only,omitempty"`
	ManagedAgentID   string `json:"managed_agent_id,omitempty"`
	ContainerID      string `json:"container_id,omitempty"`
}
type piChatBinding struct {
	Instance  string `json:"instance"`
	SessionID string `json:"session_id"`
	PaneID    string `json:"pane_id"`
	WindowID  string `json:"window_id"`
}
type piChatMessage struct {
	SubagentNotice *piChatSubagentNotice `json:"subagent_notice,omitempty"`
	Images         []piChatMessageImage  `json:"images,omitempty"`
	ID             string                `json:"id"`
	Role           string                `json:"role"`
	Text           string                `json:"text"`
	Name           string                `json:"name,omitempty"`
	Error          bool                  `json:"error,omitempty"`
	// ErrorMessage is Pi's error for a failed reply; Text may be a partial reply.
	ErrorMessage string `json:"error_message,omitempty"`
	// Notice marks a command result or extension message, not a model reply.
	Notice      bool   `json:"notice,omitempty"`
	Streaming   bool   `json:"streaming,omitempty"`
	Timestamp   string `json:"timestamp,omitempty"`
	Truncated   bool   `json:"truncated,omitempty"`
	TextOmitted bool   `json:"text_omitted,omitempty"`
	TextBytes   int    `json:"text_bytes,omitempty"`
}
type piChatWaiting struct {
	ID          string   `json:"id,omitempty"`
	Kind        string   `json:"kind"`
	Title       string   `json:"title,omitempty"`
	Message     string   `json:"message,omitempty"`
	Options     []string `json:"options,omitempty"`
	Placeholder string   `json:"placeholder,omitempty"`
}
type piChatBridgeUpdate struct {
	State            string `json:"state"`
	CurrentVersion   string `json:"current_version,omitempty"`
	AvailableVersion string `json:"available_version,omitempty"`
	Reason           string `json:"reason,omitempty"`
}
type piChatSubagent struct {
	Activity    string `json:"activity,omitempty"`
	ID          string `json:"id"`
	Agent       string `json:"agent"`
	Status      string `json:"status"`
	Task        string `json:"task,omitempty"`
	CurrentTool string `json:"current_tool,omitempty"`
	Progress    string `json:"progress,omitempty"`
	Model       string `json:"model,omitempty"`
	StartedAt   string `json:"started_at,omitempty"`
	UpdatedAt   string `json:"updated_at,omitempty"`
	Summary     string `json:"summary,omitempty"`
	Source      string `json:"source"`
}
type piChatSubagents struct {
	Available   bool             `json:"available"`
	State       string           `json:"state"`
	ActiveCount int              `json:"active_count"`
	Omitted     int              `json:"omitted"`
	Error       string           `json:"error,omitempty"`
	Items       []piChatSubagent `json:"items"`
}
type piChatSnapshot struct {
	Agent           string              `json:"agent,omitempty"`
	Subagents       *piChatSubagents    `json:"subagents,omitempty"`
	BridgeUpdate    *piChatBridgeUpdate `json:"bridge_update,omitempty"`
	QueuedFollowups []piChatFollowup    `json:"queued_followups,omitempty"`
	QueuePaused     bool                `json:"queue_paused,omitempty"`
	// QueuePausedBy is "quota" when a provider limit paused the queue, not the owner.
	QueuePausedBy     string              `json:"queue_paused_by,omitempty"`
	NativePending     bool                `json:"native_pending,omitempty"`
	QueueError        string              `json:"queue_error,omitempty"`
	Instance          string              `json:"instance"`
	SessionID         string              `json:"session_id"`
	Revision          int64               `json:"revision"`
	State             string              `json:"state"`
	Activity          string              `json:"activity,omitempty"`
	Model             string              `json:"model"`
	RunID             string              `json:"run_id,omitempty"`
	Messages          []piChatMessage     `json:"messages"`
	Waiting           *piChatWaiting      `json:"waiting,omitempty"`
	Truncated         bool                `json:"truncated,omitempty"`
	Capabilities      map[string]bool     `json:"capabilities,omitempty"`
	ThinkingLevel     string              `json:"thinking_level,omitempty"`
	Queue             []piChatQueueItem   `json:"queue,omitempty"`
	HistoryCursor     string              `json:"history_cursor,omitempty"`
	HistoryHasMore    bool                `json:"history_has_more,omitempty"`
	HistoryGeneration int64               `json:"history_generation"`
	CatalogRevision   int64               `json:"catalog_revision,omitempty"`
	ReadOnly          bool                `json:"read_only,omitempty"`
	Managed           *piChatManagedState `json:"managed,omitempty"`
}
type piChatFollowup struct {
	ID                  string `json:"id"`
	Version             int64  `json:"version"`
	Text                string `json:"text"`
	Status              string `json:"status"`
	Error               string `json:"error,omitempty"`
	ImageCount          int    `json:"image_count"`
	TextAttachmentCount int    `json:"text_attachment_count"`
}
type piChatCommand struct {
	QueueID            string `json:"queue_id,omitempty"`
	ExpectedVersion    int64  `json:"expected_version,omitempty"`
	AcknowledgeUnknown bool   `json:"acknowledge_unknown,omitempty"`
	Instance           string `json:"instance"`
	SessionID          string `json:"session_id"`
	RequestID          string `json:"request_id"`
	Action             string `json:"action"`
	// AfterMessage makes the bridge refuse the command unless this is still
	// the conversation's last message.
	AfterMessage string                 `json:"after_message,omitempty"`
	Text         string                 `json:"text"`
	RunID        string                 `json:"run_id,omitempty"`
	Delivery     string                 `json:"delivery,omitempty"`
	Images       []piChatImage          `json:"images,omitempty"`
	Attachments  []piChatTextAttachment `json:"attachments,omitempty"`
	PromptID     string                 `json:"prompt_id,omitempty"`
	Value        json.RawMessage        `json:"value,omitempty"`
	Provider     string                 `json:"provider,omitempty"`
	ModelID      string                 `json:"model_id,omitempty"`
	Level        string                 `json:"level,omitempty"`
}
type piChatReceipt struct {
	RequestID string               `json:"request_id"`
	State     string               `json:"state"`
	Error     string               `json:"error,omitempty"`
	Result    *piChatCommandResult `json:"result,omitempty"`
}
type piChatConnection struct {
	registry  piChatRegistry
	binding   piChatBinding
	container *piChatContainer
	// workDir is the folder a no-worktree session runs in, from DevX's own
	// session record; "" for other sessions.
	workDir string
}

type piChatManagedState struct {
	AgentID string `json:"agent_id"`
	Lease   struct {
		Holder     string `json:"holder"`
		Generation int64  `json:"generation"`
	} `json:"lease"`
}

func validPiChatManagedBinding(sess *session.Session, registry piChatRegistry) bool {
	agentID := sess.ManagedAgent
	if sess.LocalOnly != nil {
		if sess.LocalOnly.Owner != session.LocalOnlyOwnerPiMCP || sess.LocalOnly.AgentID == "" || (agentID != "" && agentID != sess.LocalOnly.AgentID) {
			return false
		}
		agentID = sess.LocalOnly.AgentID
	}
	if agentID != "" {
		return registry.ReadOnly && registry.ManagedAgentID == agentID
	}
	return registry.ManagedAgentID == ""
}

var errPiChatUnavailable = errors.New("Pi chat is unavailable for this pane")

func registerPiChatRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/pi-chat/image", handlePiChatImage)
	mux.HandleFunc("GET /api/pi-chat/file", handlePiChatFile)
	mux.HandleFunc("GET /api/pi-chat/capabilities", handlePiChatCapabilities)
	mux.HandleFunc("GET /api/pi-chat/history", handlePiChatHistory)
	mux.HandleFunc("GET /api/pi-chat/tool-output", handlePiChatToolOutput)
	mux.HandleFunc("GET /api/pi-chat", handlePiChatDiscovery)
	mux.HandleFunc("GET /api/pi-chat/events", handlePiChatEvents)
	mux.HandleFunc("POST /api/pi-chat/commands", handlePiChatCommand)
	mux.HandleFunc("GET /api/pi-chat/commands", handlePiChatReceipt)
}

var piChatSessionsCache = struct {
	sync.Mutex
	key   string
	store *session.SessionStore
}{}

func loadSessionsReadOnly() (*session.SessionStore, error) {
	fp := session.SessionsMetadataFingerprint()
	if fp != "missing" {
		key := config.GetSessionsPath() + "|" + fp
		piChatSessionsCache.Lock()
		if piChatSessionsCache.key == key && piChatSessionsCache.store != nil {
			store := piChatSessionsCache.store
			piChatSessionsCache.Unlock()
			return store, nil
		}
		piChatSessionsCache.Unlock()
		store, err := session.LoadSessions()
		if err != nil {
			return nil, err
		}
		piChatSessionsCache.Lock()
		piChatSessionsCache.key = key
		piChatSessionsCache.store = store
		piChatSessionsCache.Unlock()
		return store, nil
	}
	return session.LoadSessions()
}

func invalidatePiChatSessionsCache() {
	piChatSessionsCache.Lock()
	piChatSessionsCache.key = ""
	piChatSessionsCache.store = nil
	piChatSessionsCache.Unlock()
}

// piChatTarget validates user input separately from capability discovery.
func piChatTarget(w http.ResponseWriter, r *http.Request) (string, string, bool) {
	name, window := r.URL.Query().Get("name"), r.URL.Query().Get("window")
	index, err := strconv.Atoi(window)
	if !session.IsValidSessionName(name) || err != nil || index < 0 || strconv.Itoa(index) != window {
		writeJSON(w, 400, map[string]string{"error": "valid name and numeric window required"})
		return "", "", false
	}
	store, err := loadSessionsReadOnly()
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "could not read session store"})
		return "", "", false
	}
	if store.Sessions[name] == nil {
		writeJSON(w, 404, map[string]string{"error": "session not found"})
		return "", "", false
	}
	return name, window, true
}

// Every discovery, command and streaming refresh verifies the current session
// record, selected active pane and socket generation. A pane selected later in
// the same window is a different command destination and must fail closed.
func connectPiChat(ctx context.Context, name, window string) (*piChatConnection, error) {
	store, err := loadSessionsReadOnly()
	if err != nil {
		return nil, errPiChatUnavailable
	}
	sess := store.Sessions[name]
	if sess == nil || !permitted(ctx, sess) || sess.Path == "" || sess.CreatedAt.IsZero() {
		return nil, errPiChatUnavailable
	}
	out, err := execTmuxOutput("display-message", "-p", "-t", exactTmuxWindowTarget(name, window), "#{pane_id}\t#{window_id}\t#{pane_dead}")
	if err != nil {
		return nil, errPiChatUnavailable
	}
	fields := strings.Split(strings.TrimSpace(string(out)), "\t")
	if len(fields) != 3 || !piChatPaneID.MatchString(fields[0]) || !piChatWindowID.MatchString(fields[1]) || fields[2] != "0" {
		return nil, errPiChatUnavailable
	}
	if sess.Target.Type == "docker" || sess.Target.Type == "gatepost" {
		conn, err := connectContainerPiChat(ctx, sess, fields[0], fields[1])
		if err != nil || !validPiChatManagedBinding(sess, conn.registry) {
			return nil, errPiChatUnavailable
		}
		return conn, nil
	}
	if sess.Target.Type != "" && sess.Target.Type != "host" {
		return nil, errPiChatUnavailable
	}
	return hostPiChat(sess, fields[0], fields[1])
}

// hostPiChat validates the worker-owned registry and socket for one pane.
// Directory hints must apply the same instance checks as live discovery.
func hostPiChat(sess *session.Session, paneID, windowID string) (*piChatConnection, error) {
	data, err := readPiChatRegistry(sess.Path, strings.TrimPrefix(paneID, "%")+".json")
	if err != nil {
		return nil, errPiChatUnavailable
	}
	var registry piChatRegistry
	if json.Unmarshal(data, &registry) != nil || !validPiChatAgent(registry.Agent) || registry.Protocol != 1 || registry.PID <= 0 || registry.PaneID != paneID || !piChatStableID.MatchString(registry.Instance) || !piChatStableID.MatchString(registry.SessionID) || len(registry.Token) < 24 || len(registry.Token) > 256 || !piChatSocket.MatchString(registry.Socket) || filepath.Clean(registry.Worktree) != filepath.Clean(sess.Path) || registry.SessionInstance != sess.InstanceID {
		return nil, errPiChatUnavailable
	}
	if !validPiChatManagedBinding(sess, registry) {
		return nil, errPiChatUnavailable
	}
	created, err := time.Parse(time.RFC3339Nano, registry.SessionCreatedAt)
	if err != nil || !created.Equal(sess.CreatedAt) || !validPiChatSocket(registry.Socket) {
		return nil, errPiChatUnavailable
	}
	conn := &piChatConnection{registry: registry, workDir: sess.WorkDir, binding: piChatBinding{Instance: registry.Instance, SessionID: registry.SessionID, PaneID: paneID, WindowID: windowID}}
	return conn, nil
}

// validPiChatAgent accepts the agents with a chat bridge.
func validPiChatAgent(agent string) bool { return agent == "" || agent == "agy" }

func (c *piChatConnection) request(ctx context.Context, method, path string, body []byte, result any) (int, error) {
	if c.container != nil {
		return c.container.request(ctx, method, path, body, result)
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	transport := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", c.registry.Socket)
	}}
	defer transport.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, method, "http://pi-chat"+path, bytes.NewReader(body))
	if err != nil {
		return 0, errPiChatUnavailable
	}
	req.Header.Set("Authorization", "Bearer "+c.registry.Token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	response, err := (&http.Client{Transport: transport, CheckRedirect: func(req *http.Request, via []*http.Request) error { return http.ErrUseLastResponse }}).Do(req)
	if err != nil {
		return 0, errPiChatUnavailable
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, piChatMaxSnapshot+1))
	if err != nil || len(data) > piChatMaxSnapshot {
		return response.StatusCode, errPiChatUnavailable
	}
	if response.StatusCode == 404 {
		return 404, nil
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return response.StatusCode, errPiChatUnavailable
	}
	if json.Unmarshal(data, result) != nil {
		return response.StatusCode, errPiChatUnavailable
	}
	return response.StatusCode, nil
}

var piChatWaitDuration = 3 * time.Second

func (c *piChatConnection) validateSnapshot(snapshot piChatSnapshot) (piChatSnapshot, error) {
	if snapshot.Agent != c.registry.Agent || snapshot.Instance != c.registry.Instance || snapshot.SessionID != c.registry.SessionID || snapshot.Revision < 0 || !(snapshot.State == "idle" || snapshot.State == "running" || snapshot.State == "waiting") {
		return piChatSnapshot{}, errPiChatUnavailable
	}
	if c.registry.ReadOnly && (!snapshot.ReadOnly || snapshot.Managed == nil || snapshot.Managed.AgentID != c.registry.ManagedAgentID) {
		return piChatSnapshot{}, errPiChatUnavailable
	}
	if snapshot.Messages == nil {
		snapshot.Messages = []piChatMessage{}
	}
	return snapshot, nil
}

func (c *piChatConnection) snapshot(ctx context.Context) (piChatSnapshot, error) {
	var snapshot piChatSnapshot
	_, err := c.request(ctx, "GET", "/snapshot", nil, &snapshot)
	if err != nil {
		return piChatSnapshot{}, errPiChatUnavailable
	}
	return c.validateSnapshot(snapshot)
}

func (c *piChatConnection) waitSnapshot(ctx context.Context, since int64, timeout time.Duration) (piChatSnapshot, bool, bool, error) {
	if c.container != nil {
		return piChatSnapshot{}, false, false, nil
	}
	waitCtx, cancel := context.WithTimeout(ctx, timeout+2*time.Second)
	defer cancel()
	transport := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", c.registry.Socket)
	}}
	defer transport.CloseIdleConnections()
	path := fmt.Sprintf("/wait?since=%d&timeout=%d", since, timeout.Milliseconds())
	req, err := http.NewRequestWithContext(waitCtx, http.MethodGet, "http://pi-chat"+path, nil)
	if err != nil {
		return piChatSnapshot{}, false, true, errPiChatUnavailable
	}
	req.Header.Set("Authorization", "Bearer "+c.registry.Token)
	response, err := (&http.Client{Transport: transport, CheckRedirect: func(req *http.Request, via []*http.Request) error { return http.ErrUseLastResponse }}).Do(req)
	if err != nil {
		return piChatSnapshot{}, false, true, errPiChatUnavailable
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusNotFound:
		return piChatSnapshot{}, false, false, nil
	case http.StatusNoContent:
		return piChatSnapshot{}, false, true, nil
	case http.StatusOK:
		data, readErr := io.ReadAll(io.LimitReader(response.Body, piChatMaxSnapshot+1))
		if readErr != nil || len(data) > piChatMaxSnapshot {
			return piChatSnapshot{}, false, true, errPiChatUnavailable
		}
		var snapshot piChatSnapshot
		if json.Unmarshal(data, &snapshot) != nil {
			return piChatSnapshot{}, false, true, errPiChatUnavailable
		}
		valid, valErr := c.validateSnapshot(snapshot)
		if valErr != nil {
			return piChatSnapshot{}, false, true, valErr
		}
		return valid, true, true, nil
	default:
		return piChatSnapshot{}, false, true, errPiChatUnavailable
	}
}
func parsePiChatMaxMessages(raw string) int {
	if raw == "" {
		return 0
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return 0
	}
	if n < 10 {
		return 10
	}
	if n > 200 {
		return 200
	}
	return n
}

func isGuaranteedPersistedMessage(m piChatMessage) bool {
	return !m.Streaming && !strings.HasPrefix(m.ID, "live:") && !strings.HasPrefix(m.ID, "tool:")
}

func trimSnapshotMessages(snap piChatSnapshot, maxMessages int) piChatSnapshot {
	if maxMessages <= 0 || len(snap.Messages) <= maxMessages {
		return snap
	}
	start := len(snap.Messages) - maxMessages
	cut := -1
	for i := start; i < len(snap.Messages); i++ {
		if isGuaranteedPersistedMessage(snap.Messages[i]) {
			cut = i
			break
		}
	}
	if cut == -1 {
		for i := start - 1; i >= 0; i-- {
			if isGuaranteedPersistedMessage(snap.Messages[i]) {
				cut = i
				break
			}
		}
	}
	if cut <= 0 {
		return snap
	}
	snap.Messages = snap.Messages[cut:]
	snap.HistoryCursor = snap.Messages[0].ID
	snap.HistoryHasMore = true
	snap.Truncated = true
	return snap
}

func parseSinceRevision(r *http.Request, instance string) (int64, bool) {
	if raw := r.URL.Query().Get("since_revision"); raw != "" {
		rev, err := strconv.ParseInt(raw, 10, 64)
		if err == nil && rev >= 0 {
			return rev, true
		}
	}
	if lastID := r.Header.Get("Last-Event-ID"); lastID != "" {
		if inst, revStr, ok := strings.Cut(lastID, ":"); ok && inst == instance {
			rev, err := strconv.ParseInt(revStr, 10, 64)
			if err == nil && rev >= 0 {
				return rev, true
			}
		}
	}
	return 0, false
}

func handlePiChatDiscovery(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	name, window, ok := piChatTarget(w, r)
	if !ok {
		return
	}
	conn, err := connectPiChat(r.Context(), name, window)
	if err != nil {
		writeJSON(w, 200, map[string]bool{"available": false})
		return
	}
	snapshot, err := conn.snapshot(r.Context())
	if err != nil {
		writeJSON(w, 200, map[string]bool{"available": false})
		return
	}
	if r.URL.Query().Get("probe") == "1" {
		writeJSON(w, 200, map[string]any{"available": true, "binding": conn.binding})
		return
	}
	if maxMessages := parsePiChatMaxMessages(r.URL.Query().Get("max_messages")); maxMessages > 0 {
		snapshot = trimSnapshotMessages(snapshot, maxMessages)
	}
	if r.URL.Query().Get("tool_summary") == "1" {
		snapshot = summarizeToolMessages(snapshot)
	}
	writeJSON(w, 200, map[string]any{"available": true, "binding": conn.binding, "snapshot": snapshot})
}
func handlePiChatCommand(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if _, managedRequest := r.Context().Value(managedKey{}).(managed.Grant); !managedRequest && !sameOriginRequest(r) {
		writeJSON(w, 403, map[string]string{"error": "same-origin request required"})
		return
	}
	name, window, ok := piChatTarget(w, r)
	if !ok {
		return
	}
	var command piChatCommand
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 5<<20))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&command) != nil || decoder.Decode(&struct{}{}) != io.EOF || !validPiChatCommand(command) {
		writeJSON(w, 400, map[string]string{"error": "invalid Pi command"})
		return
	}
	conn, err := connectPiChat(r.Context(), name, window)
	if err != nil || conn.registry.Instance != command.Instance || conn.registry.SessionID != command.SessionID {
		writeJSON(w, 409, map[string]string{"error": "Pi connection changed; reconnect before sending"})
		return
	}
	// Prove the same live Pi still serves this registry before forwarding a write.
	if snapshot, snapshotErr := conn.snapshot(r.Context()); snapshotErr != nil {
		writeJSON(w, 409, map[string]string{"error": "Pi connection is offline"})
		return
	} else if snapshot.ReadOnly || conn.registry.ReadOnly {
		writeJSON(w, 403, map[string]string{"error": "This managed Pi chat is read only; use its normal agent controls"})
		return
	}
	data, _ := json.Marshal(command)
	var receipt piChatReceipt
	status, err := conn.request(r.Context(), "POST", "/commands", data, &receipt)
	if err != nil || receipt.RequestID != command.RequestID || !validPiChatReceipt(receipt) {
		if status == 404 {
			writeJSON(w, 409, map[string]string{"error": "Pi command capability unavailable"})
			return
		}
		// The request may have reached Pi. The caller must reconcile the original
		// request ID rather than automatically sending a new prompt.
		writeJSON(w, 502, piChatReceipt{RequestID: command.RequestID, State: "unknown", Error: "Delivery is uncertain; reconnect to check this request"})
		return
	}
	writeJSON(w, 200, receipt)
}
func validPiChatReceipt(receipt piChatReceipt) bool {
	return receipt.State == "accepted" || receipt.State == "rejected" || receipt.State == "unknown"
}
func handlePiChatReceipt(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	name, window, ok := piChatTarget(w, r)
	if !ok {
		return
	}
	instance, id := r.URL.Query().Get("instance"), r.URL.Query().Get("request_id")
	if !piChatStableID.MatchString(instance) || !piChatRequestID.MatchString(id) {
		writeJSON(w, 400, map[string]string{"error": "valid instance and request_id required"})
		return
	}
	conn, err := connectPiChat(r.Context(), name, window)
	if err != nil || conn.registry.Instance != instance {
		writeJSON(w, 409, map[string]string{"error": "Pi connection changed; delivery remains uncertain"})
		return
	}
	if _, err = conn.snapshot(r.Context()); err != nil {
		writeJSON(w, 409, map[string]string{"error": "Pi is offline; delivery remains uncertain"})
		return
	}
	var receipt piChatReceipt
	status, err := conn.request(r.Context(), "GET", "/commands?request_id="+url.QueryEscape(id), nil, &receipt)
	if status == 404 {
		writeJSON(w, 404, map[string]string{"error": "request not recorded"})
		return
	}
	if err != nil || receipt.RequestID != id || !validPiChatReceipt(receipt) {
		writeJSON(w, 502, map[string]string{"error": "could not reconcile Pi request"})
		return
	}
	writeJSON(w, 200, receipt)
}
func handlePiChatEvents(w http.ResponseWriter, r *http.Request) {
	name, window, ok := piChatTarget(w, r)
	if !ok {
		return
	}
	instance := r.URL.Query().Get("instance")
	if !piChatStableID.MatchString(instance) {
		writeJSON(w, 400, map[string]string{"error": "valid instance required"})
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, 500, map[string]string{"error": "streaming unavailable"})
		return
	}
	sinceRev, hasSinceRev := parseSinceRevision(r, instance)
	sinceSessionID := r.URL.Query().Get("since_session_id")
	useDelta := r.URL.Query().Get("delta") == "1"
	useToolSummary := r.URL.Query().Get("tool_summary") == "1"
	maxMessages := parsePiChatMaxMessages(r.URL.Query().Get("max_messages"))

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	lastRevision := int64(-1)
	var lastSnapshot *piChatSnapshot
	var lastConn *piChatConnection
	waitSupported := true
	sentInitial := false
	lastWrite := time.Now()
	lastValidate := time.Now()
	emitSnapshot := func(snapshot piChatSnapshot) bool {
		if maxMessages > 0 {
			snapshot = trimSnapshotMessages(snapshot, maxMessages)
		}
		if useToolSummary {
			snapshot = summarizeToolMessages(snapshot)
		}
		if !sentInitial {
			sentInitial = true
			if hasSinceRev && snapshot.Revision == sinceRev && (sinceSessionID == "" || sinceSessionID == snapshot.SessionID) {
				readyData, _ := json.Marshal(map[string]any{
					"instance":   instance,
					"session_id": snapshot.SessionID,
					"revision":   snapshot.Revision,
				})
				if _, err := fmt.Fprintf(w, "event: ready\nid: %s:%d\ndata: %s\n\n", instance, snapshot.Revision, readyData); err != nil {
					return false
				}
			} else {
				data, _ := json.Marshal(snapshot)
				if _, err := fmt.Fprintf(w, "event: snapshot\nid: %s:%d\ndata: %s\n\n", instance, snapshot.Revision, data); err != nil {
					return false
				}
			}
			flusher.Flush()
			lastWrite = time.Now()
			lastRevision = snapshot.Revision
			cp := snapshot
			lastSnapshot = &cp
			return true
		}
		if snapshot.Revision != lastRevision {
			eventName := "snapshot"
			data, _ := json.Marshal(snapshot)
			if useDelta && lastSnapshot != nil {
				if d, ok := computePiChatDelta(*lastSnapshot, snapshot); ok {
					if deltaBytes, merr := json.Marshal(d); merr == nil && len(deltaBytes) < len(data) {
						eventName = "delta"
						data = deltaBytes
					}
				}
			}
			if _, err := fmt.Fprintf(w, "event: %s\nid: %s:%d\ndata: %s\n\n", eventName, instance, snapshot.Revision, data); err != nil {
				return false
			}
			flusher.Flush()
			lastWrite = time.Now()
			lastRevision = snapshot.Revision
			cp := snapshot
			lastSnapshot = &cp
		}
		return true
	}
	sendKeepalive := func() bool {
		if time.Since(lastWrite) >= 15*time.Second {
			if _, err := io.WriteString(w, ": keepalive\n\n"); err != nil {
				return false
			}
			flusher.Flush()
			lastWrite = time.Now()
		}
		return true
	}
	sendOffline := func() {
		_, _ = io.WriteString(w, "event: offline\ndata: {\"error\":\"Pi connection changed or is offline\"}\n\n")
		flusher.Flush()
	}
	for {
		waitFailed := false
		if sentInitial && waitSupported && lastConn != nil && lastConn.container == nil {
			snap, changed, supported, waitErr := lastConn.waitSnapshot(r.Context(), lastRevision, piChatWaitDuration)
			if r.Context().Err() != nil {
				return
			}
			if supported {
				if waitErr == nil && changed {
					if time.Since(lastValidate) >= time.Second {
						conn, connErr := connectPiChat(r.Context(), name, window)
						if connErr != nil || conn.registry.Instance != instance {
							sendOffline()
							return
						}
						lastConn = conn
						lastValidate = time.Now()
					}
					if !emitSnapshot(snap) {
						return
					}
					continue
				}
				if waitErr == nil && !changed {
					conn, connErr := connectPiChat(r.Context(), name, window)
					if connErr != nil || conn.registry.Instance != instance {
						sendOffline()
						return
					}
					lastConn = conn
					lastValidate = time.Now()
					if !sendKeepalive() {
						return
					}
					continue
				}
				// waitErr != nil: fall through to a single connectPiChat + snapshot
				// refresh (preserving agy /new conversation-switch re-read), then
				// pace retries on ticker.C so a persistent error cannot spin.
				waitFailed = true
			} else {
				waitSupported = false
				select {
				case <-r.Context().Done():
					return
				case <-ticker.C:
				}
			}
		}
		var conn *piChatConnection
		var err error
		revalidated := false
		if lastConn != nil && !waitFailed && time.Since(lastValidate) < time.Second {
			conn = lastConn
		} else {
			conn, err = connectPiChat(r.Context(), name, window)
			revalidated = true
		}
		if err == nil && conn.registry.Instance == instance {
			var snapshot piChatSnapshot
			snapshot, err = conn.snapshot(r.Context())
			if err != nil && (!revalidated || conn.registry.Agent == "agy") {
				// Revalidate immediately on snapshot error (or when the agy
				// bridge rewrites its registry on /new) before going offline.
				if conn, err = connectPiChat(r.Context(), name, window); err == nil && conn.registry.Instance == instance {
					revalidated = true
					snapshot, err = conn.snapshot(r.Context())
				} else {
					err = errPiChatUnavailable
				}
			}
			if err == nil {
				lastConn = conn
				if revalidated {
					lastValidate = time.Now()
				}
				if !emitSnapshot(snapshot) {
					return
				}
			}
		} else {
			err = errPiChatUnavailable
		}
		if err != nil {
			sendOffline()
			return
		}
		if !sendKeepalive() {
			return
		}
		if waitFailed || !sentInitial || !waitSupported || lastConn == nil || lastConn.container != nil {
			select {
			case <-r.Context().Done():
				return
			case <-ticker.C:
			}
		}
	}
}
