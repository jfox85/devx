package target

import (
	"errors"
	"testing"
)

func TestDockerMissingResource(t *testing.T) {
	for message, want := range map[string]bool{
		"Error response from daemon: No such container: demo":       true,
		"Error response from daemon: network demo not found":        true,
		"Error response from daemon: No such network: demo":         true,
		"exec: docker: executable file not found in PATH":           false,
		"dial unix /var/run/docker.sock: no such file or directory": false,
		"permission denied": false,
	} {
		if got := isDockerNotFound(errors.New(message)); got != want {
			t.Errorf("%q: missing = %t, want %t", message, got, want)
		}
	}
}
