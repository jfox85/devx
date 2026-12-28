package main

import (
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jfox85/devx/internal/directory"
	"github.com/jfox85/devx/internal/fleet"
	"github.com/jfox85/devx/internal/managed"
	"github.com/jfox85/devx/piagent"
)

// agentFixture is the real manager over a fake Boat broker and a fake worker.
type agentFixture struct {
	t       *testing.T
	h       http.Handler
	token   string
	mu      sync.Mutex
	leases  []boatLease
	session directory.Session
	others  []directory.Session
	sent    []string
	extra   map[string]any // more snapshot fields
	actions []string
	calls   []string
	port    int
	dir     string
}

func newAgentFixture(t *testing.T, max int) *agentFixture {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the manager's owner UI needs POSIX file modes and Unix sockets")
	}
	f := &agentFixture{t: t, token: managed.Random()}
	for port := 18900; port < 19900 && f.port == 0; port++ {
		if ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port)); err == nil {
			srv := &http.Server{Handler: http.HandlerFunc(f.worker)}
			go func() { _ = srv.Serve(ln) }()
			t.Cleanup(func() { _ = srv.Close() })
			f.port = port
		}
	}
	dir, err := os.MkdirTemp("/tmp", "dxagent-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	f.dir = dir
	socket := filepath.Join(dir, "b.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	broker := &http.Server{Handler: http.HandlerFunc(f.broker)}
	go func() { _ = broker.Serve(ln) }()
	t.Cleanup(func() { _ = broker.Close() })
	_, key, _ := ed25519.GenerateKey(nil)
	data, _ := json.Marshal(pilotConfig{Manager: "https://manager.example", Owner: "o@example.org", BoatSocket: socket, Seed: key.Seed(), AgentToken: f.token, AgentMaxVMs: max})
	if err := os.WriteFile(filepath.Join(dir, "pilot.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.URL.Path == "/v1/sessions" && r.URL.Query().Get("worker") == f.session.Worker {
			result(w, directory.Page{Sessions: append([]directory.Session{f.session}, f.others...)})
			return
		}
		if f.session.ID == "" || r.URL.Path != "/v1/sessions/"+f.session.ID {
			http.NotFound(w, r)
			return
		}
		result(w, f.session)
	})
	f.h, err = withPilot(next, fleet.Access{OwnerToken: managed.Random(), ViewerToken: managed.Random()}, dir, fstest.MapFS{})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *agentFixture) broker(w http.ResponseWriter, r *http.Request) {
	var in boatRequest
	_ = json.NewDecoder(r.Body).Decode(&in)
	f.mu.Lock()
	defer f.mu.Unlock()
	action := strings.TrimPrefix(r.URL.Path, "/")
	switch action {
	case "start":
		l := boatLease{Worker: "Boat-" + in.Request[:24], Project: in.Project, State: "connected", Deadline: time.Now().Add(time.Hour).Unix(), Token: managed.Random(), Port: f.port}
		f.leases = append(f.leases, l)
		go f.beat(l)
	case "pause":
		for i := range f.leases {
			if f.leases[i].Worker == in.Worker {
				f.leases[i].State = "paused"
			}
		}
	}
	if action != "state" {
		f.calls = append(f.calls, action+" "+in.Worker)
	}
	result(w, boatState{Leases: f.leases, Projects: []string{"devx"}, Models: managed.Models{Models: []string{"p/opus"}, Default: "p/opus"}})
}

func (f *agentFixture) beat(l boatLease) {
	data, _ := json.Marshal(managed.Heartbeat{Version: managed.Version, Enrollment: l.Worker, Features: []string{"chat", "events", "artifacts", "probe"}, ResumeEpoch: managed.Random(), Projects: []string{"devx"}, Catalog: managed.Catalog{Pi: managed.Models{Models: []string{"p/opus"}}}})
	r := httptest.NewRequest("POST", "/pilot/heartbeat", strings.NewReader(string(data)))
	r.Header.Set("X-DevX-Worker", l.Worker)
	r.Header.Set("Authorization", "Bearer "+l.Token)
	f.h.ServeHTTP(httptest.NewRecorder(), r)
}

func (f *agentFixture) worker(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	worker := f.leases[len(f.leases)-1].Worker
	switch r.Method + " " + r.URL.Path {
	case "POST /api/create":
		f.session = directory.Session{ID: worker + "~si_1", Worker: worker, Online: true, Summary: directory.Summary{SessionID: "si_1", Name: "job-one", Agent: "pi"}}
		w.WriteHeader(201)
		result(w, map[string]string{"id": f.session.ID})
	case "GET /api/resume-plan":
		result(w, map[string]any{"full": map[string]any{"layout": boatLayout("devx", "job-one")}})
	case "GET /api/windows":
		result(w, map[string]any{"windows": []map[string]any{{"name": "pi", "index": 0}}})
	case "GET /api/pi-chat":
		messages := []map[string]any{}
		for _, text := range f.sent {
			messages = append(messages, map[string]any{"role": "user", "text": text}, map[string]any{"role": "assistant", "text": "answer to " + text})
		}
		snapshot := map[string]any{"state": "idle", "model": "p/opus", "messages": messages}
		for k, v := range f.extra {
			snapshot[k] = v
		}
		result(w, map[string]any{"available": true, "binding": map[string]string{"instance": "i", "session_id": "s"}, "snapshot": snapshot})
	case "POST /api/pi-chat/commands":
		var c map[string]string
		_ = json.NewDecoder(r.Body).Decode(&c)
		f.actions = append(f.actions, c["action"])
		if c["action"] == "send" {
			f.sent = append(f.sent, c["text"])
		}
		result(w, map[string]string{"request_id": c["request_id"], "state": "accepted"})
	default:
		result(w, map[string]string{})
	}
}

func (f *agentFixture) call(method, path, token, body string) (int, string) {
	r := httptest.NewRequest(method, "/v1/agent/"+path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	return w.Code, w.Body.String()
}

func TestAgentBoatJob(t *testing.T) {
	f := newAgentFixture(t, 1)
	if code, _ := f.call("GET", "hosts", managed.Random(), ""); code != 401 {
		t.Fatalf("wrong token: %d", code)
	}
	id := strings.Repeat("a", 32)
	body := `{"Request":"` + id + `","Worker":"new-boat","Project":"devx","Name":"job-one","Model":"p/opus","Prompt":"first"}`
	if code, out := f.call("POST", "jobs", f.token, body); code != 202 {
		t.Fatalf("launch: %d %s", code, out)
	}
	if code, _ := f.call("POST", "jobs", f.token, body); code != 200 {
		t.Fatalf("retry: %d", code)
	}
	var job struct {
		Job  launchView
		Chat struct{ State, Answer string }
	}
	for end := time.Now().Add(30 * time.Second); job.Job.Stage != "sent" && time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		_, out := f.call("GET", "jobs/"+id, f.token, "")
		if json.Unmarshal([]byte(out), &job) != nil || job.Job.Stage == "failed" {
			t.Fatal(out)
		}
	}
	if job.Chat.State != "idle" || job.Chat.Answer != "answer to first" {
		t.Fatalf("job: %+v", job)
	}
	// The limit counts the VM this job holds; reusing that VM is allowed.
	other := strings.Replace(body, id, strings.Repeat("b", 32), 1)
	if code, out := f.call("POST", "jobs", f.token, other); code != 409 || !strings.Contains(out, "limit") {
		t.Fatalf("limit: %d %s", code, out)
	}
	if code, out := f.call("POST", "jobs", f.token, strings.Replace(other, "new-boat", "Boat-"+strings.Repeat("c", 24), 1)); code != 409 {
		t.Fatalf("foreign VM: %d %s", code, out)
	}
	if code, out := f.call("POST", "jobs/"+id+"/send", f.token, `{"Command":"11111111-1111-4111-8111-111111111111","Prompt":"second"}`); code != 200 || !strings.Contains(out, "accepted") {
		t.Fatalf("send: %d %s", code, out)
	}
	if _, out := f.call("GET", "jobs/"+id, f.token, ""); !strings.Contains(out, "answer to second") {
		t.Fatal(out)
	}
	f.mu.Lock()
	f.others = []directory.Session{{ID: job.Job.Worker + "~si_owner", Worker: job.Job.Worker}}
	f.mu.Unlock()
	if code, _ := f.call("POST", "jobs/"+id+"/finish", f.token, ""); code != 409 || slices.Contains(f.calls, "pause "+job.Job.Worker) {
		t.Fatalf("an agent stopped a VM holding an owner session: %d", code)
	}
	f.mu.Lock()
	f.others = nil
	f.mu.Unlock()
	if code, _ := f.call("POST", "jobs/"+id+"/finish", f.token, ""); code != 200 || !slices.Contains(f.calls, "pause "+job.Job.Worker) {
		t.Fatalf("finish: %d %v", code, f.calls)
	}
}

func TestAgentCannotSeeOwnerJobs(t *testing.T) {
	f := newAgentFixture(t, 0)
	p := &pilotServer{}
	id := strings.Repeat("d", 32)
	// An owner job written to the same store.
	if err := p.loadLaunches(f.dir); err != nil {
		t.Fatal(err)
	}
	if err := p.launches.save(launchRecord{View: launchView{Request: id, Worker: "Boat-" + strings.Repeat("d", 24), Stage: "sent", Created: time.Now().Unix()}}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"jobs/" + id, "jobs/nope"} {
		if code, _ := f.call("GET", path, f.token, ""); code != 404 {
			t.Fatalf("%s: %d", path, code)
		}
	}
	if code, _ := f.call("POST", "jobs/"+id+"/finish", f.token, ""); code != 404 {
		t.Fatalf("finish owner VM: %d", code)
	}
}

// The MCP server's Boat client against this manager, so the two cannot drift.
func TestAgentAPIWithMCPClient(t *testing.T) {
	f := newAgentFixture(t, 1)
	srv := httptest.NewServer(f.h)
	defer srv.Close()
	token := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(token, []byte(f.token), 0o600); err != nil {
		t.Fatal(err)
	}
	m := piagent.NewManager(piagent.NewStore(t.TempDir()), piagent.Tmux{}, nil, piagent.Config{AllowedProjects: []string{"devx"}, BoatManager: srv.URL, BoatTokenFile: token})
	req := piagent.StartRequest{Project: "devx", SessionName: "job-one", Prompt: "first", IdempotencyKey: "k", Model: "other/opus"}
	started, err := m.StartBoat(req, piagent.HostBoat)
	if err != nil {
		t.Fatal(err)
	}
	id := started["task_id"].(string)
	if again, err := m.StartBoat(req, piagent.HostBoat); err != nil || again["task_id"] != id {
		t.Fatalf("retry: %v %v", again, err)
	}
	wait := func(answer string) {
		t.Helper()
		var status map[string]any
		for end := time.Now().Add(30 * time.Second); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
			if status, err = m.BoatStatus(id); err != nil {
				t.Fatal(err)
			}
			task := status["task"].(map[string]any)
			if task["state"] == piagent.TaskCompleted && task["result_excerpt"] == answer {
				return
			}
		}
		t.Fatalf("status: %v", status)
	}
	wait("answer to first")
	send := piagent.SendRequest{AgentID: id, Prompt: "second", IdempotencyKey: "s"}
	if out, err := m.SendBoat(send); err != nil || out["delivery"] != "accepted" {
		t.Fatalf("send: %v %v", out, err)
	}
	wait("answer to second")
	if out, err := m.BoatResult(id, 0, 0); err != nil || out["text"] != "answer to second" {
		t.Fatalf("result: %v %v", out, err)
	}
	hosts, _ := json.Marshal(m.Hosts())
	if !strings.Contains(string(hosts), started["host"].(string)) || !strings.Contains(string(hosts), "p/opus") {
		t.Fatalf("hosts: %s", hosts)
	}
	if _, err := m.FinishBoat(id); err != nil {
		t.Fatal(err)
	}
}

func (f *agentFixture) launched(id string) launchView {
	f.t.Helper()
	body := `{"Request":"` + id + `","Worker":"new-boat","Project":"devx","Name":"job-one","Prompt":"first"}`
	if code, out := f.call("POST", "jobs", f.token, body); code != 202 {
		f.t.Fatalf("launch: %d %s", code, out)
	}
	var job struct{ Job launchView }
	for end := time.Now().Add(30 * time.Second); job.Job.Stage != "sent" && time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		_, out := f.call("GET", "jobs/"+id, f.token, "")
		if json.Unmarshal([]byte(out), &job) != nil || job.Job.Stage == "failed" {
			f.t.Fatal(out)
		}
	}
	return job.Job
}

func TestAgentStatusHidesAnswerWhileMessagesWait(t *testing.T) {
	f := newAgentFixture(t, 1)
	id := strings.Repeat("a", 32)
	f.launched(id)
	set := func(extra map[string]any) { f.mu.Lock(); f.extra = extra; f.mu.Unlock() }
	set(map[string]any{"queued_followups": []any{map[string]string{"id": "x"}}, "queue_paused": true})
	if _, out := f.call("GET", "jobs/"+id, f.token, ""); strings.Contains(out, "answer to first") || !strings.Contains(out, `"Queued":true`) || !strings.Contains(out, `"Held":true`) {
		t.Fatal(out)
	}
	// Cancelling a turn lets the messages behind it run.
	set(map[string]any{"state": "running", "run_id": "r", "queued_followups": []any{map[string]string{"id": "x"}}})
	if code, out := f.call("POST", "jobs/"+id+"/stop", f.token, ""); code != 200 {
		t.Fatalf("%d %s", code, out)
	}
	if !slices.Equal(f.actions, []string{"send", "stop", "queue_resume"}) {
		t.Fatal(f.actions)
	}
	// A queue somebody paused stays paused.
	set(map[string]any{"state": "running", "run_id": "r2", "queue_paused": true, "queued_followups": []any{map[string]string{"id": "x"}}})
	f.call("POST", "jobs/"+id+"/stop", f.token, "")
	if f.actions[len(f.actions)-1] != "stop" {
		t.Fatal("cancelling released a paused queue")
	}
}

func TestOwnerUseKeepsAgentsFromStoppingVM(t *testing.T) {
	f := newAgentFixture(t, 1)
	id := strings.Repeat("a", 32)
	job := f.launched(id)
	var cookie *http.Cookie
	owner := func(path, body string) int {
		r := httptest.NewRequest("POST", "/pilot/api/"+path, strings.NewReader(body))
		r.Header.Set("Tailscale-User-Login", "o@example.org")
		r.Header.Set("Origin", "https://manager.example")
		r.Header.Set("X-DevX-Pilot", "1")
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		f.h.ServeHTTP(w, r)
		if path == "login" {
			cookie = w.Result().Cookies()[0]
		}
		return w.Code
	}
	mark := filepath.Join(f.dir, "boat-launches", job.Worker+".owner")
	owner("login", "")
	if code := owner("grant", `{"ID":"`+job.Session+`"}`); code != 200 {
		t.Fatalf("grant: %d", code)
	}
	if _, err := os.Stat(mark); err == nil {
		t.Fatal("reading a chat must not claim the VM")
	}
	// Sending a message through the relay claims it.
	relay := func(method, path string) {
		r := httptest.NewRequest(method, "/pilot/relay/"+job.Worker+"/api/"+path, strings.NewReader("{}"))
		r.Header.Set("Tailscale-User-Login", "o@example.org")
		r.Header.Set("Authorization", "Bearer grant")
		f.h.ServeHTTP(httptest.NewRecorder(), r)
	}
	relay("GET", "pi-chat")
	if _, err := os.Stat(mark); err == nil {
		t.Fatal("reading through the relay must not claim the VM")
	}
	relay("POST", "pi-chat/commands")
	if err := os.Remove(mark); err != nil {
		t.Fatal("an owner message must claim the VM")
	}
	// The body must still reach the handler, and the session is not yet
	// reported: only the mark protects it.
	if code := owner("create", `{"Worker":"`+job.Worker+`","Project":"devx","Name":"mine"}`); code != 200 {
		t.Fatalf("create: %d", code)
	}
	if code, _ := f.call("POST", "jobs/"+id+"/finish", f.token, ""); code != 409 || slices.Contains(f.calls, "pause "+job.Worker) {
		t.Fatalf("agent stopped a VM the owner uses: %d", code)
	}
	p := &pilotServer{}
	if err := p.loadLaunches(f.dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(mark); err != nil {
		t.Fatal("the mark must survive a restart")
	}
}

func TestAgentDailyLimitAndRetention(t *testing.T) {
	p := &pilotServer{pilotConfig: pilotConfig{AgentMaxDaily: 2}}
	dir := t.TempDir()
	if err := p.loadLaunches(dir); err != nil {
		t.Fatal(err)
	}
	add := func(c string, age time.Duration) {
		t.Helper()
		if err := p.launches.save(launchRecord{Agent: true, Allocation: "x", View: launchView{Request: strings.Repeat(c, 32), Worker: "Boat-" + strings.Repeat(c, 24), Stage: "sent", Created: time.Now().Add(-age).Unix()}}); err != nil {
			t.Fatal(err)
		}
	}
	add("a", time.Hour)
	add("b", 20*24*time.Hour)
	if m := p.agentMayLaunch("new-boat", boatState{}); m != "" {
		t.Fatal(m)
	}
	add("c", time.Hour)
	if m := p.agentMayLaunch("new-boat", boatState{}); !strings.Contains(m, "24 hours") {
		t.Fatalf("finished VMs must count for the day: %q", m)
	}
	// With the broker unreadable, an old agent VM may still exist: keep it.
	if err := p.loadLaunches(dir); err != nil || len(p.launches.jobs) != 3 {
		t.Fatalf("%v %d", err, len(p.launches.jobs))
	}
}
