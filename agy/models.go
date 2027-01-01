package agy

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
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
	modelsDiskTTL = 5 * time.Minute
	modelsRetry   = 5 * time.Second // how long a failure is remembered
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

// listing is one run of `agy models`. Its result may be read once done closes.
type listing struct {
	bin    string
	done   chan struct{}
	at     time.Time
	models []Model
	err    error
}

func (l *listing) expired() bool {
	select {
	case <-l.done:
	default:
		return false // still running; join it
	}
	ttl := modelsTTL
	if l.err != nil {
		ttl = modelsRetry
	}
	return time.Since(l.at) >= ttl
}

var latest struct {
	sync.Mutex
	listing *listing
}

// Models lists the models of the signed-in agy account, in agy's own order.
// Callers share one run of agy, and its result for a short while, so a slow
// or failing agy cannot make requests queue up behind each other.
func Models() ([]Model, error) {
	bin := Command()
	latest.Lock()
	l := latest.listing
	if l == nil || l.bin != bin || l.expired() {
		l = &listing{bin: bin, done: make(chan struct{})}
		latest.listing = l
		go func() {
			defer close(l.done)
			l.models, l.err = listModels(bin)
			l.at = time.Now()
		}()
	}
	latest.Unlock()
	<-l.done
	return l.models, l.err
}

func listModels(bin string) ([]Model, error) {
	// A session runs a relative path from its worktree, which is a different
	// file from the one this would run.
	if strings.ContainsAny(bin, "/\\") && !filepath.IsAbs(bin) {
		return nil, &ModelsError{Err: fmt.Errorf("agy.command %q is a relative path; use an absolute path or a command name on PATH", bin)}
	}
	cachePath := agyModelsCachePath(bin)
	if cached, ok := readAgyModelsDiskCache(cachePath, modelsDiskTTL); ok {
		return cached, nil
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
	writeAgyModelsDiskCache(cachePath, models)
	return models, nil
}

type agyDiskCacheEntry struct {
	UpdatedAt time.Time `json:"updated_at"`
	Models    []Model   `json:"models"`
}

func agyModelsCachePath(bin string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(bin))
	return filepath.Join(home, ".config", "devx", "cache", "agy-models-"+hex.EncodeToString(sum[:8])+".json")
}

func readAgyModelsDiskCache(path string, ttl time.Duration) ([]Model, bool) {
	if path == "" || ttl <= 0 {
		return nil, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	var entry agyDiskCacheEntry
	if json.Unmarshal(data, &entry) != nil || len(entry.Models) == 0 || time.Since(entry.UpdatedAt) >= ttl {
		return nil, false
	}
	return entry.Models, true
}

func writeAgyModelsDiskCache(path string, models []Model) {
	if path == "" || len(models) == 0 {
		return
	}
	data, err := json.Marshal(agyDiskCacheEntry{UpdatedAt: time.Now(), Models: models})
	if err != nil {
		return
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	tmp, err := os.CreateTemp(dir, ".cache-*.tmp")
	if err != nil {
		return
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return
	}
	_ = tmp.Chmod(0o600)
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
	}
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
