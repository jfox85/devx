package web

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	artifactpkg "github.com/jfox85/devx/artifact"
	"github.com/jfox85/devx/session"
)

func stubModels(t *testing.T) {
	t.Helper()
	old := resolvePiModel
	resolvePiModel = func(m string) (string, error) {
		if m == "nope" {
			return "", errors.New(`model "nope" is unknown`)
		}
		return "anthropic/" + m, nil
	}
	t.Cleanup(func() { resolvePiModel = old })
}

func TestStartingAHandoffLinksBothSessionsAndClearsTheFlag(t *testing.T) {
	stubModels(t)
	f := setupStart(t, nil)
	source := &session.Session{Name: "source", Path: t.TempDir()}
	store, err := session.LoadSessions()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Mutate(func(fresh *session.SessionStore) error { fresh.Sessions["source"] = source; return nil }); err != nil {
		t.Fatal(err)
	}
	a, err := artifactpkg.Add(source, artifactpkg.AddOptions{Reader: strings.NewReader("x"), Destination: "h.md", Title: "Side task", Handoff: &artifactpkg.Handoff{}})
	if err != nil {
		t.Fatal(err)
	}
	if err := session.FlagHandoff("source", "Side task"); err != nil {
		t.Fatal(err)
	}
	code, body := f.post(t, `{"prompt":"Set up the docs site","agent":"pi","model":"opus","title":"Docs access","handoff":{"session":"source","id":"`+a.ID+`"}}`)
	if code != http.StatusAccepted {
		t.Fatalf("%d %v", code, body)
	}
	if body["name"] != "docs-access" || body["display_name"] != "Docs access" {
		t.Fatalf("named %v", body)
	}
	f.settle(t, body["name"])
	if args := strings.Join(f.lastArgs.Load().([]string), " "); !strings.Contains(args, "--model=anthropic/opus") {
		t.Fatalf("create args %q", args)
	}
	// A branch name an agent suggested must be new: never main, or a branch
	// somebody pushed.
	if _, named := f.post(t, `{"prompt":"x","name":"main","handoff":{"session":"gone","id":"x"}}`); named["name"] != "main" {
		t.Fatalf("named %v", named)
	}
	f.settle(t, "main")
	if args := strings.Join(f.lastArgs.Load().([]string), " "); !strings.Contains(args, "--new-branch-only") {
		t.Fatalf("create args %q", args)
	}
	store, _ = session.LoadSessions()
	if got := store.Sessions[body["name"]].HandoffFrom; got != "source" {
		t.Fatalf("handoff_from = %q", got)
	}
	if store.Sessions["source"].AttentionFlag {
		t.Fatal("the started handoff still asks for review")
	}
	m, _ := artifactpkg.LoadManifest(source)
	if got := m.Artifacts[0].Handoff.StartedAs; len(got) != 1 || got[0] != body["name"] {
		t.Fatalf("started_as = %v", got)
	}
}

func TestAFailedStartLeavesTheHandoffWaiting(t *testing.T) {
	f := setupStart(t, errors.New("exit status 1: no such project"))
	source := &session.Session{Name: "source", Path: t.TempDir()}
	store, _ := session.LoadSessions()
	_ = store.Mutate(func(fresh *session.SessionStore) error { fresh.Sessions["source"] = source; return nil })
	a, _ := artifactpkg.Add(source, artifactpkg.AddOptions{Reader: strings.NewReader("x"), Destination: "h.md", Title: "Side task", Handoff: &artifactpkg.Handoff{}})
	_ = session.FlagHandoff("source", "Side task")
	_, body := f.post(t, `{"prompt":"Set up the docs site","handoff":{"session":"source","id":"`+a.ID+`"}}`)
	f.settle(t, body["name"])
	m, _ := artifactpkg.LoadManifest(source)
	store, _ = session.LoadSessions()
	if len(m.Artifacts[0].Handoff.StartedAs) != 0 || !store.Sessions["source"].AttentionFlag {
		t.Fatal("a start that failed used up the handoff")
	}
}

func TestStartRefusesAModelItCannotUse(t *testing.T) {
	stubModels(t)
	f := setupStart(t, nil)
	for body, want := range map[string]string{
		`{"prompt":"x","model":"nope"}`:               "unknown",
		`{"prompt":"x","agent":"agy","model":"opus"}`: "Pi only",
	} {
		if code, got := f.post(t, body); code != http.StatusBadRequest || !strings.Contains(got["error"], want) {
			t.Errorf("%s: %d %v", body, code, got)
		}
	}
	if f.creates.Load() != 0 {
		t.Fatal("a session was created")
	}
}

func TestMatchModelsFollowsPisEnabledPatterns(t *testing.T) {
	all := []string{"a/claude-1", "a/other", "f/accounts/x/models/k2", "o/gpt-6"}
	got := strings.Join(matchModels(all, []string{"a/claude-*", "f/accounts/x/models/k2", "o/gpt-6:high", "f/*"}), " ")
	if got != "a/claude-1 f/accounts/x/models/k2 o/gpt-6" {
		t.Fatalf("matched %q", got)
	}
}
