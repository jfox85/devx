package piagent

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestModelAndThinkingDiskCacheSharedAcrossManagers(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)

	dir := t.TempDir()
	runsFile := filepath.Join(dir, "runs")
	fakePi := filepath.Join(dir, "fake-pi")
	script := `#!/bin/sh
echo "$*" >> "` + runsFile + `"
if [ "$1" = "--list-models" ]; then
  printf "provider model context max-out thinking images\nanthropic claude-sonnet-4-5 200K 64K yes yes\n"
  exit 0
fi
printf '{"command":"get_available_models","success":true,"data":{"models":[{"provider":"anthropic","id":"claude-sonnet-4-5","reasoning":true,"thinkingLevelMap":{"off":"off","low":"low","medium":"medium","high":"high"}}]}}\n'
`
	if err := os.WriteFile(fakePi, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}

	// First Manager populates disk cache (simulates devx web).
	m1 := NewModelCatalog(fakePi, nil)
	models1, err := m1.AvailableModels()
	if err != nil {
		t.Fatalf("m1.AvailableModels: %v", err)
	}
	if len(models1) != 1 || models1[0] != "anthropic/claude-sonnet-4-5" {
		t.Fatalf("models1 = %v", models1)
	}
	levels1, err := m1.ThinkingLevels()
	if err != nil {
		t.Fatalf("m1.ThinkingLevels: %v", err)
	}
	if len(levels1["anthropic/claude-sonnet-4-5"]) == 0 {
		t.Fatalf("levels1 = %v", levels1)
	}

	// Brand new Manager (simulates forked `devx session create` subprocess)
	// must hit disk cache with zero additional Pi invocations.
	m2 := NewModelCatalog(fakePi, nil)
	models2, err := m2.AvailableModels()
	if err != nil {
		t.Fatalf("m2.AvailableModels: %v", err)
	}
	if len(models2) != 1 || models2[0] != "anthropic/claude-sonnet-4-5" {
		t.Fatalf("models2 = %v", models2)
	}
	levels2, err := m2.ThinkingLevels()
	if err != nil {
		t.Fatalf("m2.ThinkingLevels: %v", err)
	}
	if len(levels2["anthropic/claude-sonnet-4-5"]) == 0 {
		t.Fatalf("levels2 = %v", levels2)
	}

	data, err := os.ReadFile(runsFile)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 2 {
		t.Errorf("expected exactly 2 Pi invocations total (1 models + 1 thinking), got %d:\n%s", len(lines), string(data))
	}
}
