package agy

import (
	"strings"
	"testing"
)

func TestModelsAreReadAndMatched(t *testing.T) {
	// Trimmed from `agy models` 1.6.4.
	models := parseModels("Fetching available models...\ngemini-4-neon-high\tGemini Neon (High)\nclaude-opus-5-5-low\tClaude Opus 5.5 (Low)\n\n")
	if len(models) != 2 || models[0] != (Model{ID: "gemini-4-neon-high", Name: "Gemini Neon (High)"}) || models[1].Ref() != "agy/claude-opus-5-5-low" {
		t.Fatalf("models = %+v", models)
	}
	for _, requested := range []string{"claude-opus-5-5-low", "agy/claude-opus-5-5-low", " Claude-Opus-5-5-Low "} {
		if got, err := matchModel(models, requested); err != nil || got != "agy/claude-opus-5-5-low" {
			t.Errorf("%q: %q, %v", requested, got, err)
		}
	}
	if _, err := matchModel(models, "anthropic/claude-opus-5-5-low"); err == nil || !strings.Contains(err.Error(), "gemini-4-neon-high") {
		t.Errorf("another provider's model: %v", err)
	}
	if ModelID("agy/x") != "x" || ModelID("anthropic/x") != "" {
		t.Error("ModelID")
	}
}
