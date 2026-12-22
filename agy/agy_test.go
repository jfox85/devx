package agy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
)

func intPtr(v int) *int    { return &v }
func boolPtr(v bool) *bool { return &v }

func TestDecide(t *testing.T) {
	ask := &struct {
		Name string `json:"name"`
	}{Name: "ask_question"}
	other := &struct {
		Name string `json:"name"`
	}{Name: "run_command"}
	cases := []struct {
		name string
		ev   HookEvent
		want Action
	}{
		{"session start clears and is idle", HookEvent{HookEventName: "SessionStart"}, Action{Clear: true, Idle: true}},
		{"turn start clears and is working", HookEvent{HookEventName: "PreInvocation", InvocationNum: intPtr(0)}, Action{Clear: true, Working: true}},
		{"follow-up model call ignored", HookEvent{HookEventName: "PreInvocation", InvocationNum: intPtr(3)}, Action{}},
		{"normal stop flags", HookEvent{HookEventName: "Stop", TerminationReason: "NO_TOOL_CALL", FullyIdle: boolPtr(true)}, Action{Set: true, Reason: ReasonWaiting}},
		{"stop with background work ignored", HookEvent{HookEventName: "Stop", TerminationReason: "NO_TOOL_CALL", FullyIdle: boolPtr(false)}, Action{}},
		{"user cancel stops working without a flag", HookEvent{HookEventName: "Stop", TerminationReason: "USER_CANCELED", FullyIdle: boolPtr(true)}, Action{Idle: true}},
		{"error flags", HookEvent{HookEventName: "Stop", TerminationReason: "ERROR"}, Action{Set: true, Reason: ReasonError}},
		{"subagent stop ignored", HookEvent{HookEventName: "Stop", ConversationID: "child", RootConversationID: "root", TerminationReason: "NO_TOOL_CALL"}, Action{}},
		{"root stop flags", HookEvent{HookEventName: "Stop", ConversationID: "root", RootConversationID: "root", TerminationReason: "NO_TOOL_CALL"}, Action{Set: true, Reason: ReasonWaiting}},
		{"question flags", HookEvent{HookEventName: "PreToolUse", ToolCall: ask}, Action{Set: true, Reason: ReasonQuestion}},
		{"answered question clears and resumes", HookEvent{HookEventName: "PostToolUse", ToolCall: ask}, Action{Clear: true, Working: true}},
		{"other tool ignored", HookEvent{HookEventName: "PreToolUse", ToolCall: other}, Action{}},
		{"chat permission flags", HookEvent{HookEventName: EventPermissionWaiting}, Action{Set: true, Reason: ReasonPermission}},
		{"chat permission settled clears and resumes", HookEvent{HookEventName: EventPermissionSettled}, Action{Clear: true, Working: true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Decide(tc.ev); got != tc.want {
				t.Fatalf("Decide = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestDecideParsesRealPayload(t *testing.T) {
	// Captured from agy 1.5.32.
	payload := `{"artifactDirectoryPath":"/x","continuationActive":false,"conversationId":"4849","cwd":"/w","error":"","executionNum":0,"fullyIdle":true,"hookEventName":"Stop","lastUserInput":"hi","modelName":"gemini-4-carbon-medium","rootConversationId":"4849","terminationReason":"NO_TOOL_CALL","transcriptPath":"/t","workspacePaths":["/w"]}`
	var ev HookEvent
	if err := json.Unmarshal([]byte(payload), &ev); err != nil {
		t.Fatal(err)
	}
	if got := Decide(ev); got != (Action{Set: true, Reason: ReasonWaiting}) {
		t.Fatalf("Decide = %+v", got)
	}
}

func TestInstallHooksPreservesOtherEntriesAndIsIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config", "hooks.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	other := `{"lint":{"PostToolUse":[{"matcher":"run_command","hooks":[{"command":"./lint.sh"}]}]}}`
	if err := os.WriteFile(path, []byte("\xef\xbb\xbf"+other), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := InstallHooks(path, "/usr/local/bin/devx", true)
	if err != nil || !res.Changed || res.BackupPath == "" {
		t.Fatalf("first install = %+v, %v", res, err)
	}
	data, _ := os.ReadFile(path)
	var got map[string]json.RawMessage
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if _, ok := got["lint"]; !ok {
		t.Fatal("existing hook entry was dropped")
	}
	var spec struct {
		Stop       []hookHandler `json:"Stop"`
		PreToolUse []hookGroup   `json:"PreToolUse"`
	}
	if err := json.Unmarshal(got[HookName], &spec); err != nil {
		t.Fatal(err)
	}
	if len(spec.Stop) != 1 || spec.Stop[0].Command != "/usr/local/bin/devx agy hook" {
		t.Fatalf("Stop hook = %+v", spec.Stop)
	}
	if len(spec.PreToolUse) != 1 || spec.PreToolUse[0].Matcher != "ask_question" {
		t.Fatalf("PreToolUse = %+v", spec.PreToolUse)
	}
	// Windows does not keep Unix permission bits.
	if info, _ := os.Stat(path); runtime.GOOS != "windows" && info.Mode().Perm() != 0o644 {
		t.Fatalf("mode changed to %v", info.Mode().Perm())
	}
	if !HooksInstalled(path, "/usr/local/bin/devx") {
		t.Fatal("HooksInstalled = false after install")
	}
	res, err = InstallHooks(path, "/usr/local/bin/devx", true)
	if err != nil || res.Changed {
		t.Fatalf("second install = %+v, %v", res, err)
	}
	if HooksInstalled(path, "/other/devx") {
		t.Fatal("a different devx path must count as not installed")
	}
}

func TestInstallHooksRejectsMalformedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hooks.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := InstallHooks(path, "devx", false); err == nil {
		t.Fatal("expected a parse error; a malformed file must not be overwritten")
	}
	if data, _ := os.ReadFile(path); string(data) != "{not json" {
		t.Fatal("malformed file was modified")
	}
}

func TestInstallHooksRejectsNull(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hooks.json")
	if err := os.WriteFile(path, []byte("null"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := InstallHooks(path, "devx", false); err == nil {
		t.Fatal("expected an error for a null hooks.json")
	}
	if data, _ := os.ReadFile(path); string(data) != "null" {
		t.Fatal("file was modified")
	}
}

func TestHookSpecQuotesUnsafePath(t *testing.T) {
	data, _ := json.Marshal(HookSpec("/Users/me/My Apps/devx"))
	var spec hookSpec
	_ = json.Unmarshal(data, &spec)
	if got := spec.Stop[0].Command; got != "'/Users/me/My Apps/devx' agy hook" {
		t.Fatalf("command = %q", got)
	}
}

func TestLaunchArgs(t *testing.T) {
	wt := "/w/.worktrees/s1"
	trust := `{"trustedWorkspaces":["/w/.worktrees/s1"]}`
	cases := []struct {
		name string
		in   []string
		want []string
	}{
		{"adds trust", []string{"-c"}, []string{"--settings", trust, "-c"}},
		{"merges inline settings", []string{"-c", "--settings", `{"toolPermission":"always-proceed"}`}, []string{"-c", "--settings", `{"toolPermission":"always-proceed","trustedWorkspaces":["/w/.worktrees/s1"]}`}},
		{"merges equals form", []string{`--settings={"trustedWorkspaces":["/a"]}`}, []string{"--settings", `{"trustedWorkspaces":["/a","/w/.worktrees/s1"]}`}},
		{"keeps settings file", []string{"--settings", "/tmp/s.json"}, []string{"--settings", "/tmp/s.json"}},
		{"stops at terminator", []string{"-c", "--", "--settings", "x"}, []string{"--settings", trust, "-c", "--", "--settings", "x"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := LaunchArgs(tc.in, wt); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("LaunchArgs = %q\nwant        %q", got, tc.want)
			}
		})
	}
	if got := LaunchArgs([]string{"-c"}, ""); !reflect.DeepEqual(got, []string{"-c"}) {
		t.Fatalf("outside a session args must be unchanged: %q", got)
	}
}
