package config

import "testing"

func TestFindProjectForDir(t *testing.T) {
	r := &ProjectRegistry{Projects: map[string]*Project{
		"scratch": {Path: "/home/u/projects", NoWorktree: true},
		"app":     {Path: "/home/u/projects/app"},
		"appx":    {Path: "/home/u/projects/app-x"},
	}}
	cases := map[string]string{
		"/home/u/projects":            "scratch",
		"/home/u/projects/app":        "app",
		"/home/u/projects/app/src":    "app",
		"/home/u/projects/app-x/a":    "appx",
		"/home/u/projects/unrelated":  "", // no-worktree projects do not claim subdirectories
		"/home/u/projects/applesauce": "",
		"/home/u/other":               "",
	}
	for dir, want := range cases {
		if got, _ := r.FindProjectForDir(dir); got != want {
			t.Errorf("FindProjectForDir(%q) = %q, want %q", dir, got, want)
		}
	}
}
