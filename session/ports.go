package session

import (
	"fmt"
	"regexp"
	"strings"

	getport "github.com/jsumners/go-getport"
)

// PortAllocation represents allocated ports with their service names
type PortAllocation struct {
	Ports map[string]int // service name -> port number
}

var validServicePrefix = regexp.MustCompile(`^[A-Z_][A-Z0-9_]*$`)

// ServiceEnvPrefix maps a service name to its shell variable prefix.
func ServiceEnvPrefix(name string) string {
	return strings.ToUpper(strings.ReplaceAll(name, "-", "_"))
}

// AllocatePorts allocates unique ports for the given service names
func AllocatePorts(serviceNames []string) (*PortAllocation, error) {
	if len(serviceNames) == 0 {
		return &PortAllocation{Ports: make(map[string]int)}, nil
	}

	allocation := &PortAllocation{
		Ports: make(map[string]int),
	}

	names := make(map[string]string, len(serviceNames))
	for _, name := range serviceNames {
		prefix := ServiceEnvPrefix(name)
		if !validServicePrefix.MatchString(prefix) {
			return nil, fmt.Errorf("service %q cannot be used as a shell variable", name)
		}
		if previous, ok := names[prefix]; ok && previous != name {
			return nil, fmt.Errorf("services %q and %q both map to %s_PORT", previous, name, prefix)
		}
		names[prefix] = name
	}
	usedPorts := make(map[int]bool)

	for _, serviceName := range serviceNames {
		var port int

		// Try to get a unique port (max 20 attempts)
		for attempts := 0; attempts < 20; attempts++ {
			result, err := getport.GetPort(getport.TCP, "")
			if err != nil {
				return nil, fmt.Errorf("failed to allocate port for %s: %w", serviceName, err)
			}

			port = result.Port
			if !usedPorts[port] {
				break
			}

			if attempts == 19 {
				return nil, fmt.Errorf("failed to allocate unique port for %s after 20 attempts", serviceName)
			}
		}

		allocation.Ports[serviceName] = port
		usedPorts[port] = true
	}

	return allocation, nil
}

// AllocatePortsLegacy allocates two unique ports for frontend and API (backwards compatibility)
func AllocatePortsLegacy() (fePort, apiPort int, err error) {
	allocation, err := AllocatePorts([]string{"ui", "api"})
	if err != nil {
		return 0, 0, err
	}

	return allocation.Ports["ui"], allocation.Ports["api"], nil
}

// ValidatePort checks if a port number is valid
func ValidatePort(port int) error {
	if port < 1 || port > 65535 {
		return fmt.Errorf("port %d is out of valid range (1-65535)", port)
	}
	if port < 1024 {
		return fmt.Errorf("port %d requires root privileges (< 1024)", port)
	}
	return nil
}
