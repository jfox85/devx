package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/viper"
)

// Project represents a registered project in devx
type Project struct {
	Name          string `json:"name"`
	Path          string `json:"path"`
	Description   string `json:"description,omitempty"`
	DefaultBranch string `json:"default_branch,omitempty"`
	// AutoPullOnCreate is the owner's choice for StartsFromOrigin; nil means
	// they never made one.
	AutoPullOnCreate *bool `json:"auto_pull_on_create,omitempty"`
	// NoWorktree makes sessions of this project run directly in the project
	// directory (shared by all its sessions) instead of a new git worktree.
	// The directory does not need to be a git repository.
	NoWorktree bool `json:"no_worktree,omitempty"`
}

// StartsFromOrigin reports whether new sessions start from the latest default
// branch on origin, which they do unless the owner turned that off.
func (p *Project) StartsFromOrigin() bool {
	return !p.NoWorktree && (p.AutoPullOnCreate == nil || *p.AutoPullOnCreate)
}

// ProjectBootstrapFiles lists the files copied from the project folder into
// new sessions: the project's own setting, else the global one.
func ProjectBootstrapFiles(projectPath string) ([]string, error) {
	cfg, err := GetProjectConfig(projectPath)
	if err != nil {
		return nil, err
	}
	if cfg != nil && cfg.BootstrapFiles != nil {
		return cfg.BootstrapFiles, nil
	}
	return viper.GetStringSlice("bootstrap_files"), nil
}

// FindProjectForDir returns the registered project that contains dir: the
// one with the longest path equal to dir or an ancestor of it. A no-worktree
// project only matches its own directory, never its descendants, so
// registering a catch-all directory such as ~/projects does not capture the
// unregistered repositories inside it.
func (r *ProjectRegistry) FindProjectForDir(dir string) (string, *Project) {
	dir = filepath.Clean(dir)
	bestAlias, bestLen := "", -1
	var best *Project
	for alias, p := range r.Projects {
		if p == nil || p.Path == "" {
			continue
		}
		root := filepath.Clean(p.Path)
		match := dir == root
		if !match && !p.NoWorktree {
			match = strings.HasPrefix(dir, root+string(filepath.Separator)) || root == string(filepath.Separator)
		}
		if match && (len(root) > bestLen || (len(root) == bestLen && alias < bestAlias)) {
			bestAlias, bestLen, best = alias, len(root), p
		}
	}
	return bestAlias, best
}

// ProjectRegistry manages multiple projects
type ProjectRegistry struct {
	Projects map[string]*Project `json:"projects"`
}

// LoadProjectRegistry loads the project registry from the projects.json file
func LoadProjectRegistry() (*ProjectRegistry, error) {
	registryPath := GetProjectRegistryPath()

	// Create config directory if it doesn't exist
	dir := filepath.Dir(registryPath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, fmt.Errorf("failed to create config directory: %w", err)
	}

	// If file doesn't exist, return empty registry
	if _, err := os.Stat(registryPath); os.IsNotExist(err) {
		return &ProjectRegistry{Projects: make(map[string]*Project)}, nil
	}

	data, err := os.ReadFile(registryPath)
	if err != nil {
		return nil, fmt.Errorf("failed to read projects file: %w", err)
	}

	var registry ProjectRegistry
	if err := json.Unmarshal(data, &registry); err != nil {
		return nil, fmt.Errorf("failed to parse projects file: %w", err)
	}

	if registry.Projects == nil {
		registry.Projects = make(map[string]*Project)
	}

	return &registry, nil
}

// Save saves the project registry to disk
func (r *ProjectRegistry) Save() error {
	registryPath := GetProjectRegistryPath()

	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal projects: %w", err)
	}

	if err := os.WriteFile(registryPath, data, 0644); err != nil {
		return fmt.Errorf("failed to write projects file: %w", err)
	}

	return nil
}

// AddProject adds a new project to the registry
func (r *ProjectRegistry) AddProject(alias string, project *Project) error {
	if r.Projects == nil {
		r.Projects = make(map[string]*Project)
	}

	// Validate project path exists
	if _, err := os.Stat(project.Path); err != nil {
		return fmt.Errorf("project path does not exist: %w", err)
	}

	// Make path absolute
	absPath, err := filepath.Abs(project.Path)
	if err != nil {
		return fmt.Errorf("failed to resolve project path: %w", err)
	}
	project.Path = absPath

	r.Projects[alias] = project
	return r.Save()
}

// RemoveProject removes a project from the registry
func (r *ProjectRegistry) RemoveProject(alias string) error {
	if _, exists := r.Projects[alias]; !exists {
		return fmt.Errorf("project '%s' not found", alias)
	}

	delete(r.Projects, alias)
	return r.Save()
}

// GetProject retrieves a project by alias
func (r *ProjectRegistry) GetProject(alias string) (*Project, error) {
	project, exists := r.Projects[alias]
	if !exists {
		return nil, fmt.Errorf("project '%s' not found", alias)
	}
	return project, nil
}

// GetProjectRegistryPath returns the path to the projects.json file
func GetProjectRegistryPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}

	return filepath.Join(home, ".config", "devx", "projects.json")
}

// FindProjectByPath searches for a project by its path
func (r *ProjectRegistry) FindProjectByPath(path string) (string, *Project, error) {
	absPath, err := filepath.Abs(path)
	if err != nil {
		return "", nil, err
	}

	for alias, project := range r.Projects {
		if project.Path == absPath {
			return alias, project, nil
		}
	}

	return "", nil, nil
}

// GetProjectConfigDir returns the .devx directory path for a project
func GetProjectConfigDir(projectPath string) string {
	return filepath.Join(projectPath, ".devx")
}

// GetProjectConfig loads the config for a specific project
func GetProjectConfig(projectPath string) (*Config, error) {
	configPath := filepath.Join(GetProjectConfigDir(projectPath), "config.yaml")

	// Check if project config exists
	if _, err := os.Stat(configPath); os.IsNotExist(err) {
		// Return nil to indicate no project-specific config
		return nil, nil
	}

	// Load the project-specific config
	v := viper.New()
	v.SetConfigFile(configPath)

	if err := v.ReadInConfig(); err != nil {
		return nil, fmt.Errorf("failed to read project config: %w", err)
	}

	var cfg Config
	if err := v.Unmarshal(&cfg); err != nil {
		return nil, fmt.Errorf("failed to unmarshal project config: %w", err)
	}

	return &cfg, nil
}

// ResolveProjectTarget returns the effective default session target for a
// project: the project's .devx/config.yaml "target" if set, otherwise the
// provided global default, otherwise "host". It is the canonical statement of
// the project-or-global target precedence used by the web new-session form
// (web/api.go).
//
// cmd/session_create.go applies the same precedence inline rather than calling
// this helper: it already holds the loaded *Config (so it avoids a second
// config read), layers the --target flag on top, and validates via
// target.Resolve. The two implementations must stay in agreement; this helper
// is the reference. It deliberately performs no flag handling and no target
// validation, so callers that need either must do it themselves.
func ResolveProjectTarget(projectPath, globalTarget string) string {
	target := globalTarget
	if target == "" {
		target = "host"
	}
	if projectPath != "" {
		if cfg, err := GetProjectConfig(projectPath); err == nil && cfg != nil && cfg.Target != "" {
			target = cfg.Target
		}
	}
	return target
}

// ConfiguredTmuxTemplate resolves the selected project's custom template.
// A CLI launched from a different project's directory may have loaded that
// project's .devx/config.yaml into Viper. Never use its template by accident.
func ConfiguredTmuxTemplate(projectPath string) (string, error) {
	path := os.Getenv("DEVX_TMUXP_TEMPLATE")
	if path == "" && projectPath != "" {
		cfg, err := GetProjectConfig(projectPath)
		if err != nil {
			return "", err
		}
		if cfg != nil {
			path = cfg.TmuxpTemplate
		}
	}
	if path == "" {
		active := filepath.Dir(viper.ConfigFileUsed())
		if filepath.Base(active) == ".devx" && active != GetProjectConfigDir(projectPath) {
			global := viper.New()
			global.SetConfigFile(filepath.Join(filepath.Dir(GetGlobalTmuxTemplatePath()), "config.yaml"))
			if err := global.ReadInConfig(); err != nil && !os.IsNotExist(err) {
				return "", err
			}
			path = global.GetString("tmuxp_template")
		} else {
			path = viper.GetString("tmuxp_template")
		}
	}
	if strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, path[2:]), nil
	}
	if path != "" && !filepath.IsAbs(path) {
		if projectPath == "" {
			return "", fmt.Errorf("relative tmuxp_template requires a project path")
		}
		return filepath.Join(projectPath, path), nil
	}
	return path, nil
}
