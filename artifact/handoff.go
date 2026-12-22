package artifact

import (
	"fmt"
	"slices"

	"github.com/jfox85/devx/session"
)

// Handoff marks a Markdown artifact as a prompt for a new session: a side
// task one agent wrote up for another. The fields are the writer's
// suggestions for where to run it; the owner reviews and can change all of
// them before anything starts.
//
// It is a field on an ordinary document, not an artifact type of its own: an
// older devx refuses a whole manifest holding a type it does not know.
type Handoff struct {
	Project string `json:"project,omitempty"`
	Agent   string `json:"agent,omitempty"`
	Model   string `json:"model,omitempty"`
	Target  string `json:"target,omitempty"`
	Name    string `json:"name,omitempty"`
	// StartedAs lists the sessions started from it, oldest first.
	StartedAs []string `json:"started_as,omitempty"`
}

// HandoffTag is on every handoff. It survives an older devx rewriting the
// manifest without the Handoff field.
const HandoffTag = "handoff"

// HandoffFolder holds every handoff. With the tag it identifies one whose
// field was dropped; the tag alone could be on any document about handoffs.
const HandoffFolder = "handoffs"

// handoffStartedTag marks a started handoff, for the same reason.
const handoffStartedTag = "handoff-started"

// waiting reports a handoff nothing was started from yet.
func (a *Artifact) waiting() bool {
	return a.isHandoff() && (a.Handoff == nil || len(a.Handoff.StartedAs) == 0) && !slices.Contains(a.Tags, handoffStartedTag)
}

func (a *Artifact) isHandoff() bool {
	return a.Handoff != nil || (a.Folder == HandoffFolder && slices.Contains(a.Tags, HandoffTag))
}

// MarkHandoffStarted records that a session was started from a handoff, and
// returns the title of the newest handoff in the same session that has not
// been started yet ("" when there is none).
func MarkHandoffStarted(sess *session.Session, id, startedAs string) (nextWaiting string, err error) {
	err = withManifestLock(sess, func() error {
		m, err := LoadManifest(sess)
		if err != nil {
			return err
		}
		a, _ := Find(m, id)
		if a == nil || !a.isHandoff() {
			return fmt.Errorf("handoff %q not found in session %q", id, sess.Name)
		}
		if a.Handoff == nil {
			a.Handoff = &Handoff{}
		}
		a.Handoff.StartedAs = append(a.Handoff.StartedAs, startedAs)
		if !slices.Contains(a.Tags, handoffStartedTag) {
			a.Tags = append(a.Tags, handoffStartedTag)
		}
		var next *Artifact
		for i := range m.Artifacts {
			c := &m.Artifacts[i]
			if c.waiting() && (next == nil || c.Created.After(next.Created)) {
				next = c
			}
		}
		if next != nil {
			nextWaiting = next.Title
		}
		return SaveManifest(sess, m)
	})
	return nextWaiting, err
}
