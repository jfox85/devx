//go:build !windows

package piagent

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jfox85/devx/agy"
	"github.com/jfox85/devx/internal/tmuxfixture"
)

// newAgyFixture runs the real agy chat bridge and managed-agent bridge in an
// isolated tmux server, over testdata/fake-agy.mjs.
func newAgyFixture(t *testing.T) *piFixture {
	t.Helper()
	for _, bin := range []string{"tmux", "node", "git"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skip(bin + " not installed")
		}
	}
	fx, err := tmuxfixture.New(tmuxfixture.Options{})
	if err != nil {
		t.Fatal(err)
	}
	f := &piFixture{t: t, fx: fx}
	t.Cleanup(func() {
		if _, err := fx.Cleanup(); err != nil {
			t.Errorf("fixture cleanup: %v", err)
		}
		f.assertFixtureAudit()
		_ = os.RemoveAll(fx.Dir())
	})
	root, err := os.MkdirTemp("/tmp", "dxagy-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("fixture state kept at %s", root)
			return
		}
		_ = os.RemoveAll(root)
	})
	src, err := os.ReadFile("testdata/fake-agy.mjs")
	if err != nil {
		t.Fatal(err)
	}
	fake := filepath.Join(root, "fake-agy.mjs")
	if err := os.WriteFile(fake, src, 0o700); err != nil {
		t.Fatal(err)
	}
	f.tmux = Tmux{Exec: fx.Run}
	f.creator = &dirCreator{base: filepath.Join(root, "wt"), fx: fx, existing: map[string]time.Time{}}
	// The chat bridge excludes its runtime files through git.
	if out, err := exec.Command("git", "init", "-q", f.creator.base).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	f.m = NewManager(NewStore(filepath.Join(root, "state")), f.tmux, f.creator, Config{
		AllowedProjects: []string{"proj"}, AgyCommand: fake, PassEnv: []string{"PATH"}})
	f.m.listAgyModels = func() ([]agy.Model, error) {
		return []agy.Model{{ID: "gemini-4-neon-high"}, {ID: "gemini-4-neon-low"}}, nil
	}
	return f
}

func TestE2EAgyAgent(t *testing.T) {
	f := newAgyFixture(t)
	r, err := f.m.Start(StartRequest{Project: "proj", Prompt: "hello", IdempotencyKey: "k", Model: "google/gemini-4-neon-low"})
	if err != nil {
		t.Fatal(err)
	}
	if r.Agent != HarnessAgy || r.Model != "agy/gemini-4-neon-low" || r.Note == "" || !strings.HasPrefix(r.Session, "agy-") {
		t.Fatalf("start: %+v", r)
	}
	tv := f.waitTask(r.TaskID, 30*time.Second, TaskCompleted, TaskFailed)
	if tv.State != TaskCompleted || tv.Excerpt != "echo[gemini-4-neon-low]: hello" || tv.Model != "agy/gemini-4-neon-low" {
		t.Fatalf("first task: %+v\n%s", tv, f.pane(r.AgentID))
	}

	// A retry in the caller's own words is the same start.
	again, err := f.m.Start(StartRequest{Project: "proj", Prompt: "hello", IdempotencyKey: "k", Model: "google/gemini-4-neon-low"})
	if err != nil || !again.Replayed || again.AgentID != r.AgentID {
		t.Fatalf("replay: %+v %v", again, err)
	}

	// Follow-up with a model switch.
	sent, err := f.m.Send(SendRequest{AgentID: r.AgentID, Prompt: "/more", IdempotencyKey: "s", Model: "gemini-4-neon-high"})
	if err != nil {
		t.Fatal(err)
	}
	if tv = f.waitTask(sent.TaskID, 30*time.Second, TaskCompleted, TaskFailed); tv.Excerpt != "echo[gemini-4-neon-high]: Message: /more" {
		t.Fatalf("follow-up: %+v", tv)
	}
	if _, err := f.m.Send(SendRequest{AgentID: r.AgentID, Prompt: "x", IdempotencyKey: "bad", Model: "gpt-6.3-astra"}); err == nil {
		t.Fatal("an agy agent took a model agy does not have")
	}

	// Cancel a running turn.
	hang := f.send(r.AgentID, "hang", "h")
	f.waitTask(hang, 20*time.Second, TaskRunning)
	f.waitAgent(r.AgentID, 10*time.Second, func(v *AgentView) bool { return v.Bridge != nil && !v.Bridge.Idle }, "busy")
	if _, err := f.m.Cancel(hang); err != nil {
		t.Fatal(err)
	}
	if tv = f.waitTask(hang, 20*time.Second, TaskCancelled, TaskFailed, TaskCompleted); tv.CancelOutcome != CancelAborted {
		t.Fatalf("cancel: %+v", tv)
	}

	// A permission prompt is reported; answering it does not take control.
	ask := f.send(r.AgentID, "ask", "a")
	v := f.waitAgent(r.AgentID, 20*time.Second, func(v *AgentView) bool { return v.Bridge != nil && v.Bridge.NeedsHuman != "" }, "permission reported")
	if s, _ := agentSummary(v)["needs_human"].(string); !strings.Contains(s, "rm file") {
		t.Fatalf("needs_human: %q", s)
	}
	f.humanType(r.AgentID, "1", true)
	if tv = f.waitTask(ask, 20*time.Second, TaskCompleted, TaskFailed); tv.Excerpt != "permission allow" {
		t.Fatalf("permission: %+v", tv)
	}

	// A relaunch reopens the conversation on the last model.
	before := f.online(r.AgentID).Bridge
	if before.PiSessionID == "" {
		t.Fatal("no conversation id reported")
	}
	if err := f.m.Relaunch(r.AgentID, true); err != nil {
		t.Fatal(err)
	}
	f.waitAgent(r.AgentID, 30*time.Second, func(v *AgentView) bool {
		return v.BridgeOnline && v.Bridge.Instance != before.Instance && v.Bridge.PiSessionID == before.PiSessionID && v.Model == "agy/gemini-4-neon-high"
	}, "relaunched on the same conversation")

	// Typing in the pane takes control, and queued work then waits.
	f.humanType(r.AgentID, "mine", true)
	f.waitAgent(r.AgentID, 20*time.Second, func(v *AgentView) bool { return v.State == AgentHuman }, "human control")
	held := f.send(r.AgentID, "later", "l")
	time.Sleep(time.Second)
	if tv, _, _ := f.m.TaskStatus(held); tv.State != TaskWaiting || tv.WaitingReason != WaitHumanControl {
		t.Fatalf("task ran under human control: %+v", tv)
	}
	f.humanType(r.AgentID, "/devx-release", true)
	if tv = f.waitTask(held, 20*time.Second, TaskCompleted, TaskFailed); !strings.HasSuffix(tv.Excerpt, "later") {
		t.Fatalf("after release: %+v", tv)
	}
}

// TestE2ERealAgy sends one prompt through the signed-in agy account. Opt-in:
// DEVX_AGY_E2E=1.
func TestE2ERealAgy(t *testing.T) {
	if os.Getenv("DEVX_AGY_E2E") != "1" {
		t.Skip("set DEVX_AGY_E2E=1 to use the real agy")
	}
	f := newAgyFixture(t)
	f.m.Config.AgyCommand = "agy"
	f.m.listAgyModels = nil
	r, err := f.m.Start(StartRequest{Project: "proj", Prompt: "Reply with exactly: DEVX-AGY-OK", IdempotencyKey: "k", Model: "gemini-4-neon-low"})
	if err != nil {
		t.Fatal(err)
	}
	tv := f.waitTask(r.TaskID, 120*time.Second, TaskCompleted, TaskFailed)
	if tv.State != TaskCompleted || !strings.Contains(tv.Excerpt, "DEVX-AGY-OK") || tv.Model != "agy/gemini-4-neon-low" {
		t.Fatalf("real agy: %+v\n%s", tv, f.pane(r.AgentID))
	}
	t.Logf("%s: %s", tv.Model, tv.Excerpt)
}

// With the owner's no-prompt argument a tool runs without anyone answering.
func TestE2ERealAgyWithoutPrompts(t *testing.T) {
	if os.Getenv("DEVX_AGY_E2E") != "1" {
		t.Skip("set DEVX_AGY_E2E=1 to use the real agy")
	}
	f := newAgyFixture(t)
	f.m.Config.AgyCommand = "agy"
	f.m.Config.AgyArgs = []string{"--dangerously-skip-permissions"}
	f.m.listAgyModels = nil
	r, err := f.m.Start(StartRequest{Project: "proj", Prompt: "Run the shell command: echo unattended > proof.txt  Then reply DONE.", IdempotencyKey: "k", Model: "gemini-4-neon-low"})
	if err != nil {
		t.Fatal(err)
	}
	tv := f.waitTask(r.TaskID, 120*time.Second, TaskCompleted, TaskFailed)
	data, err := os.ReadFile(filepath.Join(f.creator.base, r.Session, "proof.txt"))
	if tv.State != TaskCompleted || err != nil || strings.TrimSpace(string(data)) != "unattended" {
		t.Fatalf("%+v %v\n%s", tv, err, f.pane(r.AgentID))
	}
}
