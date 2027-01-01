package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"github.com/jfox85/devx/agy"
	"github.com/jfox85/devx/caddy"
	"github.com/jfox85/devx/config"
	"github.com/jfox85/devx/session"
	"github.com/jfox85/devx/target"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

var (
	fePortFlag            int
	apiPortFlag           int
	noTmuxFlag            bool
	projectFlag           string
	reuseFlag             bool
	newBranchOnlyFlag     bool
	createDisplayNameFlag string
	targetFlag            string
	imageFlag             string
	agentFlag             string
	agentYoloFlag         bool
	modelFlag             string
	effortFlag            string
	skipRouteSyncFlag     bool
)

func expandUserPath(path string) string {
	if path == "" || path[0] != '~' {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	return filepath.Join(home, path[1:])
}

func trustedGatepostRuntimeConfig() target.GatepostRuntimeConfig {
	cfg := target.GatepostRuntimeConfig{}
	if cfgFile != "" {
		cfg.Root = expandUserPath(viper.GetString("gatepost.root"))
		cfg.LogsCommand = viper.GetString("gatepost.logs_command")
		cfg.ProviderBootstrapCommand = viper.GetString("gatepost.provider_bootstrap_command")
		cfg.AuthHome = expandUserPath(viper.GetString("gatepost.auth_home"))
		cfg.RequiredProviders = viper.GetString("gatepost.required_providers")
		return cfg
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return cfg
	}
	global := viper.New()
	global.SetConfigFile(filepath.Join(home, ".config", "devx", "config.yaml"))
	if err := global.ReadInConfig(); err != nil {
		return cfg
	}
	cfg.Root = expandUserPath(global.GetString("gatepost.root"))
	cfg.LogsCommand = global.GetString("gatepost.logs_command")
	cfg.ProviderBootstrapCommand = global.GetString("gatepost.provider_bootstrap_command")
	cfg.AuthHome = expandUserPath(global.GetString("gatepost.auth_home"))
	cfg.RequiredProviders = global.GetString("gatepost.required_providers")
	return cfg
}

var sessionCreateCmd = &cobra.Command{
	Use:   "create <name>",
	Short: "Create a new development session",
	Long:  `Create a new development session with a Git worktree.`,
	Args:  cobra.ExactArgs(1),
	RunE:  runSessionCreate,
}

func init() {
	sessionCmd.AddCommand(sessionCreateCmd)
	sessionCreateCmd.Flags().BoolVar(&detachFlag, "detach", false, "Detach existing worktree if it exists")
	sessionCreateCmd.Flags().BoolVar(&reuseFlag, "reuse", false, "Reuse existing worktree if it exists at the expected path")
	sessionCreateCmd.Flags().BoolVar(&newBranchOnlyFlag, "new-branch-only", false, "Fail if a branch (local or on origin) or worktree with this name already exists, instead of reusing it")
	sessionCreateCmd.Flags().IntVar(&fePortFlag, "fe-port", 0, "Frontend port (auto-allocated if not specified)")
	sessionCreateCmd.Flags().IntVar(&apiPortFlag, "api-port", 0, "API port (auto-allocated if not specified)")
	sessionCreateCmd.Flags().BoolVar(&noTmuxFlag, "no-tmux", false, "Skip launching tmux session")
	sessionCreateCmd.Flags().StringVarP(&projectFlag, "project", "p", "", "Project alias (defaults to current directory's project)")
	sessionCreateCmd.Flags().StringVar(&createDisplayNameFlag, "display-name", "", "Display name for the session")
	sessionCreateCmd.Flags().StringVar(&targetFlag, "target", "", "Execution target: host, docker, or gatepost (default from config)")
	sessionCreateCmd.Flags().StringVar(&imageFlag, "image", "", "Docker image for container sessions")
	sessionCreateCmd.Flags().StringVar(&agentFlag, "agent", "", "Coding agent for the session's agent pane: "+strings.Join(config.AgentNames(), ", ")+" or a configured agent (default from config, else pi)")
	sessionCreateCmd.Flags().StringVar(&modelFlag, "model", "", "Model to start with: provider/model for Pi, or a model from 'agy models' for agy and agy-chat (default: the agent's own default)")
	sessionCreateCmd.Flags().StringVar(&effortFlag, "effort", "", "Effort to start with, for Pi with --model: off, minimal, low, medium, high, xhigh or max, as far as the model supports it (default: Pi's own default)")
	sessionCreateCmd.Flags().BoolVar(&agentYoloFlag, "yolo", false, "Run the agent without permission prompts (agy, codex, claude)")
	sessionCreateCmd.Flags().BoolVar(&skipRouteSyncFlag, "skip-route-sync", false, "Skip synchronous Caddy/Cloudflare route sync (caller syncs asynchronously)")
	_ = sessionCreateCmd.Flags().MarkHidden("skip-route-sync")
}

func runSessionCreate(cmd *cobra.Command, args []string) error {
	name := args[0]

	// Validate session name to prevent shell injection, argument injection, and
	// path traversal. Names are used as git branch names, tmux targets, and
	// path components under .worktrees/.
	if !session.IsValidSessionName(name) {
		return fmt.Errorf("invalid session name %q: must start with a letter or digit, contain only letters/digits/dots/underscores/hyphens/slashes, and must not contain '..' or empty path segments", name)
	}

	if newBranchOnlyFlag && (detachFlag || reuseFlag) {
		return fmt.Errorf("--new-branch-only cannot be combined with --reuse or --detach")
	}

	// Validate --display-name early (before side effects)
	if createDisplayNameFlag != "" && !session.IsValidDisplayName(createDisplayNameFlag) {
		return fmt.Errorf("display name too long (max %d characters)", session.MaxDisplayNameLen)
	}

	// Resolve target type: flag > project config > global config > "host"
	targetType := targetFlag
	if targetType == "" {
		targetType = viper.GetString("target")
	}
	if targetType == "" {
		targetType = "host"
	}

	// Validate target type early
	if _, err := target.Resolve(targetType); err != nil {
		return err
	}

	// Validate an explicit agent early; config defaults are validated once the
	// project config is loaded.
	if agentFlag != "" {
		if _, _, err := config.AgentCommand(strings.ToLower(agentFlag), agentYoloFlag); err != nil {
			return err
		}
	}

	// Load project registry
	registry, err := config.LoadProjectRegistry()
	if err != nil {
		return fmt.Errorf("failed to load project registry: %w", err)
	}

	// Determine project to use
	var project *config.Project
	var projectAlias string
	var projectPath string

	if projectFlag != "" {
		// Use specified project
		project, err = registry.GetProject(projectFlag)
		if err != nil {
			return fmt.Errorf("project '%s' not found", projectFlag)
		}
		projectAlias = projectFlag
		projectPath = project.Path
	} else {
		// Try to find project for current directory
		cwd, err := os.Getwd()
		if err != nil {
			return fmt.Errorf("failed to get current directory: %w", err)
		}

		// Check if current directory is within a registered project
		if alias, proj := registry.FindProjectForDir(cwd); proj != nil {
			project = proj
			projectAlias = alias
			projectPath = proj.Path
		}

		// If no project found, use current directory as a standalone project
		if project == nil {
			projectPath = cwd
			// Verify we're in a git repository
			if !isGitRepo(cwd) {
				return fmt.Errorf("not in a git repository. Use 'devx project add' to register this project first")
			}
		}
	}

	// Load existing sessions
	store, err := session.LoadSessions()
	if err != nil {
		return fmt.Errorf("failed to load sessions: %w", err)
	}

	// Check if session already exists in metadata
	existingSession, sessionExists := store.GetSession(name)
	if sessionExists && existingSession.IsLocalOnly() {
		// A managed local-only session must never be converted into (or
		// recreated as) a normal session with ports, routes and template
		// windows. Manage it with `devx agent ...`; remove it with
		// `devx session rm`.
		return fmt.Errorf("session '%s' is a local-only managed agent session; --reuse/--detach are not supported for it", name)
	}
	if sessionExists && !detachFlag && !reuseFlag {
		return fmt.Errorf("session '%s' already exists in metadata. Use --reuse to reuse it or --detach to recreate", name)
	}

	// An existing session keeps its conversation's model. Say so now, before a
	// reuse can replace the session's record.
	if (modelFlag != "" || effortFlag != "") && reuseFlag && sessionExists {
		fmt.Printf("Note: --model and --effort apply to new sessions only; ignored for '%s'\n", name)
		modelFlag, effortFlag = "", ""
	}

	if project != nil && project.NoWorktree {
		return createNoWorktreeSession(name, projectAlias, project, store, targetFlag, modelFlag)
	}
	if sessionExists && existingSession.IsNoWorktree() {
		return fmt.Errorf("session '%s' is a no-worktree session of project '%s'; remove it first with 'devx session rm %s'", name, existingSession.ProjectAlias, name)
	}

	// Check Docker availability before any side effects. No-worktree
	// sessions, handled above, always run on the host.
	if targetType == "docker" || targetType == "gatepost" {
		if err := target.CheckAvailable(); err != nil {
			return err
		}
	}

	if project != nil && !insideGitRepo(projectPath) {
		return fmt.Errorf("project '%s' (%s) is not a git repository. If its sessions should run in the folder itself, run: devx project set %s no-worktree true", projectAlias, projectPath, projectAlias)
	}

	// If reuse flag is set and session exists, verify the worktree is still valid
	if reuseFlag && sessionExists {
		// Check if the worktree still exists
		worktreeExists, err := session.WorktreeExists(projectPath, existingSession.Path)
		if err != nil {
			return fmt.Errorf("failed to check worktree existence: %w", err)
		}

		if worktreeExists {
			// If the effective or persisted target is gatepost but no runtime is
			// running, remove stale metadata and fall through to full creation so
			// Docker/networks/secrets are set up properly. The worktree is kept.
			expectsGatepost := targetType == "gatepost" || existingSession.Target.Type == "gatepost"
			needsGatepost := expectsGatepost && !target.IsRunning(existingSession.Target)
			if needsGatepost {
				fmt.Printf("Session '%s' exists but has no container — recreating Gatepost runtime\n", name)
				if err := store.RemoveSession(name); err != nil {
					fmt.Printf("Warning: could not remove stale session metadata: %v\n", err)
				}
				// Fall through to full creation.
			} else {
				fmt.Printf("Reusing existing session '%s' at %s\n", name, existingSession.Path)
				if !noTmuxFlag {
					launchExistingSessionTmux(name, existingSession)
				}
				return nil
			}
		}
		// Worktree doesn't exist, continue with creation
		fmt.Printf("Session metadata exists but worktree is missing, recreating...\n")
	}

	// Load configuration to get port names
	// Try project-specific config first
	cfg, err := config.GetProjectConfig(projectPath)
	if err != nil {
		return fmt.Errorf("failed to load project config: %w", err)
	}

	// Fall back to global config if no project config
	if cfg == nil {
		cfg, err = config.LoadConfig()
		if err != nil {
			return fmt.Errorf("failed to load config: %w", err)
		}
	}

	// If no explicit --target flag, let project config override the global
	// default. This mirrors config.ResolveProjectTarget (the canonical rule);
	// kept inline here because cfg is already loaded and we additionally
	// validate. Keep both in sync.
	if targetFlag == "" && cfg.Target != "" {
		targetType = cfg.Target
		if _, err := target.Resolve(targetType); err != nil {
			return fmt.Errorf("invalid target in project config: %w", err)
		}
	}

	agentName := config.ResolveAgentName(agentFlag, cfg.DefaultAgent)
	agent, agentCommand, err := config.AgentCommand(agentName, agentYoloFlag)
	if err != nil {
		return err
	}

	startModel, err := resolveAgentModel(agentName, modelFlag)
	if err != nil {
		return err
	}
	if startModel != "" {
		// Only DevX's own wrappers pass the model on.
		if agy.IsAgent(agentName) {
			// Containers run agy itself, without the wrapper.
			if targetType != "" && targetType != "host" {
				return fmt.Errorf("--model works for Antigravity in host sessions only, not %s", targetType)
			}
		}
		if err := passesModelOn(agentName, agentCommand); err != nil {
			return err
		}
	}
	startEffort, err := resolveStartEffort(agentName, startModel, effortFlag)
	if err != nil {
		return err
	}

	// Unless the owner turned auto-pull off, a new branch starts from origin's default branch, so
	// leftovers in the project folder can neither block nor affect it.
	var baseRef string
	var wtOpts session.WorktreeOptions
	if project != nil && project.StartsFromOrigin() {
		fmt.Println("Getting the latest changes from origin...")
		baseRes := session.PrepareSessionBaseWithFreshness(projectPath, project.DefaultBranch, session.DefaultFetchFreshness)
		baseRef = baseRes.Base
		wtOpts = session.WorktreeOptions{
			SkipFetch:      baseRes.FetchAttempted,
			FetchSucceeded: baseRes.FetchSucceeded,
		}
		for _, warning := range baseRes.Warnings {
			fmt.Printf("Warning: %s\n", warning)
		}
	}
	if err := session.HideDevxFiles(projectPath); err != nil {
		fmt.Printf("Warning: could not hide DevX's own files from git: %v\n", err)
	}

	// Allocate or validate ports
	var portAllocation *session.PortAllocation

	if fePortFlag != 0 || apiPortFlag != 0 {
		// Legacy flag support - validate provided ports
		if fePortFlag == 0 || apiPortFlag == 0 {
			return fmt.Errorf("both --fe-port and --api-port must be specified together")
		}
		if err := session.ValidatePort(fePortFlag); err != nil {
			return fmt.Errorf("invalid frontend port: %w", err)
		}
		if err := session.ValidatePort(apiPortFlag); err != nil {
			return fmt.Errorf("invalid API port: %w", err)
		}
		if fePortFlag == apiPortFlag {
			return fmt.Errorf("frontend and API ports must be different")
		}

		// Create port allocation with legacy values mapped to service names
		portAllocation = &session.PortAllocation{
			Ports: map[string]int{
				"ui":  fePortFlag,
				"api": apiPortFlag,
			},
		}
	} else {
		// Auto-allocate ports based on config
		portAllocation, err = session.AllocatePorts(cfg.Ports)
		if err != nil {
			return fmt.Errorf("failed to allocate ports: %w", err)
		}
	}

	// Create the worktree (or adopt an existing one if the branch is already
	// checked out). A name nobody typed (the web UI derives it from the
	// prompt) must instead be new, and is refused if anything has it.
	var worktreePath string
	if newBranchOnlyFlag {
		worktreePath, err = session.CreateNewWorktreeWithOptions(projectPath, name, baseRef, wtOpts)
	} else {
		worktreePath, err = session.CreateWorktreeWithOptions(projectPath, name, detachFlag, baseRef, wtOpts)
	}
	if err != nil {
		return err
	}
	if err := session.CopyBootstrapFiles(projectPath, worktreePath, cfg.BootstrapFiles); err != nil {
		return fmt.Errorf("failed to copy bootstrap files: %w", err)
	}

	// Build hostname map for environment variables and metadata before writing
	// sessions.json so all initial fields land in a single atomic write.
	hostnames := make(map[string]string)
	for serviceName := range portAllocation.Ports {
		hostname := caddy.BuildHostname(name, serviceName, projectAlias)
		if hostname == "" {
			continue
		}
		hostnames[serviceName] = hostname
	}

	// Add session to metadata with project, agent, display name, and route
	// information in one locked atomic write.
	// Get the branch name for the session
	branchName := name // Default to session name
	gitCmd := exec.Command("git", "branch", "--show-current")
	gitCmd.Dir = worktreePath
	if output, err := gitCmd.Output(); err == nil {
		branchName = strings.TrimSpace(string(output))
	}

	if err := store.AddSessionWithSetup(name, branchName, worktreePath, portAllocation.Ports, projectAlias, projectPath, func(s *session.Session) {
		s.Agent = agentName
		s.AgentYolo = agentYoloFlag
		s.StartModel = startModel
		s.StartEffort = startEffort
		if createDisplayNameFlag != "" {
			s.DisplayName = createDisplayNameFlag
		}
		if len(hostnames) > 0 {
			s.Routes = hostnames
		}
	}); err != nil {
		return fmt.Errorf("failed to save session metadata: %w", err)
	}

	// Build external hostnames if CF tunnel is configured
	externalHostnames := make(map[string]string)
	if domain := viper.GetString("external_domain"); domain != "" {
		for serviceName := range portAllocation.Ports {
			h := caddy.BuildExternalHostname(name, serviceName, projectAlias, domain)
			if h != "" {
				externalHostnames[serviceName] = h
			}
		}
	}

	// Generate .envrc file
	envData := session.EnvrcData{
		Ports:          portAllocation.Ports,
		Routes:         hostnames,
		ExternalRoutes: externalHostnames,
		Name:           name,
	}
	if err := session.GenerateEnvrc(worktreePath, envData); err != nil {
		return fmt.Errorf("failed to generate .envrc: %w", err)
	}

	// Generate tmuxp config
	// For Docker sessions, use /workspace as the path inside the container.
	// The file is written to the host worktree (mounted at /workspace).
	tmuxpPath := worktreePath
	if targetType == "docker" || targetType == "gatepost" {
		tmuxpPath = "/workspace"
	}
	tmuxpData := session.TmuxpData{
		Name:           name,
		Path:           tmuxpPath,
		Ports:          portAllocation.Ports,
		Routes:         hostnames,
		ExternalRoutes: externalHostnames,
		AgentName:      agentName,
		AgentLabel:     agent.Label,
		AgentCommand:   agentCommand,
	}
	if err := session.GenerateTmuxpConfig(worktreePath, tmuxpData, projectPath); err != nil {
		return fmt.Errorf("failed to generate tmuxp config: %w", err)
	}

	// Start the target (container for docker, no-op for host)
	tgt, _ := target.Resolve(targetType) // already validated above
	ctx := context.Background()

	// For container targets: ensure the image exists, start the container(s)
	var targetMeta session.TargetMeta
	if targetType == "docker" || targetType == "gatepost" {
		dockerImage := imageFlag
		if targetType == "gatepost" {
			if dockerImage == "" {
				dockerImage = viper.GetString("gatepost.agent_image")
			}
			if dockerImage == "" {
				dockerImage = "gatepost-pi-agent:latest"
			}
		} else {
			if dockerImage == "" {
				dockerImage = viper.GetString("docker.image")
			}
			if dockerImage == "" {
				dockerImage = "devx-session-base:latest"
			}
		}
		if targetType == "docker" && dockerImage == "devx-session-base:latest" && !target.ImageExists(dockerImage) {
			return fmt.Errorf("devx-session-base image not found. Build it first:\n  docker build -t devx-session-base:latest docker/")
		}

		// Build env map for the container
		containerEnv := make(map[string]string)
		for svc, port := range portAllocation.Ports {
			containerEnv[session.ServiceEnvPrefix(svc)+"_PORT"] = fmt.Sprintf("%d", port)
		}
		for svc, hostname := range hostnames {
			containerEnv[session.ServiceEnvPrefix(svc)+"_HOST"] = session.LocalRouteURL(hostname)
		}
		containerEnv["SESSION_NAME"] = name

		gatepostConfig := target.GatepostRuntimeConfig{}
		if targetType == "gatepost" {
			gatepostConfig = trustedGatepostRuntimeConfig()
		}

		result, err := tgt.Start(ctx, target.StartOpts{
			SessionName:  name,
			WorktreePath: worktreePath,
			HostPorts:    portAllocation.Ports,
			Image:        dockerImage,
			Env:          containerEnv,
			Labels: map[string]string{
				"devx.session": name,
				"devx.project": projectAlias,
			},
			Security:       target.DefaultSecurityOpts(),
			GatepostConfig: gatepostConfig,
		})
		if err != nil {
			return fmt.Errorf("failed to start docker target: %w", err)
		}

		targetMeta = result.Meta

		// Save target metadata
		if err := store.UpdateSession(name, func(s *session.Session) {
			s.Target = targetMeta
		}); err != nil {
			fmt.Printf("Warning: failed to save target metadata: %v\n", err)
		}

		fmt.Printf("Started target runtime '%s'\n", target.RuntimeName(targetMeta))
		if targetMeta.Gatepost.Enabled && targetMeta.Gatepost.LogsURL != "" {
			fmt.Printf("Gatepost Logs: open DevX web and use /api/gatepost/logs?session=%s\n", name)
		}
	}

	// Sync all Caddy & Cloudflare routes in parallel, unless the caller
	// (e.g. `devx web`) handles route sync asynchronously so tmux/agent can
	// start immediately.
	if !skipRouteSyncFlag {
		var syncWG sync.WaitGroup
		var caddyErr, cfErr error
		syncWG.Add(2)
		go func() {
			defer syncWG.Done()
			caddyErr = syncAllCaddyRoutesWith(store, registry)
		}()
		go func() {
			defer syncWG.Done()
			cfErr = syncAllCloudflareRoutesWith(store, registry)
		}()
		syncWG.Wait()
		if caddyErr != nil {
			fmt.Printf("Warning: %v\n", caddyErr)
		}
		if cfErr != nil {
			fmt.Printf("Warning: Cloudflare sync failed: %v\n", cfErr)
		}
	}

	fmt.Printf("Created session '%s' at %s\n", name, worktreePath)
	if len(portAllocation.Ports) > 0 {
		fmt.Printf("Allocated ports:")
		for serviceName, port := range portAllocation.Ports {
			fmt.Printf(" %s_PORT=%d", session.ServiceEnvPrefix(serviceName), port)
		}
		fmt.Printf("\n")
	}

	if !noTmuxFlag {
		createdSession, exists := store.GetSession(name)
		if !exists {
			createdSession = &session.Session{Name: name, Path: worktreePath, Target: targetMeta}
		}
		launchCreatedSessionTmux(name, createdSession)
	}

	return nil
}

func launchExistingSessionTmux(name string, sess *session.Session) {
	launchSessionTmuxHandoff(name, sess, "exists")
}

func launchCreatedSessionTmux(name string, sess *session.Session) {
	launchSessionTmuxHandoff(name, sess, "created")
}

func launchSessionTmuxHandoff(name string, sess *session.Session, state string) {
	if session.IsTmuxRunning() {
		if sess.IsContainerized() {
			if err := target.EnsureTmuxSession(name, sess); err != nil {
				fmt.Printf("Warning: Failed to launch target tmux session: %v\n", err)
			}
		}
		fmt.Printf("Note: Already inside tmux. Session %s but not attached.\n", state)
		fmt.Printf("To attach: devx session attach %s\n", name)
		return
	}
	store, err := session.LoadSessions()
	if err != nil {
		fmt.Printf("Warning: Failed to load sessions before tmux handoff: %v\n", err)
		return
	}
	fmt.Printf("Opening tmux session...\n")
	if err := readyAttach(store, name, sess); err != nil {
		fmt.Printf("Warning: Failed to open tmux session: %v\n", err)
		fmt.Printf("Run 'devx check' for dependency installation instructions.\n")
		fmt.Printf("After resolving the terminal error: devx session attach %s\n", name)
		fmt.Printf("The worktree is ready at %s; you can use it without tmux.\n", sess.Path)
		fmt.Printf("For future worktree-only sessions: devx session create <name> --no-tmux\n")
	}
}

// insideGitRepo asks git, so a folder inside a repository and a bare
// repository count too. If git cannot be run, the create reports that itself.
func insideGitRepo(path string) bool {
	err := exec.Command("git", "-C", path, "rev-parse", "--git-dir").Run()
	var exit *exec.ExitError
	return !errors.As(err, &exit)
}

func isGitRepo(path string) bool {
	gitPath := filepath.Join(path, ".git")
	info, err := os.Stat(gitPath)
	if err != nil {
		return false
	}
	return info.IsDir() || info.Mode().IsRegular() // .git can be a directory or a file (in worktrees)
}
