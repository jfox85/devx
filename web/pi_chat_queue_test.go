package web

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPiChatQueueActionsForwardAndFence(t *testing.T) {
	const id = "61bf5735-fbc4-4d99-b908-034afbf675b1"
	for _, fields := range []map[string]any{
		{"action": "queue_update", "queue_id": id, "expected_version": 2, "text": "edited follow-up"},
		{"action": "queue_update", "queue_id": id, "expected_version": 2, "text": ""}, // Backend knows whether attachments remain.
		{"action": "queue_remove", "queue_id": id, "expected_version": 2},
		{"action": "queue_remove", "queue_id": id, "expected_version": 2, "acknowledge_unknown": true},
		{"action": "queue_resume"},
	} {
		t.Run(fields["action"].(string), func(t *testing.T) {
			f := setupPiChat(t)
			fields["instance"] = "launch-a"
			fields["session_id"] = "pi-session-a"
			fields["request_id"] = id
			data, _ := json.Marshal(fields)
			w := piChatRequest(t, "POST", f.target("/api/pi-chat/commands"), string(data))
			if w.Code != 200 || f.calls.Load() != 1 {
				t.Fatalf("queue action %d %s calls=%d", w.Code, w.Body, f.calls.Load())
			}
			fields["instance"] = "old-launch"
			data, _ = json.Marshal(fields)
			w = piChatRequest(t, "POST", f.target("/api/pi-chat/commands"), string(data))
			if w.Code != 409 || f.calls.Load() != 1 {
				t.Fatalf("stale action %d %s calls=%d", w.Code, w.Body, f.calls.Load())
			}
		})
	}
}
func TestPiChatQueueRejectsMalformedWrites(t *testing.T) {
	const id = "61bf5735-fbc4-4d99-b908-034afbf675b1"
	for _, extra := range []string{
		`"action":"queue_update","queue_id":"` + id + `","expected_version":0,"text":"x"`,
		`"action":"queue_update","queue_id":"` + id + `","expected_version":-1,"text":"x"`,
		`"action":"queue_update","queue_id":"` + id + `","expected_version":9007199254740992,"text":"x"`,
		`"action":"queue_update","queue_id":"` + id + `","expected_version":1.5,"text":"x"`,
		`"action":"queue_update","queue_id":"../bad","expected_version":1,"text":"x"`,
		`"action":"queue_update","queue_id":"` + id + `","expected_version":1,"text":" /help"`,
		`"action":"queue_remove","queue_id":"` + id + `","expected_version":1,"text":"unexpected"`,
		`"action":"queue_resume","queue_id":"` + id + `"`,
		`"action":"send","text":"hello","queue_id":"` + id + `"`,
	} {
		f := setupPiChat(t)
		body := `{"instance":"launch-a","session_id":"pi-session-a","request_id":"` + id + `",` + extra + `}`
		w := piChatRequest(t, "POST", f.target("/api/pi-chat/commands"), body)
		if w.Code != 400 || f.calls.Load() != 0 {
			t.Fatalf("bad queue write %s: %d %s", extra, w.Code, w.Body)
		}
	}
}
func TestPiChatQueueSnapshotPreservesRecoveryFields(t *testing.T) {
	const payload = `{"queued_followups":[{"id":"one","version":3,"text":"unsent","status":"unknown","error":"check Terminal","image_count":1,"text_attachment_count":2}],"queue_paused":true,"native_pending":true,"queue_error":"disk write failed"}`
	var snapshot piChatSnapshot
	if err := json.Unmarshal([]byte(payload), &snapshot); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(snapshot)
	for _, field := range []string{`"queued_followups"`, `"version":3`, `"status":"unknown"`, `"image_count":1`, `"text_attachment_count":2`, `"queue_paused":true`, `"native_pending":true`, `"queue_error":"disk write failed"`} {
		if !strings.Contains(string(data), field) {
			t.Fatalf("dropped queue state %s: %s", field, data)
		}
	}
}

func TestPiChatBridgeUpdateStatusSurvivesTypedProxy(t *testing.T) {
	const payload = `{"bridge_update":{"state":"waiting","current_version":"old","available_version":"new","reason":"Waiting for the active turn to finish"}}`
	var snapshot piChatSnapshot
	if err := json.Unmarshal([]byte(payload), &snapshot); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(snapshot)
	for _, field := range []string{`"bridge_update"`, `"state":"waiting"`, `"available_version":"new"`, `"reason":"Waiting for the active turn to finish"`} {
		if !strings.Contains(string(data), field) {
			t.Fatalf("dropped update status: %s", data)
		}
	}
}
