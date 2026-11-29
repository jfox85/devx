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

func TestPiChatTypedResultsPreserveOutcomesMetricsAndIssuesWithoutRawMetadata(t *testing.T) {
	const source = `{"id":"r","role":"assistant","text":"raw completion details","subagent_notice":{"kind":"results","agent":"Subagents","reason":"Subagent results","status":"mixed","has_issues":true,"omitted":2,"runs":[{"agent":"reviewer","status":"completed","duration_ms":0,"has_issues":true,"resume_notice":"Not auto-resumed","blockers":[{"agent":"tester","summary":"Tests failed","addressed":false,"stalemate":true}],"blockers_omitted":1,"runId":"PRIVATE"}]}}`
	var message piChatMessage
	if err := json.Unmarshal([]byte(source), &message); err != nil {
		t.Fatal(err)
	}
	out, err := json.Marshal(message)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{`"kind":"results"`, `"status":"mixed"`, `"duration_ms":0`, `"has_issues":true`, `"addressed":false`, `"stalemate":true`, `"omitted":2`} {
		if !strings.Contains(string(out), field) {
			t.Fatalf("result field lost: %s", out)
		}
	}
	if strings.Contains(string(out), "PRIVATE") {
		t.Fatal("raw run identifier leaked")
	}
}
