package web

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

const (
	maxShowReplayEvents = 32
	maxShowReplayAge    = 2 * time.Minute
)

type bufferedSSEEvent struct {
	id   uint64
	at   time.Time
	wire string
}

// sseHub broadcasts server-sent events to all connected browser clients.
type sseHub struct {
	mu          sync.Mutex
	seq         atomic.Uint64
	epoch       string
	now         func() time.Time
	showHistory []bufferedSSEEvent
	clients     map[chan string]struct{}
}

func newSSEEpoch() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(b[:])
}

func newSSEHub() *sseHub {
	return &sseHub{
		epoch:   newSSEEpoch(),
		now:     time.Now,
		clients: make(map[chan string]struct{}),
	}
}

func (h *sseHub) pruneShowHistoryLocked(now time.Time) {
	cutoff := now.Add(-maxShowReplayAge)
	start := 0
	for start < len(h.showHistory) && h.showHistory[start].at.Before(cutoff) {
		start++
	}
	if start > 0 {
		h.showHistory = append(h.showHistory[:0], h.showHistory[start:]...)
	}
	if len(h.showHistory) > maxShowReplayEvents {
		h.showHistory = append(h.showHistory[:0], h.showHistory[len(h.showHistory)-maxShowReplayEvents:]...)
	}
}

func (h *sseHub) subscribe() chan string {
	ch, _, _, _ := h.subscribeSince(0, false, "")
	return ch
}

func (h *sseHub) subscribeSince(sinceID uint64, hasSince bool, sinceEpoch string) (chan string, []string, uint64, string) {
	ch := make(chan string, 16)
	h.mu.Lock()
	defer h.mu.Unlock()
	h.clients[ch] = struct{}{}
	curSeq := h.seq.Load()
	epoch := h.epoch
	var replay []string
	if hasSince && (sinceEpoch == "" || sinceEpoch == epoch) {
		h.pruneShowHistoryLocked(h.now())
		for _, e := range h.showHistory {
			if e.id > sinceID {
				replay = append(replay, e.wire)
			}
		}
	}
	return ch, replay, curSeq, epoch
}

func (h *sseHub) unsubscribe(ch chan string) {
	h.mu.Lock()
	delete(h.clients, ch)
	h.mu.Unlock()
}

// broadcast sends data to all connected clients as a "show" event, dropping slow ones.
func (h *sseHub) broadcast(data string) {
	h.broadcastEvent("show", data)
}

// broadcastEvent sends a named SSE event to all connected clients, dropping slow ones.
// The message is formatted as "event: <name>\nid: <seq>\ndata: <data>\n\n".
func (h *sseHub) broadcastEvent(event, data string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	id := h.seq.Add(1)
	msg := fmt.Sprintf("event: %s\nid: %d\ndata: %s\n\n", event, id, data)
	if event == "show" {
		now := h.now()
		h.showHistory = append(h.showHistory, bufferedSSEEvent{id: id, at: now, wire: msg})
		h.pruneShowHistoryLocked(now)
	}
	for ch := range h.clients {
		select {
		case ch <- msg:
		default: // drop if buffer full — client is too slow
		}
	}
}

func parseEventsSince(r *http.Request) (uint64, bool) {
	// Prefer Last-Event-ID over the initial since_id query parameter so native
	// EventSource reconnects do not replay already-delivered show events.
	if raw := r.Header.Get("Last-Event-ID"); raw != "" {
		if id, err := strconv.ParseUint(raw, 10, 64); err == nil {
			return id, true
		}
	}
	if raw := r.URL.Query().Get("since_id"); raw != "" {
		if id, err := strconv.ParseUint(raw, 10, 64); err == nil {
			return id, true
		}
	}
	return 0, false
}

// handleEvents is the GET /api/events SSE endpoint.
func (h *sseHub) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	sinceID, hasSince := parseEventsSince(r)
	sinceEpoch := r.URL.Query().Get("since_epoch")

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	ch, replay, curSeq, epoch := h.subscribeSince(sinceID, hasSince, sinceEpoch)
	defer h.unsubscribe(ch)

	fmt.Fprint(w, "retry: 1500\n\n")
	for _, wire := range replay {
		fmt.Fprint(w, wire)
	}
	fmt.Fprintf(w, "event: ready\nid: %d\ndata: {\"epoch\":%q,\"seq\":%d}\n\n", curSeq, epoch, curSeq)
	flusher.Flush()

	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case msg := <-ch:
			fmt.Fprint(w, msg)
			flusher.Flush()
		case <-ticker.C:
			fmt.Fprintf(w, ": heartbeat\n\n")
			flusher.Flush()
		case <-r.Context().Done():
			return
		}
	}
}
