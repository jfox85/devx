package config

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/spf13/viper"
)

// Agent is a coding agent CLI/TUI that a session's agent pane can run. The
// session template receives Command as {{.AgentCommand}}.
type Agent struct {
	Name  string `mapstructure:"-" json:"name"`
	Label string `mapstructure:"label" json:"label"`
	// Command starts the agent, continuing the worktree's latest conversation
	// when the agent supports it.
	Command string `mapstructure:"command" json:"command"`
	// YoloCommand is Command with the agent's permission prompts disabled.
	// Empty when the agent has no such mode.
	YoloCommand string `mapstructure:"yolo_command" json:"yolo_command,omitempty"`
}

// DefaultAgentName is the agent used when neither the session, project nor
// global config chooses one.
const DefaultAgentName = "pi"

// Agent names start with a letter and are used bare in session templates
// (window_name: {{.AgentName}}), so names YAML would read as a bool or null
// are rejected too.
var agentNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

var yamlAmbiguousNames = map[string]bool{
	"y": true, "n": true, "yes": true, "no": true, "on": true, "off": true,
	"true": true, "false": true, "null": true,
}

func validAgentName(name string) bool {
	return agentNamePattern.MatchString(name) && !yamlAmbiguousNames[name]
}

// builtinAgents are always available; config can override or add entries.
// Commands continue the worktree's latest conversation and fall back to a new
// one where the CLI does not do that itself:
//   - devx pi -c and agy -c start a new conversation when none exists for the
//     working directory.
//   - codex resume --last and claude -c exit non-zero when there is nothing
//     to resume, so they fall back to a plain launch.
var builtinAgents = map[string]Agent{
	"pi": {
		Label:   "Pi",
		Command: "devx pi -c",
	},
	"agy": {
		Label:       "Antigravity",
		Command:     "devx agy -c",
		YoloCommand: "devx agy -c --dangerously-skip-permissions",
	},
	// agy behind DevX's web Chat (Agent Client Protocol); press t in the pane
	// for the agy terminal UI. Container sessions run the agy TUI instead.
	"agy-chat": {
		Label:       "Antigravity Chat",
		Command:     "devx agy chat -c",
		YoloCommand: "devx agy chat -c --dangerously-skip-permissions",
	},
	"codex": {
		Label:       "Codex",
		Command:     "codex resume --last || codex",
		YoloCommand: "codex resume --last --dangerously-bypass-approvals-and-sandbox || codex --dangerously-bypass-approvals-and-sandbox",
	},
	"claude": {
		Label:       "Claude Code",
		Command:     "claude -c || claude",
		YoloCommand: "claude -c --dangerously-skip-permissions || claude --dangerously-skip-permissions",
	},
}

// OwnerConfigPath is the owner's DevX config file. Agent commands are read
// only from it (or from an explicit --config file, see SetOwnerConfigPath),
// never from a project's .devx/config.yaml: viper lets project config win,
// which would let a cloned repository choose the commands DevX runs.
// Projects may still pick an agent by name with default_agent.
var (
	ownerConfigMu   sync.Mutex
	ownerConfigPath string
	ownerConfig     *viper.Viper
)

// OwnerConfigEnv carries an explicit owner config path (devx --config) to
// child devx processes: session create run by the web server or TUI, and
// devx agy started in a session pane.
const OwnerConfigEnv = "DEVX_OWNER_CONFIG"

// SetOwnerConfigPath overrides the owner config file (devx --config) and
// exports it so child devx processes read the same file.
func SetOwnerConfigPath(path string) {
	ownerConfigMu.Lock()
	defer ownerConfigMu.Unlock()
	ownerConfigPath = path
	ownerConfig = nil
	if path != "" {
		if abs, err := filepath.Abs(path); err == nil {
			path = abs
		}
		_ = os.Setenv(OwnerConfigEnv, path)
	} else {
		_ = os.Unsetenv(OwnerConfigEnv)
	}
}

// OwnerConfig returns the owner's config file loaded on its own (cached).
// A missing or unreadable file yields an empty config.
func OwnerConfig() *viper.Viper {
	ownerConfigMu.Lock()
	defer ownerConfigMu.Unlock()
	if ownerConfig == nil {
		ownerConfig = readOwnerConfig()
	}
	return ownerConfig
}

// ReadOwnerConfig is OwnerConfig read from disk now, for a setting that a
// running server must obey as soon as it changes.
func ReadOwnerConfig() *viper.Viper {
	ownerConfigMu.Lock()
	defer ownerConfigMu.Unlock()
	return readOwnerConfig()
}

func readOwnerConfig() *viper.Viper {
	v := viper.New()
	path := ownerConfigPath
	if path == "" {
		path = os.Getenv(OwnerConfigEnv)
	}
	if path == "" {
		if home, err := os.UserHomeDir(); err == nil {
			path = filepath.Join(home, ".config", "devx", "config.yaml")
		}
	}
	if path != "" {
		v.SetConfigFile(path)
		_ = v.ReadInConfig()
	}
	return v
}

// Agents returns the built-in agents merged with any `agents:` entries from
// the owner's config file, keyed by name.
func Agents() map[string]Agent {
	out := make(map[string]Agent, len(builtinAgents))
	for name, agent := range builtinAgents {
		agent.Name = name
		out[name] = agent
	}
	var configured map[string]Agent
	if err := OwnerConfig().UnmarshalKey("agents", &configured); err == nil {
		for name, agent := range configured {
			name = strings.ToLower(strings.TrimSpace(name))
			if !validAgentName(name) {
				continue
			}
			merged := out[name]
			if agent.Label != "" {
				merged.Label = agent.Label
			}
			if agent.Command != "" {
				merged.Command = agent.Command
			}
			if agent.YoloCommand != "" {
				merged.YoloCommand = agent.YoloCommand
			}
			if merged.Command == "" {
				continue
			}
			if merged.Label == "" {
				merged.Label = name
			}
			merged.Name = name
			out[name] = merged
		}
	}
	return out
}

// SortedAgents returns Agents ordered with the built-ins first in a fixed
// order, then configured agents alphabetically.
func SortedAgents() []Agent {
	all := Agents()
	order := []string{"pi", "agy", "agy-chat", "codex", "claude"}
	out := make([]Agent, 0, len(all))
	seen := map[string]bool{}
	for _, name := range order {
		if agent, ok := all[name]; ok {
			out = append(out, agent)
			seen[name] = true
		}
	}
	var rest []string
	for name := range all {
		if !seen[name] {
			rest = append(rest, name)
		}
	}
	sort.Strings(rest)
	for _, name := range rest {
		out = append(out, all[name])
	}
	return out
}

// ResolveAgentName picks the session agent: an explicit choice, then the
// DEVX_DEFAULT_AGENT environment variable, then the project config's
// default_agent, then the owner config's default_agent, then pi. The owner
// value is read from the owner file, not shared viper, which may hold the
// default_agent of whatever project devx was started in.
func ResolveAgentName(explicit, projectDefault string) string {
	for _, name := range []string{explicit, os.Getenv("DEVX_DEFAULT_AGENT"), projectDefault, OwnerConfig().GetString("default_agent")} {
		if name = strings.ToLower(strings.TrimSpace(name)); name != "" {
			return name
		}
	}
	return DefaultAgentName
}

// AgentCommand returns the command for name, with permission prompts
// disabled when yolo is set.
func AgentCommand(name string, yolo bool) (Agent, string, error) {
	agent, ok := Agents()[name]
	if !ok {
		return Agent{}, "", fmt.Errorf("unknown agent %q (available: %s)", name, strings.Join(AgentNames(), ", "))
	}
	if !yolo {
		return agent, agent.Command, nil
	}
	if agent.YoloCommand == "" {
		return Agent{}, "", fmt.Errorf("agent %q has no command without permission prompts", name)
	}
	return agent, agent.YoloCommand, nil
}

// AgentNames lists the available agent names in display order.
func AgentNames() []string {
	agents := SortedAgents()
	names := make([]string, len(agents))
	for i, agent := range agents {
		names[i] = agent.Name
	}
	return names
}
