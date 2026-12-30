package web

import (
	"reflect"
	"strings"
)

type piChatTextAppend struct {
	ID           string `json:"id"`
	Chunk        string `json:"chunk"`
	Streaming    bool   `json:"streaming,omitempty"`
	Truncated    bool   `json:"truncated,omitempty"`
	Timestamp    string `json:"timestamp,omitempty"`
	ErrorMessage string `json:"error_message,omitempty"`
}

type piChatDelta struct {
	Instance          string              `json:"instance"`
	SessionID         string              `json:"session_id"`
	BaseRevision      int64               `json:"base_revision"`
	Revision          int64               `json:"revision"`
	HistoryGeneration int64               `json:"history_generation"`
	State             string              `json:"state"`
	Activity          string              `json:"activity,omitempty"`
	Model             string              `json:"model"`
	RunID             string              `json:"run_id,omitempty"`
	ThinkingLevel     string              `json:"thinking_level,omitempty"`
	CatalogRevision   int64               `json:"catalog_revision,omitempty"`
	Truncated         bool                `json:"truncated,omitempty"`
	HistoryCursor     string              `json:"history_cursor,omitempty"`
	HistoryHasMore    bool                `json:"history_has_more,omitempty"`
	QueuePaused       bool                `json:"queue_paused,omitempty"`
	QueuePausedBy     string              `json:"queue_paused_by,omitempty"`
	NativePending     bool                `json:"native_pending,omitempty"`
	QueueError        string              `json:"queue_error,omitempty"`
	Waiting           *piChatWaiting      `json:"waiting,omitempty"`
	ClearWaiting      bool                `json:"clear_waiting,omitempty"`
	Subagents         *piChatSubagents    `json:"subagents,omitempty"`
	ClearSubagents    bool                `json:"clear_subagents,omitempty"`
	BridgeUpdate      *piChatBridgeUpdate `json:"bridge_update,omitempty"`
	ClearBridgeUpdate bool                `json:"clear_bridge_update,omitempty"`
	QueuedFollowups   *[]piChatFollowup   `json:"queued_followups,omitempty"`
	Queue             *[]piChatQueueItem  `json:"queue,omitempty"`
	Capabilities      *map[string]bool    `json:"capabilities,omitempty"`
	Managed           *piChatManagedState `json:"managed,omitempty"`
	AppendText        *piChatTextAppend   `json:"append_text,omitempty"`
	MessageIDs        []string            `json:"message_ids,omitempty"`
	UpsertMessages    []piChatMessage     `json:"upsert_messages,omitempty"`
	MessagesUnchanged bool                `json:"messages_unchanged,omitempty"`
}

func computePiChatDelta(prev, next piChatSnapshot) (piChatDelta, bool) {
	if prev.Instance != next.Instance ||
		prev.SessionID != next.SessionID ||
		prev.HistoryGeneration != next.HistoryGeneration ||
		prev.Agent != next.Agent ||
		prev.ReadOnly != next.ReadOnly {
		return piChatDelta{}, false
	}

	d := piChatDelta{
		Instance:          next.Instance,
		SessionID:         next.SessionID,
		BaseRevision:      prev.Revision,
		Revision:          next.Revision,
		HistoryGeneration: next.HistoryGeneration,
		State:             next.State,
		Activity:          next.Activity,
		Model:             next.Model,
		RunID:             next.RunID,
		ThinkingLevel:     next.ThinkingLevel,
		CatalogRevision:   next.CatalogRevision,
		Truncated:         next.Truncated,
		HistoryCursor:     next.HistoryCursor,
		HistoryHasMore:    next.HistoryHasMore,
		QueuePaused:       next.QueuePaused,
		QueuePausedBy:     next.QueuePausedBy,
		NativePending:     next.NativePending,
		QueueError:        next.QueueError,
	}

	if !reflect.DeepEqual(prev.Waiting, next.Waiting) {
		if next.Waiting == nil {
			d.ClearWaiting = true
		} else {
			d.Waiting = next.Waiting
		}
	}
	if !reflect.DeepEqual(prev.Subagents, next.Subagents) {
		if next.Subagents == nil {
			d.ClearSubagents = true
		} else {
			d.Subagents = next.Subagents
		}
	}
	if !reflect.DeepEqual(prev.BridgeUpdate, next.BridgeUpdate) {
		if next.BridgeUpdate == nil {
			d.ClearBridgeUpdate = true
		} else {
			d.BridgeUpdate = next.BridgeUpdate
		}
	}
	if !reflect.DeepEqual(prev.QueuedFollowups, next.QueuedFollowups) {
		followups := next.QueuedFollowups
		if followups == nil {
			followups = []piChatFollowup{}
		}
		d.QueuedFollowups = &followups
	}
	if !reflect.DeepEqual(prev.Queue, next.Queue) {
		queue := next.Queue
		if queue == nil {
			queue = []piChatQueueItem{}
		}
		d.Queue = &queue
	}
	if !reflect.DeepEqual(prev.Capabilities, next.Capabilities) {
		caps := next.Capabilities
		if caps == nil {
			caps = map[string]bool{}
		}
		d.Capabilities = &caps
	}
	if !reflect.DeepEqual(prev.Managed, next.Managed) {
		d.Managed = next.Managed
	}

	switch {
	case reflect.DeepEqual(prev.Messages, next.Messages):
		d.MessagesUnchanged = true
	case canAppendLastMessage(prev.Messages, next.Messages):
		nextLast := next.Messages[len(next.Messages)-1]
		prevLast := prev.Messages[len(prev.Messages)-1]
		d.AppendText = &piChatTextAppend{
			ID:           nextLast.ID,
			Chunk:        nextLast.Text[len(prevLast.Text):],
			Streaming:    nextLast.Streaming,
			Truncated:    nextLast.Truncated,
			Timestamp:    nextLast.Timestamp,
			ErrorMessage: nextLast.ErrorMessage,
		}
	default:
		prevByID := make(map[string]piChatMessage, len(prev.Messages))
		for _, m := range prev.Messages {
			prevByID[m.ID] = m
		}
		d.MessageIDs = make([]string, len(next.Messages))
		for i, m := range next.Messages {
			d.MessageIDs[i] = m.ID
			if old, ok := prevByID[m.ID]; !ok || !reflect.DeepEqual(old, m) {
				d.UpsertMessages = append(d.UpsertMessages, m)
			}
		}
	}

	return d, true
}

func canAppendLastMessage(prev, next []piChatMessage) bool {
	if len(prev) != len(next) || len(next) == 0 {
		return false
	}
	n := len(next)
	for i := 0; i < n-1; i++ {
		if !reflect.DeepEqual(prev[i], next[i]) {
			return false
		}
	}
	prevLast := prev[n-1]
	nextLast := next[n-1]
	if prevLast.TextOmitted || nextLast.TextOmitted || prevLast.TextBytes != nextLast.TextBytes {
		return false
	}
	return prevLast.ID == nextLast.ID &&
		prevLast.Role == nextLast.Role &&
		prevLast.Name == nextLast.Name &&
		prevLast.Error == nextLast.Error &&
		prevLast.Notice == nextLast.Notice &&
		reflect.DeepEqual(prevLast.Images, nextLast.Images) &&
		reflect.DeepEqual(prevLast.SubagentNotice, nextLast.SubagentNotice) &&
		strings.HasPrefix(nextLast.Text, prevLast.Text)
}
