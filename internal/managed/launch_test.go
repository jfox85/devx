package managed

import "testing"

func TestManagedLaunchOptions(t *testing.T) {
	c := Catalog{Pi: Models{Models: []string{"provider/sonnet"}}, Agy: Models{Models: []string{"agy/neon"}}}
	for _, tt := range []struct {
		agent, model string
		yolo, want   bool
	}{
		{"", "", false, true}, {"pi", "provider/sonnet", false, true},
		{"pi", "agy/neon", false, false}, {"pi", "", true, false},
		{"agy-chat", "agy/neon", false, true}, {"agy-chat", "provider/sonnet", false, false},
		{"agy-chat", "agy/neon", true, false}, {"agy", "", false, false}, {"custom", "", false, false},
	} {
		if c.Allows(tt.agent, tt.model, tt.yolo) != tt.want {
			t.Errorf("wrong policy for %+v", tt)
		}
	}
	c.AllowYolo = true
	if !c.Allows("agy-chat", "agy/neon", true) {
		t.Fatal("opt-in lost")
	}
	c.Agy.Models = nil
	if c.Allows("agy-chat", "", false) {
		t.Fatal("signed-out agent accepted")
	}
}
