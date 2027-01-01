package session

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

type EnvrcData struct {
	Ports          map[string]int    // service name -> port number
	Routes         map[string]string // service name -> local hostname (*.localhost)
	ExternalRoutes map[string]string // service name -> external hostname (*.domain.com), if CF configured
	Name           string
}

// LocalRouteURL turns a Caddy hostname into the URL exported to a session.
func LocalRouteURL(route string) string {
	return routeURL(route, "http://")
}

func routeURL(route, prefix string) string {
	lower := strings.ToLower(route)
	if route == "" || strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		return route
	}
	return prefix + route
}

// GenerateEnvrc creates an .envrc file in the worktree directory
func GenerateEnvrc(worktreePath string, data EnvrcData) error {
	// Generate the .envrc content dynamically
	var lines []string

	// Add ports in sorted order for consistent output
	var serviceNames []string
	for name := range data.Ports {
		serviceNames = append(serviceNames, name)
	}
	sort.Strings(serviceNames)

	for _, serviceName := range serviceNames {
		port := data.Ports[serviceName]
		// Convert service name to PORT environment variable (e.g., "ui" -> "UI_PORT")
		portVar := ServiceEnvPrefix(serviceName) + "_PORT"
		lines = append(lines, fmt.Sprintf("export %s=%d", portVar, port))
	}

	// Add hostname environment variables if routes exist
	if len(data.Routes) > 0 {
		lines = append(lines, "")
		lines = append(lines, "# HTTP hostnames")

		// Sort route names for consistent output
		var routeNames []string
		for name := range data.Routes {
			routeNames = append(routeNames, name)
		}
		sort.Strings(routeNames)

		for _, serviceName := range routeNames {
			hostname := data.Routes[serviceName]
			// Convert service name to HOST environment variable
			// e.g., "ui" -> "UI_HOST", "auth-service" -> "AUTH_SERVICE_HOST"
			hostVar := ServiceEnvPrefix(serviceName) + "_HOST"
			lines = append(lines, fmt.Sprintf("export %s=%s", hostVar, LocalRouteURL(hostname)))
		}
	}

	// Add external hostname variables if CF tunnel is configured
	if len(data.ExternalRoutes) > 0 {
		lines = append(lines, "")
		lines = append(lines, "# External hostnames (Cloudflare tunnel)")

		var extRouteNames []string
		for name := range data.ExternalRoutes {
			extRouteNames = append(extRouteNames, name)
		}
		sort.Strings(extRouteNames)

		for _, serviceName := range extRouteNames {
			hostname := data.ExternalRoutes[serviceName]
			hostVar := ServiceEnvPrefix(serviceName) + "_EXTERNAL_HOST"
			lines = append(lines, fmt.Sprintf("export %s=%s", hostVar, routeURL(hostname, "https://")))
		}
	}

	// Add session name
	lines = append(lines, "")
	lines = append(lines, fmt.Sprintf("export SESSION_NAME=%s", data.Name))

	content := strings.Join(lines, "\n") + "\n"

	envrcPath := filepath.Join(worktreePath, ".envrc")
	if err := os.WriteFile(envrcPath, []byte(content), 0644); err != nil {
		return fmt.Errorf("failed to write .envrc file: %w", err)
	}

	// Run direnv allow if direnv is available. A failure does not fail the
	// session, but the owner has to know the variables will not load.
	if err := runDirenvAllow(worktreePath); err != nil {
		fmt.Print(direnvAllowWarning(worktreePath, err))
	}

	return nil
}

// errDirenvMissing reports that direnv is not installed (or not on PATH).
var errDirenvMissing = errors.New("direnv not found in PATH")

// direnvAllowWarning explains what a failed 'direnv allow' costs the session
// and how to recover, since the session is still created without it.
func direnvAllowWarning(worktreePath string, err error) string {
	const effect = "the session's ports and hostnames in .envrc will not load into its shells"
	if errors.Is(err, errDirenvMissing) {
		return fmt.Sprintf("Warning: direnv was not found in PATH, so %s.\n"+
			"  Install direnv (macOS: brew install direnv) and add its hook to your shell, then run 'direnv allow' in %s.\n"+
			"  Until then, run 'source .envrc' in that directory to load them by hand.\n",
			effect, worktreePath)
	}
	return fmt.Sprintf("Warning: 'direnv allow' failed in %s, so %s until it succeeds:\n"+
		"  %s\n"+
		"  Fix the problem above and run 'direnv allow' in that directory, or run 'source .envrc' there to load them by hand.\n",
		worktreePath, effect, strings.ReplaceAll(strings.TrimSpace(err.Error()), "\n", "\n  "))
}

// runDirenvAllow runs 'direnv allow' in the specified directory
func runDirenvAllow(path string) error {
	// Check if direnv is available
	if _, err := exec.LookPath("direnv"); err != nil {
		return errDirenvMissing
	}

	cmd := exec.Command("direnv", "allow")
	cmd.Dir = path

	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("direnv allow failed: %w\n%s", err, output)
	}

	return nil
}
