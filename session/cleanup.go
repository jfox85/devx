package session

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/spf13/viper"
)

// prepareCleanupEnvironment creates environment variables for the cleanup command
func prepareCleanupEnvironment(sess *Session) []string {
	// Start with current environment
	env := os.Environ()

	// Add session name
	env = append(env, fmt.Sprintf("SESSION_NAME=%s", sess.Name))

	// Add port variables
	for serviceName, port := range sess.Ports {
		// Convert service name to PORT variable name
		// e.g., "ui" -> "UI_PORT", "auth-service" -> "AUTH_SERVICE_PORT"
		portVar := strings.ToUpper(serviceName)
		portVar = strings.ReplaceAll(portVar, "-", "_") + "_PORT"
		env = append(env, fmt.Sprintf("%s=%d", portVar, port))
	}

	// Add hostname variables from stored routes
	for serviceName, hostname := range sess.Routes {
		hostVar := strings.ToUpper(serviceName)
		hostVar = strings.ReplaceAll(hostVar, "-", "_") + "_HOST"
		env = append(env, fmt.Sprintf("%s=http://%s", hostVar, hostname))
	}

	// Add worktree path
	env = append(env, fmt.Sprintf("WORKTREE_PATH=%s", sess.Path))

	// Add session branch
	env = append(env, fmt.Sprintf("SESSION_BRANCH=%s", sess.Branch))

	return env
}

// RunCleanupCommandForShell executes cleanup command through shell for complex commands
func RunCleanupCommandForShell(sess *Session) error {
	cleanupCmd := viper.GetString("cleanup_command")
	if cleanupCmd == "" {
		return nil // No cleanup command configured
	}

	fmt.Printf("Running cleanup command through shell...\n")

	// Prepare environment variables
	env := prepareCleanupEnvironment(sess)

	// Execute through shell for complex commands with pipes, redirects, etc.
	cmd := exec.Command("sh", "-c", cleanupCmd)
	cmd.Dir = sess.Path
	cmd.Env = env
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	// Set timeout
	timeout := 30 * time.Second

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("failed to start cleanup command: %w", err)
	}

	done := make(chan error, 1)
	go func() {
		done <- cmd.Wait()
	}()

	select {
	case err := <-done:
		if err != nil {
			return fmt.Errorf("cleanup command failed: %w", err)
		}
		fmt.Printf("Cleanup command completed successfully\n")
		return nil
	case <-time.After(timeout):
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		return fmt.Errorf("cleanup command timed out after %v", timeout)
	}
}
