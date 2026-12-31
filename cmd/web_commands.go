package cmd

import "github.com/spf13/cobra"

var webDaemonFlag bool

var webCmd = &cobra.Command{
	Use:   "web",
	Short: "Start the devx web interface",
	Long:  `Starts a local HTTP server with a web UI for session management. Requires web_secret_token in config.`,
	RunE:  runWeb,
}

var webStopCmd = &cobra.Command{
	Use:   "stop",
	Short: "Stop the devx web daemon",
	RunE:  runWebStop,
}

var webStatusCmd = &cobra.Command{
	Use:   "status",
	Short: "Show devx web daemon status",
	RunE:  runWebStatus,
}

func init() {
	rootCmd.AddCommand(webCmd)
	webCmd.AddCommand(webStopCmd)
	webCmd.AddCommand(webStatusCmd)
	webCmd.Flags().BoolVar(&webDaemonFlag, "daemon", false, "Run as background daemon")
}
