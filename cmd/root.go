/*
Copyright © 2025 NAME HERE <EMAIL ADDRESS>
*/
package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jfox85/devx/config"
	"github.com/jfox85/devx/deps"
	"github.com/jfox85/devx/tui"
	"github.com/jfox85/devx/update"
	"github.com/jfox85/devx/version"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

var cfgFile string

// rootCmd represents the base command when called without any subcommands
var rootCmd = &cobra.Command{
	Use:   "devx",
	Short: "A macOS development environment manager",
	Long: `devx is a CLI tool for managing local development environments on macOS.
It integrates with Caddy, tmuxp, and other tools to streamline project setup and management.`,
}

// Execute adds all child commands to the root command and sets flags appropriately.
// This is called by main.main(). It only needs to happen once to the rootCmd.
func Execute() {
	err := rootCmd.Execute()
	if err != nil {
		os.Exit(1)
	}
}

func init() {
	cobra.OnInitialize(initConfig, checkForUpdatesBackground)

	// Here you will define your flags and configuration settings.
	// Cobra supports persistent flags, which, if defined here,
	// will be global for your application.

	rootCmd.PersistentFlags().StringVar(&cfgFile, "config", "", "config file (default is $HOME/.config/devx/config.yaml)")

	// Add version flag to root command
	rootCmd.Flags().BoolP("version", "v", false, "Show version information")

	// Override the default behavior to handle --version/-v
	rootCmd.RunE = func(cmd *cobra.Command, args []string) error {
		if versionFlag, _ := cmd.Flags().GetBool("version"); versionFlag {
			fmt.Println(version.Get().String())
			return nil
		}

		// Original TUI behavior
		if len(args) == 0 {
			checkDependenciesQuiet()
			go ensureCloudflaredRunning()
			return runTUI()
		}

		return nil
	}
}

// initConfig reads in config file and ENV variables if set.
func initConfig() {
	if cfgFile != "" {
		// Use config file from the flag.
		viper.SetConfigFile(cfgFile)
		config.SetOwnerConfigPath(cfgFile)
	} else {
		// Check for project-level config first, then fall back to global config
		projectConfigDir := config.FindProjectConfigDir()
		if projectConfigDir != "" {
			viper.AddConfigPath(projectConfigDir)
		}

		// Also add global config path as fallback
		home, err := os.UserHomeDir()
		cobra.CheckErr(err)
		globalConfigPath := home + "/.config/devx"
		viper.AddConfigPath(globalConfigPath)

		viper.SetConfigType("yaml")
		viper.SetConfigName("config")
	}

	viper.SetEnvPrefix("DEVX")
	viper.AutomaticEnv() // read in environment variables that match

	// Set default values
	viper.SetDefault("basedomain", "localhost")
	viper.SetDefault("caddy_api", "http://localhost:2019")
	viper.SetDefault("tmuxp_template", config.GetGlobalTmuxTemplatePath())
	viper.SetDefault("ports", []string{"ui", "api"})
	viper.SetDefault("editor", "")
	viper.SetDefault("bootstrap_files", []string{})
	viper.SetDefault("cleanup_command", "")
	viper.SetDefault("auto_check_updates", true)
	viper.SetDefault("update_check_interval", "24h")
	viper.SetDefault("external_domain", "")
	viper.SetDefault("cloudflare_tunnel_id", "")
	viper.SetDefault("cloudflare_tunnel_config", "~/.cloudflared/config.yaml")
	viper.SetDefault("web_secret_token", "")
	viper.SetDefault("web_port", 7777)
	viper.SetDefault("web_bind", "127.0.0.1")
	// Comma-separated CIDRs of reverse-proxy peers whose X-Forwarded-* headers
	// are trusted, in addition to the loopback default. Needed when the proxy
	// reaches devx web over a non-loopback path (e.g. Docker port publishing).
	viper.SetDefault("web_trusted_proxies", "")
	viper.SetDefault("web_autostart", false)
	viper.SetDefault("artifact_trigger_key", "Ctrl+Space")
	viper.SetDefault("agent_responder.enabled", false)
	viper.SetDefault("agent_responder.mode", "approval")
	viper.SetDefault("agent_responder.command", "pi")
	viper.SetDefault("agent_responder.args", []string{"--print", "--no-session", "@{{.PromptFile}}"})
	viper.SetDefault("agent_responder.timeout", "5m")
	viper.SetDefault("agent_responder.read_only", true)
	// Provider usage widget: reads Claude/Codex allowances from a Redline service
	// on this host. Enabled by default because the no-Redline failure mode is one
	// dim line in the UI, not an error.
	viper.SetDefault("usage.enabled", true)
	viper.SetDefault("usage.poll_interval", "30s")
	viper.SetDefault("usage.redline.url", "http://127.0.0.1:7436")
	viper.SetDefault("usage.redline.token_file", "")
	viper.SetDefault("usage.redline.allow_remote", false)

	// Read primary config (project-level if found, otherwise global)
	_ = viper.ReadInConfig()

	// If a project-level config was loaded, also pull in the global config so
	// machine-wide settings (external_domain, web_secret_token, etc.) are
	// available even when running from inside a project directory.
	// Global values are registered as defaults so project settings take
	// precedence: defaults → global → project → env vars.
	if cfgFile == "" {
		home, err := os.UserHomeDir()
		if err == nil {
			globalCfg := viper.New()
			globalCfg.SetConfigFile(filepath.Join(home, ".config", "devx", "config.yaml"))
			if err := globalCfg.ReadInConfig(); err == nil {
				for key, val := range globalCfg.AllSettings() {
					viper.SetDefault(key, val)
				}
			}
		}
	}
}

// checkForUpdatesBackground performs a background update check
func checkForUpdatesBackground() {
	// Skip if auto-update checking is disabled, or for stdio protocol
	// servers whose stdout must carry only protocol messages.
	if !viper.GetBool("auto_check_updates") || isStdioServerInvocation(os.Args[1:]) || isReadOnlyInvocation(os.Args[1:]) {
		return
	}

	// Parse the update check interval
	intervalStr := viper.GetString("update_check_interval")
	interval, err := time.ParseDuration(intervalStr)
	if err != nil {
		interval = 24 * time.Hour // Default to 24 hours
	}

	// Run in background to avoid blocking startup
	go func() {
		info, checked, err := update.CheckForUpdatesWithCache(interval)
		if err != nil || !checked || info == nil {
			return
		}

		// Only show notification if update is available
		if info.Available {
			shouldNotify, _ := update.ShouldNotifyUser(info)
			if shouldNotify {
				// Print notification message
				fmt.Fprintf(os.Stderr, "\n💡 devx %s is available (currently %s). Run 'devx update' to upgrade.\n\n",
					info.LatestVersion, info.CurrentVersion)

				// Mark as notified so we don't spam on every command
				if err := update.MarkUpdateNotified(info.LatestVersion); err != nil {
					// Log but don't fail - this is not critical
					fmt.Fprintf(os.Stderr, "Warning: failed to save notification state: %v\n", err)
				}
			}
		}
	}()
}

// runTUI launches the terminal user interface
func runTUI() error {
	return tui.Run()
}

// checkDependenciesQuiet performs a quick check and shows warnings for missing dependencies
func checkDependenciesQuiet() {
	results := deps.CheckAllDependencies()

	var missingRequired []string
	var missingOptional []string

	for _, result := range results {
		if !result.Available {
			if result.Dependency.Required {
				missingRequired = append(missingRequired, result.Dependency.Name)
			} else {
				missingOptional = append(missingOptional, result.Dependency.Name)
			}
		}
	}

	// Check configured editor
	if editorResult := deps.CheckConfiguredEditor(); editorResult != nil && !editorResult.Available {
		missingOptional = append(missingOptional, "Editor")
	}

	// Show warnings if needed
	if len(missingRequired) > 0 {
		fmt.Printf("⚠️  Warning: Missing required dependencies: %s\n", strings.Join(missingRequired, ", "))
		fmt.Printf("   Run 'devx check' for installation instructions.\n\n")
	}

	if len(missingOptional) > 0 {
		fmt.Printf("ℹ️  Note: Missing optional dependencies: %s\n", strings.Join(missingOptional, ", "))
		fmt.Printf("   Run 'devx check' for more details.\n\n")
	}
}

// isReadOnlyInvocation reports whether args run a command that promises to
// write nothing (the `devx session instances` and `devx session markers` dry
// runs review records before any write), so the background update check,
// which writes its state file, is skipped.
func isReadOnlyInvocation(args []string) bool {
	pos := positionalArgs(args)
	if len(pos) < 2 || pos[0] != "session" || (pos[1] != "instances" && pos[1] != "markers") {
		return false
	}
	for _, a := range args {
		if a == "--apply" || a == "--rollback" || strings.HasPrefix(a, "--apply=") || strings.HasPrefix(a, "--rollback=") {
			return false
		}
	}
	return true
}

func positionalArgs(args []string) []string {
	var pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--config" {
			i++
			continue
		}
		if strings.HasPrefix(a, "-") {
			continue
		}
		pos = append(pos, a)
	}
	return pos
}

// isStdioServerInvocation reports whether args run a stdio protocol server
// (`devx [global flags] mcp pi`), which must not print anything to stdout
// outside the protocol stream.
func isStdioServerInvocation(args []string) bool {
	var pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--config" {
			i++
			continue
		}
		if strings.HasPrefix(a, "-") {
			continue
		}
		pos = append(pos, a)
	}
	return len(pos) >= 2 && pos[0] == "mcp" && pos[1] == "pi"
}
