package pichat

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
)

//go:embed acp-bridge.mjs
var acpBridgeSource []byte

// HandoffExitCode is the acp-bridge exit status that asks `devx agy chat` to
// hand the conversation to the agy terminal UI.
const HandoffExitCode = 10

// WriteACPBridge installs the Antigravity chat bridge in dir (outside the
// worktree, so repository files cannot replace the code DevX runs) under a
// content-addressed name, and returns its path.
func WriteACPBridge(dir string) (string, error) {
	if err := privateDirectory(dir); err != nil {
		return "", err
	}
	sum := sha256.Sum256(acpBridgeSource)
	path := filepath.Join(dir, "acp-bridge-"+hex.EncodeToString(sum[:8])+".mjs")
	if existing, err := checkRuntimeFile(path); err == nil && string(existing) == string(acpBridgeSource) {
		return path, nil
	}
	if err := atomicRuntimeFile(path, acpBridgeSource, false); err != nil {
		return "", fmt.Errorf("write agy chat bridge: %w", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return "", err
	}
	return path, nil
}
