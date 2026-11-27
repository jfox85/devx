package web

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPiChatTypedSubagentNoticePreservesAllowlistedFields(t *testing.T) {
	const source = `{"id":"notice","role":"assistant","text":"raw details unchanged","subagent_notice":{"kind":"attention","agent":"reviewer","reason":"Long-running tool","signal":"tool_open_threshold","current_tool":"bash","tool_duration_ms":240000,"elapsed_ms":0,"turns":80,"tokens":133800,"tool_count":93,"step":"review"},"details":{"event":{"runId":"PRIVATE","currentPath":"/PRIVATE"}}}`
	var message piChatMessage
	if err := json.Unmarshal([]byte(source), &message); err != nil {
		t.Fatal(err)
	}
	out, err := json.Marshal(message)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{`"subagent_notice"`, `"tool_duration_ms":240000`, `"elapsed_ms":0`, `"tokens":133800`, `"current_tool":"bash"`} {
		if !strings.Contains(string(out), field) {
			t.Fatalf("notice field lost: %s", out)
		}
	}
	if strings.Contains(string(out), "PRIVATE") {
		t.Fatal("raw notice metadata leaked into typed DTO")
	}
}
