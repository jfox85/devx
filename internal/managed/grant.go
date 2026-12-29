// Package managed defines the narrow contract between an enrolled worker and
// the optional owner UI. No DevX runtime is linked into the manager.
package managed

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/jfox85/devx/internal/directory"
)

const Version = 1
const Lifetime = 5 * time.Minute
const Create = "create-pi"
const Probe = "probe"
const Terminal = "terminal-v1"
const Resume = "resume"
const FullResume = "resume-full"
const ResumeLifetime = 30 * time.Second

type Endpoint struct {
	Origin     string
	Enrollment string
}

// CreateProject is a worker-local opt-in. Only the alias is advertised.
type CreateProject struct {
	Path          string
	PrepareLayout string
}
type Config struct {
	HeartbeatRelay  string
	AllowSidebar    bool
	RemovalBinary   string
	ExternalDomain  string
	PreviewFile     string
	AllowAgyChat    bool
	AllowAgentYolo  bool
	CreateProjects  map[string]CreateProject
	Manager         string
	Worker          string
	Endpoint        Endpoint
	PublicKeys      []ed25519.PublicKey
	Reporter        string
	AllowResume     bool
	AllowTerminal   bool
	FullResumeTmuxp string
}
type SidebarState struct {
	DisplayName   string `json:"display_name,omitempty"`
	HasRoutes     bool   `json:"has_routes,omitempty"`
	Editable      bool   `json:"editable,omitempty"`
	Deletable     bool   `json:"deletable,omitempty"`
	Done          bool   `json:"done,omitempty"`
	Pinned        bool   `json:"pinned,omitempty"`
	SnoozedUntil  string `json:"snoozed_until,omitempty"`
	AttentionAt   string `json:"attention_at,omitempty"`
	AttentionSeen bool   `json:"attention_seen,omitempty"`
	AttentionKind string `json:"attention_kind,omitempty"`
}
type Heartbeat struct {
	Catalog      Catalog                 `json:"catalog"`
	Projects     []string                `json:"projects,omitempty"`
	Terminal     bool                    `json:"terminal_v1,omitempty"`
	Sidebar      map[string]SidebarState `json:"sidebar,omitempty"`
	ResumeEpoch  string                  `json:"resume_epoch,omitempty"`
	Version      int
	Enrollment   string
	Features     []string
	Availability map[string]string `json:"availability,omitempty"`
}
type Status struct {
	Epoch   string
	Revoked []string
}

const Sidebar = "sidebar"

type Grant struct {
	Action  string `json:"action,omitempty"`
	Model   string `json:"model,omitempty"`
	Yolo    bool   `json:"yolo,omitempty"`
	Project string `json:"project,omitempty"`
	Layout  string `json:"layout,omitempty"`
	jwt.RegisteredClaims
	WorkerOrigin string
	Enrollment   string
	Epoch        string
	Login        string
	Scope        string
	ResumeEpoch  string `json:"resume_epoch,omitempty"`
	Name         string `json:"name,omitempty"`
	Agent        string `json:"agent,omitempty"`
}

func Random() string {
	var b [32]byte
	rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}
func Origin(s string) bool { return strings.HasPrefix(s, "https://") && directory.ValidOrigin(s) }
func (g Grant) Sign(key ed25519.PrivateKey) (string, error) {
	return jwt.NewWithClaims(jwt.SigningMethodEdDSA, g).SignedString(key)
}
func (c Config) Verify(token string) (Grant, error) {
	for _, key := range c.PublicKeys {
		var g Grant
		_, err := jwt.ParseWithClaims(token, &g, func(*jwt.Token) (any, error) { return key, nil },
			jwt.WithValidMethods([]string{"EdDSA"}), jwt.WithIssuer(c.Manager), jwt.WithAudience(c.Worker), jwt.WithExpirationRequired(), jwt.WithIssuedAt())
		if err == nil && g.IssuedAt != nil && g.ExpiresAt.Sub(g.IssuedAt.Time) <= Lifetime &&
			g.WorkerOrigin == c.Endpoint.Origin && g.Enrollment == c.Endpoint.Enrollment && g.Login != "" && g.Epoch != "" && c.allows(g) {
			return g, nil
		}
	}
	return Grant{}, errors.New("invalid grant")
}

func (c Config) allows(g Grant) bool {
	if g.Scope == Create {
		_, allowed := c.CreateProjects[g.Project]
		return allowed && c.AllowResume && g.Subject == Create && g.ID != "" && g.ResumeEpoch != "" && directory.ValidID.MatchString(g.Name) && directory.ValidID.MatchString(g.Project) && g.ExpiresAt.Sub(g.IssuedAt.Time) <= ResumeLifetime
	}
	if g.Scope == Probe {
		return g.Subject == Probe
	}
	if !strings.HasPrefix(g.Subject, "si_") || !directory.ValidID.MatchString(g.Subject) {
		return false
	}
	if g.Scope == Terminal {
		return c.AllowTerminal && g.Name != "" && g.ID != ""
	}
	if g.Scope == "chat" {
		return true
	}
	if !c.AllowResume || g.ID == "" || g.ResumeEpoch == "" || g.ExpiresAt.Sub(g.IssuedAt.Time) > ResumeLifetime {
		return false
	}
	switch g.Scope {
	case Sidebar:
		return c.AllowSidebar && g.Name != "" && g.Action != ""
	case Resume:
		return g.Layout == ""
	case FullResume:
		return c.FullResumeTmuxp != "" && directory.ValidToken.MatchString(g.Layout)
	default:
		return false
	}
}

func ValidAction(action string) bool {
	switch action {
	case "seen", "pin", "unpin", "rename", "done", "reopen", "snooze", "wake", "dismiss", "undo", "delete":
		return true
	}
	return false
}
