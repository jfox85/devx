package web

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	artifactpkg "github.com/jfox85/devx/artifact"
	"github.com/jfox85/devx/session"
)

// A worktree whose manifest read blocks (e.g. a macOS privacy prompt for
// ~/Documents) must not hang GET /api/sessions: the list returns within the
// manifest timeout, the blocked session is listed without artifact counts,
// healthy sessions keep theirs, and repeat polls don't pile up stuck reads.
func TestListSessionsDoesNotHangOnBlockedManifest(t *testing.T) {
	healthy := setupArtifactAPITest(t)
	if err := artifactpkg.SaveManifest(healthy, &artifactpkg.Manifest{
		Version:   artifactpkg.ManifestVersion,
		Session:   healthy.Name,
		Artifacts: []artifactpkg.Artifact{{ID: "a1", Title: "Shot", File: "a.png", Type: "screenshot", Focus: true, Created: time.Now()}},
	}); err != nil {
		t.Fatalf("SaveManifest: %v", err)
	}

	blockedPath := filepath.Join(t.TempDir(), "blocked-worktree")
	if err := os.MkdirAll(blockedPath, 0o755); err != nil {
		t.Fatal(err)
	}
	blocked := &session.Session{Name: "blocked", Branch: "blocked", Path: blockedPath}
	store, err := session.LoadSessions()
	if err != nil {
		t.Fatal(err)
	}
	store.Sessions[blocked.Name] = blocked
	if err := store.Overwrite(); err != nil {
		t.Fatal(err)
	}

	release := make(chan struct{})
	var blockedReads atomic.Int32
	origLoad, origTimeout := loadManifestForList, listManifestTimeout
	loadManifestForList = func(sess *session.Session) (*artifactpkg.Manifest, error) {
		if sess.Name == blocked.Name {
			blockedReads.Add(1)
			<-release
		}
		return origLoad(sess)
	}
	listManifestTimeout = 200 * time.Millisecond
	t.Cleanup(func() {
		close(release)
		loadManifestForList, listManifestTimeout = origLoad, origTimeout
	})

	list := func() map[string]sessionResponse {
		t.Helper()
		invalidateSessionListCache()
		w := httptest.NewRecorder()
		start := time.Now()
		handleListSessions(w, httptest.NewRequest("GET", "/api/sessions", nil))
		if elapsed := time.Since(start); elapsed > 3*time.Second {
			t.Fatalf("list took %s; a blocked manifest must not stall it", elapsed)
		}
		var body struct {
			Sessions []sessionResponse `json:"sessions"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode: %v (%s)", err, w.Body.String())
		}
		byName := map[string]sessionResponse{}
		for _, s := range body.Sessions {
			byName[s.Name] = s
		}
		return byName
	}

	got := list()
	if s, ok := got[blocked.Name]; !ok || s.ArtifactCount != 0 {
		t.Fatalf("blocked session = %+v (present=%v), want listed with 0 artifacts", s, ok)
	}
	if s := got[healthy.Name]; s.ArtifactCount != 1 || s.FocusedArtifactID != "a1" {
		t.Fatalf("healthy session = %+v, want 1 artifact focused on a1", s)
	}

	list()
	if n := blockedReads.Load(); n != 1 {
		t.Fatalf("blocked manifest read started %d times across two polls, want 1 (in-flight reads must be reused)", n)
	}
}
