package pichat

import (
	"os/exec"
	"testing"
)

func TestBridgeProtocol(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is required for Pi extension tests")
	}
	out, err := exec.Command(node, "--test", "bridge.test.mjs", "loader.test.mjs", "subagents.test.mjs", "acp-bridge.test.mjs").CombinedOutput()
	if err != nil {
		t.Fatalf("Pi chat bridge: %v\n%s", err, out)
	}
}
