package web

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/jfox85/devx/session"
)

// quotaResumePrompt is what DevX sends an agent once its quota is back.
const quotaResumePrompt = "Please continue"

// How often the server looks for agents stopped by a provider quota.
var (
	quotaResumeEvery = time.Minute
	quotaResumeFirst = 20 * time.Second
)

// agyQuotaLine is the line agy ends a reply with when its quota ran out. agy
// does not mark that reply as an error, so only its exact form counts: a
// report may well end in a warning about rate limits.
var agyQuotaLine = regexp.MustCompile(`^⚠\S*\s+[\w-]+ quota reached\. .*\bResets in \d[\dhms]*\.$`)

// quotaGoneAfter is how long an agent may be away, for example restarting,
// before DevX forgets that it was waiting for quota.
const quotaGoneAfter = 15 * time.Minute

// quotaReceiptAfter is how long after a send DevX checks whether it arrived.
// It is longer than any send can take.
const quotaReceiptAfter = time.Minute

// quotaReceiptGiveUp is when DevX stops asking and tells the owner instead.
const quotaReceiptGiveUp = 10 * time.Minute

// quotaResumer is one server's view of the agents stopped by a quota.
type quotaResumer struct {
	server *Server
	// missing is when a waiting conversation's chat was first not found.
	missing map[string]time.Time
}

// quotaResumeLoop looks for stopped agents on a timer until ctx ends.
func (s *Server) quotaResumeLoop(ctx context.Context) {
	q := &quotaResumer{server: s, missing: map[string]time.Time{}}
	for wait := quotaResumeFirst; sleepCtx(ctx, wait); wait = quotaResumeEvery {
		q.run(ctx)
	}
}

// run looks once at every agent chat. It reads the conversations rather than
// the attention flags because an agent's hooks do not always report a quota
// error.
func (q *quotaResumer) run(ctx context.Context) {
	if !session.AutoResumeEnabled() {
		return
	}
	store, err := session.LoadSessions()
	if err != nil {
		log.Printf("auto-resume: %v", err)
		return
	}
	out, err := execTmuxOutput("list-panes", "-a", "-F", "#{session_name}\t#{window_index}\t#{pane_id}\t#{window_id}\t#{pane_active}\t#{pane_dead}")
	if err != nil {
		return // no tmux server, so no agents
	}
	seen, live := map[string]bool{}, map[string]bool{}
	for _, line := range strings.Split(string(out), "\n") {
		if ctx.Err() != nil {
			return
		}
		f := strings.Split(strings.TrimSpace(line), "\t")
		// A pane is listed again under the session's "-web" twin.
		if len(f) != 6 || f[5] != "0" || seen[f[2]] {
			continue
		}
		sess := store.Sessions[f[0]]
		if sess == nil {
			sess = store.Sessions[strings.TrimSuffix(f[0], "-web")]
		}
		if sess == nil || sess.IsLocalOnly() || sess.ManagedAgent != "" {
			continue
		}
		seen[f[2]] = true
		conn := quotaChatConnection(ctx, sess, f[1], f[2], f[3], f[4] == "1")
		if conn == nil {
			continue
		}
		// A crashed agent leaves its registry behind; only an answer counts.
		snapshot, err := conn.snapshot(ctx)
		if err != nil {
			continue
		}
		live[sess.Name+"\x00"+conn.registry.SessionID] = true
		if q.check(ctx, sess, conn, snapshot) {
			q.server.notifySessionChanged(sess.Name)
		}
	}
	q.prune(store, live, time.Now())
}

// quotaChatConnection connects to the chat in one pane, or returns nil.
func quotaChatConnection(ctx context.Context, sess *session.Session, window, pane, windowID string, active bool) *piChatConnection {
	if !sess.IsContainerized() {
		conn, err := hostPiChat(sess, pane, windowID)
		if err != nil {
			return nil
		}
		return conn
	}
	// Reading a container's chat starts a process in it. Do that only when its
	// agent reported an error or is already waiting.
	if !active || (!sess.WatchingQuota(time.Now()) && sess.EffectiveAttentionKind() != session.AttentionKindError) {
		return nil
	}
	reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	conn, err := connectPiChat(reqCtx, sess.Name, window)
	if err != nil || conn.binding.PaneID != pane {
		return nil
	}
	return conn
}

// prune forgets waits whose agent has been gone for a while.
func (q *quotaResumer) prune(store *session.SessionStore, live map[string]bool, now time.Time) {
	missing := map[string]time.Time{}
	for name, sess := range store.Sessions {
		if sess == nil || len(sess.QuotaWaits) == 0 {
			continue
		}
		gone := map[string]bool{}
		for conversation := range sess.QuotaWaits {
			key := name + "\x00" + conversation
			if live[key] {
				continue
			}
			since, known := q.missing[key]
			if !known {
				since = now
			}
			missing[key] = since
			gone[conversation] = now.Sub(since) >= quotaGoneAfter
		}
		pruned, err := quotaRef(sess).PruneQuotaWaits(gone, now)
		if err != nil {
			log.Printf("auto-resume: %s: %v", name, err)
		}
		if pruned {
			q.server.notifySessionChanged(name)
		}
	}
	q.missing = missing
}

// quotaRef addresses this session and not a later one with the same name.
func quotaRef(sess *session.Session) session.SessionRef {
	return session.SessionRef{Name: sess.Name, InstanceID: sess.InstanceID}
}

// check records, ends or acts on the quota wait of one chat, and reports
// whether anything the owner sees changed.
func (q *quotaResumer) check(ctx context.Context, sess *session.Session, conn *piChatConnection, snapshot piChatSnapshot) (changed bool) {
	name, ref := sess.Name, quotaRef(sess)
	if conn.registry.ReadOnly || snapshot.ReadOnly || snapshot.State == "waiting" {
		return false
	}
	conversation, pane := conn.registry.SessionID, conn.binding.PaneID
	last, text, stalled := quotaStall(snapshot)
	if !stalled {
		if len(sess.QuotaWaits) == 0 {
			return false
		}
		cleared, err := ref.ClearQuotaWait(conversation, pane, sess.QuotaWaits, snapshot.State == "running")
		if err != nil {
			log.Printf("auto-resume: %s: %v", name, err)
		}
		return cleared
	}
	at, _ := time.Parse(time.RFC3339Nano, last.Timestamp)
	wait, changed, err := ref.NoteQuotaStall(conversation, pane, text, at)
	if err != nil {
		log.Printf("auto-resume: %s: %v", name, err)
		return false
	}
	switch {
	case wait == nil:
		return changed
	case wait.GaveUp:
		if changed {
			log.Printf("auto-resume: %s is still out of quota after %d tries; stopping", name, wait.Tries)
			flagQuota(sess, fmt.Sprintf("Still out of quota after %d tries. DevX stopped continuing it.", wait.Tries))
		}
		return changed
	case !wait.SentAt.IsZero():
		// Sent, and the conversation still ends on the same error.
		if wait.Unsure || wait.RequestID == "" || time.Since(wait.SentAt) < quotaReceiptAfter {
			return changed
		}
		return settleQuotaResume(ctx, sess, conn, conversation, wait) || changed
	}
	if changed {
		log.Printf("auto-resume: %s is out of quota; due to continue at %s", name, wait.ResumeAt.Local().Format(time.RFC1123))
	}
	if ctx.Err() != nil || wait.ResumeAt.After(time.Now()) {
		return changed
	}
	command := piChatCommand{Instance: conn.registry.Instance, SessionID: conversation, RequestID: newRequestID(), AfterMessage: last.ID, Action: "send", Text: quotaResumePrompt}
	if len(snapshot.QueuedFollowups) > 0 {
		// The owner's own next message continues the work.
		command.Action, command.Text = "queue_resume", ""
	}
	claimedAt := time.Now()
	claimed, err := ref.ClaimQuotaResume(conversation, wait.Key, command.RequestID, command.Instance, claimedAt)
	if err != nil {
		// Not saved, so nothing would stop or explain a second send.
		log.Printf("auto-resume: %s: %v", name, err)
		return changed
	}
	if !claimed {
		return changed
	}
	// A shutdown must not cut a claimed send short; it has its own time limit.
	ctx = context.WithoutCancel(ctx)
	// A bridge older than AfterMessage ignores it, so look again first.
	state := "rejected"
	if again, err := conn.snapshot(ctx); err == nil {
		// After a long pause (the Mac slept) another server may have released
		// this claim. Round strips the monotonic clock, which stops in sleep.
		fresh := time.Now().Round(0).Sub(claimedAt.Round(0)) < quotaReceiptAfter/2
		if now, _, still := quotaStall(again); fresh && still && now.ID == last.ID && len(again.QueuedFollowups) == len(snapshot.QueuedFollowups) {
			state = postQuotaResume(ctx, conn, command)
		}
	}
	if state == "rejected" {
		// Busy, moved on, or a draft in its terminal. Nothing was sent.
		if err := ref.ReleaseQuotaResume(conversation, command.RequestID); err != nil {
			log.Printf("auto-resume: %s: %v", name, err)
		}
		return changed
	}
	// Not confirmed yet is normal for Pi. The next looks settle it, also when
	// this server stops here.
	log.Printf("auto-resume: asked %s to continue (%s)", name, state)
	return true
}

// postQuotaResume posts a command once. Anything but "rejected" means it may
// have arrived.
func postQuotaResume(ctx context.Context, conn *piChatConnection, command piChatCommand) string {
	data, _ := json.Marshal(command)
	var receipt piChatReceipt
	status, err := conn.request(ctx, "POST", "/commands", data, &receipt)
	switch {
	case err == nil && status == http.StatusNotFound:
		return "rejected" // no command route, so nothing was delivered
	case err != nil || receipt.RequestID != command.RequestID || !validPiChatReceipt(receipt):
		return "unknown"
	}
	return receipt.State
}

// settleQuotaResume finds out what became of a message the conversation does
// not show. One that never arrived is tried again; otherwise the owner is told.
func settleQuotaResume(ctx context.Context, sess *session.Session, conn *piChatConnection, conversation string, wait *session.QuotaWait) bool {
	name, ref := sess.Name, quotaRef(sess)
	if conn.registry.Instance == wait.Instance {
		var receipt piChatReceipt
		status, err := conn.request(ctx, "GET", "/commands?request_id="+url.QueryEscape(wait.RequestID), nil, &receipt)
		if err != nil && time.Since(wait.SentAt) < quotaReceiptGiveUp {
			return false // look again next time
		}
		if err == nil && (status == http.StatusNotFound || receipt.State == "rejected") {
			if err := ref.ReleaseQuotaResume(conversation, wait.RequestID); err != nil {
				log.Printf("auto-resume: %s: %v", name, err)
			}
			return true
		}
	}
	first, err := ref.MarkQuotaResumeUnsure(conversation, wait.RequestID)
	if err != nil {
		log.Printf("auto-resume: %s: %v", name, err)
	}
	if first {
		log.Printf("auto-resume: could not confirm that %s continued; not sending it again", name)
		flagQuota(sess, "DevX could not confirm that the agent continued after its quota reset")
	}
	return first
}

// flagQuota asks the owner to look, unless they have filed the session.
func flagQuota(sess *session.Session, reason string) {
	if _, err := quotaRef(sess).FlagAttentionUnlessDone(reason, "devx", session.AttentionKindError); err != nil {
		log.Printf("auto-resume: %s: %v", sess.Name, err)
	}
}

// quotaStall returns the message an idle conversation ends on and its quota
// error, if that is why it stopped.
func quotaStall(snapshot piChatSnapshot) (last piChatMessage, text string, stalled bool) {
	messages := snapshot.Messages
	// Command results and extension notices can follow the error.
	for len(messages) > 0 && messages[len(messages)-1].Notice {
		messages = messages[:len(messages)-1]
	}
	if snapshot.State != "idle" || len(messages) == 0 || len(snapshot.Queue) > 0 || snapshot.NativePending {
		return last, "", false
	}
	// A queue the owner paused, or one from an earlier run, is theirs to resume.
	if len(snapshot.QueuedFollowups) > 0 && (snapshot.QueuePausedBy != "quota" || snapshot.QueueError != "") {
		return last, "", false
	}
	last = messages[len(messages)-1]
	// Streaming is not checked: agy can write after its turn has ended, when a
	// background subagent wakes it, and such a message stays marked streaming.
	if last.Role != "assistant" {
		return last, "", false
	}
	if snapshot.Agent != "agy" {
		// Only Pi's own error counts: the text may be a partial reply.
		return last, last.ErrorMessage, last.Error && session.IsQuotaError(last.ErrorMessage)
	}
	text = strings.TrimSpace(last.Text)
	if last.Error {
		return last, text, session.IsQuotaError(text)
	}
	if last.ErrorMessage != "" {
		text = last.ErrorMessage // the reply was cut short, and with it this line
	}
	text = strings.TrimSpace(text[strings.LastIndex(text, "\n")+1:])
	return last, text, agyQuotaLine.MatchString(text)
}

// quotaResumePtr is the time shown for a session stopped by a quota.
func quotaResumePtr(sess *session.Session, now time.Time) *time.Time {
	if len(sess.QuotaWaits) == 0 || !session.AutoResumeEnabled() || !sess.EffectiveDoneAt().IsZero() {
		return nil
	}
	return timePtr(sess.QuotaResumeAt(now))
}

// handleAutoResume turns continuing after a quota reset off (DELETE) or back
// on (POST) for one session.
func handleAutoResume(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name query param required"})
		return
	}
	if !requireValidSession(w, name) {
		return
	}
	if err := session.SetAutoResume(name, r.Method != http.MethodDelete); err != nil {
		writeSessionStateError(w, fmt.Errorf("auto-resume: %w", err))
		return
	}
	invalidateSessionListCache()
	w.WriteHeader(http.StatusNoContent)
}
