package session

import (
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jfox85/devx/config"
)

// AutoResumeNever is the Session.AutoResume value that stops DevX continuing
// the session's agent when its provider quota comes back.
const AutoResumeNever = "never"

const (
	// quotaResumeMargin is added to the reset time a provider reports.
	quotaResumeMargin = time.Minute
	// quotaRetryBase is the first wait when an error names no reset time. It
	// doubles with every try that hits the limit again straight away.
	quotaRetryBase = 15 * time.Minute
	// quotaMaxTries is how many tries in a row may hit the limit again
	// before DevX stops trying.
	quotaMaxTries = 5
	// quotaSameStall is how soon after a try a new quota error counts as that
	// try failing. A later one means the agent worked in between.
	quotaSameStall = 10 * time.Minute
	// quotaStale is how long past its resume time DevX still continues an
	// agent. After that it is a conversation somebody left, not a job to pick
	// up, for example in a session reopened from Done.
	quotaStale = 12 * time.Hour
	// quotaMaxWait is the longest reset time believed. Anything later is
	// treated as an error that names no time.
	quotaMaxWait = 32 * 24 * time.Hour
)

// AutoResumeEnabled reads the auto_resume setting, from the owner's config or
// environment only, never a project's. It is on unless turned off. The file is
// read every time, so a running server obeys a change at once.
func AutoResumeEnabled() bool {
	value := os.Getenv("DEVX_AUTO_RESUME")
	if value == "" {
		value = config.ReadOwnerConfig().GetString("auto_resume")
	}
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "off", "false", "no", "never", "0":
		return false
	}
	return true
}

// QuotaWait is an agent conversation that stopped because its provider's
// quota ran out.
type QuotaWait struct {
	// Key identifies the error in the conversation.
	Key string `json:"key"`
	// Pane is the tmux pane the conversation ran in.
	Pane    string `json:"pane,omitempty"`
	Message string `json:"message"`
	// At is when the error was raised.
	At time.Time `json:"at"`
	// ResumeAt is when DevX asks the agent to continue.
	ResumeAt time.Time `json:"resume_at"`
	// Tries counts the attempts in a row that hit the limit again.
	Tries int `json:"tries,omitempty"`
	// SentAt is set, under the store's lock, just before DevX sends. Only one
	// DevX process can set it, and the record outlives the wait, so a message
	// is never sent twice for one error.
	SentAt time.Time `json:"sent_at,omitempty"`
	// RequestID and Instance identify the message that was sent and the chat
	// connection it went to, to look its receipt up later.
	RequestID string `json:"request_id,omitempty"`
	Instance  string `json:"instance,omitempty"`
	// Unsure is set when delivery could not be confirmed and the owner was told.
	Unsure bool `json:"unsure,omitempty"`
	// GaveUp is set when quotaMaxTries tries in a row failed.
	GaveUp bool `json:"gave_up,omitempty"`
}

var (
	quotaError = regexp.MustCompile(`(?i)quota (?:reached|exceeded|exhausted)|usage limit|session limit|RESOURCE_EXHAUSTED|rate_limit|rate limit|model_cooldown`)
	// Running out of paid credits does not fix itself with time.
	quotaNeedsPayment = regexp.MustCompile(`(?i)credits_required|credits are required|out[ _]of[ _](?:usage )?credits|insufficient_quota|billing`)

	quotaResetIn = regexp.MustCompile(`(?i)(?:resets?|try again|retry|available(?: again)?)\s+(?:in|after)\s+~?\s*(\d.*)`)
	quotaSpan    = regexp.MustCompile(`(?i)^[\s,]*(?:and\s+)?(\d{1,9}(?:\.\d+)?)\s*([a-z]+)`)
	quotaSeconds = regexp.MustCompile(`"(?:reset_seconds|resets_in_seconds)"\s*:\s*(\d{1,8})`)
	quotaEpoch   = regexp.MustCompile(`"resets_at"\s*:\s*(\d{10})\b`)
	quotaResetAt = regexp.MustCompile(`(?i)resets?(?:_at"\s*:\s*"|\s+at\s+)(\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2}))`)
)

// quotaUnits gives each unit in seconds.
var quotaUnits = map[string]float64{
	"ms": 0.001, "millisecond": 0.001, "milliseconds": 0.001,
	"s": 1, "sec": 1, "secs": 1, "second": 1, "seconds": 1,
	"m": 60, "min": 60, "mins": 60, "minute": 60, "minutes": 60,
	"h": 3600, "hr": 3600, "hrs": 3600, "hour": 3600, "hours": 3600,
	"d": 86400, "day": 86400, "days": 86400,
}

// IsQuotaError reports whether an agent's error text says that a provider
// limit was reached which comes back by itself.
func IsQuotaError(text string) bool {
	return quotaError.MatchString(text) && !quotaNeedsPayment.MatchString(text)
}

// quotaResetTime reads when the quota comes back from an error raised at the
// given time. It reports false when the text does not say, or says something
// that cannot be right.
func quotaResetTime(text string, at time.Time) (time.Time, bool) {
	reset, ok := parseQuotaReset(text, at)
	if !ok || reset.Before(at.Add(-5*time.Minute)) || reset.After(at.Add(quotaMaxWait)) {
		return time.Time{}, false
	}
	return reset, true
}

func parseQuotaReset(text string, at time.Time) (time.Time, bool) {
	if m := quotaResetAt.FindStringSubmatch(text); m != nil {
		if t, err := time.Parse(time.RFC3339Nano, m[1]); err == nil {
			return t, true
		}
	}
	if m := quotaEpoch.FindStringSubmatch(text); m != nil {
		if n, err := strconv.ParseInt(m[1], 10, 64); err == nil {
			return time.Unix(n, 0), true
		}
	}
	if m := quotaSeconds.FindStringSubmatch(text); m != nil {
		if n, err := strconv.Atoi(m[1]); err == nil {
			return at.Add(time.Duration(n) * time.Second), true
		}
	}
	m := quotaResetIn.FindStringSubmatch(text)
	if m == nil {
		return time.Time{}, false
	}
	seconds, found := 0.0, false
	for rest := m[1]; ; {
		part := quotaSpan.FindStringSubmatch(rest)
		if part == nil {
			break
		}
		unit, known := quotaUnits[strings.ToLower(part[2])]
		n, err := strconv.ParseFloat(part[1], 64)
		if !known || err != nil {
			break
		}
		seconds, found = seconds+n*unit, true
		rest = rest[len(part[0]):]
	}
	if !found || seconds > quotaMaxWait.Seconds() {
		return time.Time{}, false
	}
	return at.Add(time.Duration(seconds * float64(time.Second))), true
}

// NoteQuotaStall records that a conversation stopped on a quota error and
// works out when to continue it. at is when the error was raised, or zero when
// the agent does not say (a conversation it reopened). It returns the wait, or
// nil when there is nothing to wait for, and whether this call changed it.
func (ref SessionRef) NoteQuotaStall(conversation, pane, text string, at time.Time) (wait *QuotaWait, changed bool, err error) {
	message := strings.Join(strings.Fields(text), " ")
	if runes := []rune(message); len(runes) > 300 {
		message = string(runes[:300])
	}
	// Not the message id: that changes when an agent reopens a conversation.
	key := at.UTC().Format(time.RFC3339Nano) + " " + message
	err = ref.updateIf(func(s *Session) bool {
		old := s.QuotaWaits[conversation]
		if old != nil && (old.Key == key || (at.IsZero() && old.Message == message)) {
			moved := old.Pane != pane
			old.Pane = pane
			copied := *old
			wait = &copied
			return moved
		}
		if at.IsZero() {
			if old == nil || old.SentAt.IsZero() || time.Since(old.SentAt) > quotaSameStall {
				return false // nothing says how old this error is
			}
			// Not the error DevX sent for, so it came after that message.
			at = time.Now()
		}
		// Both times are the agent's own clock; SentAt is this machine's.
		if old != nil && at.Before(old.At) {
			return false // read before the conversation moved on
		}
		next := QuotaWait{Key: key, Pane: pane, Message: message, At: at}
		if old != nil && !old.SentAt.IsZero() && at.Sub(old.SentAt) < quotaSameStall {
			next.Tries = old.Tries
		}
		next.GaveUp = next.Tries >= quotaMaxTries
		if reset, known := quotaResetTime(text, at); known {
			next.ResumeAt = reset.Add(quotaResumeMargin)
			// A reset time that turned out wrong must not become a tight loop.
			if next.Tries > 0 {
				if earliest := at.Add(quotaRetryBase << (next.Tries - 1)); next.ResumeAt.Before(earliest) {
					next.ResumeAt = earliest
				}
			}
		} else {
			next.ResumeAt = at.Add(quotaRetryBase << next.Tries)
		}
		if time.Since(next.ResumeAt) > quotaStale {
			delete(s.QuotaWaits, conversation)
			changed = old != nil
			return changed
		}
		if s.QuotaWaits == nil {
			s.QuotaWaits = map[string]*QuotaWait{}
		}
		stored := next
		s.QuotaWaits[conversation] = &stored
		wait, changed = &next, true
		return true
	})
	return wait, changed, err
}

// ClearQuotaWait ends the conversation's wait, and that of any other
// conversation the same pane held before. It reports whether anything changed.
// While the turn DevX asked for is running its try count stays. A wait that
// was sent keeps its record, so a late reader of the old conversation cannot
// send for that error again. seen is the waits the caller knew of before it
// read the conversation; a newer one is left alone.
func (ref SessionRef) ClearQuotaWait(conversation, pane string, seen map[string]*QuotaWait, running bool) (cleared bool, err error) {
	err = ref.updateIf(func(s *Session) bool {
		for id, w := range s.QuotaWaits {
			if w != nil && id != conversation && (pane == "" || w.Pane != pane) {
				continue
			}
			if known := seen[id]; w != nil && (known == nil || known.Key != w.Key) {
				continue
			}
			switch {
			case w != nil && w.GaveUp && id != conversation:
				// The owner was told; coming back to it must not start over.
			case w == nil || w.SentAt.IsZero():
				delete(s.QuotaWaits, id)
				cleared = true
			case (w.Tries != 0 || w.RequestID != "") && !(running && id == conversation):
				// It continued, so there is no receipt left to look up.
				w.Tries, w.RequestID, w.Instance = 0, "", ""
				cleared = true
			}
		}
		return cleared
	})
	return cleared, err
}

// PruneQuotaWaits drops the unsent waits of conversations in gone, whose agent
// is no longer there, and records too old to matter.
func (ref SessionRef) PruneQuotaWaits(gone map[string]bool, now time.Time) (pruned bool, err error) {
	err = ref.updateIf(func(s *Session) bool {
		for id, w := range s.QuotaWaits {
			if w == nil || (gone[id] && w.SentAt.IsZero() && !w.GaveUp) || (now.Sub(w.ResumeAt) > quotaStale && now.Sub(w.SentAt) > quotaStale) {
				delete(s.QuotaWaits, id)
				pruned = true
			}
		}
		return pruned
	})
	return pruned, err
}

// ClaimQuotaResume reports whether the caller may now ask the agent to
// continue, and records that it did. Of several callers only one may.
func (ref SessionRef) ClaimQuotaResume(conversation, key, requestID, instance string, now time.Time) (claimed bool, err error) {
	err = ref.updateIf(func(s *Session) bool {
		w := s.QuotaWaits[conversation]
		if w == nil || w.Key != key || !w.SentAt.IsZero() || w.GaveUp || w.ResumeAt.After(now) || now.Sub(w.ResumeAt) > quotaStale ||
			s.AutoResume == AutoResumeNever || !AutoResumeEnabled() || !s.EffectiveDoneAt().IsZero() || !s.CloseRequestedAt.IsZero() {
			return false
		}
		w.SentAt, w.RequestID, w.Instance = now, requestID, instance
		w.Tries++
		claimed = true
		return true
	})
	return claimed, err
}

// ReleaseQuotaResume takes back the claim made for a message that was
// certainly not delivered, so it is tried again.
func (ref SessionRef) ReleaseQuotaResume(conversation, requestID string) error {
	return ref.updateIf(func(s *Session) bool {
		w := s.QuotaWaits[conversation]
		if w == nil || w.SentAt.IsZero() || w.RequestID != requestID {
			return false
		}
		w.SentAt, w.RequestID, w.Instance = time.Time{}, "", ""
		if w.Tries > 0 {
			w.Tries--
		}
		return true
	})
}

// MarkQuotaResumeUnsure records that a message could not be confirmed. It
// reports true once, to the caller that should tell the owner.
func (ref SessionRef) MarkQuotaResumeUnsure(conversation, requestID string) (first bool, err error) {
	err = ref.updateIf(func(s *Session) bool {
		w := s.QuotaWaits[conversation]
		if w == nil || w.RequestID != requestID || w.Unsure {
			return false
		}
		w.Unsure, first = true, true
		return true
	})
	return first, err
}

// SetAutoResume turns continuing after a quota reset on (the default) or off
// for a session.
func SetAutoResume(sessionName string, enabled bool) error {
	value := AutoResumeNever
	if enabled {
		value = ""
	}
	return updateSessionQuietlyIf(sessionName, func(s *Session) bool {
		if s.AutoResume == value {
			return false
		}
		s.AutoResume = value
		return true
	})
}

// WatchingQuota reports whether the session has a wait that still needs its
// conversation read: one not sent yet, or sent so recently that the outcome is
// not known.
func (s *Session) WatchingQuota(now time.Time) bool {
	for _, w := range s.QuotaWaits {
		if w != nil && !w.GaveUp && (w.SentAt.IsZero() || (w.RequestID != "" && !w.Unsure) || now.Sub(w.SentAt) < quotaSameStall) {
			return true
		}
	}
	return false
}

// QuotaResumeAt is when the session's next stopped agent is due to continue,
// or zero when none is waiting. With auto-resume off it is when the quota
// comes back, and zero once that has passed.
func (s *Session) QuotaResumeAt(now time.Time) time.Time {
	var next time.Time
	if s == nil {
		return next
	}
	for _, w := range s.QuotaWaits {
		if w == nil || w.GaveUp || !w.SentAt.IsZero() || now.Sub(w.ResumeAt) > quotaStale || (s.AutoResume == AutoResumeNever && !w.ResumeAt.After(now)) {
			continue
		}
		if next.IsZero() || w.ResumeAt.Before(next) {
			next = w.ResumeAt
		}
	}
	return next
}
