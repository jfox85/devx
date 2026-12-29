package piagent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"
)

// thinkingLevels are Pi's effort levels, weakest first.
var thinkingLevels = []string{"off", "minimal", "low", "medium", "high", "xhigh", "max"}

const modelsRPCCommand = "get_available_models"

// ThinkingLevels returns the effort levels each available model supports, by
// provider/model. A model that cannot reason has only "off". Models that come
// from discovered extensions are missing: listing them would run every
// extension's session hooks. Successful listings are cached briefly.
func (m *Manager) ThinkingLevels() (map[string][]string, error) {
	m.thinking.mu.Lock()
	defer m.thinking.mu.Unlock()
	if m.thinking.levels != nil && time.Since(m.thinking.at) < modelCatalogTTL {
		return m.thinking.levels, nil
	}
	levels, err := m.piThinkingLevels()
	if err != nil {
		return nil, err
	}
	m.thinking.levels, m.thinking.at = levels, time.Now()
	return levels, nil
}

// ResolveEffort checks an effort level against what model (a canonical
// provider/model) supports. Pi would silently use another level instead.
func (m *Manager) ResolveEffort(model, requested string) (string, error) {
	effort := strings.ToLower(strings.TrimSpace(requested))
	if effort == "" {
		return "", nil
	}
	if !slices.Contains(thinkingLevels, effort) {
		return "", fmt.Errorf("unknown effort %q; use one of: %s", requested, strings.Join(thinkingLevels, ", "))
	}
	if model == "" {
		return "", fmt.Errorf("an effort needs a model: the levels depend on it")
	}
	all, err := m.ThinkingLevels()
	if err != nil {
		return "", fmt.Errorf("could not check the effort: %w", err)
	}
	levels, ok := all[model]
	if !ok {
		return "", fmt.Errorf("could not check the effort: Pi did not report the levels of %s", model)
	}
	if !slices.Contains(levels, effort) {
		return "", fmt.Errorf("%s does not support effort %q; it supports: %s", model, effort, strings.Join(levels, ", "))
	}
	return effort, nil
}

// ClampEffort returns the level Pi uses when asked for one that a model lacks:
// the next stronger one it has, else the next weaker.
func ClampEffort(effort string, levels []string) string {
	at := slices.Index(thinkingLevels, effort)
	if at < 0 || len(levels) == 0 {
		return "off"
	}
	for _, level := range thinkingLevels[at:] {
		if slices.Contains(levels, level) {
			return level
		}
	}
	for i := at - 1; i >= 0; i-- {
		if slices.Contains(levels, thinkingLevels[i]) {
			return thinkingLevels[i]
		}
	}
	return "off"
}

func (m *Manager) piThinkingLevels() (map[string][]string, error) {
	if err := m.launchPolicyUsable(); err != nil {
		return nil, err
	}
	if isRelativeCommandPath(m.Config.PiCommand) {
		return nil, fmt.Errorf("pi_mcp.pi_command %q is a relative path", m.Config.PiCommand)
	}
	args := append(append([]string{}, m.Config.PiCommandArgs...), m.Config.PiArgs...)
	args = append(args, "--mode", "rpc", "--no-session", "--no-extensions", "--no-skills", "--no-context-files", "--no-prompt-templates")
	ctx, cancel := context.WithTimeout(context.Background(), modelCatalogTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, m.Config.PiCommand, args...)
	cmd.Dir = os.TempDir()
	// Pi answers what it was sent, then exits at the end of its input.
	cmd.Stdin = strings.NewReader(`{"type":"` + modelsRPCCommand + `"}` + "\n")
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("list Pi's effort levels: %w", err)
	}
	return parseThinkingLevels(stdout.Bytes())
}

func parseThinkingLevels(out []byte) (map[string][]string, error) {
	lines := bufio.NewScanner(bytes.NewReader(out))
	lines.Buffer(nil, len(out)+1)
	for lines.Scan() {
		var reply struct {
			Command string `json:"command"`
			Success bool   `json:"success"`
			Data    struct {
				Models []struct {
					Provider  string             `json:"provider"`
					ID        string             `json:"id"`
					Reasoning bool               `json:"reasoning"`
					Map       map[string]*string `json:"thinkingLevelMap"`
				} `json:"models"`
			} `json:"data"`
		}
		if json.Unmarshal(lines.Bytes(), &reply) != nil || reply.Command != modelsRPCCommand || !reply.Success {
			continue
		}
		levels := make(map[string][]string, len(reply.Data.Models))
		for _, model := range reply.Data.Models {
			levels[model.Provider+"/"+model.ID] = supportedLevels(model.Reasoning, model.Map)
		}
		return levels, nil
	}
	return nil, fmt.Errorf("Pi did not report its models' effort levels")
}

// supportedLevels follows Pi's getSupportedThinkingLevels: a null entry hides
// a level, and xhigh and max exist only where the model maps them.
func supportedLevels(reasoning bool, mapped map[string]*string) []string {
	if !reasoning {
		return []string{"off"}
	}
	var out []string
	for _, level := range thinkingLevels {
		value, listed := mapped[level]
		if (listed && value == nil) || (!listed && (level == "xhigh" || level == "max")) {
			continue
		}
		out = append(out, level)
	}
	return out
}
