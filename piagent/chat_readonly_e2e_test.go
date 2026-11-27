package piagent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestE2EManagedReadOnlyChatBrokerObservesButNeverTakesControl(t *testing.T) {
	probeDir := t.TempDir()
	output := filepath.Join(probeDir, "broker.json")
	probe := filepath.Join(probeDir, "probe.mjs")
	source := `import {writeFileSync} from 'node:fs';
export default function(pi){let timer;pi.on('session_start',(_event,ctx)=>{
 const read=()=>pi.events.emit('devx:managed:read-state',{agent_id:process.env.DEVX_PI_AGENT_ID,launch_nonce:process.env.DEVX_PI_LAUNCH_NONCE,pane_id:process.env.TMUX_PANE,pi_session_id:ctx.sessionManager.getSessionId(),respond:value=>writeFileSync(process.env.DEVX_PI_READ_PROBE,JSON.stringify(value))});
 read();timer=setInterval(read,100);
});pi.on('session_shutdown',()=>clearInterval(timer));}`
	if err := os.WriteFile(probe, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	f := newPiFixture(t, "DEVX_PI_READ_PROBE="+output)
	f.m.Config.ChatReadOnly = true
	f.m.Config.PiArgs = append(f.m.Config.PiArgs, "-e", probe)
	first := f.start("first managed turn", "readonly-broker-start")
	f.waitTask(first.TaskID, 20*time.Second, TaskCompleted)
	readHolder := func(want string) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			data, err := os.ReadFile(output)
			var result struct {
				OK       bool   `json:"ok"`
				ReadOnly bool   `json:"read_only"`
				AgentID  string `json:"agent_id"`
				Lease    Lease  `json:"lease"`
			}
			if err == nil && json.Unmarshal(data, &result) == nil && result.OK && result.ReadOnly && result.AgentID == first.AgentID && result.Lease.Holder == want {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		data, _ := os.ReadFile(output)
		t.Fatalf("broker did not observe %s: %s", want, data)
	}
	readHolder(LeaseManaged)
	before, err := f.m.Store.LoadAgent(first.AgentID)
	if err != nil {
		t.Fatal(err)
	}
	if before.Lease.Generation != 1 {
		t.Fatalf("observation changed lease: %+v", before.Lease)
	}
	// Read the actual sidecar's private registry, retaining credentials only
	// in memory. These requests go through the real Pi extension and broker.
	type registry struct {
		Instance  string `json:"instance"`
		SessionID string `json:"session_id"`
		Socket    string `json:"socket"`
		Token     string `json:"token"`
		ReadOnly  bool   `json:"read_only"`
		AgentID   string `json:"managed_agent_id"`
	}
	var chat registry
	registryPath := filepath.Join(before.Worktree, ".devx", "pi-chat", strings.TrimPrefix(before.Binding.PaneID, "%")+".json")
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		data, readErr := os.ReadFile(registryPath)
		if readErr == nil && json.Unmarshal(data, &chat) == nil && chat.ReadOnly && chat.AgentID == first.AgentID && chat.Token != "" && chat.Socket != "" {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !chat.ReadOnly || chat.AgentID != first.AgentID || chat.Token == "" || chat.Socket == "" {
		t.Fatal("real managed Pi Chat registry unavailable")
	}
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", chat.Socket)
	}}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 4 * time.Second}
	request := func(method, path string, body any) (int, []byte) {
		t.Helper()
		var data []byte
		if body != nil {
			data, err = json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
		}
		req, reqErr := http.NewRequest(method, "http://localhost"+path, bytes.NewReader(data))
		if reqErr != nil {
			t.Fatal(reqErr)
		}
		req.Header.Set("Authorization", "Bearer "+chat.Token)
		res, reqErr := client.Do(req)
		if reqErr != nil {
			t.Fatalf("managed chat request failed: %v", reqErr)
		}
		defer res.Body.Close()
		result, readErr := io.ReadAll(io.LimitReader(res.Body, 4<<20))
		if readErr != nil {
			t.Fatal(readErr)
		}
		return res.StatusCode, result
	}
	assertReadOnly := func(want string) {
		t.Helper()
		status, data := request(http.MethodGet, "/snapshot", nil)
		var snap struct {
			ReadOnly bool `json:"read_only"`
			Managed  struct {
				AgentID string `json:"agent_id"`
				Lease   Lease  `json:"lease"`
			} `json:"managed"`
			Capabilities map[string]bool   `json:"capabilities"`
			Messages     []json.RawMessage `json:"messages"`
		}
		if status != 200 || json.Unmarshal(data, &snap) != nil || !snap.ReadOnly || snap.Managed.AgentID != first.AgentID || snap.Managed.Lease.Holder != want {
			t.Fatal("managed Chat did not expose the exact read-only broker identity")
		}
		for _, capability := range []string{"commands", "questions", "queue", "queue_edit", "models", "thinking", "images", "text_attachments"} {
			if snap.Capabilities[capability] {
				t.Fatalf("managed Chat advertised write capability %q", capability)
			}
		}
		if !snap.Capabilities["history"] || len(snap.Messages) == 0 {
			t.Fatal("read-only Chat did not retain transcript/history access")
		}
	}
	assertUnchangedAfterPosts := func() {
		t.Helper()
		prior, loadErr := f.m.Store.LoadAgent(first.AgentID)
		if loadErr != nil {
			t.Fatal(loadErr)
		}
		tasks, loadErr := f.m.Store.ListTasks(first.AgentID)
		if loadErr != nil {
			t.Fatal(loadErr)
		}
		priorTasks, _ := json.Marshal(tasks)
		for i, action := range []string{"send", "stop", "command", "answer", "set_model", "set_thinking", "queue_update", "queue_remove", "queue_resume"} {
			status, data := request(http.MethodPost, "/commands", map[string]any{"instance": chat.Instance, "session_id": chat.SessionID, "request_id": fmt.Sprintf("11111111-1111-4111-8111-%012d", i), "action": action, "text": "/new", "run_id": "existing-run", "prompt_id": "11111111-1111-4111-8111-111111111111", "value": true, "provider": "devx-faux", "model_id": "faux-1", "level": "high"})
			var receipt struct {
				State string `json:"state"`
			}
			if status != 200 || json.Unmarshal(data, &receipt) != nil || receipt.State != "rejected" {
				t.Fatalf("managed Chat admitted %s", action)
			}
		}
		after, loadErr := f.m.Store.LoadAgent(first.AgentID)
		if loadErr != nil {
			t.Fatal(loadErr)
		}
		afterTasks, loadErr := f.m.Store.ListTasks(first.AgentID)
		if loadErr != nil {
			t.Fatal(loadErr)
		}
		encoded, _ := json.Marshal(afterTasks)
		if after.Lease != prior.Lease || after.PiSessionID != prior.PiSessionID || !bytes.Equal(priorTasks, encoded) {
			t.Fatal("read-only Chat writes changed lease, Pi session, task or queue state")
		}
	}
	assertReadOnly(LeaseManaged)
	assertUnchangedAfterPosts()
	if _, err := f.m.Takeover(first.AgentID, "test-human"); err != nil {
		t.Fatal(err)
	}
	readHolder(LeaseHuman)
	assertReadOnly(LeaseHuman)
	assertUnchangedAfterPosts()
	queued := f.send(first.AgentID, "queued while human controls", "readonly-broker-queued")
	f.waitTask(queued, 5*time.Second, TaskWaiting)
	if _, err := f.m.Release(first.AgentID, "test-human", false); err != nil {
		t.Fatal(err)
	}
	readHolder(LeaseManaged)
	f.waitTask(queued, 20*time.Second, TaskCompleted)
	assertReadOnly(LeaseManaged)
	assertUnchangedAfterPosts()
	// A sidecar with the right old registry must stop serving data once the
	// managed launch identity is fenced, even if its Unix socket stays alive.
	if err := f.m.Store.WithAgentLock(first.AgentID, func() error {
		agent, err := f.m.Store.LoadAgent(first.AgentID)
		if err != nil {
			return err
		}
		agent.LaunchNonce = "fenced-test-launch"
		return f.m.Store.SaveAgent(agent)
	}); err != nil {
		t.Fatal(err)
	}
	if status, _ := request(http.MethodGet, "/snapshot", nil); status != 409 {
		t.Fatalf("stale managed broker still available: status %d", status)
	}
}

func TestReadOnlyChatFactoryRequiresExactBrokerProof(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node unavailable")
	}
	bridge, err := filepath.Abs("../pichat/bridge.mjs")
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"missing", "denied", "wrong-identity"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			source := `import init from ` + fmt.Sprintf("%q", "file://"+filepath.ToSlash(bridge)) + `;import{existsSync}from'node:fs';import{join}from'node:path';
const handlers=new Map();const pi={registerCommand(){},on:(name,fn)=>handlers.set(name,fn),events:{emit:(_name,request)=>{if(process.env.DEVX_PI_TEST_BROKER==='denied')request.respond({ok:false});if(process.env.DEVX_PI_TEST_BROKER==='wrong-identity')request.respond({ok:true,protocol:1,read_only:true,agent_id:'pa_other',launch_nonce:request.launch_nonce,pane_id:request.pane_id,pi_session_id:request.pi_session_id})}}};
await init(pi);await handlers.get('session_start')({},{mode:'tui',sessionManager:{getSessionId:()=> 'test-session'}});if(existsSync(join(process.env.DEVX_PI_CHAT_DIR,'42.json')))throw Error('Sidecar advertised without an exact broker proof');`
			cmd := exec.Command(node, "--input-type=module", "-e", source)
			cmd.Env = append(os.Environ(), "DEVX_PI_CHAT_DIR="+dir, "TMUX_PANE=%42", "DEVX_PI_AGENT_ID=pa_123456789abc", "DEVX_PI_CHAT_READ_ONLY=1", "DEVX_PI_LAUNCH_NONCE=test-launch", "DEVX_PI_TEST_BROKER="+mode)
			if output, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("broker proof %s failed: %v\n%s", mode, err, output)
			}
		})
	}
}
