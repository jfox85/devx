package fleet

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jfox85/devx/internal/directory"
)

var runner = strings.Repeat("r", 42)
var otherRunner = strings.Repeat("s", 42)
var readOnly = strings.Repeat("v", 42)

func queueConfig() Access {
	return Access{OwnerToken: owner, ViewerToken: readOnly, JobKey: strings.Repeat("ab", 32), Workers: []WorkerKey{{"mac", mac}, {"vm", vm}}, Runners: map[string]string{"mac": runner, "vm": otherRunner}}
}

func jobs(t *testing.T, path string, now *time.Time) (*Registry, http.Handler) {
	t.Helper()
	reg, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	reg.now = func() time.Time { return *now }
	h, err := reg.Handler(queueConfig())
	if err != nil {
		t.Fatal(err)
	}
	return reg, h
}

const jobID = "submission-12345678"
const testPrompt = "private task content"

func enqueue(now time.Time) directory.Submission {
	return directory.Submission{JobSpec: directory.JobSpec{ID: jobID, Worker: "mac", Project: "demo", Revision: strings.Repeat("a", 40), Agent: "pi", Profile: strings.Repeat("b", 64), Services: "project", Deadline: now.Add(time.Hour)}, Prompt: testPrompt}
}

const claimPath = "/v1/worker/claim"
const jobPath = "/v1/jobs/" + jobID
const receiptPath = "/v1/worker/jobs/" + jobID

func jobRequest(h http.Handler, key, path string, body any) *httptest.ResponseRecorder {
	b, _ := json.Marshal(body)
	method := "POST"
	if body == nil {
		method = "GET"
	}
	r := httptest.NewRequest(method, path, strings.NewReader(string(b)))
	r.Header.Set("Authorization", "Bearer "+key)
	worker := "mac"
	if key == otherRunner {
		worker = "vm"
	}
	r.Header.Set("X-DevX-Worker", worker)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func jobCall(t *testing.T, h http.Handler, key, path string, body any, status int) directory.Claim {
	t.Helper()
	w := jobRequest(h, key, path, body)
	if w.Code != status {
		t.Fatalf("%s got %d, want %d", path, w.Code, status)
	}
	var value directory.Claim
	if status == 200 {
		if err := json.Unmarshal(w.Body.Bytes(), &value); err != nil {
			t.Fatal(err)
		}
		if path != claimPath && strings.Contains(w.Body.String(), testPrompt) {
			t.Fatal("prompt in response")
		}
	}
	return value
}

func TestDurableQueue(t *testing.T) {
	now := time.Now()
	path := filepath.Join(t.TempDir(), "db")
	reg, h := jobs(t, path, &now)
	input := enqueue(now)
	for _, k := range []string{readOnly, mac, vm} {
		jobCall(t, h, k, "/v1/jobs", input, 401)
	}
	jobCall(t, h, runner, "/v1/jobs", input, 403)
	jobCall(t, h, owner, claimPath, true, 403)
	jobCall(t, h, owner, "/v1/jobs", input, 200)
	jobCall(t, h, owner, "/v1/jobs", input, 200)
	input.Prompt += "different"
	jobCall(t, h, owner, "/v1/jobs", input, 409)
	var b []byte
	if err := reg.db.QueryRow("SELECT prompt FROM jobs").Scan(&b); err != nil || len(b) == 0 || strings.Contains(string(b), testPrompt) {
		t.Fatal("prompt not sealed", err)
	}
	jobCall(t, h, otherRunner, claimPath, true, 204)
	first := jobCall(t, h, runner, claimPath, true, 200)
	if first.Prompt != testPrompt || first.Fence != 1 {
		t.Fatal("bad claim")
	}
	jobCall(t, h, runner, claimPath, true, 204)
	now = now.Add(50 * time.Second)
	jobCall(t, h, runner, receiptPath, directory.Transition{Action: "renew", Fence: 1}, 200)
	now = now.Add(20 * time.Second)
	jobCall(t, h, runner, claimPath, true, 204)
	now = now.Add(time.Minute)
	second := jobCall(t, h, runner, claimPath, true, 200)
	if second.Fence != 2 {
		t.Fatal(second.Fence)
	}
	begin := directory.Transition{Action: "begin", Fence: 1}
	jobCall(t, h, runner, receiptPath, begin, 409)
	begin.Fence = 2
	jobCall(t, h, otherRunner, receiptPath, begin, 404)
	jobCall(t, h, runner, receiptPath, begin, 200)
	jobCall(t, h, runner, receiptPath, begin, 409)
	jobCall(t, h, owner, jobPath+"/cancel", true, 409)
	if err := reg.Close(); err != nil {
		t.Fatal(err)
	}
	reg, h = jobs(t, path, &now)
	defer func() { _ = reg.Close() }()
	now = now.Add(2 * time.Minute)
	jobCall(t, h, runner, claimPath, true, 204)
	if j := jobCall(t, h, owner, jobPath, nil, 200); j.State != "uncertain" {
		t.Fatal(j.State)
	}
	sent := directory.Transition{Action: "sent", Fence: 2, Session: input.SessionName()}
	jobCall(t, h, runner, receiptPath, sent, 200)
	jobCall(t, h, runner, receiptPath, sent, 200)
	jobCall(t, h, runner, receiptPath, begin, 409)
	if j := jobCall(t, h, owner, "/v1/jobs", enqueue(input.Deadline.Add(-time.Hour)), 200); j.State != "sent" {
		t.Fatal(j.State)
	}
	if err := reg.db.QueryRow("SELECT prompt FROM jobs").Scan(&b); err != nil || b != nil {
		t.Fatal("retained prompt", err)
	}
}

func TestJobCancellationBackoffAndExpiry(t *testing.T) {
	now := time.Now()
	reg, h := jobs(t, filepath.Join(t.TempDir(), "db"), &now)
	defer func() { _ = reg.Close() }()
	input := enqueue(now)
	jobCall(t, h, owner, "/v1/jobs", input, 200)
	results := make(chan int, 8)
	for range 8 {
		go func() { results <- jobRequest(h, runner, claimPath, true).Code }()
	}
	winners := 0
	for range 8 {
		switch <-results {
		case 200:
			winners++
		case 204:
		default:
			t.Fatal("claim failed")
		}
	}
	if winners != 1 {
		t.Fatal(winners)
	}
	jobCall(t, h, runner, receiptPath, directory.Transition{Action: "begin", Fence: 1}, 200)
	jobCall(t, h, runner, receiptPath, directory.Transition{Action: "busy", Fence: 1}, 200)
	jobCall(t, h, runner, claimPath, true, 204)
	now = now.Add(30 * time.Second)
	jobCall(t, h, runner, claimPath, true, 200)
	jobCall(t, h, owner, jobPath+"/cancel", true, 200)
	jobCall(t, h, runner, receiptPath, directory.Transition{Action: "begin", Fence: 2}, 409)
	input.ID += "b"
	jobCall(t, h, owner, "/v1/jobs", input, 200)
	now = now.Add(2 * time.Hour)
	if err := reg.ExpireJobs(t.Context()); err != nil {
		t.Fatal(err)
	}
	if j := jobCall(t, h, owner, jobPath+"b", nil, 200); j.State != "expired" {
		t.Fatal(j)
	}
	var count int
	if err := reg.db.QueryRow("SELECT COUNT(prompt) FROM jobs").Scan(&count); err != nil || count != 0 {
		t.Fatal("retained expired or cancelled content")
	}
}
