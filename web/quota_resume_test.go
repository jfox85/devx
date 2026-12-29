package web

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jfox85/devx/session"
)

// quotaChat is a chat fixture whose window the server finds through tmux.
func quotaChat(t *testing.T, agent string) (*piChatFixture, *quotaResumer) {
	t.Helper()
	setOwnerYAML(t, "")
	f := setupPiChat(t)
	f.registry.Agent = agent
	f.writeRegistry(t)
	display := execTmuxOutput
	execTmuxOutput = func(args ...string) ([]byte, error) {
		if args[0] == "list-panes" {
			return []byte("other\t0\t%1\t@1\t1\t0\n" + f.sess.Name + "\t0\t%42\t@7\t1\t0\n" + f.sess.Name + "-web\t0\t%42\t@7\t1\t0\n"), nil
		}
		return display(args...)
	}
	return f, &quotaResumer{server: &Server{hub: newSSEHub()}, missing: map[string]time.Time{}}
}

func (f *piChatFixture) says(t *testing.T, state string, messages ...piChatMessage) {
	t.Helper()
	data, err := json.Marshal(piChatSnapshot{Agent: f.registry.Agent, Instance: f.registry.Instance, SessionID: f.registry.SessionID, State: state, Messages: messages})
	if err != nil {
		t.Fatal(err)
	}
	f.snapshot.Store(string(data))
}

func (f *piChatFixture) stored(t *testing.T) *session.Session {
	t.Helper()
	store, err := session.LoadSessions()
	if err != nil {
		t.Fatal(err)
	}
	return store.Sessions[f.sess.Name]
}

func ago(d time.Duration) string { return time.Now().Add(-d).UTC().Format(time.RFC3339Nano) }

const agyQuotaReply = "I'll read the logs next.\n\n⚠ Individual quota reached. Please upgrade your subscription to increase your limits. Resets in 2h7m45s.\n"
const codexQuotaError = "You have hit your ChatGPT usage limit (prolite plan). Try again in ~120 min."

func TestAgentsStoppedByAQuotaContinueOnceItIsBack(t *testing.T) {
	for _, tc := range []struct {
		name, agent string
		message     piChatMessage
	}{
		{"agy", "agy", piChatMessage{Text: agyQuotaReply}},
		{"agy, reply cut short", "agy", piChatMessage{Text: "xxx", Truncated: true, ErrorMessage: "⚠ Individual quota reached. Please upgrade. Resets in 2h7m45s."}},
		{"agy after its turn ended", "agy", piChatMessage{Text: agyQuotaReply, Streaming: true}},
		{"pi", "", piChatMessage{Text: "I'll start with", ErrorMessage: codexQuotaError, Error: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, s := quotaChat(t, tc.agent)
			m := tc.message
			m.ID, m.Role, m.Timestamp = "a1", "assistant", ago(time.Minute)
			f.says(t, "idle", m)
			s.run(context.Background())
			at := f.stored(t).QuotaResumeAt(time.Now())
			if wait := time.Until(at); f.calls.Load() != 0 || wait < 118*time.Minute || wait > 128*time.Minute {
				t.Fatalf("sent %d, waiting %v", f.calls.Load(), wait)
			}
			// The same kind of error in a chat seen for the first time after its reset.
			store, _ := session.LoadSessions()
			if err := store.UpdateSession(f.sess.Name, func(s *session.Session) { s.QuotaWaits = nil }); err != nil {
				t.Fatal(err)
			}
			m.ID, m.Timestamp = "a2", ago(3*time.Hour)
			f.says(t, "idle", m, piChatMessage{ID: "n", Role: "assistant", Text: "Command result: reconnected", Notice: true})
			s.run(context.Background())
			s.run(context.Background())
			body, _ := f.lastCommand.Load().(map[string]any)
			if f.calls.Load() != 1 || body["action"] != "send" || body["text"] != quotaResumePrompt || body["after_message"] != "a2" {
				t.Fatalf("sent %d: %v", f.calls.Load(), body)
			}
			// The turn finished, so there is nothing left to wait for.
			f.says(t, "idle", piChatMessage{ID: "a3", Role: "assistant", Text: "Done."})
			s.run(context.Background())
			if got := f.stored(t); !got.QuotaResumeAt(time.Now()).IsZero() || got.QuotaWaits["pi-session-a"].Tries != 0 {
				t.Fatalf("still waiting: %+v", got.QuotaWaits["pi-session-a"])
			}
			// A server that saw the conversation before that sends nothing.
			f.says(t, "idle", m)
			s.run(context.Background())
			if f.calls.Load() != 1 {
				t.Fatalf("sent %d for one error", f.calls.Load())
			}
		})
	}
}

func TestQuotaResumeLeavesOtherConversationsAlone(t *testing.T) {
	old := ago(3 * time.Hour)
	for name, tc := range map[string]struct {
		agent, state string
		messages     []piChatMessage
	}{
		"pi only talks about a quota":  {"", "idle", []piChatMessage{{ID: "a", Role: "assistant", Text: "⚠ " + codexQuotaError, Timestamp: old}}},
		"agy only talks about a quota": {"agy", "idle", []piChatMessage{{ID: "a", Role: "assistant", Text: agyQuotaReply + "\nThat is the error you asked about.", Timestamp: old}}},
		"needs payment":                {"", "idle", []piChatMessage{{ID: "a", Role: "assistant", ErrorMessage: "rate_limit_error: Usage credits are required for this model.", Error: true, Timestamp: old}}},
		"agy ends on a warning":        {"agy", "idle", []piChatMessage{{ID: "a", Role: "assistant", Text: "Done.\n\n⚠️ Rate limit handling is not covered by tests.", Timestamp: old}}},
		"pi failed for another reason": {"", "idle", []piChatMessage{{ID: "a", Role: "assistant", Text: "I'll fix the rate limit code", ErrorMessage: "terminated", Error: true, Timestamp: old}}},
		"already running":              {"agy", "running", []piChatMessage{{ID: "a", Role: "assistant", Text: agyQuotaReply, Timestamp: old}}},
		"owner wrote since":            {"agy", "idle", []piChatMessage{{ID: "a", Role: "assistant", Text: agyQuotaReply, Timestamp: old}, {ID: "u", Role: "user", Text: "never mind"}}},
		"abandoned days ago":           {"agy", "idle", []piChatMessage{{ID: "a", Role: "assistant", Text: agyQuotaReply, Timestamp: ago(72 * time.Hour)}}},
	} {
		t.Run(name, func(t *testing.T) {
			f, s := quotaChat(t, tc.agent)
			f.says(t, tc.state, tc.messages...)
			s.run(context.Background())
			if f.calls.Load() != 0 || len(f.stored(t).QuotaWaits) != 0 {
				t.Fatalf("sent %d, waits %v", f.calls.Load(), f.stored(t).QuotaWaits)
			}
		})
	}
}

func TestQuotaResumeCanBeTurnedOff(t *testing.T) {
	f, s := quotaChat(t, "agy")
	f.says(t, "idle", piChatMessage{ID: "a", Role: "assistant", Text: agyQuotaReply, Timestamp: ago(3 * time.Hour)})
	route := "/api/sessions/auto-resume?name=" + f.sess.Name
	if code, _ := postJSON(t, piChatMux(), http.MethodDelete, route); code != http.StatusNoContent {
		t.Fatalf("off = %d", code)
	}
	s.run(context.Background())
	if f.calls.Load() != 0 {
		t.Fatal("continued a session that is turned off")
	}
	if code, _ := postJSON(t, piChatMux(), http.MethodPost, route); code != http.StatusNoContent {
		t.Fatalf("on = %d", code)
	}
	if err := os.WriteFile(os.Getenv("DEVX_OWNER_CONFIG"), []byte("auto_resume: off\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.run(context.Background())
	if f.calls.Load() != 0 {
		t.Fatal("continued with auto_resume off in the config")
	}
	setOwnerYAML(t, "")
	s.run(context.Background())
	if f.calls.Load() != 1 {
		t.Fatalf("sent %d after turning it back on", f.calls.Load())
	}
}

func TestARefusedQuotaResumeIsTriedAgainAndAnUncertainOneIsNot(t *testing.T) {
	f, s := quotaChat(t, "")
	f.says(t, "idle", piChatMessage{ID: "a", Role: "assistant", ErrorMessage: codexQuotaError, Error: true, Timestamp: ago(3 * time.Hour)})
	f.postState.Store("rejected")
	s.run(context.Background())
	f.postState.Store("unknown")
	f.getState.Store("rejected")
	later := func() {
		t.Helper()
		// The receipt is looked up a minute after the send.
		store, _ := session.LoadSessions()
		if err := store.UpdateSession(f.sess.Name, func(s *session.Session) {
			w := s.QuotaWaits["pi-session-a"]
			w.SentAt = w.SentAt.Add(-2 * time.Minute)
		}); err != nil {
			t.Fatal(err)
		}
	}
	s.run(context.Background())
	s.run(context.Background())
	if f.calls.Load() != 2 {
		t.Fatalf("sent %d before knowing the outcome", f.calls.Load())
	}
	later()
	s.run(context.Background()) // never arrived: released
	f.getState.Store("unknown")
	s.run(context.Background()) // sent again
	later()
	s.run(context.Background()) // could not be confirmed: the owner is told
	s.run(context.Background())
	if f.calls.Load() != 3 {
		t.Fatalf("sent %d, want 3", f.calls.Load())
	}
	if got := f.stored(t); got.EffectiveAttentionKind() != session.AttentionKindError || !strings.Contains(got.AttentionReason, "could not confirm") {
		t.Fatalf("the owner was not told: %q", got.AttentionReason)
	}
}

func TestQueuedMessagesGoFirstOnlyWhenTheQuotaPausedThem(t *testing.T) {
	f, s := quotaChat(t, "agy")
	show := func(pausedBy string) {
		t.Helper()
		data, _ := json.Marshal(piChatSnapshot{Agent: "agy", Instance: f.registry.Instance, SessionID: f.registry.SessionID, State: "idle", QueuePaused: true, QueuePausedBy: pausedBy,
			QueuedFollowups: []piChatFollowup{{ID: "q", Text: "then the tests"}}, Messages: []piChatMessage{{ID: "a", Role: "assistant", Text: agyQuotaReply, Timestamp: ago(3 * time.Hour)}}})
		f.snapshot.Store(string(data))
	}
	show("")
	s.run(context.Background())
	if f.calls.Load() != 0 || len(f.stored(t).QuotaWaits) != 0 {
		t.Fatal("touched a queue the owner paused")
	}
	show("quota")
	s.run(context.Background())
	if body, _ := f.lastCommand.Load().(map[string]any); f.calls.Load() != 1 || body["action"] != "queue_resume" {
		t.Fatalf("sent %d: %v", f.calls.Load(), body)
	}
}

func TestAWaitIsForgottenOnceItsAgentHasBeenGoneAWhile(t *testing.T) {
	f, s := quotaChat(t, "agy")
	f.says(t, "idle", piChatMessage{ID: "a", Role: "assistant", Text: agyQuotaReply, Timestamp: ago(time.Minute)})
	s.run(context.Background())
	store, err := session.LoadSessions()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	s.prune(store, nil, now)
	s.prune(store, nil, now.Add(quotaGoneAfter/2))
	if len(f.stored(t).QuotaWaits) != 1 {
		t.Fatal("a restarting agent lost its wait")
	}
	s.prune(store, nil, now.Add(quotaGoneAfter))
	if len(f.stored(t).QuotaWaits) != 0 {
		t.Fatal("still waiting for an agent that is gone")
	}
}

func TestListReportsAQuotaWait(t *testing.T) {
	setOwnerYAML(t, "")
	at := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	mux := seedStateSession(t, func(s *session.Session) {
		s.QuotaWaits = map[string]*session.QuotaWait{"c": {Key: "k", ResumeAt: at}}
	})
	if got := listedSession(t, mux); got["quota_resume_at"] != at.Format(time.RFC3339) || got["auto_resume"] != true {
		t.Fatalf("listed %v %v", got["quota_resume_at"], got["auto_resume"])
	}
	if code, _ := postJSON(t, mux, http.MethodDelete, "/api/sessions/auto-resume?name=s1"); code != http.StatusNoContent {
		t.Fatalf("off = %d", code)
	}
	if got := listedSession(t, mux); got["auto_resume"] != false {
		t.Fatalf("listed %v", got["auto_resume"])
	}
}
