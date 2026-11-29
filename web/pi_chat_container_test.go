package web

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/jfox85/devx/pichat"
	"github.com/jfox85/devx/session"
)

// This test creates only a fixture-owned, network-disabled container from a
// cached image. The real shipped ChatSession, Unix HTTP service and stdio proxy
// run inside Linux; Pi's provider/input API is deterministic and local.
func TestPiChatContainerE2E(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Linux container fixture requires a Unix host, Unix paths and bind mounts")
	}
	if os.Getenv("DEVX_CONTAINER_E2E") == "0" {
		t.Skip("DEVX_CONTAINER_E2E=0")
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("Docker unavailable")
	}
	image := "node:20.19.5-bookworm-slim"
	if exec.Command("docker", "image", "inspect", image).Run() != nil {
		t.Skip("cached Node test image unavailable (no pull performed)")
	}
	dir, err := os.MkdirTemp("/tmp", "dx-chat-container-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	resourceDir := filepath.Join(dir, ".devx", "pi-chat")
	if err := os.MkdirAll(resourceDir, 0755); err != nil {
		t.Fatal(err)
	}
	sources, err := pichat.ContainerSources()
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range sources {
		if err := os.WriteFile(filepath.Join(resourceDir, name), data, 0644); err != nil {
			t.Fatal(err)
		}
	}
	fixture := `import {createServer} from 'node:http';import {mkdirSync,writeFileSync,chmodSync} from 'node:fs';import {randomUUID,randomBytes} from 'node:crypto';import {ChatSession} from './.devx/pi-chat/bridge-container.mjs';
const root='/tmp/devx-pi-chat-registry';mkdirSync(root,{mode:0o700});const instance=randomUUID(),token=randomBytes(32).toString('hex'),socket='/tmp/devx-pi-chat-fixture.sock';let idle=true,timer,chat,partial='',entries=[{type:'message',id:'old',message:{role:'user',content:'existing terminal history',timestamp:Date.now()}}];
const ctx={mode:'tui',hasUI:false,isIdle:()=>idle,hasPendingMessages:()=>false,model:{provider:'local',id:'faux',input:['text','image']},sessionManager:{getSessionId:()=> 'container-session',getBranch:()=>entries},abort:()=>{clearTimeout(timer);entries.push({type:'message',id:randomUUID(),message:{role:'assistant',content:[{type:'text',text:partial}],stopReason:'aborted',timestamp:Date.now()}});idle=true;chat.event('agent_settled',{},ctx)}};
const pi={sendUserMessage:content=>{const text=typeof content==='string'?content:content.filter(x=>x.type==='text').map(x=>x.text).join(' ');idle=false;chat.event('agent_start',{},ctx);const user={role:'user',content:text,timestamp:Date.now()};chat.event('message_start',{message:user},ctx);entries.push({type:'message',id:randomUUID(),message:user});chat.event('message_start',{message:{role:'assistant',content:[],timestamp:Date.now()}},ctx);partial='ECHO '+text;timer=setTimeout(()=>{const message={role:'assistant',content:[{type:'text',text:partial}],timestamp:Date.now()};chat.event('message_update',{message,assistantMessageEvent:{type:'text_delta'}},ctx);if(!text.includes('SLOW')){entries.push({type:'message',id:randomUUID(),message});idle=true;chat.event('agent_settled',{},ctx)}},100)}};
chat=new ChatSession(pi,ctx,{instance,receiptPath:root+'/receipts.json'});
const server=createServer(async(req,res)=>{if(req.headers.authorization!=='Bearer '+token){res.writeHead(401);return res.end('{}')}const u=new URL(req.url,'http://local');let body;if(req.method==='POST'){const chunks=[];for await(const c of req)chunks.push(c);body=JSON.parse(Buffer.concat(chunks))}let result,status=200;if(u.pathname==='/snapshot')result=chat.snapshot();else if(u.pathname==='/capabilities')result=chat.capabilities();else if(u.pathname==='/history')result=chat.historyPage({before:u.searchParams.get('before')??undefined,limit:10});else if(u.pathname==='/commands'&&req.method==='POST')result=chat.command(body);else if(u.pathname==='/commands'){result=chat.receipt(u.searchParams.get('request_id'));if(!result){status=404;result={error:'not found'}}}else{status=404;result={error:'not found'}}res.writeHead(status,{'Content-Type':'application/json'});res.end(JSON.stringify(result))});
server.listen(socket,()=>{chmodSync(socket,0o600);writeFileSync(root+'/77.json',JSON.stringify({protocol:1,instance,session_id:'container-session',pane_id:'%77',pid:process.pid,socket,token,worktree:process.env.TEST_WORKTREE,session_instance:'fixture-instance',session_created_at:process.env.TEST_CREATED,container_id:process.env.TEST_CONTAINER_ID}),{mode:0o600})});`
	if err := os.WriteFile(filepath.Join(dir, "fixture.mjs"), []byte(fixture), 0644); err != nil {
		t.Fatal(err)
	}
	name := "devx-chat-test-" + filepath.Base(dir)
	run := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("docker", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("owned Docker fixture: %v %s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	id := run("run", "-d", "--network", "none", "--name", name, "--label", "devx.session=container-chat-test", "--label", "devx.project=fixture", "--volume", dir+":/workspace", image, "sleep", "infinity")
	t.Cleanup(func() {
		// Best effort: the fixture may already have removed/replaced this container.
		_ = exec.Command("docker", "rm", "-f", id).Run()
	})
	created := time.Now().UTC()
	sess := &session.Session{Name: "container-chat-test", ProjectAlias: "fixture", Path: dir, InstanceID: "fixture-instance", CreatedAt: created, Target: session.TargetMeta{Type: "docker", ContainerID: id, ContainerName: name}}
	run("exec", "-d", "--env", "TEST_WORKTREE="+dir, "--env", "TEST_CREATED="+created.Format(time.RFC3339Nano), "--env", "TEST_CONTAINER_ID="+id, id, "node", "/workspace/fixture.mjs")
	var conn *piChatConnection
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		conn, err = connectContainerPiChat(context.Background(), sess, "%77", "@1")
		if err == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("container discovery: %v", err)
	}
	if conn.registry.Token != "" || conn.registry.Socket != "" {
		t.Fatal("container credentials escaped")
	}
	snapshot, err := conn.snapshot(context.Background())
	if err != nil || len(snapshot.Messages) != 1 || snapshot.Messages[0].Text != "existing terminal history" {
		t.Fatalf("snapshot: %+v %v", snapshot, err)
	}
	send := func(requestID, text string) piChatReceipt {
		t.Helper()
		body, _ := json.Marshal(piChatCommand{Instance: conn.registry.Instance, SessionID: conn.registry.SessionID, RequestID: requestID, Action: "send", Text: text})
		var receipt piChatReceipt
		if _, err := conn.request(context.Background(), "POST", "/commands", body, &receipt); err != nil {
			t.Fatal(err)
		}
		return receipt
	}
	if receipt := send("11111111-1111-4111-8111-111111111111", "hello from web"); receipt.State != "accepted" && receipt.State != "unknown" {
		t.Fatalf("%+v", receipt)
	}
	time.Sleep(150 * time.Millisecond)
	snapshot, err = conn.snapshot(context.Background())
	if err != nil || snapshot.State != "idle" || len(snapshot.Messages) != 3 {
		t.Fatalf("send/history %+v %v", snapshot, err)
	}
	var receipt piChatReceipt
	if _, err := conn.request(context.Background(), "GET", "/commands?request_id=11111111-1111-4111-8111-111111111111", nil, &receipt); err != nil || receipt.State != "accepted" {
		t.Fatalf("receipt %+v %v", receipt, err)
	}
	send("22222222-2222-4222-8222-222222222222", "SLOW stop this")
	snapshot, err = conn.snapshot(context.Background())
	if err != nil || snapshot.RunID == "" {
		t.Fatalf("running %+v %v", snapshot, err)
	}
	stop, _ := json.Marshal(piChatCommand{Instance: conn.registry.Instance, SessionID: conn.registry.SessionID, RequestID: "33333333-3333-4333-8333-333333333333", Action: "stop", RunID: snapshot.RunID})
	if _, err := conn.request(context.Background(), "POST", "/commands", stop, &receipt); err != nil || receipt.State != "accepted" {
		t.Fatalf("stop %+v %v", receipt, err)
	}
	var catalog map[string]any
	if _, err := conn.request(context.Background(), "GET", "/capabilities", nil, &catalog); err != nil {
		t.Fatal(err)
	}
	var history map[string]any
	if _, err := conn.request(context.Background(), "GET", "/history?before=old&limit=10", nil, &history); err != nil {
		t.Fatal(err)
	}
	run("exec", id, "chmod", "644", "/tmp/devx-pi-chat-registry/77.json")
	if _, err := connectContainerPiChat(context.Background(), sess, "%77", "@1"); err == nil {
		t.Fatal("public credential registry accepted")
	}
	run("exec", id, "chmod", "600", "/tmp/devx-pi-chat-registry/77.json")
	replaced := *sess
	replaced.InstanceID = "replacement"
	if _, err := connectContainerPiChat(context.Background(), &replaced, "%77", "@1"); err == nil {
		t.Fatal("recreated session accepted")
	}
	run("rm", "-f", id)
	replacementID := run("run", "-d", "--network", "none", "--name", name, "--label", "devx.session=container-chat-test", "--label", "devx.project=fixture", "--volume", dir+":/workspace", image, "sleep", "infinity")
	t.Cleanup(func() {
		// Best effort: remove only this fixture-owned replacement container.
		_ = exec.Command("docker", "rm", "-f", replacementID).Run()
	})
	if replacementID == id {
		t.Fatal("fixture replacement reused its id")
	}
	if _, err := conn.snapshot(context.Background()); err == nil {
		t.Fatal("removed container still authorized")
	}
}

func TestVerifyPiChatContainerBindings(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Docker inspect fixture executes a POSIX /bin/sh stub")
	}
	workspace := t.TempDir()
	bin := t.TempDir()
	fixture := filepath.Join(t.TempDir(), "inspect.json")
	script := "#!/bin/sh\n[ \"$1\" = inspect ] || exit 9\ncat \"$DX_PI_CONTAINER_INSPECT\"\n"
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("DX_PI_CONTAINER_INSPECT", fixture)
	id := strings.Repeat("a", 64)
	sess := &session.Session{Name: "test-container", ProjectAlias: "fixture", Path: workspace, Target: session.TargetMeta{Type: "docker", ContainerID: id, ContainerName: "can-be-reused"}}
	type record map[string]any
	good := func() record {
		return record{"Id": id, "State": record{"Running": true}, "Config": record{"Labels": map[string]string{"devx.session": sess.Name, "devx.project": sess.ProjectAlias}}, "Mounts": []record{{"Source": workspace, "Destination": "/workspace", "RW": true}}}
	}
	cases := []struct {
		name   string
		change func(record)
		valid  bool
	}{
		{"correct full identity", func(record) {}, true},
		{"replacement container", func(r record) { r["Id"] = strings.Repeat("b", 64) }, false},
		{"stopped", func(r record) { r["State"] = record{"Running": false} }, false},
		{"foreign labels", func(r record) {
			r["Config"] = record{"Labels": map[string]string{"devx.session": "other", "devx.project": "fixture"}}
		}, false},
		{"foreign worktree", func(r record) {
			r["Mounts"] = []record{{"Source": t.TempDir(), "Destination": "/workspace", "RW": true}}
		}, false},
		{"readonly proxy mount", func(r record) {
			r["Mounts"] = []record{{"Source": workspace, "Destination": "/workspace", "RW": false}}
		}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := good()
			tc.change(r)
			data, _ := json.Marshal([]record{r})
			if err := os.WriteFile(fixture, data, 0600); err != nil {
				t.Fatal(err)
			}
			got, err := VerifyPiChatContainer(context.Background(), sess)
			if (err == nil) != tc.valid || (tc.valid && got != id) {
				t.Fatalf("id=%s err=%v", got, err)
			}
		})
	}
	sess.Target.Type = "gatepost"
	data, _ := json.Marshal([]record{good()})
	if err := os.WriteFile(fixture, data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyPiChatContainer(context.Background(), sess); err == nil {
		t.Fatal("Gatepost proxy sidecar can impersonate agent")
	}
}
