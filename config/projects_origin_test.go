package config

import (
	"encoding/json"
	"testing"
)

func TestSessionsStartFromOriginUnlessTurnedOff(t *testing.T) {
	for raw, want := range map[string]bool{
		`{}`:                             true,
		`{"auto_pull_on_create": true}`:  true,
		`{"auto_pull_on_create": false}`: false,
		`{"no_worktree": true}`:          false,
	} {
		var p Project
		if err := json.Unmarshal([]byte(raw), &p); err != nil {
			t.Fatal(err)
		}
		saved, err := json.Marshal(&p)
		if err != nil {
			t.Fatal(err)
		}
		var again Project
		if err := json.Unmarshal(saved, &again); err != nil {
			t.Fatal(err)
		}
		if p.StartsFromOrigin() != want || again.StartsFromOrigin() != want {
			t.Errorf("%s: %v, after saving %v; want %v", raw, p.StartsFromOrigin(), again.StartsFromOrigin(), want)
		}
	}
}
