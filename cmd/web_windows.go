//go:build windows

package cmd

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"

	"github.com/jfox85/devx/web"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

func runWeb(cmd *cobra.Command, args []string) error {
	if webDaemonFlag {
		return fmt.Errorf("daemon mode not supported on Windows")
	}

	token := viper.GetString("web_secret_token")
	port := viper.GetInt("web_port")
	bind := viper.GetString("web_bind")

	srv, err := web.NewWithBind(token, port, bind, trustedGatepostRuntimeConfig())
	if err != nil {
		return err
	}
	// A misconfigured Redline URL (non-loopback without allow_remote) must not
	// stop devx web from starting: log it and serve with usage disabled.
	if err := srv.ConfigureUsage(web.UsageOptionsFromGlobalConfig()); err != nil {
		log.Printf("usage: %v; provider usage disabled", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	errCh := make(chan error, 1)
	go func() { errCh <- srv.Start() }()

	select {
	case <-ctx.Done():
		fmt.Println("\nShutting down...")
		return srv.Shutdown(context.Background())
	case err := <-errCh:
		return err
	}
}

func runWebStop(cmd *cobra.Command, args []string) error {
	return fmt.Errorf("web daemon not supported on Windows")
}

func runWebStatus(cmd *cobra.Command, args []string) error {
	fmt.Println("web daemon not supported on Windows")
	return nil
}
