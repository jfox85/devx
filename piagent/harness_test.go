package piagent

import (
	"errors"
	"strings"
	"testing"

	"github.com/jfox85/devx/agy"
)

func routeManager(t *testing.T) *Manager {
	t.Helper()
	m, _ := newTestManager(t)
	m.listModels = func() ([]string, error) {
		return []string{"anthropic-cli/claude-opus-5-6", "anthropic/claude-opus-5-6", "google-ai-ultra/gemini-4-neon", "openai-codex/gpt-6.3-astra"}, nil
	}
	m.listAgyModels = func() ([]agy.Model, error) {
		return []agy.Model{{ID: "gemini-4-neon-low"}, {ID: "gemini-4-neon-high"}, {ID: "claude-opus-5-5-high"}}, nil
	}
	return m
}

func TestRouteModelPicksHarness(t *testing.T) {
	m := routeManager(t)
	for _, tc := range []struct {
		agent, model, wantAgent, wantModel string
		note                               bool
	}{
		{"", "", "pi", "", false},
		{"agy", "", "agy-chat", "", false},
		{"", "openai-codex/gpt-6.3-astra", "pi", "openai-codex/gpt-6.3-astra", false},
		{"", "gpt-6.3-astra", "pi", "openai-codex/gpt-6.3-astra", false},
		{"", "agy/gemini-4-neon-low", "agy-chat", "agy/gemini-4-neon-low", false},
		{"", "gemini-4-neon-low", "agy-chat", "agy/gemini-4-neon-low", false},
		{"", "google-ai-ultra/gemini-4-neon", "agy-chat", "agy/gemini-4-neon-high", true},
		{"", "agy/claude-opus-5-5-high", "agy-chat", "agy/claude-opus-5-5-high", false},
		{"agy-chat", "claude-opus-5-5-high", "agy-chat", "agy/claude-opus-5-5-high", false},
	} {
		r, err := m.RouteModel(tc.agent, tc.model)
		if err != nil {
			t.Errorf("RouteModel(%q, %q): %v", tc.agent, tc.model, err)
			continue
		}
		if r.Agent != tc.wantAgent || r.Model != tc.wantModel || (r.Note != "") != tc.note {
			t.Errorf("RouteModel(%q, %q) = %+v", tc.agent, tc.model, r)
		}
	}
}

func TestRouteModelRefusals(t *testing.T) {
	m := routeManager(t)
	var he *HarnessError
	if _, err := m.RouteModel("pi", "google-ai-ultra/gemini-4-neon"); !errors.As(err, &he) || he.UseAgent != HarnessAgy || len(he.UseModels) != 1 || he.UseModels[0] != "agy/gemini-4-neon-high" {
		t.Fatalf("Gemini on Pi must name the Antigravity model: %v", err)
	}
	if _, err := m.RouteModel("codex", ""); !errors.As(err, &he) || he.Reason != "unknown_agent" {
		t.Fatalf("unknown agent: %v", err)
	}
	var me *ModelError
	if _, err := m.RouteModel("agy-chat", "openai-codex/gpt-6.3-astra"); !errors.As(err, &me) || strings.Contains(err.Error(), "pi --list-models") {
		t.Fatalf("agy must refuse a model it lacks without blaming Pi: %v", err)
	}
	if _, err := m.RouteModel("", "claude-opus-5-6"); !errors.As(err, &me) || me.Reason != "ambiguous" {
		t.Fatalf("ambiguous Pi model: %v", err)
	}
	if _, err := m.RouteModel("", "openai/nope"); !errors.As(err, &me) {
		t.Fatalf("unknown Pi model: %v", err)
	}
	for _, ref := range me.Valid {
		if IsGeminiModel(ref) {
			t.Fatalf("valid Pi models must not offer Gemini: %v", me.Valid)
		}
	}
}
