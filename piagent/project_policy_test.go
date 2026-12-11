package piagent

import "testing"

func TestProjectAllowed(t *testing.T) {
	for _, tc := range []struct {
		name    string
		allowed []string
		project string
		want    bool
	}{
		{"missing policy", nil, "proj", false},
		{"empty policy", []string{}, "proj", false},
		{"exact alias", []string{"proj"}, "proj", true},
		{"unlisted alias", []string{"proj"}, "new-project", false},
		{"all existing", []string{"*"}, "proj", true},
		{"all future", []string{"*"}, "new-project", true},
		{"mixed list", []string{"proj", "*"}, "new-project", true},
		{"no partial globs", []string{"proj*"}, "project", false},
		{"missing project", []string{"*"}, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ProjectAllowed(tc.allowed, tc.project); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestWildcardStartReachesSessionCreation(t *testing.T) {
	m, creator := newTestManager(t)
	m.Config.AllowedProjects = []string{"*"}
	// Launch fails at the disabled tmux fixture, after session creation. This
	// proves a future alias passes the actual Start policy without launching Pi.
	_, err := m.Start(StartRequest{Project: "future-project", SessionName: "future-session", Prompt: "p", IdempotencyKey: "future"})
	if err == nil || IsPermissionDenied(err) || creator.creates != 1 {
		t.Fatalf("creates=%d err=%v", creator.creates, err)
	}
}

func TestSessionInventoryReportsWildcard(t *testing.T) {
	s := sessionInventoryFixture(t, 0, 0)
	s.M.Config.AllowedProjects = []string{"*"}
	p := sessionPage(t, s, map[string]any{"limit": 100})
	allowed := p["allowed_projects"].([]string)
	if len(allowed) != 1 || allowed[0] != "*" || p["eof"] != true {
		t.Fatalf("wildcard inventory: %v", p)
	}
}
