package piagent

import (
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/jfox85/devx/agy"
	"github.com/jfox85/devx/pichat"
)

// Harnesses a managed task can run in. The names match DevX's agent names.
const (
	HarnessPi  = "pi"
	HarnessAgy = "agy-chat"
)

// agyEfforts is the order in which a model named without an effort level
// ("gemini-4-neon") is matched to one agy offers ("gemini-4-neon-high").
var agyEfforts = []string{"high", "medium", "low", "xhigh"}

// Route is the harness and canonical model a request runs on.
type Route struct {
	Agent string
	Model string // "" = the harness's own default
	// Note tells the caller when this is not literally what it asked for.
	Note string
}

// HarnessError reports a harness that cannot run the request. Nothing was
// started or queued.
type HarnessError struct {
	Agent     string
	Model     string
	Reason    string // "unknown_agent" or "model_needs_other_agent"
	UseAgent  string
	UseModels []string
}

func (e *HarnessError) Error() string {
	if e.Reason == "unknown_agent" {
		return fmt.Sprintf("agent %q is not available over MCP; use %q or %q, or omit agent to have it chosen from the model. Nothing was started or queued", e.Agent, HarnessPi, HarnessAgy)
	}
	msg := fmt.Sprintf("model %q does not run in agent %q; use agent %q. Nothing was started or queued", e.Model, e.Agent, e.UseAgent)
	if len(e.UseModels) > 0 {
		msg += "; matching models: " + strings.Join(e.UseModels, ", ")
	}
	return msg
}

// IsGeminiModel reports a Gemini model under any provider's name for it.
// Gemini runs through Antigravity's own login, never through a Pi provider.
func IsGeminiModel(ref string) bool { return strings.Contains(strings.ToLower(ref), "gemini") }

func harnessOrPi(harness string) string {
	if harness == "" {
		return HarnessPi
	}
	return harness
}

// HarnessInfo describes one harness and the models it offers.
type HarnessInfo struct {
	Agent  string   `json:"agent"`
	Label  string   `json:"label"`
	UseFor string   `json:"use_for"`
	Models []string `json:"models"`
	Error  string   `json:"error,omitempty"`
}

// Harnesses lists what can be started. One harness failing to list its
// models does not hide the other.
func (m *Manager) Harnesses() []HarnessInfo {
	out := []HarnessInfo{
		{Agent: HarnessPi, Label: "Pi", UseFor: "Claude, GPT and every other model except Gemini; the default"},
		{Agent: HarnessAgy, Label: "Antigravity", UseFor: "all Gemini models, and the other models listed here under agy/"},
	}
	for i, list := range []func() ([]string, error){m.PiModels, m.AgyModels} {
		models, err := list()
		if err != nil {
			out[i].Error = Redact(err.Error())
		}
		out[i].Models = append([]string{}, models...)
	}
	return out
}

func normalizeHarness(agent string) (string, error) {
	switch a := strings.ToLower(strings.TrimSpace(agent)); a {
	case "", HarnessPi, HarnessAgy:
		return a, nil
	case "agy":
		// The agy terminal UI cannot take a queued prompt; its Chat can.
		return HarnessAgy, nil
	}
	return "", &HarnessError{Agent: agent, Reason: "unknown_agent"}
}

// RouteModel picks the harness for a request and validates the model there.
// Gemini and "agy/..." models run in Antigravity, everything else in Pi.
func (m *Manager) RouteModel(agent, requested string) (Route, error) {
	harness, err := normalizeHarness(agent)
	if err != nil {
		return Route{}, err
	}
	requested = strings.TrimSpace(requested)
	if requested == "" {
		if harness == "" {
			harness = HarnessPi
		}
		return Route{Agent: harness}, nil
	}
	if err := checkModelSyntax(requested); err != nil {
		return Route{}, err
	}
	needsAgy := agy.ModelID(requested) != "" || IsGeminiModel(requested)
	if harness == HarnessPi && needsAgy {
		e := &HarnessError{Agent: harness, Model: requested, Reason: "model_needs_other_agent", UseAgent: HarnessAgy}
		if refs, err := m.AgyModels(); err == nil {
			if ref, err := resolveAgyRef(requested, refs); err == nil {
				e.UseModels = []string{ref}
			}
		}
		return Route{}, e
	}
	if needsAgy || harness == HarnessAgy {
		refs, err := m.AgyModels()
		if err != nil {
			return Route{}, err
		}
		ref, err := resolveAgyRef(requested, refs)
		if err != nil {
			return Route{}, err
		}
		r := Route{Agent: HarnessAgy, Model: ref}
		if !strings.EqualFold(ref, requested) && !strings.EqualFold(agy.ModelID(ref), requested) {
			r.Note = fmt.Sprintf("%s runs in Antigravity as %s", requested, ref)
		}
		return r, nil
	}
	valid, err := m.PiModels()
	if err != nil {
		return Route{}, err
	}
	ref, err := resolveModelRef(requested, valid)
	if err != nil {
		return Route{}, err
	}
	return Route{Agent: HarnessPi, Model: ref}, nil
}

// PiModels are the models offered for Pi over MCP: all it lists but Gemini.
func (m *Manager) PiModels() ([]string, error) {
	all, err := m.AvailableModels()
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(all))
	for _, ref := range all {
		if !IsGeminiModel(ref) {
			out = append(out, ref)
		}
	}
	return out, nil
}

// AgyModels are the "agy/<id>" models of the signed-in Antigravity account.
func (m *Manager) AgyModels() ([]string, error) {
	list := m.listAgyModels
	if list == nil {
		list = agy.Models
	}
	models, err := list()
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(models))
	for _, model := range models {
		out = append(out, model.Ref())
	}
	return out, nil
}

// resolveAgyRef matches a model under agy's or another provider's name. A
// name without an effort level gets the first of agyEfforts that exists.
func resolveAgyRef(requested string, valid []string) (string, error) {
	id := requested[strings.LastIndex(requested, "/")+1:]
	names := []string{id}
	for _, effort := range agyEfforts {
		names = append(names, id+"-"+effort)
	}
	for _, name := range names {
		for _, ref := range valid {
			if strings.EqualFold(agy.ModelID(ref), name) {
				return ref, nil
			}
		}
	}
	return "", &ModelError{Requested: requested, Agent: HarnessAgy, Reason: "unknown_or_unavailable", Suggestions: suggestModels(requested, valid), Valid: valid}
}

// agyArgv is the command for an Antigravity agent's pane: DevX's agy chat
// bridge, hosting the same managed-agent bridge Pi loads.
func (m *Manager) agyArgv(a *Agent, bridgePath string) ([]string, error) {
	node, err := exec.LookPath("node")
	if err != nil {
		return nil, fmt.Errorf("Antigravity agents need Node.js (node) on PATH")
	}
	name := m.Config.AgyCommand
	if name == "" {
		name = agy.Command()
	}
	bin, err := exec.LookPath(name)
	if err != nil {
		return nil, fmt.Errorf("Antigravity CLI not found: %w", err)
	}
	// The pane starts in the worktree, where a relative path is another file.
	if bin, err = filepath.Abs(bin); err != nil {
		return nil, err
	}
	if err := pichat.IgnoreRuntimeFiles(a.Worktree); err != nil {
		return nil, err
	}
	runtime := filepath.Join(m.Store.Root, "agy")
	chat, err := pichat.WriteACPBridge(runtime)
	if err != nil {
		return nil, err
	}
	// The bridge runs only as node's main module, which node names by its
	// real path: started through a symlink it would exit at once.
	if chat, err = filepath.EvalSymlinks(chat); err != nil {
		return nil, err
	}
	argv := []string{node, "--experimental-strip-types", "--no-warnings", chat, "--agy", bin,
		"--agent-bridge", bridgePath, "--model-dir", filepath.Join(runtime, "models")}
	if m.Config.DevxExecutable != "" {
		argv = append(argv, "--devx", m.Config.DevxExecutable)
	}
	for _, arg := range m.Config.AgyArgs {
		argv = append(argv, "--agy-arg", arg)
	}
	// The bridge last reported the conversation it had open: reopen it.
	b, err := m.Store.LoadBridge(a.ID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	if b != nil && piSessionIDRe.MatchString(b.PiSessionID) {
		argv = append(argv, "--conversation", b.PiSessionID)
	}
	return argv, nil
}
