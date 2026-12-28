package main

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBoatLeaseBoundaries(t *testing.T) {
	l := boatLease{Worker: "Boat-0123456789abcdef12345678", State: "connected", Deadline: time.Now().Add(time.Hour).Unix(), Token: strings.Repeat("z", 64), Port: 18000, Project: "devx"}
	if !l.active() {
		t.Fatal("valid lease rejected")
	}
	for _, state := range []string{"stopping", "stopped", "failed", "installing", "paused", "resuming", "resume-failed"} {
		copy := l
		copy.State = state
		if copy.active() {
			t.Fatal(state)
		}
	}
	copy := l
	copy.Deadline = 1
	if copy.active() {
		t.Fatal("expired")
	}
	copy = l
	copy.Port = 8317
	if copy.active() {
		t.Fatal("invalid port")
	}
}
func TestBoatStateDoesNotDiscloseSecretOrPort(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "boat-test-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "b.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	key := strings.Repeat("s", 64)
	go http.Serve(ln, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(boatState{Leases: []boatLease{{Worker: "Boat-0123456789abcdef12345678", Token: key, Port: 18000, Project: "devx", State: "creating"}}})
	}))
	p := &pilotServer{pilotConfig: pilotConfig{BoatSocket: path, Owner: "me"}}
	w := httptest.NewRecorder()
	p.boats(w, httptest.NewRequest("GET", "/pilot/api/boat/state", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "devx") || strings.Contains(w.Body.String(), key) || strings.Contains(w.Body.String(), "18000") {
		t.Fatal("bad public status")
	}
	for _, action := range []string{"start", "stop", "pause", "resume"} {
		w = httptest.NewRecorder()
		p.boats(w, httptest.NewRequest("POST", "/pilot/api/boat/"+action, strings.NewReader(`{"Worker":"MacBook","Request":"abc"}`)))
		if w.Code != 400 {
			t.Fatal("invalid request")
		}
	}
	w = httptest.NewRecorder()
	p.relay(w, httptest.NewRequest("GET", "/pilot/relay/Boat-0123456789abcdef12345678/api/windows", nil))
	if w.Code != 403 {
		t.Fatal("anonymous relay")
	}
}
