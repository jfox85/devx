package web

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPiChatSubagentProjectionPreservesOnlyPublicDisplayFields(t *testing.T) {
	const payload = `{"subagents":{"available":true,"state":"stale","active_count":2,"omitted":1,"error":"Status delayed","items":[{"id":"opaque-one","agent":"reviewer","status":"running","activity":"needs_attention","task":"Review queue","current_tool":"read","progress":"Checking tests","model":"faux/model","started_at":"2026-11-27T10:00:00Z","updated_at":"2026-11-27T10:00:01Z","summary":"Public summary","source":"async","sessionFile":"PRIVATE_PATH","thinking":"PRIVATE_REASONING","raw":{"secret":"SECRET_METADATA"}}]}}`
	var snapshot piChatSnapshot
	if err := json.Unmarshal([]byte(payload), &snapshot); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(snapshot)
	for _, field := range []string{`"subagents"`, `"state":"stale"`, `"active_count":2`, `"current_tool":"read"`, `"summary":"Public summary"`, `"activity":"needs_attention"`, `"started_at":"2026-11-27T10:00:00Z"`} {
		if !strings.Contains(string(data), field) {
			t.Fatalf("dropped public field %s: %s", field, data)
		}
	}
	for _, field := range []string{"PRIVATE_PATH", "PRIVATE_REASONING", "SECRET_METADATA"} {
		if strings.Contains(string(data), field) {
			t.Fatalf("private subagent metadata leaked: %s", field)
		}
	}
}
