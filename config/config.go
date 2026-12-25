package config

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/viper"
)

type Config struct {
	Target                 string               `mapstructure:"target"`
	DefaultAgent           string               `mapstructure:"default_agent"`
	BaseDomain             string               `mapstructure:"basedomain"`
	CaddyAPI               string               `mapstructure:"caddy_api"`
	TmuxpTemplate          string               `mapstructure:"tmuxp_template"`
	Ports                  []string             `mapstructure:"ports"`
	BootstrapFiles         []string             `mapstructure:"bootstrap_files"`
	ExternalDomain         string               `mapstructure:"external_domain"`
	CloudflareTunnelID     string               `mapstructure:"cloudflare_tunnel_id"`
	CloudflareTunnelConfig string               `mapstructure:"cloudflare_tunnel_config"`
	WebSecretToken         string               `mapstructure:"web_secret_token"`
	WebPort                int                  `mapstructure:"web_port"`
	WebAutostart           bool                 `mapstructure:"web_autostart"`
	ArtifactTriggerKey     string               `mapstructure:"artifact_trigger_key"`
	AgentResponder         AgentResponderConfig `mapstructure:"agent_responder"`
	Usage                  UsageConfig          `mapstructure:"usage"`
	Gatepost               struct {
		Root                     string `mapstructure:"root"`
		AgentImage               string `mapstructure:"agent_image"`
		LogsCommand              string `mapstructure:"logs_command"`
		ProviderBootstrapCommand string `mapstructure:"provider_bootstrap_command"`
		AuthHome                 string `mapstructure:"auth_home"`
		RequiredProviders        string `mapstructure:"required_providers"`
	} `mapstructure:"gatepost"`
}

type AgentResponderConfig struct {
	Enabled  bool     `mapstructure:"enabled"`
	Mode     string   `mapstructure:"mode"`
	Command  string   `mapstructure:"command"`
	Args     []string `mapstructure:"args"`
	Timeout  string   `mapstructure:"timeout"`
	ReadOnly bool     `mapstructure:"read_only"`
}

// UsageConfig configures the provider usage widget, which reads Claude/Codex
// allowances from a Redline service on this host.
type UsageConfig struct {
	Enabled      bool   `mapstructure:"enabled"`
	PollInterval string `mapstructure:"poll_interval"`
	Redline      struct {
		URL       string `mapstructure:"url"`
		TokenFile string `mapstructure:"token_file"`
		// AllowRemote permits a non-loopback Redline URL, which puts the API
		// token on the network and so must be opted into explicitly.
		AllowRemote bool `mapstructure:"allow_remote"`
	} `mapstructure:"redline"`
}

func LoadConfig() (*Config, error) {
	var cfg Config
	err := viper.Unmarshal(&cfg)
	if err != nil {
		return nil, fmt.Errorf("unable to decode config: %w", err)
	}

	// Expand ~ in tmuxp_template path
	if cfg.TmuxpTemplate != "" && cfg.TmuxpTemplate[0] == '~' {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		cfg.TmuxpTemplate = filepath.Join(home, cfg.TmuxpTemplate[1:])
	}

	// Expand ~ in gatepost.root path
	if cfg.Gatepost.Root != "" && cfg.Gatepost.Root[0] == '~' {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		cfg.Gatepost.Root = filepath.Join(home, cfg.Gatepost.Root[1:])
	}

	// Expand ~ in gatepost.auth_home path
	if cfg.Gatepost.AuthHome != "" && cfg.Gatepost.AuthHome[0] == '~' {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		cfg.Gatepost.AuthHome = filepath.Join(home, cfg.Gatepost.AuthHome[1:])
	}

	// Expand ~ in cloudflare_tunnel_config path
	if cfg.CloudflareTunnelConfig != "" && cfg.CloudflareTunnelConfig[0] == '~' {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		cfg.CloudflareTunnelConfig = filepath.Join(home, cfg.CloudflareTunnelConfig[1:])
	}

	return &cfg, nil
}

func SaveConfig(cfg *Config) error {
	// Ensure config directory exists. Use os.UserHomeDir (USERPROFILE on
	// Windows) to match the read side in discovery.go; $HOME is usually unset on
	// Windows, which made this a relative ".config/devx" under the CWD.
	home, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("failed to resolve home directory: %w", err)
	}
	configPath := filepath.Join(home, ".config", "devx")
	if err := os.MkdirAll(configPath, 0755); err != nil {
		return fmt.Errorf("failed to create config directory: %w", err)
	}

	// Set the values in viper
	viper.Set("basedomain", cfg.BaseDomain)
	viper.Set("caddy_api", cfg.CaddyAPI)
	viper.Set("tmuxp_template", cfg.TmuxpTemplate)
	viper.Set("external_domain", cfg.ExternalDomain)
	viper.Set("cloudflare_tunnel_id", cfg.CloudflareTunnelID)
	viper.Set("cloudflare_tunnel_config", cfg.CloudflareTunnelConfig)
	viper.Set("web_secret_token", cfg.WebSecretToken)
	viper.Set("web_port", cfg.WebPort)
	viper.Set("web_autostart", cfg.WebAutostart)
	viper.Set("artifact_trigger_key", cfg.ArtifactTriggerKey)
	viper.Set("agent_responder.enabled", cfg.AgentResponder.Enabled)
	viper.Set("agent_responder.mode", cfg.AgentResponder.Mode)
	viper.Set("agent_responder.command", cfg.AgentResponder.Command)
	viper.Set("agent_responder.args", cfg.AgentResponder.Args)
	viper.Set("agent_responder.timeout", cfg.AgentResponder.Timeout)
	viper.Set("agent_responder.read_only", cfg.AgentResponder.ReadOnly)
	viper.Set("usage.enabled", cfg.Usage.Enabled)
	viper.Set("usage.poll_interval", cfg.Usage.PollInterval)
	viper.Set("usage.redline.url", cfg.Usage.Redline.URL)
	viper.Set("usage.redline.token_file", cfg.Usage.Redline.TokenFile)
	viper.Set("usage.redline.allow_remote", cfg.Usage.Redline.AllowRemote)
	viper.Set("gatepost.root", cfg.Gatepost.Root)
	viper.Set("gatepost.agent_image", cfg.Gatepost.AgentImage)
	viper.Set("gatepost.logs_command", cfg.Gatepost.LogsCommand)
	viper.Set("gatepost.provider_bootstrap_command", cfg.Gatepost.ProviderBootstrapCommand)
	viper.Set("gatepost.auth_home", cfg.Gatepost.AuthHome)
	viper.Set("gatepost.required_providers", cfg.Gatepost.RequiredProviders)

	// Write the config file
	configFile := filepath.Join(configPath, "config.yaml")
	return viper.WriteConfigAs(configFile)
}

func GetConfigValue(key string) interface{} {
	return viper.Get(key)
}

func SetConfigValue(key string, value interface{}) error {
	viper.Set(key, value)
	return viper.WriteConfig()
}
