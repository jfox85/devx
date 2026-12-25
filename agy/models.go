package agy

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/jfox85/devx/config"
)

// ModelProvider prefixes agy's model ids in DevX ("agy/claude-opus-5-5-high"),
// so they never look like one of Pi's provider/model names.
const ModelProvider = "agy"

const (
	modelsTTL     = time.Minute
	modelsTimeout = 20 * time.Second
)

// Model is one model the signed-in agy account can use.
type Model struct {
	ID   string
	Name string
}

// Ref is the model's DevX name, "agy/<id>".
func (m Model) Ref() string { return ModelProvider + "/" + m.ID }

// ModelsError means agy's models could not be listed, so a requested model
// could not be checked.
type ModelsError struct{ Err error }

func (e *ModelsError) Error() string {
	return fmt.Sprintf("could not list Antigravity's models: %v", e.Err)
}
func (e *ModelsError) Unwrap() error { return e.Err }

// IsAgent reports whether a DevX agent name runs agy.
func IsAgent(name string) bool { return name == "agy" || name == "agy-chat" }

// ModelID returns the id in an "agy/<id>" name, or "" for anything else.
func ModelID(ref string) string {
	id, ok := strings.CutPrefix(ref, ModelProvider+"/")
	if !ok {
		return ""
	}
	return id
}

// Command is the agy executable, from the owner's config only: a project's
// .devx/config.yaml must not choose what DevX runs.
func Command() string {
	if bin := config.OwnerConfig().GetString("agy.command"); bin != "" {
		return bin
	}
	return "agy"
}

var modelCache struct {
	sync.Mutex
	bin    string
	at     time.Time
	models []Model
}

// Models lists the models of the signed-in agy account, in agy's own order.
// A successful listing is cached briefly; failures are not.
func Models() ([]Model, error) {
	bin := Command()
	modelCache.Lock()
	defer modelCache.Unlock()
	if modelCache.bin == bin && modelCache.models != nil && time.Since(modelCache.at) < modelsTTL {
		return modelCache.models, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), modelsTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "models")
	cmd.Dir = os.TempDir()
	cmd.WaitDelay = time.Second
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		return nil, &ModelsError{Err: err}
	}
	models := parseModels(stdout.String())
	if len(models) == 0 {
		return nil, &ModelsError{Err: errors.New("agy listed none; is it signed in?")}
	}
	modelCache.bin, modelCache.models, modelCache.at = bin, models, time.Now()
	return models, nil
}

// parseModels reads `agy models`: one "<id>\t<name>" row per model. Other
// lines, such as "Fetching available models...", are skipped.
func parseModels(out string) []Model {
	var models []Model
	for _, line := range strings.Split(out, "\n") {
		id, name, ok := strings.Cut(strings.TrimSpace(line), "\t")
		id, name = strings.TrimSpace(id), strings.TrimSpace(name)
		if !ok || id == "" || strings.ContainsAny(id, " /") {
			continue
		}
		if name == "" {
			name = id
		}
		models = append(models, Model{ID: id, Name: name})
	}
	return models
}

// ResolveModel checks a model, given as "agy/<id>" or a bare id, against what
// the account offers and returns its "agy/<id>" name.
func ResolveModel(requested string) (string, error) {
	models, err := Models()
	if err != nil {
		return "", err
	}
	return matchModel(models, requested)
}

func matchModel(models []Model, requested string) (string, error) {
	id := strings.TrimPrefix(strings.TrimSpace(requested), ModelProvider+"/")
	ids := make([]string, 0, len(models))
	for _, m := range models {
		if strings.EqualFold(m.ID, id) {
			return m.Ref(), nil
		}
		ids = append(ids, m.ID)
	}
	return "", fmt.Errorf("model %q is not one Antigravity offers; use one of: %s", requested, strings.Join(ids, ", "))
}
