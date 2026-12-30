package web

import (
	"container/list"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"
)

const (
	piChatToolSummaryThreshold = 256
	piChatToolPreviewBytes     = 200
	piChatMaxToolIDsPerReq     = 25
	piChatToolCacheMaxEntries  = 256
	piChatToolCacheMaxBytes    = 8 << 20
	piChatToolHistoryWalkLimit = 5
)

type cachedToolOutput struct {
	text      string
	truncated bool
}

type toolCacheEntry struct {
	key   string
	value cachedToolOutput
}

var piChatToolCache = newToolOutputCache(piChatToolCacheMaxEntries, piChatToolCacheMaxBytes)

type toolOutputCache struct {
	mu         sync.Mutex
	maxEntries int
	maxBytes   int
	totalBytes int
	ll         *list.List
	items      map[string]*list.Element
}

func newToolOutputCache(maxEntries, maxBytes int) *toolOutputCache {
	return &toolOutputCache{
		maxEntries: maxEntries,
		maxBytes:   maxBytes,
		ll:         list.New(),
		items:      make(map[string]*list.Element),
	}
}

func toolCacheKey(instance, sessionID string, historyGen int64, messageID string) string {
	return instance + "|" + sessionID + "|" + strconv.FormatInt(historyGen, 10) + "|" + messageID
}

func (c *toolOutputCache) get(key string) (cachedToolOutput, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	elem, ok := c.items[key]
	if !ok {
		return cachedToolOutput{}, false
	}
	c.ll.MoveToFront(elem)
	return elem.Value.(*toolCacheEntry).value, true
}

func (c *toolOutputCache) put(key string, val cachedToolOutput) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if elem, ok := c.items[key]; ok {
		entry := elem.Value.(*toolCacheEntry)
		c.totalBytes -= len(entry.value.text)
		entry.value = val
		c.totalBytes += len(val.text)
		c.ll.MoveToFront(elem)
	} else {
		if len(val.text) > c.maxBytes {
			return
		}
		elem := c.ll.PushFront(&toolCacheEntry{key: key, value: val})
		c.items[key] = elem
		c.totalBytes += len(val.text)
	}
	for (c.ll.Len() > c.maxEntries || c.totalBytes > c.maxBytes) && c.ll.Len() > 0 {
		back := c.ll.Back()
		c.ll.Remove(back)
		entry := back.Value.(*toolCacheEntry)
		delete(c.items, entry.key)
		c.totalBytes -= len(entry.value.text)
	}
}

func (c *toolOutputCache) del(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	elem, ok := c.items[key]
	if !ok {
		return
	}
	c.ll.Remove(elem)
	entry := elem.Value.(*toolCacheEntry)
	delete(c.items, entry.key)
	c.totalBytes -= len(entry.value.text)
}

func toolPreview(text string) string {
	lines := 0
	end := 0
	for i, r := range text {
		if i >= piChatToolPreviewBytes {
			break
		}
		rLen := utf8.RuneLen(r)
		if i+rLen > piChatToolPreviewBytes {
			break
		}
		if r == '\n' {
			lines++
			if lines >= 2 {
				end = i
				break
			}
		}
		end = i + rLen
	}
	preview := text[:end]
	return strings.TrimRight(preview, "\r\n")
}

func summarizeToolMessageSlice(instance, sessionID string, historyGen int64, msgs []piChatMessage) []piChatMessage {
	if len(msgs) == 0 {
		return msgs
	}
	out := make([]piChatMessage, len(msgs))
	copy(out, msgs)
	for i := range out {
		m := &out[i]
		if m.Role != "tool" || m.TextOmitted {
			continue
		}
		key := toolCacheKey(instance, sessionID, historyGen, m.ID)
		if m.Streaming {
			piChatToolCache.del(key)
		}
		if len(m.Text) <= piChatToolSummaryThreshold {
			continue
		}
		if !m.Streaming {
			piChatToolCache.put(key, cachedToolOutput{text: m.Text, truncated: m.Truncated})
		}
		m.TextBytes = len(m.Text)
		m.TextOmitted = true
		m.Text = toolPreview(m.Text)
	}
	return out
}

func summarizeToolMessages(snap piChatSnapshot) piChatSnapshot {
	snap.Messages = summarizeToolMessageSlice(snap.Instance, snap.SessionID, snap.HistoryGeneration, snap.Messages)
	return snap
}

type piChatToolOutputItem struct {
	Text      string `json:"text"`
	Truncated bool   `json:"truncated,omitempty"`
	Streaming bool   `json:"streaming,omitempty"`
}

func handlePiChatToolOutput(w http.ResponseWriter, r *http.Request) {
	conn, snap, ok := piChatReadConnectionWithSnapshot(w, r)
	if !ok {
		return
	}
	rawIDs := r.URL.Query()["message_id"]
	if len(rawIDs) == 0 || len(rawIDs) > piChatMaxToolIDsPerReq {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "provide 1 to 25 message_id values"})
		return
	}
	seen := make(map[string]struct{}, len(rawIDs))
	ids := make([]string, 0, len(rawIDs))
	for _, id := range rawIDs {
		if !piChatHistoryCursor.MatchString(id) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid message_id"})
			return
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}

	outputs := make(map[string]piChatToolOutputItem, len(ids))
	snapByID := make(map[string]piChatMessage, len(snap.Messages))
	for _, m := range snap.Messages {
		if m.Role == "tool" {
			snapByID[m.ID] = m
		}
	}

	missing := make([]string, 0)
	for _, id := range ids {
		if m, found := snapByID[id]; found {
			key := toolCacheKey(snap.Instance, snap.SessionID, snap.HistoryGeneration, m.ID)
			if m.Streaming {
				piChatToolCache.del(key)
			} else if len(m.Text) > piChatToolSummaryThreshold {
				piChatToolCache.put(key, cachedToolOutput{text: m.Text, truncated: m.Truncated})
			}
			outputs[id] = piChatToolOutputItem{Text: m.Text, Truncated: m.Truncated, Streaming: m.Streaming}
			continue
		}
		if cached, found := piChatToolCache.get(toolCacheKey(snap.Instance, snap.SessionID, snap.HistoryGeneration, id)); found {
			outputs[id] = piChatToolOutputItem{Text: cached.text, Truncated: cached.truncated}
			continue
		}
		missing = append(missing, id)
	}

	startBefore := r.URL.Query().Get("before")
	if startBefore != "" && !piChatHistoryCursor.MatchString(startBefore) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid history cursor"})
		return
	}
	if len(missing) > 0 {
		params := url.Values{}
		for _, id := range missing {
			params.Add("id", id)
		}
		var bridgeResp struct {
			Instance          string                          `json:"instance"`
			SessionID         string                          `json:"session_id"`
			HistoryGeneration int64                           `json:"history_generation"`
			Outputs           map[string]piChatToolOutputItem `json:"outputs"`
		}
		status, err := conn.request(r.Context(), http.MethodGet, "/tool-output?"+params.Encode(), nil, &bridgeResp)
		if err == nil && status == http.StatusOK &&
			bridgeResp.Instance == conn.registry.Instance &&
			bridgeResp.SessionID == conn.registry.SessionID &&
			bridgeResp.HistoryGeneration == snap.HistoryGeneration {
			for _, id := range missing {
				if item, found := bridgeResp.Outputs[id]; found {
					outputs[id] = item
					if !item.Streaming && len(item.Text) > piChatToolSummaryThreshold {
						piChatToolCache.put(toolCacheKey(snap.Instance, snap.SessionID, snap.HistoryGeneration, id), cachedToolOutput{text: item.Text, truncated: item.Truncated})
					}
				}
			}
		} else if status == http.StatusNotFound || (conn.container != nil && status == 0 && err == errPiChatUnavailable) {
			// Fallback for pre-wave2 bridges (and older container helpers that
			// reject /tool-output): walk up to 5 /history pages.
			missingSet := make(map[string]struct{}, len(missing))
			for _, id := range missing {
				missingSet[id] = struct{}{}
			}
			before := snap.HistoryCursor
			hasMore := snap.HistoryHasMore
			if startBefore != "" {
				before = startBefore
				hasMore = true
			}
			for pageNum := 0; pageNum < piChatToolHistoryWalkLimit && len(missingSet) > 0 && hasMore && before != ""; pageNum++ {
				q := url.Values{"limit": {"100"}, "before": {before}}
				var page piChatHistoryPage
				pStatus, pErr := conn.request(r.Context(), http.MethodGet, "/history?"+q.Encode(), nil, &page)
				if pErr != nil || pStatus != http.StatusOK || page.Instance != conn.registry.Instance || page.SessionID != conn.registry.SessionID || page.HistoryGeneration != snap.HistoryGeneration {
					break
				}
				for _, m := range page.Messages {
					if m.Role != "tool" {
						continue
					}
					if _, want := missingSet[m.ID]; want {
						outputs[m.ID] = piChatToolOutputItem{Text: m.Text, Truncated: m.Truncated, Streaming: m.Streaming}
						if !m.Streaming && len(m.Text) > piChatToolSummaryThreshold {
							piChatToolCache.put(toolCacheKey(snap.Instance, snap.SessionID, snap.HistoryGeneration, m.ID), cachedToolOutput{text: m.Text, truncated: m.Truncated})
						}
						delete(missingSet, m.ID)
					}
				}
				if page.Before == "" || page.Before == before {
					break
				}
				before = page.Before
				hasMore = page.HasMore
			}
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"instance":           snap.Instance,
		"session_id":         snap.SessionID,
		"history_generation": snap.HistoryGeneration,
		"outputs":            outputs,
	})
}
