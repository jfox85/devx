package web

import (
	"encoding/json"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"

	"github.com/jfox85/devx/agy"
	artifactpkg "github.com/jfox85/devx/artifact"
	"github.com/jfox85/devx/config"
	"github.com/jfox85/devx/internal/managed"
	"github.com/jfox85/devx/piagent"
	"github.com/jfox85/devx/session"
)

// handoffRef names a handoff artifact: the session it is in and its id.
type handoffRef struct {
	Session string `json:"session"`
	ID      string `json:"id"`
}

// linkHandoff records that session started came from a handoff, on both
// sides, and clears the handoff's flag. The session exists by now, so a
// source that is gone or unreadable is only logged.
func (s *Server) linkHandoff(ref *handoffRef, started string) {
	if ref == nil || ref.Session == "" || ref.ID == "" {
		return
	}
	store, err := session.LoadSessions()
	if err != nil {
		log.Printf("handoff %s: %v", ref.ID, err)
		return
	}
	source, ok := store.GetSession(ref.Session)
	if !ok {
		log.Printf("handoff %s: session %q is gone", ref.ID, ref.Session)
		return
	}
	next, err := artifactpkg.MarkHandoffStarted(source, ref.ID, started)
	if err != nil {
		log.Printf("handoff %s: %v", ref.ID, err)
		return
	}
	if err := store.UpdateSession(started, func(n *session.Session) { n.HandoffFrom = ref.Session }); err != nil {
		log.Printf("handoff %s: %v", ref.ID, err)
	}
	if err := session.ResolveHandoffFlag(ref.Session, next); err != nil {
		log.Printf("handoff %s: %v", ref.ID, err)
	}
	s.notifySessionChanged(ref.Session)
}

// piModels is shared so that its short cache covers opening the start box
// and then starting. The command comes from the owner's config only.
var piModels = sync.OnceValue(func() *piagent.Manager {
	owner := config.OwnerConfig()
	return piagent.NewModelCatalog(owner.GetString("pi_mcp.pi_command"), owner.GetStringSlice("pi_mcp.pi_args"))
})

// Test seams.
var (
	resolvePiModel = func(m string) (string, error) { return piModels().ResolveModel(m) }
	listPiModels   = func() ([]string, error) { return piModels().AvailableModels() }

	resolveAgyModel = agy.ResolveModel
	listAgyModels   = agy.Models
)

// checkStartModel replaces model with its full provider/model form, or
// answers the request with an error and reports false. Without an agent it
// fills in the one the project would start, so that the session is created with
// the agent the model was checked against.
func checkStartModel(w http.ResponseWriter, model, agent *string, project string) bool {
	if strings.TrimSpace(*model) == "" {
		*model = ""
		return true
	}
	if *agent == "" {
		*agent = projectAgent(project)
	}
	resolve := resolvePiModel
	switch {
	case agy.IsAgent(*agent):
		resolve = resolveAgyModel
	case *agent != config.DefaultAgentName:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "a model can be chosen for Pi and Antigravity only"})
		return false
	}
	resolved, err := resolve(*model)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": strings.TrimSuffix(err.Error(), ". Pass one of valid_models as provider/model")})
		return false
	}
	*model = resolved
	return true
}

// projectAgent is the agent `devx session create` would pick for project.
func projectAgent(project string) string {
	path, noWorktree := startProjectPath(project)
	if noWorktree {
		return config.DefaultAgentName
	}
	fromProject := ""
	if path != "" {
		if cfg, err := config.GetProjectConfig(path); err == nil && cfg != nil {
			fromProject = cfg.DefaultAgent
		}
	}
	return config.ResolveAgentName("", fromProject)
}

// handleListModels lists the models to offer for a new Pi session: those the
// owner enabled in Pi's settings, or every available one if none are. With
// ?agent=agy (or agy-chat) it lists the agy account's models instead, with
// agy's own names for them, and an error if agy could not list them.
func handleListModels(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, sessionModels(r.URL.Query().Get("agent")))
}
func sessionModels(agent string) managed.Models {
	if agy.IsAgent(agent) {
		refs, names := []string{}, map[string]string{}
		models, err := listAgyModels()
		failed := ""
		if err != nil {
			log.Printf("models: %v", err)
			failed = "Could not list Antigravity's models. Check that agy is signed in on this machine."
		}
		for _, m := range models {
			refs = append(refs, m.Ref())
			names[m.Ref()] = m.Name
		}
		return managed.Models{Models: refs, Names: names, Error: failed}
	}
	models, err := listPiModels()
	if err != nil {
		log.Printf("models: %v", err)
		return managed.Models{Models: []string{}}
	}
	enabled, def := piModelSettings()
	if picked := matchModels(models, enabled); len(picked) > 0 {
		models = picked
	}
	return managed.Models{Models: models, Default: def}
}

// matchModels keeps the models that match any pattern. Like Pi, "*" stops at
// a slash and a pattern may end in a thinking level (":high").
func matchModels(models, patterns []string) []string {
	var out []string
	for _, m := range models {
		for _, p := range patterns {
			base := p
			if i := strings.LastIndex(p, ":"); i > strings.LastIndex(p, "/") {
				base = p[:i]
			}
			if ok, _ := path.Match(strings.ToLower(base), strings.ToLower(m)); ok || strings.EqualFold(p, m) {
				out = append(out, m)
				break
			}
		}
	}
	return out
}

func piModelSettings() (enabled []string, def string) {
	dir := os.Getenv("PI_CODING_AGENT_DIR")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, ""
		}
		dir = filepath.Join(home, ".pi", "agent")
	}
	data, err := os.ReadFile(filepath.Join(dir, "settings.json"))
	if err != nil {
		return nil, ""
	}
	var s struct {
		Provider string   `json:"defaultProvider"`
		Model    string   `json:"defaultModel"`
		Enabled  []string `json:"enabledModels"`
	}
	if json.Unmarshal(data, &s) != nil {
		return nil, ""
	}
	if s.Provider != "" && s.Model != "" {
		def = s.Provider + "/" + s.Model
	}
	return s.Enabled, def
}
