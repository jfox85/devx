package web

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"
)

func TestPiChatExpandedActionsForwardThroughPinnedConnection(t *testing.T) {
	for _, fields := range []map[string]any{
		{"action": "command", "text": "/help"},
		{"action": "send", "text": "follow up", "delivery": "followUp"},
		{"action": "answer", "prompt_id": "6074803c-b397-4dc6-a50e-67ac59c72ead", "value": false},
		{"action": "set_model", "provider": "faux", "model_id": "one"},
		{"action": "set_thinking", "level": "high"},
		{"action": "send", "text": "", "attachments": []map[string]any{{"name": "notes.md", "mimeType": "text/markdown", "text": "user file content"}}},
	} {
		t.Run(fields["action"].(string), func(t *testing.T) {
			f := setupPiChat(t)
			fields["instance"] = "launch-a"
			fields["session_id"] = "pi-session-a"
			fields["request_id"] = "61bf5735-fbc4-4d99-b908-034afbf675b1"
			data, _ := json.Marshal(fields)
			w := piChatRequest(t, "POST", f.target("/api/pi-chat/commands"), string(data))
			if w.Code != 200 || f.calls.Load() != 1 {
				t.Fatalf("%d %s calls=%d", w.Code, w.Body, f.calls.Load())
			}
		})
	}
}

func TestPiChatExpandedReadEndpointsFenceInstance(t *testing.T) {
	f := setupPiChat(t)
	for _, path := range []string{"/api/pi-chat/capabilities", "/api/pi-chat/history"} {
		w := piChatRequest(t, "GET", f.target(path)+"&instance=launch-a", "")
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"session_id":"pi-session-a"`) {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
		w = piChatRequest(t, "GET", f.target(path)+"&instance=old-launch", "")
		if w.Code != 409 {
			t.Fatalf("stale %s: %d", path, w.Code)
		}
	}
	for _, query := range []string{"&limit=0", "&limit=101", "&before=../other"} {
		w := piChatRequest(t, "GET", f.target("/api/pi-chat/history")+"&instance=launch-a"+query, "")
		if w.Code != 400 {
			t.Fatalf("bad page %s: %d", query, w.Code)
		}
	}
}

func TestPiChatCommandDocumentationSurvivesTypedProxy(t *testing.T) {
	const payload = `{"instance":"launch-a","session_id":"pi-session-a","commands":[{"name":"model","description":"Choose a Pi model","source":"builtin","native":true,"usage":"/model [provider/model]","argument_hint":"[provider/model]"}]}`
	var catalog piChatCapabilities
	if err := json.Unmarshal([]byte(payload), &catalog); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(catalog)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{`"usage":"/model [provider/model]"`, `"argument_hint":"[provider/model]"`} {
		if !strings.Contains(string(data), field) {
			t.Fatalf("command documentation discarded: %s", data)
		}
	}
}

func TestPiChatAgentVersionSurvivesTypedCatalogProxy(t *testing.T) {
	const payload = `{"instance":"launch-a","session_id":"pi-session-a","agent_version":"1.6.1-dev+build.7","commands":[],"models":[],"thinking_levels":["off"]}`
	var catalog piChatCapabilities
	if err := json.Unmarshal([]byte(payload), &catalog); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(catalog)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"agent_version":"1.6.1-dev+build.7"`) {
		t.Fatalf("actual Pi version discarded: %s", data)
	}
	var unknown piChatCapabilities
	empty, _ := json.Marshal(unknown)
	if strings.Contains(string(empty), `agent_version`) {
		t.Fatalf("unknown version must be omitted: %s", empty)
	}
}

func TestPiChatHistoryAcceptsProjectedToolCursors(t *testing.T) {
	f := setupPiChat(t)
	for _, before := range []string{"entry-a", "tool:call_123", "tool:call:provider-123", "tool:call_123|fc_456.1"} {
		w := piChatRequest(t, "GET", f.target("/api/pi-chat/history")+"&instance=launch-a&before="+url.QueryEscape(before), "")
		if w.Code != 200 {
			t.Fatalf("valid cursor %q: %d %s", before, w.Code, w.Body)
		}
	}
	for _, before := range []string{"../other", "tool:../other", "tool:call?limit=100", "tool:call&limit=100", "tool:call#fragment", "tool:call%2Fother", "tool:call\nother", strings.Repeat("x", 257)} {
		w := piChatRequest(t, "GET", f.target("/api/pi-chat/history")+"&instance=launch-a&before="+url.QueryEscape(before), "")
		if w.Code != 400 {
			t.Fatalf("unsafe cursor %q: %d %s", before, w.Code, w.Body)
		}
	}
}
