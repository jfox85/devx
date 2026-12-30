package main

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jfox85/devx/internal/directory"

	"github.com/jfox85/devx/internal/fleet"
	"github.com/jfox85/devx/internal/managed"
)

func TestPilotIdentity(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("pilot.json must have private POSIX file modes")
	}
	const origin = "https://manager.example:8444"
	const owner = "owner@example.org"
	dir := t.TempDir()
	pub, key, _ := ed25519.GenerateKey(nil)
	ep := managed.Endpoint{Origin: "https://mac.example:9443", Enrollment: "first"}
	data, _ := json.Marshal(pilotConfig{Manager: origin, Owner: owner, Workers: map[string]managed.Endpoint{"mac": ep}, Seed: key.Seed()})
	if err := os.WriteFile(filepath.Join(dir, "pilot.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	access := fleet.Access{ViewerToken: managed.Random(), Workers: []fleet.WorkerKey{{ID: "mac", Token: managed.Random()}}, Origins: map[string]string{"mac": "https://mac.example"}}
	h, err := withPilot(http.NotFoundHandler(), access, dir, fstest.MapFS{"index.html": {Data: []byte("test")}})
	if err != nil {
		t.Fatal(err)
	}
	var cookie *http.Cookie
	call := func(path, user, from string, code int) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/pilot/api/"+path, strings.NewReader(`{"ID":"mac~probe"}`))
		r.Header.Set("Tailscale-User-Login", user)
		r.Header.Set("Origin", from)
		r.Header.Set("X-DevX-Pilot", "1")
		r.SetBasicAuth("devx", access.ViewerToken)
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != code {
			t.Fatalf("%s got %d want %d", path, w.Code, code)
		}
		return w
	}
	call("login", "", origin, 403)
	call("login", owner, "https://elsewhere.example", 403)
	call("grant", owner, origin, 401)
	login := call("login", owner, origin, 200)
	cookie = login.Result().Cookies()[0]
	if !cookie.Secure || !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode {
		t.Fatal("unsafe owner cookie")
	}
	call("grant", owner, origin, 409)
	beat := httptest.NewRequest("POST", "/pilot/heartbeat", strings.NewReader(`{"Version":1,"Enrollment":"first","Features":["chat","events","artifacts","probe"]}`))
	beat.Header.Set("Authorization", "Bearer "+access.Workers[0].Token)
	beat.Header.Set("X-DevX-Worker", "mac")
	response := httptest.NewRecorder()
	h.ServeHTTP(response, beat)
	if response.Code != 200 {
		t.Fatal(response.Code)
	}
	call("grant", "other@example.org", origin, 403)
	issued := call("grant", owner, origin, 200)
	var body struct{ Token string }
	if json.Unmarshal(issued.Body.Bytes(), &body) != nil {
		t.Fatal("not JSON")
	}
	c := managed.Config{Manager: origin, Worker: "mac", Endpoint: ep, PublicKeys: []ed25519.PublicKey{pub}}
	g, err := c.Verify(body.Token)
	if err != nil || g.Scope != managed.Probe {
		t.Fatal("probe grant invalid")
	}
	call("terminal", owner, origin, 409)
	call("logout", owner, origin, 200)
	call("grant", owner, origin, 401)
}

func TestPilotAvailabilityScopedToCurrentPage(t *testing.T) {
	const id = "mac~si_123"
	p := &pilotServer{api: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		result(w, directory.Page{Sessions: []directory.Session{{ID: id, Worker: "mac", Online: true, Summary: directory.Summary{SessionID: "si_123"}}}, Next: "cursor"})
	}), beats: map[string]time.Time{"mac": time.Now()}, availability: map[string]map[string]string{
		"mac": {"si_123": "stopped", "not-on-page": "chat"}, "other": {"si_123": "chat"},
	}}
	for _, fresh := range []bool{true, false} {
		if !fresh {
			p.beats["mac"] = time.Now().Add(-time.Hour)
		}
		w := httptest.NewRecorder()
		p.ownerDirectory(w, httptest.NewRequest("GET", "/pilot/api/directory", nil))
		var page struct {
			directory.Page
			Availability map[string]string
		}
		if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil || page.Next != "cursor" || len(page.Sessions) != 1 {
			t.Fatal("lost directory page")
		}
		if fresh && (len(page.Availability) != 1 || page.Availability[id] != "stopped") {
			t.Fatal("worker scope lost")
		}
		if !fresh && len(page.Availability) != 0 {
			t.Fatal("stale availability")
		}
	}
}

func TestPilotResumeRequiresOptInAndSeparateGrant(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(nil)
	ep := managed.Endpoint{Origin: "https://mac.invalid", Enrollment: "first"}
	c := managed.Config{Manager: "https://manager.invalid", Worker: "mac", Endpoint: ep, PublicKeys: []ed25519.PublicKey{pub}, AllowResume: true}
	sid := "si_0123456789abcdef01234567"
	s := directory.Session{ID: "mac~" + sid, Worker: "mac", Online: true, Summary: directory.Summary{Name: "example", SessionID: sid, Agent: "pi"}}
	p := &pilotServer{pilotConfig: pilotConfig{Manager: c.Manager, Workers: map[string]managed.Endpoint{"mac": ep}}, key: key, epoch: "epoch",
		api:   http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { result(w, s) }),
		beats: map[string]time.Time{"mac": time.Now()}, resume: map[string]string{}}
	extra := ""
	issue := func(path string, want int) managed.Grant {
		t.Helper()
		w := httptest.NewRecorder()
		p.issue(w, httptest.NewRequest("POST", "/pilot/api/"+path, strings.NewReader(`{"ID":"`+s.ID+`"`+extra+`}`)), ownerSession{ID: "login", End: time.Now().Add(time.Hour)})
		if w.Code != want {
			t.Fatalf("got %d want %d", w.Code, want)
		}
		if want != 200 {
			return managed.Grant{}
		}
		var v struct{ Token string }
		if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
			t.Fatal(err)
		}
		g, err := c.Verify(v.Token)
		if err != nil {
			t.Fatal(err)
		}
		return g
	}
	issue("terminal", 409)
	p.terminals = map[string]bool{"mac": true}
	c.AllowTerminal = true
	term := issue("terminal", 200)
	if term.Scope != managed.Terminal || term.Name != s.Name || term.Subject != sid {
		t.Fatal("wrong terminal binding")
	}
	issue("resume", 409)
	p.resume["mac"] = managed.Random()
	if issue("grant", 200).Scope != "chat" {
		t.Fatal("opening a row issued launch authority")
	}
	g := issue("resume", 200)
	if g.Scope != managed.Resume || g.Name != s.Name || g.Agent != s.Agent || g.ResumeEpoch != p.resume["mac"] || g.Subject != sid || g.ExpiresAt.Sub(g.IssuedAt.Time) > managed.ResumeLifetime {
		t.Fatal("wrong resume binding")
	}
	issue("resume-full", 400)
	layout := managed.Random()
	extra = `,"Layout":"` + layout + `"`
	c.FullResumeTmuxp = "/bin/tmuxp"
	full := issue("resume-full", 200)
	if full.Scope != managed.FullResume || full.Layout != layout {
		t.Fatal("full launch not scoped")
	}
	s.Agent = "unsupported"
	issue("resume", 409)
	s.Agent = "pi"
	s.Online = false
	issue("resume", 503)
}

func TestPilotCreateBoundToAdvertisedProject(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(nil)
	ep := managed.Endpoint{Origin: "https://worker.invalid", Enrollment: "first"}
	p := &pilotServer{pilotConfig: pilotConfig{Manager: "https://owner.invalid", Workers: map[string]managed.Endpoint{"Boat": ep}}, key: key, epoch: "epoch", beats: map[string]time.Time{"Boat": time.Now()}, resume: map[string]string{"Boat": "boot"}, projects: map[string][]string{"Boat": {"devx"}}}
	issue := func(name, project string, want int) string {
		t.Helper()
		w := httptest.NewRecorder()
		p.issueCreate(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"worker":"Boat","name":"`+name+`","project":"`+project+`"}`)), ownerSession{ID: "owner", End: time.Now().Add(time.Minute)})
		if w.Code != want {
			t.Fatalf("got %d want %d", w.Code, want)
		}
		var v struct{ Token string }
		if want == 200 && json.Unmarshal(w.Body.Bytes(), &v) != nil {
			t.Fatal("missing grant")
		}
		return v.Token
	}
	issue("../bad", "devx", 400)
	issue("new", "unknown", 409)
	token := issue("new", "devx", 200)
	c := managed.Config{Worker: "Boat", Manager: p.Manager, Endpoint: ep, PublicKeys: []ed25519.PublicKey{pub}, AllowResume: true}
	if _, err := c.Verify(token); err == nil {
		t.Fatal("worker not opted in")
	}
	c.CreateProjects = map[string]managed.CreateProject{"devx": {Path: "/repo"}}
	g, err := c.Verify(token)
	if err != nil || g.Scope != managed.Create || g.Name != "new" || g.Project != "devx" || g.ResumeEpoch != "boot" {
		t.Fatal("invalid grant")
	}
	p.beats["Boat"] = time.Now().Add(-time.Hour)
	issue("new", "devx", 409)
}

func TestPilotBootstrapAndAssetCaching(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("pilot.json must have private POSIX file modes")
	}
	const origin = "https://manager.example:8444"
	const owner = "owner@example.org"
	dir := t.TempDir()
	_, key, _ := ed25519.GenerateKey(nil)
	ep := managed.Endpoint{Origin: "https://mac.example:9443", Enrollment: "first"}
	data, _ := json.Marshal(pilotConfig{Manager: origin, Owner: owner, Workers: map[string]managed.Endpoint{"mac": ep}, Seed: key.Seed()})
	if err := os.WriteFile(filepath.Join(dir, "pilot.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	access := fleet.Access{ViewerToken: managed.Random(), Workers: []fleet.WorkerKey{{ID: "mac", Token: managed.Random()}}, Origins: map[string]string{"mac": "https://mac.example"}}
	dirAPI := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		result(w, directory.Page{Sessions: []directory.Session{}})
	})
	h, err := withPilot(dirAPI, access, dir, fstest.MapFS{"index.html": {Data: []byte("test")}, "assets/app-123.js": {Data: []byte("console.log(1)")}})
	if err != nil {
		t.Fatal(err)
	}

	// Hashed asset gets immutable cache; shell stays no-store.
	aw := httptest.NewRecorder()
	h.ServeHTTP(aw, httptest.NewRequest(http.MethodGet, "/pilot/assets/app-123.js", nil))
	if aw.Code != http.StatusOK || aw.Header().Get("Cache-Control") != "public, max-age=31536000, immutable" {
		t.Fatalf("expected immutable on /pilot/assets/*, got %d %v", aw.Code, aw.Header())
	}
	iw := httptest.NewRecorder()
	h.ServeHTTP(iw, httptest.NewRequest(http.MethodGet, "/pilot/", nil))
	if iw.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("expected no-store on /pilot/, got %v", iw.Header())
	}

	// Bootstrap requires login.
	bw := httptest.NewRequest(http.MethodGet, "/pilot/api/bootstrap", nil)
	bw.Header.Set("Tailscale-User-Login", owner)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, bw)
	if rec.Code != http.StatusUnauthorized || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("expected 401 no-store before login, got %d %v", rec.Code, rec.Header())
	}

	// Login then bootstrap.
	lr := httptest.NewRequest(http.MethodPost, "/pilot/api/login", strings.NewReader(`{}`))
	lr.Header.Set("Tailscale-User-Login", owner)
	lr.Header.Set("Origin", origin)
	lr.Header.Set("X-DevX-Pilot", "1")
	lrec := httptest.NewRecorder()
	h.ServeHTTP(lrec, lr)
	cookie := lrec.Result().Cookies()[0]

	br := httptest.NewRequest(http.MethodGet, "/pilot/api/bootstrap", nil)
	br.Header.Set("Tailscale-User-Login", owner)
	br.AddCookie(cookie)
	brec := httptest.NewRecorder()
	h.ServeHTTP(brec, br)
	if brec.Code != http.StatusOK {
		t.Fatalf("expected 200 bootstrap, got %d: %s", brec.Code, brec.Body.String())
	}
	var body struct {
		Protocol  int            `json:"protocol"`
		Ok        bool           `json:"ok"`
		Directory map[string]any `json:"directory"`
		Boats     []any          `json:"boats"`
	}
	if err := json.Unmarshal(brec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Protocol != 1 || !body.Ok || body.Directory == nil || body.Boats == nil {
		t.Fatalf("unexpected pilot bootstrap payload: %#v", body)
	}
	etag := brec.Header().Get("ETag")
	if etag == "" || brec.Header().Get("Cache-Control") != "private, no-cache" {
		t.Fatalf("expected ETag and private, no-cache on bootstrap, got etag=%q cc=%q", etag, brec.Header().Get("Cache-Control"))
	}
	br304 := httptest.NewRequest(http.MethodGet, "/pilot/api/bootstrap", nil)
	br304.Header.Set("Tailscale-User-Login", owner)
	br304.Header.Set("If-None-Match", etag)
	br304.AddCookie(cookie)
	brec304 := httptest.NewRecorder()
	h.ServeHTTP(brec304, br304)
	if brec304.Code != http.StatusNotModified {
		t.Fatalf("expected 304 on matching bootstrap ETag, got %d", brec304.Code)
	}
}

func TestPilotStaticCachingAndSSE(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("pilot.json must have private POSIX file modes")
	}
	const origin = "https://manager.example:8444"
	const owner = "owner@example.org"
	dir := t.TempDir()
	_, key, _ := ed25519.GenerateKey(nil)
	ep := managed.Endpoint{Origin: "https://mac.example:9443", Enrollment: "first"}
	data, _ := json.Marshal(pilotConfig{Manager: origin, Owner: owner, Workers: map[string]managed.Endpoint{"mac": ep}, Seed: key.Seed()})
	if err := os.WriteFile(filepath.Join(dir, "pilot.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	access := fleet.Access{ViewerToken: managed.Random(), Workers: []fleet.WorkerKey{{ID: "mac", Token: managed.Random()}}, Origins: map[string]string{"mac": "https://mac.example"}}
	assets := fstest.MapFS{
		"index.html":    {Data: []byte("<html></html>")},
		"sw.js":         {Data: []byte("// sw")},
		"nerd-font.css": {Data: []byte("@font-face{}")},
		"assets/a.js":   {Data: []byte("export const a=1")},
	}
	dirAPI := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		result(w, directory.Page{Sessions: []directory.Session{}})
	})
	h, err := withPilot(dirAPI, access, dir, assets)
	if err != nil {
		t.Fatal(err)
	}

	// Unhashed static CSS gets 24h cache + strong ETag + 304.
	cw := httptest.NewRecorder()
	h.ServeHTTP(cw, httptest.NewRequest(http.MethodGet, "/pilot/nerd-font.css?v=2", nil))
	if cw.Code != http.StatusOK || cw.Header().Get("Cache-Control") != "public, max-age=86400" || cw.Header().Get("ETag") == "" {
		t.Fatalf("unexpected nerd-font.css headers: code=%d %v", cw.Code, cw.Header())
	}
	c304Req := httptest.NewRequest(http.MethodGet, "/pilot/nerd-font.css?v=2", nil)
	c304Req.Header.Set("If-None-Match", cw.Header().Get("ETag"))
	c304 := httptest.NewRecorder()
	h.ServeHTTP(c304, c304Req)
	if c304.Code != http.StatusNotModified {
		t.Fatalf("expected 304 on nerd-font.css ETag, got %d", c304.Code)
	}

	// sw.js stays no-store.
	sw := httptest.NewRecorder()
	h.ServeHTTP(sw, httptest.NewRequest(http.MethodGet, "/pilot/sw.js", nil))
	if sw.Header().Get("Cache-Control") != "no-store" || sw.Header().Get("ETag") != "" {
		t.Fatalf("expected no-store without ETag on sw.js, got %v", sw.Header())
	}

	// SSE /pilot/api/events requires login.
	unauth := httptest.NewRequest(http.MethodGet, "/pilot/api/events", nil)
	unauth.Header.Set("Tailscale-User-Login", owner)
	urec := httptest.NewRecorder()
	h.ServeHTTP(urec, unauth)
	if urec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on unauthenticated pilot events, got %d", urec.Code)
	}

	// Login and subscribe.
	lr := httptest.NewRequest(http.MethodPost, "/pilot/api/login", strings.NewReader(`{}`))
	lr.Header.Set("Tailscale-User-Login", owner)
	lr.Header.Set("Origin", origin)
	lr.Header.Set("X-DevX-Pilot", "1")
	lrec := httptest.NewRecorder()
	h.ServeHTTP(lrec, lr)
	cookie := lrec.Result().Cookies()[0]

	ctx, cancel := context.WithCancel(context.Background())
	evReq := httptest.NewRequest(http.MethodGet, "/pilot/api/events", nil).WithContext(ctx)
	evReq.Header.Set("Tailscale-User-Login", owner)
	evReq.AddCookie(cookie)
	pr, pw := httptest.NewRecorder(), make(chan struct{})
	srv := httptest.NewServer(h)
	defer srv.Close()
	_ = pr
	go func() {
		defer close(pw)
		clientReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/pilot/api/events", nil)
		clientReq.Header.Set("Tailscale-User-Login", owner)
		clientReq.AddCookie(cookie)
		res, doErr := http.DefaultClient.Do(clientReq)
		if doErr != nil {
			return
		}
		defer res.Body.Close()
		rd := bufio.NewReader(res.Body)
		var events []string
		for {
			line, readErr := rd.ReadString('\n')
			if readErr != nil {
				break
			}
			if strings.HasPrefix(line, "event: ") {
				events = append(events, strings.TrimSpace(strings.TrimPrefix(line, "event: ")))
				if len(events) >= 2 {
					break
				}
			}
		}
		if len(events) < 2 || events[0] != "ready" || events[1] != "directory" {
			t.Errorf("unexpected SSE events: %v", events)
		}
	}()

	// Wait briefly for subscription to register, then send 2 identical heartbeats (only first should emit).
	time.Sleep(100 * time.Millisecond)
	sendBeat := func() {
		beat := httptest.NewRequest(http.MethodPost, "/pilot/heartbeat", strings.NewReader(`{"Version":1,"Enrollment":"first","Features":["chat","events","artifacts","probe"]}`))
		beat.Header.Set("Authorization", "Bearer "+access.Workers[0].Token)
		beat.Header.Set("X-DevX-Worker", "mac")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, beat)
		if rec.Code != 200 {
			t.Errorf("heartbeat code=%d", rec.Code)
		}
	}
	sendBeat()
	sendBeat()
	select {
	case <-pw:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for pilot SSE heartbeat event")
	}
	cancel()

	// Verify logout closes active SSE streams immediately.
	evCtx2, evCancel2 := context.WithCancel(context.Background())
	defer evCancel2()
	closedCh := make(chan struct{})
	go func() {
		defer close(closedCh)
		req2, _ := http.NewRequestWithContext(evCtx2, http.MethodGet, srv.URL+"/pilot/api/events", nil)
		req2.Header.Set("Tailscale-User-Login", owner)
		req2.AddCookie(cookie)
		res, doErr := http.DefaultClient.Do(req2)
		if doErr != nil {
			return
		}
		defer res.Body.Close()
		buf := make([]byte, 1024)
		for {
			if _, rErr := res.Body.Read(buf); rErr != nil {
				return
			}
		}
	}()
	time.Sleep(100 * time.Millisecond)
	loReq := httptest.NewRequest(http.MethodPost, "/pilot/api/logout", strings.NewReader(`{}`))
	loReq.Header.Set("Tailscale-User-Login", owner)
	loReq.Header.Set("Origin", origin)
	loReq.Header.Set("X-DevX-Pilot", "1")
	loReq.AddCookie(cookie)
	loRec := httptest.NewRecorder()
	h.ServeHTTP(loRec, loReq)
	if loRec.Code != http.StatusOK {
		t.Fatalf("logout code=%d", loRec.Code)
	}
	select {
	case <-closedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("expected logout to close active pilot SSE stream")
	}
}
