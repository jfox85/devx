package artifact

import (
	"strings"
	"testing"
	"time"

	"github.com/jfox85/devx/session"
)

func TestHandoffKeepsItsSettingsAndRemembersWhatItStarted(t *testing.T) {
	sess := &session.Session{Name: "s", Path: t.TempDir()}
	add := func(title string, at time.Time) Artifact {
		a, err := Add(sess, AddOptions{Reader: strings.NewReader("Do it.\n"), Destination: Slugify(title) + ".md", Folder: "handoffs", Title: title, Now: at, Handoff: &Handoff{Project: "docs", Agent: "pi", Model: "a/b"}})
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	first := add("First", time.Now().Add(-time.Minute))
	second := add("Second", time.Now())
	next, err := MarkHandoffStarted(sess, second.ID, "jf-second")
	if err != nil || next != "First" {
		t.Fatalf("next waiting = %q, %v", next, err)
	}
	// Starting it again (another model) is recorded beside the first.
	if _, err := MarkHandoffStarted(sess, second.ID, "jf-second-2"); err != nil {
		t.Fatal(err)
	}
	m, err := LoadManifest(sess)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := Find(m, second.ID)
	if got.Handoff == nil || strings.Join(got.Handoff.StartedAs, ",") != "jf-second,jf-second-2" || got.Handoff.Model != "a/b" {
		t.Fatalf("handoff = %+v", got.Handoff)
	}
	if next, _ = MarkHandoffStarted(sess, first.ID, "jf-first"); next != "" {
		t.Fatalf("nothing should wait, got %q", next)
	}
	if _, err := MarkHandoffStarted(sess, "nope", "x"); err == nil {
		t.Fatal("unknown handoff accepted")
	}
}

func TestAHandoffStrippedByAnOlderDevxCanStillBeStarted(t *testing.T) {
	sess := &session.Session{Name: "s", Path: t.TempDir()}
	// An older devx rewrites the manifest without the field; the tag stays.
	a, err := Add(sess, AddOptions{Reader: strings.NewReader("x"), Destination: "h.md", Folder: HandoffFolder, Title: "T", Tags: []string{HandoffTag}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := MarkHandoffStarted(sess, a.ID, "new"); err != nil {
		t.Fatal(err)
	}
	// Dropped again after it was started: it must not be offered once more.
	m, _ := LoadManifest(sess)
	m.Artifacts[0].Handoff = nil
	if err := SaveManifest(sess, m); err != nil {
		t.Fatal(err)
	}
	if m, _ = LoadManifest(sess); m.Artifacts[0].waiting() {
		t.Fatal("a started handoff is waiting again")
	}
	// A document about handoffs, tagged by hand, is not one.
	plain, _ := Add(sess, AddOptions{Reader: strings.NewReader("x"), Destination: "p.md", Title: "P", Tags: []string{"proposal", HandoffTag}})
	if next, err := MarkHandoffStarted(sess, a.ID, "again"); err != nil || next != "" {
		t.Fatalf("next waiting = %q, %v", next, err)
	}
	if _, err := MarkHandoffStarted(sess, plain.ID, "new"); err == nil {
		t.Fatal("an ordinary document is not a handoff")
	}
}
