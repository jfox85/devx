package web

import (
	"github.com/jfox85/devx/target"
	"net"
	"os"
	"path/filepath"
	"testing"
)

func TestPiChatRuntimePublisherDoesNotActivateBeforeBinding(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	dir := t.TempDir()
	srv, err := New("test-runtime-token", listener.Addr().(*net.TCPAddr).Port, target.GatepostRuntimeConfig{})
	if err != nil {
		t.Fatal(err)
	}
	srv.EnablePiChatRuntimeUpdates(dir)
	if err = srv.Start(); err == nil {
		t.Fatal("expected occupied listener rejection")
	}
	if _, err = os.Stat(filepath.Join(dir, "current.json")); !os.IsNotExist(err) {
		t.Fatalf("failed listener published runtime: %v", err)
	}
}
