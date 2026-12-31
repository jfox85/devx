package session

import (
	"testing"
	"time"
)

func TestQuotaErrorsSeenInRealSessions(t *testing.T) {
	at := time.Date(2026, 12, 25, 8, 15, 38, 0, time.UTC)
	for name, tc := range map[string]struct {
		text  string
		quota bool
		wait  time.Duration // 0: the text names no reset time
	}{
		"agy":              {"⚠ Individual quota reached. Please upgrade your subscription to increase your limits. Resets in 2h7m45s.", true, 2*time.Hour + 7*time.Minute + 45*time.Second},
		"agy third party":  {"Third-party quota reached. Please switch to Gemini models or upgrade. Resets in 3h44m12s.", true, 3*time.Hour + 44*time.Minute + 12*time.Second},
		"codex":            {"You have hit your ChatGPT usage limit (prolite plan). Try again in ~5504 min.", true, 5504 * time.Minute},
		"words":            {"usage limit. Resets in 2 days, 3 hours 5 minutes", true, 51*time.Hour + 5*time.Minute},
		"and":              {"Usage limit. Try again in 2 hours and 30 minutes.", true, 150 * time.Minute},
		"unknown unit":     {"Usage limit reached. Try again in 1 month.", true, 0},
		"not a unit":       {"Rate limit reached. Try again in 2 more hours.", true, 0},
		"microseconds":     {"Rate limit reached. Retry after 500 microseconds.", true, 0},
		"overflow":         {"Usage limit. Resets in 200000 days 200000 days", true, 0},
		"unset":            {`usage limit "resets_at":"1970-01-01T00:00:00Z"`, true, 0},
		"far future":       {`usage limit "resets_at":9999999999`, true, 0},
		"milliseconds":     {"Rate limit reached. Please try again in 500ms.", true, 500 * time.Millisecond},
		"proxy cooldown":   {`429: {"code":"model_cooldown","last_upstream_error":"rate_limit_error: x","reset_seconds":7,"reset_time":"7s"}`, true, 7 * time.Second},
		"epoch":            {`{"type":"usage_limit_reached","message":"usage limit","resets_at":1798190138}`, true, time.Hour},
		"clock":            {"quota exceeded, resets at 2026-12-25T10:15:38Z", true, 2 * time.Hour},
		"claude, no time":  {`429: {"type":"rate_limit_error","message":"This request would exceed your account's rate limit. Please try again later."}`, true, 0},
		"claude credits":   {`429: {"type":"rate_limit_error","message":"Usage credits are required for this model."}`, false, 0},
		"unrelated error":  {"OAuth refresh failed for google-ai-ultra", false, 0},
		"unrelated outage": {"503: upstream connect error", false, 0},
	} {
		if got := IsQuotaError(tc.text); got != tc.quota {
			t.Errorf("%s: IsQuotaError = %v", name, got)
		}
		if !tc.quota {
			continue
		}
		reset, known := quotaResetTime(tc.text, at)
		if known != (tc.wait != 0) || (known && !reset.Equal(at.Add(tc.wait))) {
			t.Errorf("%s: reset = %v %v, want %v later", name, reset, known, tc.wait)
		}
	}
}

func quotaTestSession(t *testing.T) func() *Session {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	store := &SessionStore{Sessions: map[string]*Session{"s1": {Name: "s1", Path: t.TempDir()}}}
	if err := store.Overwrite(); err != nil {
		t.Fatal(err)
	}
	return func() *Session {
		t.Helper()
		store, err := LoadSessions()
		if err != nil {
			t.Fatal(err)
		}
		return store.Sessions["s1"]
	}
}

var quotaRefS1 = SessionRef{Name: "s1"}

const agyQuota = "Individual quota reached. Resets in 1h0m0s."

func noteStall(t *testing.T, text string, at time.Time) *QuotaWait {
	t.Helper()
	wait, _, err := quotaRefS1.NoteQuotaStall("c1", "%1", text, at)
	if err != nil {
		t.Fatal(err)
	}
	return wait
}

func claim(t *testing.T, key string, now time.Time) bool {
	t.Helper()
	ok, err := quotaRefS1.ClaimQuotaResume("c1", key, "r1", "i1", now)
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

func TestAQuotaResumeIsClaimedOnceAndOnlyWhenDue(t *testing.T) {
	quotaTestSession(t)
	at := time.Now()
	wait := noteStall(t, agyQuota, at)
	if !wait.ResumeAt.Equal(at.Add(time.Hour + quotaResumeMargin)) {
		t.Fatalf("resume at %v", wait.ResumeAt)
	}
	if claim(t, wait.Key, wait.ResumeAt.Add(-time.Second)) || claim(t, "other", wait.ResumeAt) {
		t.Fatal("claimed early or for another error")
	}
	if !claim(t, wait.Key, wait.ResumeAt) || claim(t, wait.Key, wait.ResumeAt) {
		t.Fatal("want exactly one claim")
	}
	if err := quotaRefS1.ReleaseQuotaResume("c1", "r1"); err != nil {
		t.Fatal(err)
	}
	if !claim(t, wait.Key, wait.ResumeAt) {
		t.Fatal("a released claim can be taken again")
	}
}

func TestAutoResumeOffAndDoneStopAResume(t *testing.T) {
	stored := quotaTestSession(t)
	wait := noteStall(t, agyQuota, time.Now())
	due := wait.ResumeAt
	if err := SetAutoResume("s1", false); err != nil {
		t.Fatal(err)
	}
	if claim(t, wait.Key, due) {
		t.Fatal("resumed with auto-resume off")
	}
	if got := stored().QuotaResumeAt(due.Add(-time.Minute)); !got.Equal(due) {
		t.Fatalf("the reset time should still show: %v", got)
	}
	if got := stored().QuotaResumeAt(due); !got.IsZero() {
		t.Fatalf("nothing is due any more: %v", got)
	}
	if err := SetAutoResume("s1", true); err != nil {
		t.Fatal(err)
	}
	if err := SetDone("s1", true); err != nil {
		t.Fatal(err)
	}
	if claim(t, wait.Key, due) {
		t.Fatal("resumed a session filed as Done")
	}
	if err := SetDone("s1", false); err != nil {
		t.Fatal(err)
	}
	if !claim(t, wait.Key, due) {
		t.Fatal("a reopened session should resume")
	}
}

func TestRepeatedQuotaErrorsBackOffAndThenStop(t *testing.T) {
	stored := quotaTestSession(t)
	const text = "This request would exceed your account's rate limit."
	at := time.Now()
	want := quotaRetryBase
	for try := 0; try < quotaMaxTries; try++ {
		wait := noteStall(t, text, at)
		if wait.GaveUp || wait.ResumeAt.Sub(at) != want {
			t.Fatalf("try %d waits %v (gave up %v), want %v", try, wait.ResumeAt.Sub(at), wait.GaveUp, want)
		}
		if !claim(t, wait.Key, wait.ResumeAt) {
			t.Fatalf("try %d not claimed", try)
		}
		at, want = wait.ResumeAt.Add(time.Minute), want*2
	}
	wait := noteStall(t, text, at)
	if !wait.GaveUp || claim(t, wait.Key, at.Add(100*time.Hour)) {
		t.Fatalf("should have stopped: %+v", wait)
	}
	// Closing the agent, or another conversation in its pane, does not start over.
	if _, err := quotaRefS1.PruneQuotaWaits(map[string]bool{"c1": true}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := quotaRefS1.ClearQuotaWait("c2", "%1", stored().QuotaWaits, false); err != nil {
		t.Fatal(err)
	}
	if again := noteStall(t, text, at); !again.GaveUp {
		t.Fatalf("started over: %+v", again)
	}
}

func TestAQuotaErrorAfterRealWorkStartsCountingAgain(t *testing.T) {
	quotaTestSession(t)
	wait := noteStall(t, agyQuota, time.Now())
	if !claim(t, wait.Key, wait.ResumeAt) {
		t.Fatal("not claimed")
	}
	if next := noteStall(t, agyQuota, wait.ResumeAt.Add(4*time.Hour)); next.Tries != 0 {
		t.Fatalf("tries = %d", next.Tries)
	}
}

func TestALongOverdueWaitNeitherFiresNorShows(t *testing.T) {
	stored := quotaTestSession(t)
	wait := noteStall(t, agyQuota, time.Now())
	due := wait.ResumeAt
	if got := stored().QuotaResumeAt(due.Add(time.Hour)); !got.Equal(due) {
		t.Fatalf("one that may still fire should show: %v", got)
	}
	if got := stored().QuotaResumeAt(due.Add(quotaStale + time.Hour)); !got.IsZero() {
		t.Fatalf("still shown: %v", got)
	}
	// Reopened from Done, or turned back on, two weeks later.
	if claim(t, wait.Key, due.Add(14*24*time.Hour)) {
		t.Fatal("continued a conversation left two weeks ago")
	}
	if !claim(t, wait.Key, due.Add(8*time.Hour)) {
		t.Fatal("a Mac that slept overnight should still continue")
	}
}

func TestTheRunningTurnKeepsItsTryCount(t *testing.T) {
	stored := quotaTestSession(t)
	wait := noteStall(t, agyQuota, time.Now())
	if !claim(t, wait.Key, wait.ResumeAt) {
		t.Fatal("not claimed")
	}
	if cleared, err := quotaRefS1.ClearQuotaWait("c1", "%1", stored().QuotaWaits, true); err != nil || cleared || stored().QuotaWaits["c1"] == nil {
		t.Fatalf("cleared = %v %v", cleared, err)
	}
	if cleared, err := quotaRefS1.ClearQuotaWait("c1", "%1", stored().QuotaWaits, false); err != nil || !cleared || stored().QuotaWaits["c1"].Tries != 0 || stored().QuotaWaits["c1"].RequestID != "" {
		t.Fatalf("a finished turn should reset the count: %v %v", cleared, err)
	}
	// A server that read the conversation before all this must not send again.
	if late := noteStall(t, agyQuota, wait.At); late == nil || late.SentAt.IsZero() || claim(t, late.Key, wait.ResumeAt) {
		t.Fatalf("the same error was picked up twice: %+v", late)
	}
	if late := noteStall(t, "quota reached. Resets in 1m.", wait.At.Add(-time.Minute)); late != nil {
		t.Fatalf("an older error replaced a newer one: %+v", late)
	}
}

func TestOldQuotaErrorsAreLeftAlone(t *testing.T) {
	stored := quotaTestSession(t)
	if wait := noteStall(t, agyQuota, time.Now().Add(-48*time.Hour)); wait != nil {
		t.Fatalf("an abandoned conversation was picked up: %+v", wait)
	}
	if wait := noteStall(t, agyQuota, time.Time{}); wait != nil {
		t.Fatalf("an error of unknown age was picked up: %+v", wait)
	}
	// The agent restarted while DevX was waiting: same error, no time.
	first := noteStall(t, agyQuota, time.Now())
	if again := noteStall(t, agyQuota, time.Time{}); again == nil || again.Key != first.Key || !again.ResumeAt.Equal(first.ResumeAt) {
		t.Fatalf("the wait was lost: %+v", again)
	}
	// The pane moved on to another conversation.
	if cleared, err := quotaRefS1.ClearQuotaWait("c2", "%1", stored().QuotaWaits, false); err != nil || !cleared || len(stored().QuotaWaits) != 0 {
		t.Fatalf("cleared = %v %v", cleared, err)
	}
}

func TestATryThatFailedBeforeTheAgentRestartedIsCounted(t *testing.T) {
	quotaTestSession(t)
	wait := noteStall(t, agyQuota, time.Now().Add(-61*time.Minute))
	if !claim(t, wait.Key, time.Now()) {
		t.Fatal("not claimed")
	}
	next := noteStall(t, "Individual quota reached. Resets in 9m0s.", time.Time{})
	if next == nil || next.Tries != 1 || !next.SentAt.IsZero() || next.ResumeAt.Before(time.Now()) {
		t.Fatalf("lost: %+v", next)
	}
	if again := noteStall(t, "Individual quota reached. Resets in 9m0s.", time.Time{}); !again.ResumeAt.Equal(next.ResumeAt) {
		t.Fatal("each look moved the resume time")
	}
}

func TestAServerThatReadEarlierLeavesANewerWaitAlone(t *testing.T) {
	stored := quotaTestSession(t)
	first := noteStall(t, agyQuota, time.Now().Add(-61*time.Minute))
	if !claim(t, first.Key, time.Now()) {
		t.Fatal("not claimed")
	}
	seen := stored().QuotaWaits
	noteStall(t, agyQuota, time.Now())
	if cleared, err := quotaRefS1.ClearQuotaWait("c1", "%1", seen, true); err != nil || cleared || stored().QuotaWaits["c1"].Tries != 1 {
		t.Fatalf("the newer wait was cleared: %v %v", cleared, err)
	}
}

func TestQuotaNewsDoesNotReopenADoneSession(t *testing.T) {
	stored := quotaTestSession(t)
	if err := SetDone("s1", true); err != nil {
		t.Fatal(err)
	}
	if applied, err := quotaRefS1.FlagAttentionUnlessDone("x", "devx", AttentionKindError); err != nil || applied || stored().DoneAt.IsZero() {
		t.Fatalf("applied = %v %v", applied, err)
	}
}

func TestAnotherSessionWithTheSameNameIsLeftAlone(t *testing.T) {
	stored := quotaTestSession(t)
	old := SessionRef{Name: "s1", InstanceID: "removed"}
	if _, _, err := old.NoteQuotaStall("c1", "%1", agyQuota, time.Now()); err == nil || len(stored().QuotaWaits) != 0 {
		t.Fatalf("err = %v, waits %v", err, stored().QuotaWaits)
	}
}
