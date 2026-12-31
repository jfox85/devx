package web

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/jfox85/devx/internal/managed"
	"github.com/jfox85/devx/session"
)

func TestManagedSidebarChecksInstanceAndReplay(t *testing.T) {
	s := setupArtifactAPITest(t)
	s.InstanceID = session.NewInstanceID()
	st := &session.SessionStore{Sessions: map[string]*session.Session{s.Name: s}}
	if err := st.Overwrite(); err != nil {
		t.Fatal(err)
	}
	a := &accessServer{Config: managed.Config{AllowResume: true, AllowSidebar: true}, resumeEpoch: "boot", status: managed.Status{Epoch: "epoch"}, used: map[string]time.Time{}, starting: map[string]bool{}}
	g := managed.Grant{RegisteredClaims: jwt.RegisteredClaims{Subject: s.InstanceID, ID: "once", ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Second * 30))}, Name: s.Name, Action: "pin", ResumeEpoch: "boot", Epoch: "epoch", Scope: managed.Sidebar}
	call := func(want int) {
		t.Helper()
		rec := httptest.NewRecorder()
		a.sidebarAction(rec, httptest.NewRequest("POST", "/api/sidebar", strings.NewReader("{}")), g)
		if rec.Code != want {
			t.Fatalf("got %d, want %d", rec.Code, want)
		}
	}
	call(200)
	call(409)
	fresh, err := session.LoadSessions()
	if err != nil || !fresh.Sessions[s.Name].Pinned {
		t.Fatal("pin missing")
	}
	s.InstanceID = session.NewInstanceID()
	if err := st.Overwrite(); err != nil {
		t.Fatal(err)
	}
	g.ID = "new"
	call(410)
	ref := session.SessionRef{Name: s.Name, InstanceID: g.Subject}
	if ref.SetPin(true) == nil {
		t.Fatal("stale locked update")
	}
}

func TestManagedServiceLinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the preview file must have private POSIX file modes")
	}
	s := setupArtifactAPITest(t)
	s.InstanceID = "si_0123456789abcdef01234567"
	f := filepath.Join(t.TempDir(), "routes.json")
	if err := os.WriteFile(f, []byte(`{"si_0123456789abcdef01234567":{"ui":{"port":3000,"url":"https://preview.invalid/?test=1"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	a := &accessServer{Config: managed.Config{PreviewFile: f}}
	if a.serviceLinks(s)["ui"] != "https://preview.invalid/?test=1" {
		t.Fatal("missing link")
	}
	s.Ports["ui"] = 3001
	if len(a.serviceLinks(s)) != 0 {
		t.Fatal("wrong port")
	}
	s.Ports["ui"] = 3000
	s.InstanceID = session.NewInstanceID()
	if len(a.serviceLinks(s)) != 0 {
		t.Fatal("replacement got link")
	}
	a.ExternalDomain = "host.invalid"
	if !strings.HasSuffix(a.serviceLinks(s)["ui"], ".host.invalid") {
		t.Fatal("missing mac route")
	}
}
