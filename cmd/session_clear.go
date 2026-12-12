package cmd

import (
	"bufio"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/jfox85/devx/session"
	"github.com/spf13/cobra"
)

var sessionClearCmd = &cobra.Command{
	Use:   "clear",
	Short: "Remove all development sessions",
	Long: `Remove the listed sessions, archive retained artifacts, and sync routes.
External worktrees are skipped. Project cleanup scripts are not run.
Failed sessions stay registered for retry. --force only skips confirmation.

WARNING: This cannot be undone!`,
	RunE: runSessionClear,
}

func init() {
	sessionCmd.AddCommand(sessionClearCmd)
	sessionClearCmd.Flags().Bool("force", false, "Skip confirmation without discarding retained artifacts")
}

func runSessionClear(cmd *cobra.Command, args []string) error {
	store, err := session.LoadSessions()
	if err != nil {
		return fmt.Errorf("load sessions: %w", err)
	}
	if len(store.Sessions) == 0 {
		cmd.Println("No sessions to clear.")
		return nil
	}
	names := make([]string, 0, len(store.Sessions))
	for name, sess := range store.Sessions {
		if sess == nil {
			return fmt.Errorf("invalid session record for %q", name)
		}
		names = append(names, name)
	}
	sort.Strings(names)
	cmd.Printf("This will remove %d sessions:\n", len(names))
	for _, name := range names {
		cmd.Printf("  - %s\n", name)
	}
	force, _ := cmd.Flags().GetBool("force")
	if !force {
		cmd.Print("Are you sure? (y/N): ")
		response, err := bufio.NewReader(cmd.InOrStdin()).ReadString('\n')
		if err != nil {
			return fmt.Errorf("read confirmation: %w", err)
		}
		switch strings.ToLower(strings.TrimSpace(response)) {
		case "y", "yes":
		default:
			cmd.Println("Aborted")
			return nil
		}
	}

	var failures []error
	syncRoutes := false
	for _, name := range names {
		expected := store.Sessions[name]
		if expected.InstanceID == "" && expected.CreatedAt.IsZero() {
			failures = append(failures, fmt.Errorf("cannot verify identity of session %q, inspect it individually", name))
			continue
		}
		err := removeSessionByName(name, removeSessionOptions{SkipConfirm: true, Expected: expected, Batch: true})
		if err != nil {
			failures = append(failures, fmt.Errorf("remove %q: %w", name, err))
			continue
		}
		if !expected.IsLocalOnly() {
			syncRoutes = true
		}
	}
	if syncRoutes {
		if err := syncAllCaddyRoutes(); err != nil {
			failures = append(failures, fmt.Errorf("sync Caddy routes: %w", err))
		}
		if err := syncAllCloudflareRoutes(); err != nil {
			failures = append(failures, fmt.Errorf("sync Cloudflare routes: %w", err))
		}
	}
	if len(failures) > 0 {
		return errors.Join(failures...)
	}
	cmd.Printf("Successfully removed all %d sessions.\n", len(names))
	return nil
}
