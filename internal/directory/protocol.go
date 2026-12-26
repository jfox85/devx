// Package directory contains the wire types shared by DevX and the manager.
// It deliberately has no dependency on SQLite or the local session store.
package directory

import (
	"net"
	"net/url"
	"regexp"
	"strings"
	"time"
)

func ValidOrigin(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || raw != u.Scheme+"://"+u.Host || strings.ContainsAny(raw, "\\?#") {
		return false
	}
	return u.Scheme == "https" || (u.Scheme == "http" && net.ParseIP(u.Hostname()).IsLoopback())
}

type Summary struct {
	SessionID string `json:"session_id"`
	Name      string `json:"name"`
	Project   string `json:"project,omitempty"`
	Branch    string `json:"branch,omitempty"`
	Agent     string `json:"agent,omitempty"`
	Activity  int64  `json:"activity_ms,omitempty"`
	State     string `json:"state"`
}

type Report struct {
	Generation int64     `json:"generation"`
	Sequence   int64     `json:"sequence"`
	Kind       string    `json:"kind"`
	Sessions   []Summary `json:"sessions"`
	Removed    []string  `json:"removed,omitempty"`
}

type Receipt struct {
	Generation       int64 `json:"generation"`
	NextSequence     int64 `json:"next_sequence"`
	SnapshotRequired bool  `json:"snapshot_required"`
}

type Session struct {
	ID     string `json:"id"`
	Worker string `json:"worker"`
	Summary
	LastSeen time.Time `json:"last_seen"`
	Origin   string    `json:"origin,omitempty"`
	Online   bool      `json:"online"`
}

type Page struct {
	Sessions []Session `json:"sessions"`
	Next     string    `json:"next_cursor,omitempty"`
}

var (
	ValidID    = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,95}$`)
	ValidToken = regexp.MustCompile(`^[a-zA-Z0-9._~-]{32,256}$`)
	validLabel = regexp.MustCompile(`^[a-zA-Z0-9_.-][a-zA-Z0-9_./-]{0,254}$`)
)

func ValidState(state string) bool {
	switch state {
	case "idle", "working", "attention", "done", "unknown":
		return true
	}
	return false
}

func Label(s string) bool {
	return validLabel.MatchString(s) && !strings.Contains(s, "..") && !strings.Contains(s, "//")
}

func (p *Report) Valid() bool {
	// Keep wire counters safe for JSON clients. Require a non-null sessions
	// array so an accidentally omitted field can never wipe an entire worker.
	if p.Sequence < 1 || p.Sequence >= 1<<53-1 || p.Sessions == nil || len(p.Sessions)+len(p.Removed) > 5000 {
		return false
	}
	if p.Kind != "delta" && (p.Kind != "snapshot" || len(p.Removed) != 0) {
		return false
	}
	used := map[string]bool{}
	for _, s := range p.Sessions {
		if s.Activity < 0 || s.Activity > 253402300799999 || !ValidID.MatchString(s.SessionID) || used[s.SessionID] || !Label(s.Name) || !ValidState(s.State) ||
			(s.Project != "" && !Label(s.Project)) || (s.Branch != "" && !Label(s.Branch)) || (s.Agent != "" && !ValidID.MatchString(s.Agent)) {
			return false
		}
		used[s.SessionID] = true
	}
	for _, id := range p.Removed {
		if !ValidID.MatchString(id) || used[id] {
			return false
		}
		used[id] = true
	}
	return true
}
