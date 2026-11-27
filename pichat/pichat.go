package pichat

import _ "embed"

//go:embed container-proxy.mjs
var containerProxySource []byte

// ContainerSources returns the compiled resources installed into an opted-in
// container worktree. Neither resource contains runtime credentials.
func ContainerSources() (map[string][]byte, error) {
	bridge, err := source.ReadFile("bridge.mjs")
	if err != nil {
		return nil, err
	}
	return map[string][]byte{"bridge-container.mjs": bridge, "container-proxy.mjs": append([]byte(nil), containerProxySource...)}, nil
}
