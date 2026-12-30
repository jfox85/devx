package web

import (
	"encoding/json"
	"io"
	"log"
	"mime"
	"net/http"
	"net/url"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	artifactpkg "github.com/jfox85/devx/artifact"
	"github.com/jfox85/devx/session"
)

func registerArtifactRoutes(mux *http.ServeMux) {
	registerArtifactRoutesWithHub(mux, nil)
}

func registerArtifactRoutesWithHub(mux *http.ServeMux, hub *sseHub) {
	mux.HandleFunc("GET /api/artifacts", handleListArtifacts)
	mux.HandleFunc("GET /api/artifacts/item", handleGetArtifact)
	mux.HandleFunc("DELETE /api/artifacts/item", func(w http.ResponseWriter, r *http.Request) {
		handleRemoveArtifactWithHub(w, r, hub)
	})
	mux.HandleFunc("GET /api/artifacts/file", handleServeArtifactByID)
	mux.HandleFunc("POST /api/artifacts/upload", func(w http.ResponseWriter, r *http.Request) {
		handleUploadArtifactWithHub(w, r, hub)
	})
	mux.HandleFunc("POST /api/artifacts/rename", func(w http.ResponseWriter, r *http.Request) {
		handleRenameArtifactWithHub(w, r, hub)
	})
	mux.HandleFunc("POST /api/artifacts/archive", func(w http.ResponseWriter, r *http.Request) {
		handleArchiveArtifactWithHub(w, r, hub)
	})
	mux.HandleFunc("POST /api/artifacts/seen", handleMarkArtifactsSeen)
	mux.HandleFunc("DELETE /api/artifacts/focus", handleClearArtifactFocus)
	mux.HandleFunc("/sessions/", handleServeSessionArtifact)
}

func broadcastArtifactEvent(hub *sseHub, sessionName, artifactID, title string, focus bool) {
	if hub == nil {
		return
	}
	payload, _ := json.Marshal(artifactNotifyEvent{Session: sessionName, ArtifactID: artifactID, Title: title, Focus: focus})
	hub.broadcastEvent("artifact", string(payload))
}

func artifactSessionFromRequest(w http.ResponseWriter, r *http.Request) (*session.Session, bool) {
	name := r.URL.Query().Get("session")
	if name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "session query param required"})
		return nil, false
	}
	store, err := session.LoadSessions()
	if err != nil {
		log.Printf("failed to load sessions for artifact request: %v", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to load sessions"})
		return nil, false
	}
	sess, ok := store.GetSession(name)
	if !ok || !permitted(r.Context(), sess) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "session not found"})
		return nil, false
	}
	return sess, true
}

func handleListArtifacts(w http.ResponseWriter, r *http.Request) {
	sess, ok := artifactSessionFromRequest(w, r)
	if !ok {
		return
	}
	manifest, err := artifactpkg.LoadManifest(sess)
	if err != nil {
		log.Printf("failed to load artifact manifest for session %q: %v", sess.Name, err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to load artifact manifest"})
		return
	}
	items := artifactpkg.Filter(manifest.Artifacts, artifactpkg.FilterOptions{
		Type:   r.URL.Query().Get("type"),
		Tag:    r.URL.Query().Get("tag"),
		Agent:  r.URL.Query().Get("agent"),
		Search: r.URL.Query().Get("search"),
		Folder: r.URL.Query().Get("folder"),
	})
	writeJSON(w, http.StatusOK, map[string]any{"session": sess.Name, "artifacts": artifactpkg.WithComputedFields(sess.Name, items)})
}

func handleGetArtifact(w http.ResponseWriter, r *http.Request) {
	sess, ok := artifactSessionFromRequest(w, r)
	if !ok {
		return
	}
	id := r.URL.Query().Get("id")
	if id == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "id query param required"})
		return
	}
	manifest, err := artifactpkg.LoadManifest(sess)
	if err != nil {
		log.Printf("failed to load artifact manifest for session %q: %v", sess.Name, err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to load artifact manifest"})
		return
	}
	a, _ := artifactpkg.Find(manifest, id)
	if a == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "artifact not found"})
		return
	}
	writeJSON(w, http.StatusOK, artifactpkg.WithComputedFields(sess.Name, []artifactpkg.Artifact{*a})[0])
}

func handleRemoveArtifact(w http.ResponseWriter, r *http.Request) {
	handleRemoveArtifactWithHub(w, r, nil)
}

func handleRemoveArtifactWithHub(w http.ResponseWriter, r *http.Request, hub *sseHub) {
	sess, ok := artifactSessionFromRequest(w, r)
	if !ok {
		return
	}
	id := r.URL.Query().Get("id")
	if id == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "id query param required"})
		return
	}
	if _, err := artifactpkg.Remove(sess, id); err != nil {
		log.Printf("failed to remove artifact %q for session %q: %v", id, sess.Name, err)
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "failed to remove artifact"})
		return
	}
	invalidateSessionListCache()
	broadcastArtifactEvent(hub, sess.Name, id, "", false)
	w.WriteHeader(http.StatusNoContent)
}

func handleServeArtifactByID(w http.ResponseWriter, r *http.Request) {
	sess, ok := artifactSessionFromRequest(w, r)
	if !ok {
		return
	}
	id := r.URL.Query().Get("id")
	if id == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "id query param required"})
		return
	}
	manifest, err := artifactpkg.LoadManifest(sess)
	if err != nil {
		log.Printf("failed to load artifact manifest for session %q: %v", sess.Name, err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to load artifact manifest"})
		return
	}
	a, _ := artifactpkg.Find(manifest, id)
	if a == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "artifact not found"})
		return
	}
	serveManifestArtifactFile(w, r, sess, a.File)
}

func handleServeSessionArtifact(w http.ResponseWriter, r *http.Request) {
	if !strings.HasPrefix(r.URL.Path, "/sessions/") {
		http.NotFound(w, r)
		return
	}
	rawPath := r.URL.RawPath
	if rawPath == "" {
		rawPath = r.URL.EscapedPath()
	}
	rest := strings.TrimPrefix(rawPath, "/sessions/")
	encodedSession, encodedFile, ok := strings.Cut(rest, "/artifacts/")
	if !ok || encodedSession == "" || encodedFile == "" {
		http.NotFound(w, r)
		return
	}
	name, err := url.PathUnescape(encodedSession)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	file, err := url.PathUnescape(encodedFile)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	store, err := session.LoadSessions()
	if err != nil {
		log.Printf("failed to load sessions for artifact file request: %v", err)
		http.Error(w, "failed to load sessions", http.StatusInternalServerError)
		return
	}
	sess, ok := store.GetSession(name)
	if !ok {
		http.NotFound(w, r)
		return
	}
	serveManifestArtifactFile(w, r, sess, file)
}

func serveManifestArtifactFile(w http.ResponseWriter, r *http.Request, sess *session.Session, rel string) {
	manifest, err := artifactpkg.LoadManifest(sess)
	if err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	cleanRel := filepath.ToSlash(filepath.Clean(rel))
	allowed := cleanRel == "theme.css"
	for _, a := range manifest.Artifacts {
		if filepath.ToSlash(filepath.Clean(a.File)) == cleanRel {
			allowed = true
			break
		}
		for _, ref := range a.Assets {
			if filepath.ToSlash(filepath.Clean(ref)) == cleanRel {
				allowed = true
				break
			}
		}
		if allowed {
			break
		}
	}
	if !allowed {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	abs, err := artifactpkg.SecureExistingPath(artifactpkg.DirForSession(sess), cleanRel)
	if err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'; img-src 'self' data: blob:; media-src 'self' blob:; style-src 'unsafe-inline'; font-src 'self';")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.Query().Get("download") == "1" {
		// Attachment disposition makes downloads work where <a download> is
		// ignored (iOS Safari, installed PWAs) and never renders the file inline.
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(cleanRel)}))
	}
	http.ServeFile(w, r, abs)
}

func handleUploadArtifact(w http.ResponseWriter, r *http.Request) {
	handleUploadArtifactWithHub(w, r, nil)
}

func handleUploadArtifactWithHub(w http.ResponseWriter, r *http.Request, hub *sseHub) {
	sess, ok := artifactSessionFromRequest(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 20<<20)
	if err := r.ParseMultipartForm(20 << 20); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "failed to parse form"})
		return
	}
	if r.MultipartForm != nil {
		defer func() { _ = r.MultipartForm.RemoveAll() }()
	}
	artifactType := r.FormValue("type")
	title := r.FormValue("title")
	retention := r.FormValue("retention")
	tags := artifactpkg.ParseTags(r.FormValue("tags"))
	summary := r.FormValue("summary")
	folder := r.FormValue("folder")

	var added []artifactpkg.ListItem
	var addedIDs []string
	rollbackAdded := func() error {
		var firstErr error
		for i := len(addedIDs) - 1; i >= 0; i-- {
			id := addedIDs[i]
			if _, err := artifactpkg.Remove(sess, id); err != nil {
				log.Printf("failed to roll back artifact %q for session %q: %v", id, sess.Name, err)
				if firstErr == nil {
					firstErr = err
				}
			}
		}
		return firstErr
	}
	if text := r.FormValue("text"); text != "" {
		if title == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "title is required for text artifacts"})
			return
		}
		format := strings.TrimPrefix(strings.TrimSpace(r.FormValue("format")), ".")
		if format == "" {
			format = "md"
		}
		dest := artifactpkg.Slugify(title) + "." + format
		a, err := artifactpkg.Add(sess, artifactpkg.AddOptions{Source: "-", Reader: strings.NewReader(text), Destination: dest, Folder: folder, Type: artifactType, Title: title, Summary: summary, Agent: "human", Retention: retention, Tags: tags})
		if err != nil {
			log.Printf("failed to create text artifact for session %q: %v", sess.Name, err)
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "failed to create artifact"})
			return
		}
		addedIDs = append(addedIDs, a.ID)
		added = append(added, artifactpkg.WithComputedFields(sess.Name, []artifactpkg.Artifact{a})[0])
	}

	files := r.MultipartForm.File["file"]
	for _, header := range files {
		file, err := header.Open()
		if err != nil {
			if rollbackErr := rollbackAdded(); rollbackErr != nil {
				log.Printf("failed to roll back artifact upload for session %q after open error %v: %v", sess.Name, err, rollbackErr)
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to roll back partial artifact upload"})
				return
			}
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "failed to open uploaded file"})
			return
		}
		itemTitle := title
		if itemTitle == "" || len(files) > 1 {
			itemTitle = strings.TrimSuffix(header.Filename, filepath.Ext(header.Filename))
			if itemTitle == "" {
				itemTitle = header.Filename
			}
		}
		itemType := artifactType
		if itemType == "" {
			itemType = artifactpkg.DetectType(header.Filename)
		}
		dest := artifactpkg.DefaultDestination(itemType, header.Filename)
		a, addErr := artifactpkg.Add(sess, artifactpkg.AddOptions{Source: header.Filename, Reader: file, Destination: dest, Folder: folder, Type: itemType, Title: itemTitle, Summary: summary, Agent: "human", Retention: retention, Tags: tags})
		_ = file.Close()
		if addErr != nil {
			if rollbackErr := rollbackAdded(); rollbackErr != nil {
				log.Printf("failed to roll back artifact upload for session %q after add error %v: %v", sess.Name, addErr, rollbackErr)
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to roll back partial artifact upload"})
				return
			}
			log.Printf("failed to create uploaded artifact for session %q: %v", sess.Name, addErr)
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "failed to create artifact"})
			return
		}
		addedIDs = append(addedIDs, a.ID)
		added = append(added, artifactpkg.WithComputedFields(sess.Name, []artifactpkg.Artifact{a})[0])
	}
	if len(added) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "file or text is required"})
		return
	}
	invalidateSessionListCache()
	last := added[len(added)-1]
	broadcastArtifactEvent(hub, sess.Name, last.ID, last.Title, false)
	writeJSON(w, http.StatusCreated, map[string]any{"artifacts": added})
}

type renameArtifactRequest struct {
	Title     *string  `json:"title"`
	Type      *string  `json:"type"`
	Summary   *string  `json:"summary"`
	Tags      []string `json:"tags"`
	TagsSet   bool     `json:"-"`
	Retention *string  `json:"retention"`
}

func handleRenameArtifact(w http.ResponseWriter, r *http.Request) {
	handleRenameArtifactWithHub(w, r, nil)
}

func handleRenameArtifactWithHub(w http.ResponseWriter, r *http.Request, hub *sseHub) {
	sess, ok := artifactSessionFromRequest(w, r)
	if !ok {
		return
	}
	id := r.URL.Query().Get("id")
	if id == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "id query param required"})
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "request body too large"})
		return
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	var req renameArtifactRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	_, req.TagsSet = raw["tags"]
	updated, err := artifactpkg.UpdateMetadata(sess, id, artifactpkg.MetadataUpdate{Title: req.Title, Type: req.Type, Summary: req.Summary, Tags: req.Tags, TagsSet: req.TagsSet, Retention: req.Retention})
	if err != nil {
		log.Printf("failed to update artifact %q for session %q: %v", id, sess.Name, err)
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "failed to update artifact"})
		return
	}
	invalidateSessionListCache()
	broadcastArtifactEvent(hub, sess.Name, updated.ID, updated.Title, updated.Focus)
	writeJSON(w, http.StatusOK, artifactpkg.WithComputedFields(sess.Name, []artifactpkg.Artifact{updated})[0])
}

func handleArchiveArtifact(w http.ResponseWriter, r *http.Request) {
	handleArchiveArtifactWithHub(w, r, nil)
}

func handleArchiveArtifactWithHub(w http.ResponseWriter, r *http.Request, hub *sseHub) {
	sess, ok := artifactSessionFromRequest(w, r)
	if !ok {
		return
	}
	id := r.URL.Query().Get("id")
	if id == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "id query param required"})
		return
	}
	updated, err := artifactpkg.SetRetention(sess, id, artifactpkg.ArchiveRetention)
	if err != nil {
		log.Printf("failed to archive artifact %q for session %q: %v", id, sess.Name, err)
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "failed to archive artifact"})
		return
	}
	invalidateSessionListCache()
	broadcastArtifactEvent(hub, sess.Name, updated.ID, updated.Title, updated.Focus)
	writeJSON(w, http.StatusOK, artifactpkg.WithComputedFields(sess.Name, []artifactpkg.Artifact{updated})[0])
}

func handleClearArtifactFocus(w http.ResponseWriter, r *http.Request) {
	sess, ok := artifactSessionFromRequest(w, r)
	if !ok {
		return
	}
	if err := artifactpkg.ClearFocus(sess); err != nil {
		log.Printf("failed to clear artifact focus for session %q: %v", sess.Name, err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to clear artifact focus"})
		return
	}
	if err := clearArtifactAttentionFlag(sess.Name); err != nil {
		log.Printf("failed to clear artifact attention for session %q: %v", sess.Name, err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to clear artifact attention"})
		return
	}
	invalidateSessionListCache()
	w.WriteHeader(http.StatusNoContent)
}

func clearArtifactAttentionFlag(name string) error {
	store, err := session.LoadSessions()
	if err != nil {
		return err
	}
	return store.UpdateSession(name, func(s *session.Session) {
		if s.AttentionSource == "artifact" {
			s.ResetAttention()
		}
	})
}

func handleMarkArtifactsSeen(w http.ResponseWriter, r *http.Request) {
	sess, ok := artifactSessionFromRequest(w, r)
	if !ok {
		return
	}
	manifest, err := artifactpkg.LoadManifest(sess)
	if err != nil {
		log.Printf("failed to load artifact manifest for session %q: %v", sess.Name, err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to load artifact manifest"})
		return
	}
	if err := markArtifactsSeen(sess.Name, manifest); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to mark artifacts seen"})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func markArtifactsSeen(sessionName string, manifest *artifactpkg.Manifest) error {
	latest := latestArtifactCreatedAt(manifest)
	store, err := session.LoadSessions()
	if err != nil {
		return err
	}
	current, ok := store.Sessions[sessionName]
	if !ok {
		return nil
	}
	if (latest.IsZero() || !latest.After(current.LastArtifactSeenAt)) && current.AttentionSource != "artifact" {
		return nil
	}
	if err := store.Mutate(func(fresh *session.SessionStore) error {
		s, ok := fresh.Sessions[sessionName]
		if !ok {
			return nil
		}
		if latest.After(s.LastArtifactSeenAt) {
			s.LastArtifactSeenAt = latest
		}
		if s.AttentionSource == "artifact" {
			s.ResetAttention()
		}
		return nil
	}); err != nil {
		return err
	}
	invalidateSessionListCache()
	return nil
}

func latestArtifactCreatedAt(manifest *artifactpkg.Manifest) time.Time {
	var latest time.Time
	if manifest == nil {
		return latest
	}
	for _, a := range manifest.Artifacts {
		if a.Created.After(latest) {
			latest = a.Created
		}
	}
	return latest
}

// listManifestTimeout bounds how long the session list waits for one
// session's artifact manifest. Reading a worktree can block indefinitely: a
// macOS privacy (TCC) prompt for ~/Documents, a stalled network mount or a
// sleeping external disk. Without a bound, one such session hangs the whole
// sidebar on "loading...". The list shows that session with no artifact counts
// rather than waiting.
var listManifestTimeout = 750 * time.Millisecond

// loadManifestForList is the manifest loader used by the list path; tests swap it.
var loadManifestForList = artifactpkg.LoadManifest

// manifestReads deduplicates in-flight manifest reads per session and path. A
// blocked read can't be cancelled, only abandoned, so without this every list
// poll would start another goroutine stuck behind the same prompt. Later
// callers wait on the existing read (bounded by their own deadline) instead.
// The key includes the session name because LoadManifest validates the
// manifest against the caller's session, and two sessions can share a path.
var manifestReads = struct {
	sync.Mutex
	inflight map[string]*manifestRead
}{inflight: map[string]*manifestRead{}}

type manifestRead struct {
	done     chan struct{}
	manifest *artifactpkg.Manifest
	err      error
}

// startManifestRead begins (or joins) the background read of sess's manifest.
func startManifestRead(sess *session.Session) *manifestRead {
	key := sess.Name + "\x00" + artifactpkg.ManifestPath(sess)
	manifestReads.Lock()
	defer manifestReads.Unlock()
	if read, running := manifestReads.inflight[key]; running {
		return read
	}
	read := &manifestRead{done: make(chan struct{})}
	manifestReads.inflight[key] = read
	load := loadManifestForList
	go func() {
		read.manifest, read.err = load(sess)
		manifestReads.Lock()
		delete(manifestReads.inflight, key)
		manifestReads.Unlock()
		close(read.done)
	}()
	return read
}

// awaitManifest waits for read until deadline. ok is false when the read
// failed or did not finish in time.
func awaitManifest(sess *session.Session, read *manifestRead, deadline time.Time) (*artifactpkg.Manifest, bool) {
	// A read that already finished wins even if the shared deadline has
	// passed (select would otherwise pick randomly between the two).
	select {
	case <-read.done:
		return read.manifest, read.err == nil
	default:
	}
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	select {
	case <-read.done:
		return read.manifest, read.err == nil
	case <-timer.C:
		log.Printf("sessions: artifact manifest for %q still unreadable; listing it without artifact counts", sess.Name)
		return nil, false
	}
}

// prefetchManifests starts every session's manifest read at once so a list
// request waits at most one listManifestTimeout in total, not one per
// blocked session.
func prefetchManifests(sessions map[string]*session.Session) map[string]*manifestRead {
	reads := make(map[string]*manifestRead, len(sessions))
	for name, sess := range sessions {
		reads[name] = startManifestRead(sess)
	}
	return reads
}

func artifactCountAndFocus(sess *session.Session) (int, string, int) {
	return artifactCountAndFocusFrom(sess, startManifestRead(sess), time.Now().Add(listManifestTimeout))
}

func artifactCountAndFocusFrom(sess *session.Session, read *manifestRead, deadline time.Time) (int, string, int) {
	manifest, ok := awaitManifest(sess, read, deadline)
	if !ok {
		return 0, "", 0
	}
	focused := ""
	unseen := 0
	for _, a := range manifest.Artifacts {
		if a.Focus && focused == "" {
			focused = a.ID
		}
		if a.Created.After(sess.LastArtifactSeenAt) {
			unseen++
		}
	}
	return len(manifest.Artifacts), focused, unseen
}
