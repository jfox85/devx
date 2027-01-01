package web

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jfox85/devx/config"
	"github.com/jfox85/devx/session"
)

// askGuess posts a prompt with a fake decision model behind the handler, and
// returns the reply and what the model was sent ("" when it was not asked).
func askGuess(t *testing.T, prompt string, status int, choice string, probability float64) (*httptest.ResponseRecorder, string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	registry := &config.ProjectRegistry{Projects: map[string]*config.Project{
		"brigade":       {Name: "Brigade", Path: "/b", Description: "Runs the bots"},
		"toneclone-cli": {Name: "ToneClone CLI", Path: "/t"},
		"scratch":       {Name: "Scratch", Path: "/s", NoWorktree: true},
	}}
	if err := os.MkdirAll(filepath.Dir(config.GetProjectRegistryPath()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := registry.Save(); err != nil {
		t.Fatal(err)
	}
	sent := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		sent = r.Header.Get("Authorization") + " " + string(body)
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"answers": []any{map[string]any{
			"type": "choice", "name": "project", "choice": choice,
			"probabilities": []any{map[string]any{"value": choice, "probability": probability}},
		}}})
	}))
	oldURL, oldLimit := projectGuessURL, projectGuesses
	projectGuessURL, projectGuesses = srv.URL, newSimpleRateLimiter(60, time.Minute)
	defer func() { srv.Close(); projectGuessURL, projectGuesses = oldURL, oldLimit }()

	body, _ := json.Marshal(map[string]string{"prompt": prompt})
	r := httptest.NewRequest("POST", "http://devx.test/api/projects/guess", strings.NewReader(string(body)))
	r.Header.Set("Origin", "http://devx.test")
	w := httptest.NewRecorder()
	handleGuessProject(w, r)
	return w, sent
}

func TestGuessProjectFollowsAConfidentAnswer(t *testing.T) {
	setOwnerYAML(t, "")
	t.Setenv("DEVX_DICTATION_API_KEY", "sk-test")
	w, sent := askGuess(t, "In Brigade, QA bot got stuck on the ToneClone CLI. password=hunter22", 200, "brigade", 0.94)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"project":"brigade"`) {
		t.Fatalf("reply = %d %s", w.Code, w.Body)
	}
	if !strings.HasPrefix(sent, "Bearer sk-test ") || !strings.Contains(sent, "Runs the bots") || !strings.Contains(sent, "QA bot") {
		t.Fatalf("sent = %s", sent)
	}
	if strings.Contains(sent, "hunter22") || strings.Contains(sent, `"scratch"`) {
		t.Fatalf("sent a password or a catch-all project: %s", sent)
	}
}

func TestGuessProjectLeavesUnclearAnswersAlone(t *testing.T) {
	setOwnerYAML(t, "")
	t.Setenv("DEVX_DICTATION_API_KEY", "sk-test")
	for _, tc := range []struct {
		choice      string
		probability float64
	}{{"brigade", 0.49}, {projectGuessNone, 0.99}, {"unregistered", 0.99}} {
		if w, _ := askGuess(t, "Fix the login page", 200, tc.choice, tc.probability); w.Code != 200 || !strings.Contains(w.Body.String(), `"project":""`) {
			t.Errorf("%v: reply = %d %s", tc, w.Code, w.Body)
		}
	}
	if w, _ := askGuess(t, "Fix the login page", 500, "brigade", 1); w.Code != http.StatusBadGateway {
		t.Errorf("failed model: %d", w.Code)
	}
}

func TestGuessProjectSendsNoLeadingCredentialAndNotTheWholePrompt(t *testing.T) {
	setOwnerYAML(t, "")
	t.Setenv("DEVX_DICTATION_API_KEY", "sk-test")
	for _, prompt := range []string{"--token mysecret123 debug this", "-u admin:mysecret123 log in", "open postgres://al:pa@mysecret123@db.example/app",
		`run --token "first mysecret123" debug`, `run --user "alice:first mysecret123" debug`, `run -u 'alice:first mysecret123' debug`} {
		if _, sent := askGuess(t, prompt, 200, "brigade", 0.5); sent == "" || strings.Contains(sent, "mysecret123") {
			t.Errorf("sent = %s", sent)
		}
	}
	w, sent := askGuess(t, strings.Repeat("é", projectGuessMaxRunes)+"THE END", 200, "brigade", 0.5)
	if !strings.Contains(w.Body.String(), `"project":"brigade"`) || strings.Contains(sent, "THE END") {
		t.Errorf("reply = %s", w.Body)
	}
}

func TestGuessProjectRefusesOtherSites(t *testing.T) {
	r := httptest.NewRequest("POST", "http://devx.test/api/projects/guess", strings.NewReader(`{"prompt":"x"}`))
	r.Header.Set("Origin", "http://evil.test")
	w := httptest.NewRecorder()
	handleGuessProject(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("code = %d", w.Code)
	}
}

func TestGuessProjectCanBeTurnedOff(t *testing.T) {
	t.Setenv("DEVX_DICTATION_API_KEY", "sk-test")
	setOwnerYAML(t, "project_guess: off\n")
	if w, sent := askGuess(t, "Fix the login page", 200, "brigade", 1); w.Code != http.StatusServiceUnavailable || sent != "" {
		t.Fatalf("off: %d, sent %q", w.Code, sent)
	}
	setOwnerYAML(t, "")
	t.Setenv("DEVX_DICTATION_API_KEY", "")
	if w, sent := askGuess(t, "Fix the login page", 200, "brigade", 1); w.Code != http.StatusServiceUnavailable || sent != "" {
		t.Fatalf("no key: %d, sent %q", w.Code, sent)
	}
}

func TestProjectChoicesListTheNewestSessionTitles(t *testing.T) {
	sessions := map[string]*session.Session{}
	for i, title := range []string{"oldest", "b", "c", "d", "e", "f", "g", "h", "newest"} {
		sessions[title] = &session.Session{Name: title, ProjectAlias: "web", CreatedAt: time.Unix(int64(i), 0)}
	}
	sessions["newest"].DisplayName = "Fix the login"
	choices := projectChoices(map[string]*config.Project{"web": {}}, sessions)
	if len(choices) != 1 || choices[0].Description != "web. Recent sessions: Fix the login; h; g; f; e; d; c; b" {
		t.Fatalf("choices = %+v", choices)
	}
}
