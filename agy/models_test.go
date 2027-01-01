package agy

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/jfox85/devx/config"
)

// A slow or failing agy is run once for everybody waiting, not once each.
func TestCallersShareOneListing(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script")
	}
	dir := t.TempDir()
	bin, runs, cfg := filepath.Join(dir, "agy"), filepath.Join(dir, "runs"), filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho run >> '"+runs+"'\nsleep 0.2\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	use := func(command string) {
		if err := os.WriteFile(cfg, []byte("agy:\n  command: "+command+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		config.SetOwnerConfigPath(cfg)
	}
	t.Cleanup(func() { config.SetOwnerConfigPath("") })
	use(bin)
	var wg sync.WaitGroup
	for range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := Models(); err == nil {
				t.Error("a failed listing reported no error")
			}
		}()
	}
	wg.Wait()
	if data, _ := os.ReadFile(runs); strings.Count(string(data), "run") != 1 {
		t.Errorf("agy ran %d times", strings.Count(string(data), "run"))
	}
	use("bin/agy")
	if _, err := Models(); err == nil || !strings.Contains(err.Error(), "relative path") {
		t.Errorf("relative command: %v", err)
	}
}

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

func TestAgyModelsDiskCacheReusedAcrossListings(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script")
	}
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	bin, runs := filepath.Join(dir, "agy"), filepath.Join(dir, "runs")
	script := "#!/bin/sh\necho run >> '" + runs + "'\nprintf 'gemini-4-neon-high\\tGemini Neon (High)\\n'\n"
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	got1, err := listModels(bin)
	if err != nil || len(got1) != 1 || got1[0].ID != "gemini-4-neon-high" {
		t.Fatalf("first listModels: %+v, %v", got1, err)
	}
	// Second call bypasses in-memory cache (calling listModels directly) and
	// must hit the disk cache without invoking the agy binary again.
	got2, err := listModels(bin)
	if err != nil || len(got2) != 1 || got2[0].ID != "gemini-4-neon-high" {
		t.Fatalf("second listModels: %+v, %v", got2, err)
	}
	data, _ := os.ReadFile(runs)
	if strings.Count(string(data), "run") != 1 {
		t.Errorf("expected agy to run once, ran %d times", strings.Count(string(data), "run"))
	}
}
