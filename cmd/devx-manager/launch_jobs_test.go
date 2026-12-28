package main

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestBoatExactPlan(t *testing.T) {
	name := "reply-with-exactly-harbor-7291-and-nothing-else-do-n-77487e"
	hash := "0e481e18fc2b72dc1dc1b2a274d61f8588dd300a40a4fdbbd38b5a84ffb8dc3a"
	if boatLayout("devx", name) != hash || boatLayout("alt", name) == hash || boatLayout("devx", name+"2") == hash {
		t.Fatal("layout mismatch")
	}
}
func TestBoatLaunchReceiptAndRedaction(t *testing.T) {
	p := &pilotServer{}
	dir := t.TempDir()
	if err := p.loadLaunches(dir); err != nil {
		t.Fatal(err)
	}
	v := launchView{Request: strings.Repeat("a", 32), Worker: "Boat-" + strings.Repeat("a", 24), Created: time.Now().Unix()}
	a := launchRunner{pilotServer: p, ctx: context.Background(), launchRecord: launchRecord{View: v, Prompt: "private prompt", Command: "unique"}}
	if !a.stage("layout", "") {
		t.Fatal("save")
	}
	path := filepath.Join(dir, "boat-launches", v.Request+".json")
	if info, err := os.Stat(path); err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0600) {
		t.Fatal("not private")
	}
	w := httptest.NewRecorder()
	p.launchAPI(w, httptest.NewRequest("GET", "/", nil))
	if strings.Contains(w.Body.String(), "private prompt") {
		t.Fatal("prompt disclosed")
	}
	if !a.stage("sending", "") || a.finishReceipt(launchReceipt{"other", "accepted"}) || a.finishReceipt(launchReceipt{"unique", "unknown"}) {
		t.Fatal("incorrect receipt")
	}
	b, _ := os.ReadFile(path)
	if strings.Contains(string(b), "private prompt") {
		t.Fatal("prompt retained")
	}
	if !a.finishReceipt(launchReceipt{"unique", "accepted"}) {
		t.Fatal("receipt not matched")
	}
	if err := p.loadLaunches(dir); err != nil || p.launches.jobs[v.Request].Stage != "sent" {
		t.Fatal("restart")
	}
}
func TestBoatLaunchInvalidInput(t *testing.T) {
	p := &pilotServer{}
	if err := p.loadLaunches(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"/new", "!shutdown", strings.Repeat("x", 65537)} {
		data, _ := json.Marshal(launchInput{Request: strings.Repeat("a", 32), Worker: "new-boat", Name: "one", Project: "devx", Prompt: text})
		w := httptest.NewRecorder()
		p.launchAPI(w, httptest.NewRequest("POST", "/", strings.NewReader(string(data))))
		if w.Code != 400 {
			t.Fatal(w.Code)
		}
	}
}
