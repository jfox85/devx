package web

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jfox85/devx/agy"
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
		`{"prompt":"x","model":"nope"}`:                 "unknown",
		`{"prompt":"x","agent":"codex","model":"opus"}`: "Pi and Antigravity only",
	} {
		if code, got := f.post(t, body); code != http.StatusBadRequest || !strings.Contains(got["error"], want) {
			t.Errorf("%s: %d %v", body, code, got)
		}
	}
	if f.creates.Load() != 0 {
		t.Fatal("a session was created")
	}
}

func TestEffortIsListedPerModelAndStarted(t *testing.T) {
	stubModels(t)
	oldList, oldEfforts, oldResolve := listPiModels, listPiEfforts, resolvePiEffort
	t.Cleanup(func() { listPiModels, listPiEfforts, resolvePiEffort = oldList, oldEfforts, oldResolve })
	listPiModels = func() ([]string, error) { return []string{"a/opus", "a/own", "cli/opus", "ext/new"}, nil }
	listPiEfforts = func() (map[string][]string, error) {
		return map[string][]string{"a/opus": {"low", "high"}, "a/own": {"low", "max"}, "cli/opus": {"off"}, "a/hidden": {"off"}}, nil
	}
	dir := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", dir)
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"defaultThinkingLevel":"medium","modelThinkingLevels":{"a/own":"low"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	handleListModels(w, httptest.NewRequest("GET", "/api/models", nil))
	var got struct {
		Efforts        map[string][]string `json:"efforts"`
		DefaultEfforts map[string]string   `json:"default_efforts"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Efforts) != 3 || strings.Join(got.Efforts["a/opus"], " ") != "low high" {
		t.Fatalf("efforts %v", got.Efforts)
	}
	if d := got.DefaultEfforts; d["a/opus"] != "high" || d["a/own"] != "low" || d["cli/opus"] != "off" {
		t.Fatalf("default efforts %v", d)
	}

	// Without levels the models are still offered.
	listPiEfforts = func() (map[string][]string, error) { return nil, errors.New("no Pi") }
	w = httptest.NewRecorder()
	handleListModels(w, httptest.NewRequest("GET", "/api/models", nil))
	if body := w.Body.String(); !strings.Contains(body, "a/opus") || strings.Contains(body, "efforts") {
		t.Fatalf("listed %s", body)
	}

	resolvePiEffort = func(model, effort string) (string, error) {
		if model != "anthropic/opus" || effort != "high" {
			return "", errors.New("does not support effort")
		}
		return effort, nil
	}
	f := setupStart(t, nil)
	if code, body := f.post(t, `{"prompt":"x","agent":"pi","model":"opus","effort":"max"}`); code != http.StatusBadRequest || !strings.Contains(body["error"], "does not support") {
		t.Fatalf("%d %v", code, body)
	}
	if code, body := f.post(t, `{"prompt":"x","agent":"agy-chat","effort":"high"}`); code != http.StatusBadRequest || !strings.Contains(body["error"], "Pi only") {
		t.Fatalf("%d %v", code, body)
	}
	code, body := f.post(t, `{"prompt":"x","agent":"pi","model":"opus","effort":"high"}`)
	if code != http.StatusAccepted {
		t.Fatalf("%d %v", code, body)
	}
	f.settle(t, body["name"])
	if args := strings.Join(f.lastArgs.Load().([]string), " "); !strings.Contains(args, "--model=anthropic/opus --effort=high") {
		t.Fatalf("create args %q", args)
	}
}

func TestAntigravityModelsAreListedAndStarted(t *testing.T) {
	oldList, oldResolve := listAgyModels, resolveAgyModel
	t.Cleanup(func() { listAgyModels, resolveAgyModel = oldList, oldResolve })
	listAgyModels = func() ([]agy.Model, error) {
		return []agy.Model{{ID: "gemini-4-neon-high", Name: "Gemini Neon (High)"}, {ID: "claude-opus-5-5-low", Name: "Claude Opus 5.5 (Low)"}}, nil
	}
	resolveAgyModel = func(m string) (string, error) { return m, nil }
	w := httptest.NewRecorder()
	handleListModels(w, httptest.NewRequest("GET", "/api/models?agent=agy-chat", nil))
	var got struct {
		Models []string
		Names  map[string]string
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if strings.Join(got.Models, " ") != "agy/gemini-4-neon-high agy/claude-opus-5-5-low" || got.Names["agy/claude-opus-5-5-low"] != "Claude Opus 5.5 (Low)" {
		t.Fatalf("listed %+v", got)
	}
	f := setupStart(t, nil)
	code, body := f.post(t, `{"prompt":"x","agent":"agy-chat","model":"agy/claude-opus-5-5-low"}`)
	if code != http.StatusAccepted {
		t.Fatalf("%d %v", code, body)
	}
	f.settle(t, body["name"])
	if args := strings.Join(f.lastArgs.Load().([]string), " "); !strings.Contains(args, "--model=agy/claude-opus-5-5-low") {
		t.Fatalf("create args %q", args)
	}
	// With no agent named, the default agent's models count, not always Pi's.
	t.Setenv("DEVX_DEFAULT_AGENT", "agy-chat")
	resolvePi := resolvePiModel
	t.Cleanup(func() { resolvePiModel = resolvePi })
	resolvePiModel = func(string) (string, error) { return "", errors.New("asked Pi") }
	if code, body := f.post(t, `{"prompt":"y","name":"by-default","model":"agy/claude-opus-5-5-low"}`); code != http.StatusAccepted {
		t.Fatalf("%d %v", code, body)
	}
	f.settle(t, "by-default")
	if args := strings.Join(f.lastArgs.Load().([]string), " "); !strings.Contains(args, "--agent agy-chat") {
		t.Fatalf("created with another agent than the model was checked for: %q", args)
	}
}

func TestMatchModelsFollowsPisEnabledPatterns(t *testing.T) {
	all := []string{"a/claude-1", "a/other", "f/accounts/x/models/k2", "o/gpt-6"}
	got := strings.Join(matchModels(all, []string{"a/claude-*", "f/accounts/x/models/k2", "o/gpt-6:high", "f/*"}), " ")
	if got != "a/claude-1 f/accounts/x/models/k2 o/gpt-6" {
		t.Fatalf("matched %q", got)
	}
}
