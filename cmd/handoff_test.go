package cmd

import (
	"bytes"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jfox85/devx/agy"
	artifactpkg "github.com/jfox85/devx/artifact"
	"github.com/jfox85/devx/config"
	"github.com/jfox85/devx/session"
	"github.com/spf13/viper"
)

func seedHandoffSession(t *testing.T) *session.Session {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("SESSION_NAME", "")
	t.Setenv("DEVX_SESSION_PATH", "")
	old := viper.GetString("web_secret_token")
	viper.Set("web_secret_token", "")
	oldResolve := resolveStartModel
	resolveStartModel = func(m string) (string, error) { return "anthropic/" + m, nil }
	t.Cleanup(func() { viper.Set("web_secret_token", old); resolveStartModel = oldResolve })
	store, err := session.LoadSessions()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AddSessionWithProject("src", "src", t.TempDir(), nil, "app", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	registry, _ := config.LoadProjectRegistry()
	if err := registry.AddProject("scratch", &config.Project{Name: "Scratch", Path: t.TempDir(), NoWorktree: true}); err != nil {
		t.Fatal(err)
	}
	if err := session.SetAgentWorking("src", true); err != nil {
		t.Fatal(err)
	}
	sess, _ := store.GetSession("src")
	return sess
}

func runHandoffCmd(t *testing.T, prompt string, set func()) (string, error) {
	t.Helper()
	handoffFlags = struct{ session, title, project, agent, model, target, name string }{session: "src", title: "Set up  Access"}
	set()
	var out bytes.Buffer
	handoffCmd.SetOut(&out)
	handoffCmd.SetErr(&out)
	handoffCmd.SetIn(strings.NewReader(prompt))
	t.Cleanup(func() { handoffCmd.SetOut(nil); handoffCmd.SetErr(nil); handoffCmd.SetIn(nil) })
	err := handoffCmd.RunE(handoffCmd, []string{"-"})
	return out.String(), err
}

func TestHandoffSavesThePromptAndTellsTheAgentToCarryOn(t *testing.T) {
	sess := seedHandoffSession(t)
	out, err := runHandoffCmd(t, "Do the thing.\n", func() { handoffFlags.project, handoffFlags.model = "scratch", "opus" })
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "carry on") || !strings.Contains(out, "Nothing has started") {
		t.Fatalf("the agent is not told it keeps running: %q", out)
	}
	m, err := artifactpkg.LoadManifest(sess)
	if err != nil || len(m.Artifacts) != 1 {
		t.Fatalf("artifacts = %+v, %v", m, err)
	}
	a := m.Artifacts[0]
	if a.Title != "Set up Access" || a.Handoff == nil || a.Handoff.Project != "scratch" || a.Handoff.Model != "anthropic/opus" || a.Handoff.Agent != "pi" {
		t.Fatalf("artifact = %+v %+v", a, a.Handoff)
	}
	store, _ := session.LoadSessions()
	got := store.Sessions["src"]
	if got.AttentionReason != "Handoff ready: Set up Access" || got.EffectiveWorkingSince().IsZero() {
		t.Fatalf("reason=%q working=%v", got.AttentionReason, got.EffectiveWorkingSince())
	}
	// Without --project it is for the session's own project.
	if _, err := runHandoffCmd(t, "More.", func() {}); err != nil {
		t.Fatal(err)
	}
	if m, _ = artifactpkg.LoadManifest(sess); m.Artifacts[1].Handoff.Project != "app" {
		t.Fatalf("default project = %+v", m.Artifacts[1].Handoff)
	}
}

func TestHandoffRefusesWhatCouldNotBeStarted(t *testing.T) {
	sess := seedHandoffSession(t)
	for name, c := range map[string]struct {
		prompt string
		set    func()
		want   string
	}{
		"empty prompt":    {" \n", func() {}, "empty"},
		"huge prompt":     {strings.Repeat("x", handoffMaxPrompt+1), func() {}, "KB"},
		"no title":        {"x", func() { handoffFlags.title = " " }, "--title"},
		"unknown project": {"x", func() { handoffFlags.project = "nope" }, "scratch"},
		"unknown agent":   {"x", func() { handoffFlags.agent = "nope" }, "unknown agent"},
		"unknown target":  {"x", func() { handoffFlags.target = "moon" }, "moon"},
		"model for codex": {"x", func() { handoffFlags.agent, handoffFlags.model = "codex", "opus" }, "Pi and Antigravity only"},
	} {
		if _, err := runHandoffCmd(t, c.prompt, c.set); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if m, _ := artifactpkg.LoadManifest(sess); len(m.Artifacts) != 0 {
		t.Fatalf("a refused handoff was saved: %+v", m.Artifacts)
	}
}

func TestHandoffTakesAnAntigravityModel(t *testing.T) {
	sess := seedHandoffSession(t)
	old := resolveAgyModel
	t.Cleanup(func() { resolveAgyModel = old })
	resolveAgyModel = func(m string) (string, error) { return "agy/" + m, nil }
	set := func() {
		handoffFlags.agent, handoffFlags.model, handoffFlags.target = "agy-chat", "claude-opus-5-5-low", "host"
	}
	if _, err := runHandoffCmd(t, "x", set); err != nil {
		t.Fatal(err)
	}
	// Without agy to ask, the model is kept for the start box to check.
	resolveAgyModel = func(string) (string, error) { return "", &agy.ModelsError{Err: errors.New("no agy")} }
	out, err := runHandoffCmd(t, "x", set)
	if err != nil || !strings.Contains(out, "no agy") {
		t.Fatalf("%q, %v", out, err)
	}
	m, _ := artifactpkg.LoadManifest(sess)
	for _, a := range m.Artifacts {
		if h := a.Handoff; h.Agent != "agy-chat" || h.Model != "agy/claude-opus-5-5-low" {
			t.Fatalf("handoff = %+v", h)
		}
	}
	// The target of the project this session belongs to says nothing about
	// where the handoff would run.
	t.Setenv("DEVX_TARGET", "")
	oldTarget := viper.Get("target")
	t.Cleanup(func() { viper.Set("target", oldTarget) })
	viper.Set("target", "docker")
	if _, err := runHandoffCmd(t, "x", func() { set(); handoffFlags.target = "" }); err != nil {
		t.Errorf("checked against the wrong project: %v", err)
	}
	// Where the model could not be used, the agent hears about it now.
	for want, change := range map[string]func(){
		"host sessions only": func() { set(); handoffFlags.target = "docker" },
		"only Pi runs there": func() { set(); handoffFlags.project = "scratch" },
	} {
		if _, err := runHandoffCmd(t, "x", change); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", want, err)
		}
	}
}

func TestPiStartsOnTheChosenModelOnce(t *testing.T) {
	seedHandoffSession(t)
	store, _ := session.LoadSessions()
	if err := store.UpdateSession("src", func(s *session.Session) { s.StartModel = "a/b" }); err != nil {
		t.Fatal(err)
	}
	sess := store.Sessions["src"]
	if got := strings.Join(withStartModel(sess, []string{"-c"}), " "); got != "--model a/b -c" {
		t.Fatalf("args = %q", got)
	}
	if err := store.UpdateSession("src", func(s *session.Session) { s.StartEffort = "high" }); err != nil {
		t.Fatal(err)
	}
	sess = store.Sessions["src"]
	if got := strings.Join(withStartModel(sess, []string{"-c"}), " "); got != "--model a/b --thinking high -c" {
		t.Fatalf("args = %q", got)
	}
	// A Pi that cannot start leaves the choice for the next try.
	if err := runAgentChild(exec.Command(filepath.Join(t.TempDir(), "no-pi")), sess, "a/b"); err == nil {
		t.Fatal("expected a start error")
	}
	if s, _ := session.LoadSessions(); s.Sessions["src"].StartModel != "a/b" {
		t.Fatal("the model was dropped without being used")
	}
	// Nor one that exits at once, before it can have taken the prompt.
	if err := runAgentChild(exec.Command("go", "version"), sess, "a/b"); err != nil {
		t.Fatal(err)
	}
	if s, _ := session.LoadSessions(); s.Sessions["src"].StartModel != "a/b" {
		t.Fatal("a Pi that quit at once used up the model")
	}
	old := startModelSettled
	startModelSettled = time.Millisecond
	t.Cleanup(func() { startModelSettled = old })
	// Nor does an agent of an earlier session with this name use it up.
	earlier := *sess
	earlier.InstanceID = "earlier"
	if err := session.ClearStartModel(&earlier); err != nil {
		t.Fatal(err)
	}
	// Another agent, which was not given the model, leaves it alone.
	if err := runAgentChild(exec.Command("sleep", "0.2"), sess, ""); err != nil {
		t.Fatal(err)
	}
	if s, _ := session.LoadSessions(); s.Sessions["src"].StartModel != "a/b" {
		t.Fatal("an agent that was not given the model used it up")
	}
	if err := runAgentChild(exec.Command("sleep", "0.5"), sess, "a/b"); err != nil {
		t.Fatal(err)
	}
	if s, _ := session.LoadSessions(); s.Sessions["src"].StartModel != "" || s.Sessions["src"].StartEffort != "" {
		t.Fatal("the next launch would override a model or effort the owner switched to")
	}
}

func TestStartEffortNeedsPiAndAModel(t *testing.T) {
	if got, err := resolveStartEffort("codex", "", ""); err != nil || got != "" {
		t.Fatalf("no effort: %q, %v", got, err)
	}
	for _, c := range [][3]string{
		{"agy-chat", "agy/x", "part of the model"},
		{"codex", "", "Pi only"},
		{"pi", "", "needs --model"},
	} {
		if _, err := resolveStartEffort(c[0], c[1], "high"); err == nil || !strings.Contains(err.Error(), c[2]) {
			t.Errorf("%v: %v", c, err)
		}
	}
}

func TestHandoffNeedsAProjectToRunIn(t *testing.T) {
	seedHandoffSession(t)
	store, _ := session.LoadSessions()
	_ = store.UpdateSession("src", func(s *session.Session) { s.ProjectAlias = "" })
	if _, err := runHandoffCmd(t, "x", func() {}); err == nil || !strings.Contains(err.Error(), "--project") {
		t.Fatalf("err = %v", err)
	}
}
