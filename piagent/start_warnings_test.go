package piagent

import (
	"reflect"
	"testing"
)

// The first response may be lost, so a retry must say the same.
func TestStartKeepsWarningsForReplays(t *testing.T) {
	m, creator := newTestManager(t)
	creator.warnings = []string{"could not fetch from origin"}
	req := StartRequest{Project: "proj", SessionName: "s", Prompt: "p", IdempotencyKey: "key-warnings-1"}
	_, _ = m.Start(req) // the session is made; launching fails without tmux
	creator.warnings = nil
	rec, err := m.Store.loadIdem(hashKey("start", req.IdempotencyKey))
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"could not fetch from origin"}; !reflect.DeepEqual(rec.Warnings, want) {
		t.Fatalf("warnings = %q", rec.Warnings)
	}
}
