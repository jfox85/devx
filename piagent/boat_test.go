package piagent

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestBoatJobsOverMCP(t *testing.T) {
	m, _ := newTestManager(t)
	stage, chat, commands := "queued", "", []string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret-token" {
			http.Error(w, "unauthorized", 401)
			return
		}
		var in map[string]string
		_ = json.NewDecoder(r.Body).Decode(&in)
		path := strings.TrimPrefix(r.URL.Path, "/v1/agent/")
		switch {
		case path == "hosts":
			_, _ = w.Write([]byte(`{"Projects":["proj"],"Models":{"models":["anthropic-cli/claude-opus-5-6"],"default":"anthropic-cli/claude-opus-5-6"},"VMs":[],"MaxVMs":3}`))
		case path == "jobs":
			if in["Worker"] != "new-boat" || in["Model"] != "anthropic-cli/claude-opus-5-6" || in["Prompt"] != "work" {
				t.Errorf("job: %v", in)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"Worker": "Boat-1", "Name": in["Name"], "Stage": stage})
		case strings.HasSuffix(path, "/send"):
			commands = append(commands, in["Command"])
			_, _ = w.Write([]byte(`{"State":"accepted"}`))
		case strings.HasSuffix(path, "/stop"), strings.HasSuffix(path, "/finish"):
			_, _ = w.Write([]byte(`{"State":"accepted"}`))
		default:
			_, _ = w.Write([]byte(`{"Job":{"Worker":"Boat-1","Name":"n","Stage":"` + stage + `"}` + chat + `}`))
		}
	}))
	defer srv.Close()
	token := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(token, []byte("secret-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &MCPServer{M: m, Name: "t", Version: "1"}
	call := func(tool string, args map[string]any) map[string]any {
		t.Helper()
		data, _ := json.Marshal(mcpCallRaw(t, s, tool, args)["structuredContent"])
		var out map[string]any
		_ = json.Unmarshal(data, &out)
		return out
	}
	start := map[string]any{"project": "proj", "prompt": "work", "idempotency_key": "k", "host": "boat", "model": "anthropic/claude-opus-5-6"}
	if out := call("pi_start_task", start); out["error"] != "host_unavailable" {
		t.Fatalf("unconfigured: %v", out)
	}
	m.Config.BoatManager, m.Config.BoatTokenFile = srv.URL, token

	first := call("pi_start_task", start)
	id, _ := first["task_id"].(string)
	if !IsBoatJob(id) || first["host"] != "Boat-1" || first["note"] == nil {
		t.Fatalf("start: %v", first)
	}
	if again := call("pi_start_task", start); again["task_id"] != id {
		t.Fatalf("a retry must name the same job: %v", again)
	}
	start["model"] = "gemini-4-neon"
	if out := call("pi_start_task", start); out["error"] != "host_unavailable" || !strings.Contains(out["message"].(string), "Pi only") {
		t.Fatalf("Gemini on Boat: %v", out)
	}
	start["model"] = "gpt-6.3-astra"
	if out := call("pi_start_task", start); out["error"] != "invalid_model" {
		t.Fatalf("model Boat lacks: %v", out)
	}
	start["project"], start["model"] = "other", ""
	if out := call("pi_start_task", start); out["error"] != "permission_denied" {
		t.Fatalf("project allowlist: %v", out)
	}

	state := func() any { return call("pi_status", map[string]any{"task_id": id})["task"].(map[string]any)["state"] }
	if state() != TaskWaiting {
		t.Fatal(state())
	}
	stage = "sent"
	if state() != TaskUnknown {
		t.Fatal("unreachable VM must not look finished")
	}
	chat = `,"Chat":{"State":"running","Model":"m","Answer":"partial"}`
	if state() != TaskRunning {
		t.Fatal(state())
	}
	for flags, want := range map[string]string{`"Queued":true`: TaskRunning, `"Queued":true,"Held":true`: TaskUnknown} {
		chat = `,"Chat":{"State":"idle","Model":"m","Answer":"",` + flags + `}`
		if got := state(); got != want {
			t.Fatalf("%s: %v", flags, got)
		}
	}
	chat = `,"Chat":{"State":"idle","Model":"m","Answer":"done"}`
	if out := call("pi_result", map[string]any{"task_id": id}); state() != TaskCompleted || out["text"] != "done" || out["eof"] != true {
		t.Fatalf("result: %v", out)
	}
	send := map[string]any{"agent_id": id, "prompt": "more", "idempotency_key": "s"}
	call("pi_send", send)
	call("pi_send", send)
	if len(commands) != 2 || commands[0] != commands[1] {
		t.Fatalf("a retried send must reuse its command id: %v", commands)
	}
	if out := call("pi_finish_host", map[string]any{"task_id": id}); out["stopping"] != true {
		t.Fatalf("finish: %v", out)
	}
	if runtime.GOOS == "windows" {
		return // no POSIX file modes to check
	}
	if err := os.Chmod(token, 0o644); err != nil {
		t.Fatal(err)
	}
	if out := call("pi_status", map[string]any{"task_id": id}); out["error"] != "host_unavailable" {
		t.Fatalf("shared token file: %v", out)
	}
}
