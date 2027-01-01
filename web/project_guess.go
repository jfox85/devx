package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jfox85/devx/config"
	"github.com/jfox85/devx/session"
)

// The start box follows a project named in the prompt by itself. When none or
// several are named, it asks here, and a decision model picks one from the
// projects' names, descriptions and recent session titles. Measured on 200 of
// the owner's prompts: names alone, then the last-used project, were right for
// 106; with the model in between, 146.

const (
	projectGuessModel    = "gpt-6-luna"
	projectGuessNone     = "(none)"
	projectGuessMinimum  = 0.5 // below this, wrong picks grow faster than right ones
	projectGuessRecent   = 8
	projectGuessMaxRunes = 2000
	projectGuessTimeout  = 2 * time.Second // usually 0.2 s, and someone is waiting
)

const projectGuessPrompt = `A developer typed this request to start a new coding session. Which project is the work in? Pick the project whose code or content would be changed or examined. Other projects may be mentioned only as examples, tools or places where a problem showed up. DevX is the tool the request is typed into, so pick it only when the request is about DevX itself. Pick (none) when the request does not show which project it is.`

var (
	projectGuessURL = "https://api.openai.com/v1/decisions"
	// The box asks at every pause in typing, and every question costs a little.
	projectGuesses = newSimpleRateLimiter(60, time.Minute)
)

// projectGuessKey is the OpenAI key for guessing, the one dictation uses, or ""
// when guessing is off. Only the owner's config counts.
func projectGuessKey() string {
	switch strings.ToLower(strings.TrimSpace(ownerSetting("project_guess"))) {
	case "off", "false", "no":
		return ""
	}
	return dictationKey()
}

type projectChoice struct {
	Value       string `json:"value"`
	Description string `json:"description"`
}

// handleGuessProject answers {"project": alias}, or "" when it is not clear.
func handleGuessProject(w http.ResponseWriter, r *http.Request) {
	if !sameOriginRequest(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "same-origin request required"})
		return
	}
	var req struct {
		Prompt string `json:"prompt"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if !handleDecodeJSON(w, r, &req) {
		return
	}
	key := projectGuessKey()
	if key == "" {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "guessing the project is not configured"})
		return
	}
	prompt := strings.TrimSpace(strings.ToValidUTF8(req.Prompt, ""))
	if prompt == "" {
		writeJSON(w, http.StatusOK, map[string]string{"project": ""})
		return
	}
	if !projectGuesses.allow("guess", time.Now()) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "too many guesses, try again in a minute"})
		return
	}
	// Redacted before the cut, which could hide what a secret is.
	prompt, _ = redactDictation(prompt, 0)
	if runes := []rune(prompt); len(runes) > projectGuessMaxRunes {
		prompt = string(runes[:projectGuessMaxRunes])
	}
	registry, err := config.LoadProjectRegistry()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	var sessions map[string]*session.Session
	if store, err := session.LoadSessions(); err == nil {
		sessions = store.Sessions // only a help: names and descriptions do without
	}
	project, err := guessProject(r.Context(), key, prompt, projectChoices(registry.Projects, sessions))
	if err != nil {
		if r.Context().Err() == nil { // not when the prompt changed meanwhile
			logWebError("guess project: %v", err)
		}
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "could not guess the project"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"project": project})
}

// projectChoices describes each project by its name, description and newest
// session titles. Catch-all projects (scratch) are left out: nothing is about them.
func projectChoices(projects map[string]*config.Project, sessions map[string]*session.Session) []projectChoice {
	recent := map[string][]*session.Session{}
	for _, sess := range sessions {
		if sess != nil && sess.ProjectAlias != "" {
			recent[sess.ProjectAlias] = append(recent[sess.ProjectAlias], sess)
		}
	}
	clip := func(text string, limit int) string {
		text, _ = redactDictation(strings.Join(strings.Fields(text), " "), 0)
		runes := []rune(text)
		return string(runes[:min(len(runes), limit)])
	}
	choices := []projectChoice{}
	for alias, project := range projects {
		if project == nil || project.NoWorktree {
			continue
		}
		about := clip(project.Name, 80)
		if about == "" {
			about = alias
		}
		if project.Description != "" {
			about += ". " + clip(project.Description, 200)
		}
		list := recent[alias]
		slices.SortFunc(list, func(a, b *session.Session) int { return b.CreatedAt.Compare(a.CreatedAt) })
		titles := []string{}
		for _, sess := range list[:min(len(list), projectGuessRecent)] {
			title := sess.DisplayName
			if title == "" {
				title = sess.Name
			}
			titles = append(titles, clip(title, 80))
		}
		if len(titles) > 0 {
			about += ". Recent sessions: " + strings.Join(titles, "; ")
		}
		choices = append(choices, projectChoice{alias, about})
	}
	slices.SortFunc(choices, func(a, b projectChoice) int { return strings.Compare(a.Value, b.Value) })
	return choices
}

// guessProject returns the project the model is fairly sure of, or "".
func guessProject(ctx context.Context, key, prompt string, choices []projectChoice) (string, error) {
	if len(choices) == 0 {
		return "", nil
	}
	ctx, cancel := context.WithTimeout(ctx, projectGuessTimeout)
	defer cancel()
	input, err := json.Marshal(map[string]string{"request": prompt})
	if err != nil {
		return "", err
	}
	body, err := json.Marshal(map[string]any{
		"model": projectGuessModel,
		"input": string(input),
		"questions": []any{map[string]any{
			"type": "choice", "name": "project", "instructions": projectGuessPrompt,
			"choices": append(slices.Clone(choices), projectChoice{projectGuessNone, "The request does not show which project it is about"}),
		}},
	})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, projectGuessURL, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("OpenAI answered %s", resp.Status)
	}
	var reply struct {
		Answers []struct {
			Name          string `json:"name"`
			Type          string `json:"type"`
			Choice        string `json:"choice"`
			Probabilities []struct {
				Value       string  `json:"value"`
				Probability float64 `json:"probability"`
			} `json:"probabilities"`
		} `json:"answers"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&reply); err != nil {
		return "", errors.New("unreadable reply")
	}
	for _, answer := range reply.Answers {
		if answer.Name != "project" || answer.Type != "choice" {
			continue
		}
		if !slices.ContainsFunc(choices, func(c projectChoice) bool { return c.Value == answer.Choice }) {
			return "", nil // none, or not a project
		}
		for _, p := range answer.Probabilities {
			if p.Value == answer.Choice && p.Probability >= projectGuessMinimum {
				return answer.Choice, nil
			}
		}
		return "", nil
	}
	return "", errors.New("no answer")
}
