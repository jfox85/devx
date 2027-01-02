package managed

import (
	"crypto/ed25519"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// Verify decides whether a worker trusts a token from the network. Each refusal
// test starts from a grant that is accepted and breaks one property, so the
// refusal can only come from that property.

const (
	testManager  = "https://manager.invalid"
	testInstance = "si_0123456789abcdef01234567"
)

func testKey(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	return pub, key
}

// fullConfig opts in to every feature, so a scope is never refused merely
// because the worker has it switched off.
func fullConfig(keys ...ed25519.PublicKey) Config {
	return Config{
		Manager:         testManager,
		Worker:          "mac",
		Endpoint:        Endpoint{Origin: "https://mac.invalid", Enrollment: "first"},
		PublicKeys:      keys,
		AllowResume:     true,
		AllowTerminal:   true,
		AllowSidebar:    true,
		FullResumeTmuxp: "/opt/tmuxp",
		CreateProjects:  map[string]CreateProject{"app": {Path: "/srv/app"}},
	}
}

// issued is on a whole second because JWT times are: the lifetimes below are
// then exact, and the tests do not depend on where in a second they run.
func issued() time.Time { return time.Now().Truncate(time.Second) }

func setLifetime(g *Grant, d time.Duration) {
	g.ExpiresAt = jwt.NewNumericDate(g.IssuedAt.Add(d))
}

// validGrant returns a grant fullConfig accepts for scope.
func validGrant(scope string) Grant {
	g := Grant{
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:   testManager,
			Audience: jwt.ClaimStrings{"mac"},
			Subject:  testInstance,
			ID:       "once",
			IssuedAt: jwt.NewNumericDate(issued()),
		},
		WorkerOrigin: "https://mac.invalid",
		Enrollment:   "first",
		Epoch:        "epoch",
		Login:        "login",
		Scope:        scope,
		ResumeEpoch:  "boot",
		Name:         "feature",
	}
	setLifetime(&g, ResumeLifetime)
	switch scope {
	case Probe:
		g.Subject = Probe
	case Create:
		g.Subject, g.Project = Create, "app"
	case Sidebar:
		g.Action = "pin"
	case FullResume:
		g.Layout = strings.Repeat("A", 43)
	}
	return g
}

func sign(t *testing.T, g Grant, key ed25519.PrivateKey) string {
	t.Helper()
	token, err := g.Sign(key)
	if err != nil {
		t.Fatal(err)
	}
	return token
}

// wantRefused also checks that no claims leak out with the error.
func wantRefused(t *testing.T, c Config, token string) {
	t.Helper()
	g, err := c.Verify(token)
	if err == nil {
		t.Fatal("grant was accepted")
	}
	if g.Login != "" || g.Subject != "" || g.Scope != "" {
		t.Fatalf("refused grant returned claims: %+v", g)
	}
}

func TestVerifyAcceptsEveryScopeItsWorkerAllows(t *testing.T) {
	pub, key := testKey(t)
	for _, scope := range []string{"chat", Probe, Terminal, Resume, FullResume, Sidebar, Create} {
		t.Run(scope, func(t *testing.T) {
			want := validGrant(scope)
			got, err := fullConfig(pub).Verify(sign(t, want, key))
			if err != nil {
				t.Fatal(err)
			}
			if got.Scope != scope || got.Subject != want.Subject || got.Login != want.Login {
				t.Fatalf("got %+v", got)
			}
		})
	}
}

func TestVerifyRefusesTokensTheManagerDidNotSign(t *testing.T) {
	pub, key := testKey(t)
	_, otherKey := testKey(t)
	c := fullConfig(pub)
	g := validGrant("chat")
	good := sign(t, g, key)
	if _, err := c.Verify(good); err != nil {
		t.Fatal(err)
	}

	t.Run("another key", func(t *testing.T) { wantRefused(t, c, sign(t, g, otherKey)) })
	t.Run("claims swapped under a good signature", func(t *testing.T) {
		changed := g
		changed.Login = "someone-else"
		parts := strings.Split(good, ".")
		parts[1] = strings.Split(sign(t, changed, otherKey), ".")[1]
		wantRefused(t, c, strings.Join(parts, "."))
	})
	t.Run("unsigned", func(t *testing.T) {
		token, err := jwt.NewWithClaims(jwt.SigningMethodNone, g).SignedString(jwt.UnsafeAllowNoneSignatureType)
		if err != nil {
			t.Fatal(err)
		}
		wantRefused(t, c, token)
	})
	t.Run("public key used as an HMAC secret", func(t *testing.T) {
		token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, g).SignedString([]byte(pub))
		if err != nil {
			t.Fatal(err)
		}
		wantRefused(t, c, token)
	})
	t.Run("no keys enrolled", func(t *testing.T) { wantRefused(t, fullConfig(), good) })
	t.Run("empty", func(t *testing.T) { wantRefused(t, c, "") })
}

// During a key rotation a worker trusts two keys; either may have signed.
func TestVerifyTriesEveryEnrolledKey(t *testing.T) {
	oldPub, oldKey := testKey(t)
	newPub, newKey := testKey(t)
	c := fullConfig(oldPub, newPub)
	for name, key := range map[string]ed25519.PrivateKey{"first": oldKey, "second": newKey} {
		if _, err := c.Verify(sign(t, validGrant("chat"), key)); err != nil {
			t.Errorf("%s key: %v", name, err)
		}
	}
	wantRefused(t, fullConfig(newPub), sign(t, validGrant("chat"), oldKey))
}

func TestVerifyRefusesGrantsNotMeantForThisWorker(t *testing.T) {
	pub, key := testKey(t)
	for name, change := range map[string]func(*Grant){
		"other issuer":        func(g *Grant) { g.Issuer = "https://other.invalid" },
		"no issuer":           func(g *Grant) { g.Issuer = "" },
		"other audience":      func(g *Grant) { g.Audience = jwt.ClaimStrings{"other"} },
		"no audience":         func(g *Grant) { g.Audience = nil },
		"other worker origin": func(g *Grant) { g.WorkerOrigin = "https://other.invalid" },
		"other enrollment":    func(g *Grant) { g.Enrollment = "replacement" },
		"no login":            func(g *Grant) { g.Login = "" },
		"no epoch":            func(g *Grant) { g.Epoch = "" },
	} {
		t.Run(name, func(t *testing.T) {
			g := validGrant("chat")
			change(&g)
			wantRefused(t, fullConfig(pub), sign(t, g, key))
		})
	}
}

func TestVerifyBoundsGrantTimes(t *testing.T) {
	pub, key := testKey(t)
	c := fullConfig(pub)
	for name, change := range map[string]func(*Grant){
		"expired": func(g *Grant) {
			g.IssuedAt = jwt.NewNumericDate(issued().Add(-2 * time.Minute))
			setLifetime(g, time.Minute)
		},
		"issued in the future": func(g *Grant) {
			g.IssuedAt = jwt.NewNumericDate(issued().Add(time.Hour))
			setLifetime(g, time.Minute)
		},
		"never expires":   func(g *Grant) { g.ExpiresAt = nil },
		"no issue time":   func(g *Grant) { g.IssuedAt = nil },
		"lives too long":  func(g *Grant) { setLifetime(g, Lifetime+time.Second) },
		"lives for years": func(g *Grant) { setLifetime(g, 10*365*24*time.Hour) },
	} {
		t.Run(name, func(t *testing.T) {
			g := validGrant("chat")
			change(&g)
			wantRefused(t, c, sign(t, g, key))
		})
	}
	t.Run("longest allowed", func(t *testing.T) {
		g := validGrant("chat")
		setLifetime(&g, Lifetime)
		if _, err := c.Verify(sign(t, g, key)); err != nil {
			t.Fatal(err)
		}
	})
}

// Scopes that change something are single use. They need an ID to be recorded
// as used, the worker's boot epoch, and a lifetime shorter than a chat grant's.
func TestVerifyHoldsSingleUseScopesToStricterLimits(t *testing.T) {
	pub, key := testKey(t)
	c := fullConfig(pub)
	for _, scope := range []string{Resume, FullResume, Sidebar, Create} {
		for name, change := range map[string]func(*Grant){
			"lives too long":  func(g *Grant) { setLifetime(g, ResumeLifetime+time.Second) },
			"no id":           func(g *Grant) { g.ID = "" },
			"no resume epoch": func(g *Grant) { g.ResumeEpoch = "" },
		} {
			t.Run(scope+"/"+name, func(t *testing.T) {
				g := validGrant(scope)
				change(&g)
				wantRefused(t, c, sign(t, g, key))
			})
		}
	}
}

func TestVerifyRefusesScopesTheWorkerDidNotOptInTo(t *testing.T) {
	pub, key := testKey(t)
	for _, tc := range []struct {
		name   string
		scopes []string
		off    func(*Config)
	}{
		{"terminal", []string{Terminal}, func(c *Config) { c.AllowTerminal = false }},
		{"resume", []string{Resume, FullResume, Sidebar, Create}, func(c *Config) { c.AllowResume = false }},
		{"sidebar", []string{Sidebar}, func(c *Config) { c.AllowSidebar = false }},
		{"full resume", []string{FullResume}, func(c *Config) { c.FullResumeTmuxp = "" }},
		{"project", []string{Create}, func(c *Config) { c.CreateProjects = nil }},
	} {
		for _, scope := range tc.scopes {
			t.Run(tc.name+" off/"+scope, func(t *testing.T) {
				c := fullConfig(pub)
				tc.off(&c)
				wantRefused(t, c, sign(t, validGrant(scope), key))
			})
		}
	}
}

func TestVerifyRefusesMalformedScopes(t *testing.T) {
	pub, key := testKey(t)
	for _, tc := range []struct {
		name, scope string
		change      func(*Grant)
	}{
		{"unknown scope", "admin", func(*Grant) {}},
		{"no scope", "", func(*Grant) {}},
		{"probe naming a session", Probe, func(g *Grant) { g.Subject = testInstance }},
		{"chat without a session", "chat", func(g *Grant) { g.Subject = Probe }},
		{"chat with a path as its session", "chat", func(g *Grant) { g.Subject = "si_../../etc" }},
		{"terminal without a name", Terminal, func(g *Grant) { g.Name = "" }},
		{"terminal without an id", Terminal, func(g *Grant) { g.ID = "" }},
		{"sidebar without an action", Sidebar, func(g *Grant) { g.Action = "" }},
		{"sidebar without a name", Sidebar, func(g *Grant) { g.Name = "" }},
		{"plain resume with a layout", Resume, func(g *Grant) { g.Layout = strings.Repeat("A", 43) }},
		{"full resume without a layout", FullResume, func(g *Grant) { g.Layout = "" }},
		{"create for a session", Create, func(g *Grant) { g.Subject = testInstance }},
		{"create in an unlisted project", Create, func(g *Grant) { g.Project = "other" }},
		{"create with a path as its name", Create, func(g *Grant) { g.Name = "../escape" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := validGrant(tc.scope)
			tc.change(&g)
			wantRefused(t, fullConfig(pub), sign(t, g, key))
		})
	}
}
