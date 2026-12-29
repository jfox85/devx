package piagent

import (
	"strings"
	"testing"
	"time"
)

func TestParseThinkingLevels(t *testing.T) {
	out := `{"type":"extension_ui_request"}
not json
{"type":"response","command":"get_available_models","success":true,"data":{"models":[
`
	if _, err := parseThinkingLevels([]byte(out)); err == nil {
		t.Fatal("a missing answer must be an error, not an empty list")
	}
	out = `{"type":"notice"}
{"type":"response","command":"get_available_models","success":true,"data":{"models":[{"provider":"a","id":"opus","reasoning":true,"thinkingLevelMap":{"off":null,"minimal":null,"xhigh":"xhigh","max":"max"}},{"provider":"a","id":"plain","reasoning":true},{"provider":"cli","id":"x/opus","reasoning":false}]}}
`
	got, err := parseThinkingLevels([]byte(out))
	if err != nil {
		t.Fatal(err)
	}
	for model, want := range map[string]string{
		"a/opus":     "low medium high xhigh max",
		"a/plain":    "off minimal low medium high",
		"cli/x/opus": "off",
	} {
		if levels := strings.Join(got[model], " "); levels != want {
			t.Errorf("%s: %q, want %q", model, levels, want)
		}
	}
}

func TestResolveEffortFitsTheModel(t *testing.T) {
	m := NewModelCatalog("pi", nil)
	m.thinking.levels, m.thinking.at = map[string][]string{"a/opus": {"low", "high"}, "cli/opus": {"off"}}, time.Now()
	if got, err := m.ResolveEffort("a/opus", " High "); err != nil || got != "high" {
		t.Fatalf("got %q, %v", got, err)
	}
	if got, err := m.ResolveEffort("", ""); err != nil || got != "" {
		t.Fatalf("no effort: %q, %v", got, err)
	}
	for _, c := range [][3]string{
		{"a/opus", "max", "it supports: low, high"},
		{"cli/opus", "high", "it supports: off"},
		{"a/opus", "huge", "unknown effort"},
		{"", "high", "needs a model"},
		{"ext/new", "high", "did not report"},
	} {
		if _, err := m.ResolveEffort(c[0], c[1]); err == nil || !strings.Contains(err.Error(), c[2]) {
			t.Errorf("%v: %v", c, err)
		}
	}
}

func TestClampEffort(t *testing.T) {
	for _, c := range []struct{ level, levels, want string }{
		{"medium", "low medium", "medium"},
		{"minimal", "low high", "low"},
		{"max", "low high", "high"},
		{"medium", "off", "off"},
	} {
		if got := ClampEffort(c.level, strings.Fields(c.levels)); got != c.want {
			t.Errorf("%+v: got %q", c, got)
		}
	}
}
