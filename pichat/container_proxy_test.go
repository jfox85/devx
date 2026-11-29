package pichat

import (
	"os/exec"
	"testing"
)

func TestContainerProxyProtocol(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node required for container proxy protocol")
	}
	output, err := exec.Command(node, "--test", "container-proxy.test.mjs").CombinedOutput()
	if err != nil {
		t.Fatalf("container proxy: %v\n%s", err, output)
	}
}
