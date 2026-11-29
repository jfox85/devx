package web

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jfox85/devx/session"
)

const chatManagedAgent = "pa_123456789abc"

func managedChatFixture(t *testing.T, localOnly bool) *piChatFixture {
	t.Helper()
	f := setupPiChat(t)
	f.sess.ManagedAgent = chatManagedAgent
	if localOnly {
		f.sess.LocalOnly = &session.LocalOnlyMeta{Owner: session.LocalOnlyOwnerPiMCP, AgentID: chatManagedAgent, CreatedAt: f.sess.CreatedAt}
	}
	persistChatFixtureSession(t, f)
	f.registry.ReadOnly = true
	f.registry.ManagedAgentID = chatManagedAgent
	f.writeRegistry(t)
	f.snapshot.Store(`{"instance":"launch-a","session_id":"pi-session-a","revision":2,"state":"idle","model":"faux","read_only":true,"managed":{"agent_id":"` + chatManagedAgent + `","lease":{"holder":"managed","generation":4}},"capabilities":{"history":true,"commands":false},"messages":[{"id":"observed","role":"assistant","text":"Managed transcript"}]}`)
	return f
}

func persistChatFixtureSession(t *testing.T, f *piChatFixture) {
	t.Helper()
	store := &session.SessionStore{Sessions: map[string]*session.Session{f.sess.Name: f.sess}}
	if err := store.Overwrite(); err != nil {
		t.Fatal(err)
	}
}

func TestPiChatManagedReadOnlyDiscoveryAndWriteGuard(t *testing.T) {
	for _, localOnly := range []bool{false, true} {
		name := "adopted"
		if localOnly {
			name = "local-only"
		}
		t.Run(name, func(t *testing.T) {
			f := managedChatFixture(t, localOnly)
			w := piChatRequest(t, "GET", f.target("/api/pi-chat"), "")
			var result struct {
				Available bool `json:"available"`
				Snapshot  struct {
					ReadOnly bool                `json:"read_only"`
					Managed  *piChatManagedState `json:"managed"`
				} `json:"snapshot"`
			}
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || !result.Available || !result.Snapshot.ReadOnly || result.Snapshot.Managed == nil || result.Snapshot.Managed.AgentID != chatManagedAgent || result.Snapshot.Managed.Lease.Generation != 4 {
				t.Fatalf("managed discovery failed: %d %s", w.Code, w.Body)
			}
			for _, command := range []map[string]any{
				{"action": "send", "text": "mutate"},
				{"action": "stop", "run_id": "run-one"},
				{"action": "command", "text": "/new"},
				{"action": "answer", "prompt_id": "6074803c-b397-4dc6-a50e-67ac59c72ead", "value": true},
				{"action": "set_model", "provider": "faux", "model_id": "two"},
				{"action": "set_thinking", "level": "high"},
				{"action": "queue_update", "queue_id": "6074803c-b397-4dc6-a50e-67ac59c72ead", "expected_version": 1, "text": "mutate"},
				{"action": "queue_remove", "queue_id": "6074803c-b397-4dc6-a50e-67ac59c72ead", "expected_version": 1},
				{"action": "queue_resume"},
			} {
				command["instance"] = "launch-a"
				command["session_id"] = "pi-session-a"
				command["request_id"] = "11111111-1111-4111-8111-111111111111"
				data, _ := json.Marshal(command)
				w = piChatRequest(t, "POST", f.target("/api/pi-chat/commands"), string(data))
				if w.Code != 403 || f.calls.Load() != 0 {
					t.Fatalf("managed %s reached writer: %d %s calls=%d", command["action"], w.Code, w.Body, f.calls.Load())
				}
			}
		})
	}
}

func TestPiChatManagedMetadataMustAgreeWithReadOnlyRegistryAndSnapshot(t *testing.T) {
	for _, change := range []string{"writable-registry", "other-registry-agent", "snapshot-not-readonly", "other-snapshot-agent", "foreign-owner", "empty-local-agent", "conflicting-owner-agent", "registry-agent-without-session-owner"} {
		t.Run(change, func(t *testing.T) {
			f := managedChatFixture(t, true)
			switch change {
			case "writable-registry":
				f.registry.ReadOnly = false
			case "other-registry-agent":
				f.registry.ManagedAgentID = "pa_aaaaaaaaaaaa"
			case "snapshot-not-readonly":
				f.snapshot.Store(strings.Replace(f.snapshot.Load().(string), `"read_only":true`, `"read_only":false`, 1))
			case "other-snapshot-agent":
				f.snapshot.Store(strings.Replace(f.snapshot.Load().(string), chatManagedAgent, "pa_aaaaaaaaaaaa", 1))
			case "foreign-owner":
				f.sess.LocalOnly.Owner = "another-owner"
			case "empty-local-agent":
				f.sess.LocalOnly.AgentID = ""
			case "conflicting-owner-agent":
				f.sess.ManagedAgent = "pa_aaaaaaaaaaaa"
			case "registry-agent-without-session-owner":
				f.sess.LocalOnly = nil
				f.sess.ManagedAgent = ""
			}
			persistChatFixtureSession(t, f)
			f.writeRegistry(t)
			w := piChatRequest(t, "GET", f.target("/api/pi-chat"), "")
			if w.Code != 200 || strings.Contains(w.Body.String(), `"available":true`) {
				t.Fatalf("admitted mismatched %s: %d %s", change, w.Code, w.Body)
			}
		})
	}
}
