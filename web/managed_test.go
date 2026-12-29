package web

import (
	"context"
	"crypto/ed25519"
	"net/http"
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

func TestManagedWorker(t *testing.T) {
	f := setupPiChat(t)
	f.sess.InstanceID = "si_0123456789abcdef01234567"
	f.registry.SessionInstance = f.sess.InstanceID
	f.writeRegistry(t)
	store := &session.SessionStore{Sessions: map[string]*session.Session{f.sess.Name: f.sess}}
	if err := store.Overwrite(); err != nil {
		t.Fatal(err)
	}
	pub, key, _ := ed25519.GenerateKey(nil)
	const issuer = "https://manager.invalid:8444"
	a := &accessServer{Config: managed.Config{Manager: issuer, Worker: "mac", Endpoint: managed.Endpoint{Origin: "https://mac.invalid", Enrollment: "first"}, PublicKeys: []ed25519.PublicKey{pub}}, status: managed.Status{Epoch: "e"}, streams: map[*http.Request]context.CancelFunc{}}
	now := time.Now()
	g := managed.Grant{RegisteredClaims: jwt.RegisteredClaims{Issuer: issuer, Audience: jwt.ClaimStrings{"mac"}, Subject: f.sess.InstanceID, IssuedAt: jwt.NewNumericDate(now), ExpiresAt: jwt.NewNumericDate(now.Add(time.Minute))}, WorkerOrigin: a.Endpoint.Origin, Enrollment: "first", Epoch: "e", Login: "l", Scope: "chat"}
	send := func(grant managed.Grant, origin, path string, want int) {
		token, err := grant.Sign(key)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest("POST", f.target(path), strings.NewReader(piChatSend))
		r.Header.Set("Origin", origin)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		if w.Code != want {
			t.Errorf("%s: got %d, expected %d", path, w.Code, want)
		}
		if w.Header().Get("Access-Control-Allow-Origin") != "" && origin != issuer {
			t.Error("CORS open")
		}
	}
	const path = "/api/pi-chat/commands"
	send(g, issuer, path, 200)
	send(g, "https://other.invalid", path, 403)
	send(g, issuer, "/api/sessions/start", 403)
	send(g, issuer, "/api/terminal/send-input", 403)
	bad := g
	bad.Audience = jwt.ClaimStrings{"other"}
	send(bad, issuer, path, 401)
	bad = g
	bad.Enrollment = "replacement"
	send(bad, issuer, path, 401)
	bad = g
	bad.Subject = "si_other"
	send(bad, issuer, path, 410)
	bad = g
	bad.ExpiresAt = jwt.NewNumericDate(now.Add(-time.Minute))
	send(bad, issuer, path, 401)
	bad = g
	bad.Scope = managed.Probe
	bad.Subject = managed.Probe
	send(bad, issuer, path, 404)
	if f.calls.Load() != 1 {
		t.Fatal("an unauthorized command was forwarded")
	}
	req, done, ok := a.attach(httptest.NewRequest("GET", "/", nil), g)
	if !ok {
		t.Fatal("could not start stream")
	}
	defer done()
	a.update(managed.Status{Epoch: "e", Revoked: []string{g.Login}})
	if req.Context().Err() == nil {
		t.Fatal("revoked stream survived logout")
	}
	send(g, issuer, path, 401)
}

func TestManagedAvailability(t *testing.T) {
	f := setupPiChat(t)
	store := &session.SessionStore{Sessions: map[string]*session.Session{
		f.sess.Name: f.sess,
		"quiet":     {InstanceID: "saved"},
		"private":   {InstanceID: "hidden", LocalOnly: &session.LocalOnlyMeta{}},
		"shell":     {InstanceID: "shell"},
	}}
	data := f.sess.Name + "\t%42\t@7\t1\t0\nshell\t%8\t@1\t1\t0\n"
	got := classifyPanes(store, data)
	if len(got) != 3 || got["hidden"] != "" || got["saved"] != "stopped" || got["shell"] != "terminal" || got[f.sess.InstanceID] != "chat" {
		t.Fatalf("classification: %v", got)
	}
	f.sess.InstanceID = "replacement"
	if classifyPanes(store, data)["replacement"] != "terminal" {
		t.Fatal("reused a stale bridge")
	}
	if classifyPanes(store, "invalid") != nil {
		t.Fatal("treated failed scan as stopped")
	}
}

func TestManagedResume(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX tmux fixture")
	}
	s := setupArtifactAPITest(t)
	s.InstanceID = session.NewInstanceID()
	s.CreatedAt = time.Now()
	s.Agent = "pi"
	store := &session.SessionStore{Sessions: map[string]*session.Session{s.Name: s}}
	if err := store.Overwrite(); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	t.Setenv("TRACE", filepath.Join(bin, "trace"))
	for path, body := range map[string]string{
		filepath.Join(s.Path, ".git"): "",
		filepath.Join(bin, "devx"):    "#!/bin/sh\nexit 1",
		filepath.Join(bin, "tmux"): `#!/bin/sh
if [ "$1" = list-sessions ]; then echo "$RUNNING"; exit 0; fi
echo "$@" >> "$TRACE"
`,
	} {
		if err := os.WriteFile(path, []byte(body), 0700); err != nil {
			t.Fatal(err)
		}
	}
	pub, key, _ := ed25519.GenerateKey(nil)
	a := &accessServer{Config: managed.Config{AllowResume: true, Manager: "https://manager.invalid", Worker: "mac", Endpoint: managed.Endpoint{Origin: "https://mac.invalid", Enrollment: "e"}, PublicKeys: []ed25519.PublicKey{pub}}, status: managed.Status{Epoch: "epoch"}, streams: map[*http.Request]context.CancelFunc{}, used: map[string]time.Time{}, starting: map[string]bool{}, resumeEpoch: "boot", capacity: func(n int) bool { return n <= 1 }}
	g := managed.Grant{RegisteredClaims: jwt.RegisteredClaims{Issuer: a.Manager, Audience: jwt.ClaimStrings{"mac"}, Subject: s.InstanceID, ID: managed.Random(), IssuedAt: jwt.NewNumericDate(time.Now()), ExpiresAt: jwt.NewNumericDate(time.Now().Add(25 * time.Second))}, WorkerOrigin: a.Endpoint.Origin, Enrollment: "e", Epoch: "epoch", Login: "l", Scope: managed.Resume, ResumeEpoch: "boot", Name: s.Name, Agent: "pi"}
	send := func(grant managed.Grant, path string, want int) {
		t.Helper()
		token, err := grant.Sign(key)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest("POST", path, nil)
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Origin", a.Manager)
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s got %d want %d", path, w.Code, want)
		}
	}
	const route = "/api/resume"
	bad := g
	bad.Scope = "chat"
	send(bad, route, 403)
	send(g, route+"?cmd=echo", 403)
	send(g, "/api/pi-chat/commands", 403)
	a.AllowResume = false
	send(g, route, 401)
	a.AllowResume = true
	bad = g
	bad.ResumeEpoch = "old"
	send(bad, route, 409)
	bad = g
	bad.Subject = session.NewInstanceID()
	bad.ID = managed.Random()
	send(bad, route, 410)
	for _, suffix := range []string{"", "-web"} {
		t.Setenv("RUNNING", s.Name+suffix)
		bad = g
		bad.ID = managed.Random()
		send(bad, route, 409)
	}
	t.Setenv("RUNNING", s.Name+"-other")
	send(g, route, 202)
	send(g, route, 409)
	got, err := os.ReadFile(os.Getenv("TRACE"))
	if err != nil || strings.Count(string(got), "new-session") != 1 || !strings.HasSuffix(string(got), "devx pi --continue\n") {
		t.Fatalf("unexpected launch %s %v", got, err)
	}
	// Full restore is separately authorized and pinned to the reviewed file.
	const fullRoute = "/api/resume-full"
	f := g
	f.Scope = managed.FullResume
	f.ID = managed.Random()
	f.Layout = managed.Random()
	send(f, fullRoute, 401)
	a.FullResumeTmuxp = filepath.Join(bin, "tmuxp")
	if err := os.WriteFile(a.FullResumeTmuxp, []byte("#!/bin/sh\necho layout >> \"$TRACE\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(s.Path, ".tmuxp.yaml")
	template := "start_directory: " + s.Path + "\nwindows:\n  - window_name: services\n    panes: [echo, devx]\n"
	if err := os.WriteFile(path, []byte(template), 0600); err != nil {
		t.Fatal(err)
	}
	plan, _ := a.layout(s)
	if plan == nil || plan.Panes != 2 || len(plan.Windows) != 1 {
		t.Fatal("invalid layout plan")
	}
	send(g, fullRoute, 403)
	send(f, route, 403)
	f.Layout = plan.Layout
	if err := os.WriteFile(path, []byte(template+"# edited\n"), 0600); err != nil {
		t.Fatal(err)
	}
	send(f, fullRoute, 412)
	plan, _ = a.layout(s)
	f.ID = managed.Random()
	f.Layout = plan.Layout
	send(f, fullRoute, 507)
	f.ID = managed.Random()
	a.capacity = func(n int) bool { return n == 2 }
	send(f, fullRoute, 202)
	send(f, fullRoute, 409)
	got, _ = os.ReadFile(os.Getenv("TRACE"))
	if strings.Count(string(got), "layout\n") != 1 {
		t.Fatal("expected one layout load")
	}
	s.Agent = "agy-chat"
	if !strings.HasSuffix(strings.Join(resumeArgs(s), " "), "devx agy chat --continue") {
		t.Fatal("incorrect agy command")
	}
	s.LocalOnly = &session.LocalOnlyMeta{}
	if resumeArgs(s) != nil {
		t.Fatal("local session eligible")
	}
}

func TestManagedSessionOpenAndPreflightCache(t *testing.T) {
	f := setupPiChat(t)
	f.sess.InstanceID = "si_0123456789abcdef01234567"
	f.registry.SessionInstance = f.sess.InstanceID
	f.writeRegistry(t)
	store := &session.SessionStore{Sessions: map[string]*session.Session{f.sess.Name: f.sess}}
	if err := store.Overwrite(); err != nil {
		t.Fatal(err)
	}
	oldOut := execTmuxOutput
	oldRun := execTmuxRun
	execTmuxRun = func(args ...string) error { return nil }
	execTmuxOutput = func(args ...string) ([]byte, error) {
		if len(args) > 0 && args[0] == "list-windows" {
			return []byte("0\tpi\t1\n"), nil
		}
		return []byte("%42\t@7\t0"), nil
	}
	t.Cleanup(func() { execTmuxOutput, execTmuxRun = oldOut, oldRun })

	pub, key, _ := ed25519.GenerateKey(nil)
	const issuer = "https://manager.invalid:8444"
	a := &accessServer{Config: managed.Config{Manager: issuer, Worker: "mac", Endpoint: managed.Endpoint{Origin: "https://mac.invalid", Enrollment: "first"}, PublicKeys: []ed25519.PublicKey{pub}}, status: managed.Status{Epoch: "e"}, streams: map[*http.Request]context.CancelFunc{}}

	// Preflight cache age raised to 7200s.
	opt := httptest.NewRequest(http.MethodOptions, "/api/session/open", nil)
	opt.Header.Set("Origin", issuer)
	ow := httptest.NewRecorder()
	a.ServeHTTP(ow, opt)
	if ow.Code != http.StatusNoContent || ow.Header().Get("Access-Control-Max-Age") != "7200" {
		t.Fatalf("unexpected preflight: %d %v", ow.Code, ow.Header())
	}

	now := time.Now()
	makeGrant := func(scope, subject string) string {
		g := managed.Grant{RegisteredClaims: jwt.RegisteredClaims{Issuer: issuer, Audience: jwt.ClaimStrings{"mac"}, Subject: subject, ID: managed.Random(), IssuedAt: jwt.NewNumericDate(now), ExpiresAt: jwt.NewNumericDate(now.Add(time.Minute))}, WorkerOrigin: a.Endpoint.Origin, Enrollment: "first", Epoch: "e", Login: "l", Scope: scope}
		tok, err := g.Sign(key)
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}
	body := `{"name":"` + f.sess.Name + `","max_messages":40,"include_capabilities":true,"include_artifacts":true}`
	call := func(tok string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/api/session/open", strings.NewReader(body))
		r.Header.Set("Origin", issuer)
		r.Header.Set("Authorization", "Bearer "+tok)
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		return w
	}

	// Valid chat grant succeeds with windows, pi_chat, capabilities, artifacts.
	w := call(makeGrant("chat", f.sess.InstanceID))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"protocol":1`) || !strings.Contains(w.Body.String(), `"available":true`) || !strings.Contains(w.Body.String(), `"capabilities"`) || !strings.Contains(w.Body.String(), `"artifacts"`) {
		t.Fatalf("expected valid open payload, got %d: %s", w.Code, w.Body.String())
	}

	// Wrong subject returns 410.
	if w = call(makeGrant("chat", "si_other")); w.Code != http.StatusGone {
		t.Fatalf("expected 410 for wrong subject, got %d", w.Code)
	}

	// Wrong scope (Resume / Sidebar) rejected.
	if w = call(makeGrant(managed.Resume, f.sess.InstanceID)); w.Code != http.StatusUnauthorized && w.Code != http.StatusForbidden {
		t.Fatalf("expected 401/403 for resume grant on open, got %d", w.Code)
	}
	if w = call(makeGrant(managed.Sidebar, f.sess.InstanceID)); w.Code != http.StatusForbidden && w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401/403 for sidebar grant on open, got %d", w.Code)
	}
}
