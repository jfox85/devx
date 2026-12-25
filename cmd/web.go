//go:build !windows

package cmd

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/jfox85/devx/pichat"
	"github.com/jfox85/devx/web"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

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

func webPIDPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		home = os.TempDir()
	}
	return filepath.Join(home, ".config", "devx", "web.pid")
}

func runWeb(cmd *cobra.Command, args []string) error {
	token := viper.GetString("web_secret_token")
	port := viper.GetInt("web_port")
	bind := viper.GetString("web_bind")

	if webDaemonFlag {
		// Validate token before daemonizing so errors are caught in foreground
		if token == "" {
			return fmt.Errorf("web_secret_token must be set in config to use devx web")
		}
		return startWebDaemon(port)
	}

	srv, err := web.NewWithBind(token, port, bind, trustedGatepostRuntimeConfig())
	if err != nil {
		return err
	}
	if dir, runtimeErr := pichat.DefaultRuntimeDir(); runtimeErr == nil {
		srv.EnablePiChatRuntimeUpdates(dir)
	}
	// A misconfigured Redline URL (non-loopback without allow_remote) must not
	// stop devx web from starting: log it and serve with usage disabled.
	if err := srv.ConfigureUsage(web.UsageOptionsFromGlobalConfig()); err != nil {
		log.Printf("usage: %v; provider usage disabled", err)
	}

	// The serving process owns the PID file: it is written once the port is
	// bound (so a second devx web that fails to bind never overwrites it) and
	// removed on exit if it still names this process.
	pidPath, pid := webPIDPath(), os.Getpid()
	srv.OnListening = func() {
		if err := writeWebPIDFile(pidPath, pid); err != nil {
			log.Printf("could not write PID file: %v", err)
		}
	}
	defer removeWebPIDFile(pidPath, pid)

	// Foreground mode: handle SIGTERM/SIGINT for graceful shutdown
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() { errCh <- srv.Start() }()

	select {
	case <-ctx.Done():
		fmt.Println("\nShutting down...")
		// Long-lived SSE and terminal streams never go idle, so an unbounded
		// graceful shutdown would never return and the old server would keep
		// the port. Give in-flight requests a few seconds, then exit.
		shutdownCtx, cancel := context.WithTimeout(context.Background(), webShutdownTimeout)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil && !errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		return nil
	case err := <-errCh:
		return err
	}
}

// webShutdownTimeout bounds graceful shutdown before devx web exits anyway.
const webShutdownTimeout = 3 * time.Second

func startWebDaemon(port int) error {
	self, err := os.Executable()
	if err != nil {
		return fmt.Errorf("failed to find executable: %w", err)
	}

	pidPath := webPIDPath()
	if err := os.MkdirAll(filepath.Dir(pidPath), 0o700); err != nil {
		return fmt.Errorf("failed to create web state dir: %w", err)
	}
	if running, _ := findWebServer(pidPath, port); running != 0 {
		return fmt.Errorf("devx web is already running (pid %d, port %d); use devx web stop first", running, port)
	}

	cmd := exec.Command(self, "web")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Stdin = nil
	// Redirect daemon output to a log file so errors are not silently lost.
	logPath := strings.TrimSuffix(pidPath, ".pid") + ".log"
	if lf, err := os.OpenFile(logPath, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600); err == nil {
		cmd.Stdout = lf
		cmd.Stderr = lf
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("failed to start daemon: %w", err)
	}

	pid := cmd.Process.Pid
	exited := make(chan struct{})
	go func() { _ = cmd.Wait(); close(exited) }()

	// Poll the health endpoint to confirm the child is actually listening before
	// writing the PID file and reporting success. This catches immediate failures
	// like port-already-in-use that cmd.Start() cannot detect.
	healthURL := fmt.Sprintf("http://localhost:%d/api/health", port)
	deadline := time.Now().Add(5 * time.Second)
	ready := false
	for time.Now().Before(deadline) {
		resp, err := http.Get(healthURL) //nolint:noctx
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode < 500 {
				ready = true
				break
			}
		}
		// Stop waiting if the child already exited (failed fast).
		select {
		case <-exited:
			return fmt.Errorf("web daemon failed to start (port %d may be in use; see %s)", port, logPath)
		case <-time.After(100 * time.Millisecond):
		}
	}
	if !ready {
		_ = cmd.Process.Kill()
		return fmt.Errorf("web daemon failed to start (port %d may be in use)", port)
	}

	// The child writes the PID file itself once it is listening. Report
	// failure if it exited (another server answered the health check).
	select {
	case <-exited:
		return fmt.Errorf("web daemon exited; is another devx web already running on port %d? (see %s)", port, logPath)
	case <-time.After(300 * time.Millisecond):
	}
	if !processAlive(pid) {
		return fmt.Errorf("web daemon exited; is another devx web already running on port %d? (see %s)", port, logPath)
	}
	fmt.Printf("devx web daemon started (pid %d, port %d)\n", pid, port)
	return nil
}

func runWebStop(cmd *cobra.Command, args []string) error {
	pidPath, port := webPIDPath(), viper.GetInt("web_port")
	pid, stale := findWebServer(pidPath, port)
	if pid == 0 {
		if stale {
			_ = os.Remove(pidPath)
		}
		fmt.Println("devx web is not running")
		return nil
	}
	if stale {
		fmt.Printf("PID file was stale; found devx web on port %d (pid %d)\n", port, pid)
	}
	if err := stopWebServer(pid, webShutdownTimeout+2*time.Second); err != nil {
		return err
	}
	removeWebPIDFile(pidPath, pid)
	if stale {
		_ = os.Remove(pidPath)
	}
	fmt.Printf("devx web stopped (pid %d)\n", pid)
	if webUnderLaunchd() {
		fmt.Println("Note: launchd (com.jfox.devx-web) restarts it automatically.")
	}
	return nil
}

func runWebStatus(cmd *cobra.Command, args []string) error {
	pidPath, port := webPIDPath(), viper.GetInt("web_port")
	pid, stale := findWebServer(pidPath, port)
	switch {
	case pid == 0 && stale:
		fmt.Println("devx web is not running (stale PID file)")
	case pid == 0:
		fmt.Println("devx web is not running")
	case stale:
		fmt.Printf("devx web is running (pid %d, port %d; PID file was stale)\n", pid, port)
	default:
		fmt.Printf("devx web is running (pid %d, port %d)\n", pid, port)
	}
	return nil
}

// webUnderLaunchd reports whether a launchd job named like DevX's web agent
// is loaded, so stop can explain that the server will come back.
func webUnderLaunchd() bool {
	out, err := exec.Command("launchctl", "list").Output()
	return err == nil && strings.Contains(string(out), "devx-web")
}
