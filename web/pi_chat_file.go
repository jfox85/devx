package web

import (
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// piChatFileBytes caps a local file previewed from a chat message.
const piChatFileBytes = 25 << 20

// Chat replies often link local files (agy writes [plan.md](file:///…)). The
// chat may preview only files under the session worktree (or the folder a
// no-worktree session runs in), or, for agy, under
// its current conversation folder (where agy keeps plans, walkthroughs and
// screenshots). Everything else stays a plain path in the message.
var piChatFileTypes = map[string]string{
	".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif", ".webp": "image/webp",
	".mp4": "video/mp4", ".webm": "video/webm", ".mov": "video/quicktime", ".pdf": "application/pdf",
	".md": "text/plain; charset=utf-8", ".txt": "text/plain; charset=utf-8", ".log": "text/plain; charset=utf-8",
	".diff": "text/plain; charset=utf-8", ".patch": "text/plain; charset=utf-8", ".json": "text/plain; charset=utf-8",
	".csv": "text/plain; charset=utf-8", ".yaml": "text/plain; charset=utf-8", ".yml": "text/plain; charset=utf-8",
	".toml": "text/plain; charset=utf-8", ".go": "text/plain; charset=utf-8", ".js": "text/plain; charset=utf-8",
	".mjs": "text/plain; charset=utf-8", ".ts": "text/plain; charset=utf-8", ".tsx": "text/plain; charset=utf-8",
	".jsx": "text/plain; charset=utf-8", ".py": "text/plain; charset=utf-8", ".sh": "text/plain; charset=utf-8",
	".kt": "text/plain; charset=utf-8", ".swift": "text/plain; charset=utf-8", ".css": "text/plain; charset=utf-8",
	".sql": "text/plain; charset=utf-8", ".svelte": "text/plain; charset=utf-8", ".html": "text/plain; charset=utf-8",
}

// agyBrainDir is where agy keeps per-conversation files; a var for tests.
var agyBrainDir = func() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".gemini", "antigravity-cli", "brain")
}

// piChatFileRoots lists the directories a chat may preview files from.
func piChatFileRoots(conn *piChatConnection) []string {
	roots := []string{conn.registry.Worktree}
	if conn.workDir != "" {
		roots = append(roots, conn.workDir)
	}
	if conn.registry.Agent == "agy" && piChatStableID.MatchString(conn.registry.SessionID) {
		if brain := agyBrainDir(); brain != "" {
			roots = append(roots, filepath.Join(brain, conn.registry.SessionID))
		}
	}
	return roots
}

var errPiChatFileDenied = errors.New("file is outside this chat's folders")

// piChatFile is a validated chat file: its real path, and the real allowed
// root and slash-separated path beneath it used to open it confined.
type piChatFile struct{ real, root, rel string }

// resolvePiChatFile checks that raw names an existing regular file under one
// of roots. Symlinks are resolved first, so a link inside the worktree cannot
// expose a file outside it. Opening goes through openConfinedFile, which keeps
// the descriptor inside the root even if the tree changes after this check.
func resolvePiChatFile(raw string, roots []string) (piChatFile, error) {
	if !filepath.IsAbs(raw) || strings.ContainsRune(raw, 0) {
		return piChatFile{}, errPiChatFileDenied
	}
	real, err := filepath.EvalSymlinks(filepath.Clean(raw))
	if err != nil {
		return piChatFile{}, errPiChatFileDenied
	}
	for _, root := range roots {
		if root == "" {
			continue
		}
		realRoot, err := filepath.EvalSymlinks(filepath.Clean(root))
		if err != nil {
			continue
		}
		rel, err := filepath.Rel(realRoot, real)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			continue
		}
		// Hidden path parts (.git, .env files, .devx runtime state) stay
		// private, except DevX artifacts (.artifacts) and agy's generated
		// conversation output (.system_generated).
		for _, part := range strings.Split(rel, string(filepath.Separator)) {
			if strings.HasPrefix(part, ".") && part != ".system_generated" && part != ".artifacts" {
				return piChatFile{}, errPiChatFileDenied
			}
		}
		info, err := os.Stat(real)
		if err != nil || !info.Mode().IsRegular() || info.Size() > piChatFileBytes {
			return piChatFile{}, errPiChatFileDenied
		}
		return piChatFile{real: real, root: realRoot, rel: filepath.ToSlash(rel)}, nil
	}
	return piChatFile{}, errPiChatFileDenied
}

// ResolveChatFile applies the chat file rules for the desktop app's native
// Open and Download: path must be a previewable file inside the chat bound to
// the session window and instance. It returns the real path.
func ResolveChatFile(ctx context.Context, sessionName string, window int, instance, path string) (string, error) {
	conn, err := connectPiChat(ctx, sessionName, strconv.Itoa(window))
	if err != nil || conn.registry.Instance != instance {
		return "", errPiChatUnavailable
	}
	if _, known := piChatFileTypes[strings.ToLower(filepath.Ext(path))]; !known {
		return "", errPiChatFileDenied
	}
	file, err := resolvePiChatFile(path, piChatFileRoots(conn))
	return file.real, err
}

// handlePiChatFile serves a local file linked from a chat message, for the
// chat's inline cards and viewer. The response is sandboxed like artifacts.
func handlePiChatFile(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	conn, ok := piChatReadConnection(w, r)
	if !ok {
		return
	}
	path := r.URL.Query().Get("path")
	contentType, known := piChatFileTypes[strings.ToLower(filepath.Ext(path))]
	if !known {
		writeJSON(w, 415, map[string]string{"error": "this file type cannot be previewed"})
		return
	}
	checked, err := resolvePiChatFile(path, piChatFileRoots(conn))
	if err != nil {
		writeJSON(w, 404, map[string]string{"error": "file not found in this session"})
		return
	}
	file, err := openConfinedFile(checked.root, checked.rel)
	if err != nil {
		writeJSON(w, 404, map[string]string{"error": "file not found in this session"})
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > piChatFileBytes {
		writeJSON(w, 404, map[string]string{"error": "file not found in this session"})
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'; img-src 'self' data: blob:; media-src 'self' blob:; style-src 'unsafe-inline';")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.URL.Query().Get("download") == "1" {
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filepath.Base(checked.real)}))
	}
	// Serve exactly the size that was checked, even if the file grows.
	http.ServeContent(w, r, "", info.ModTime(), io.NewSectionReader(file, 0, info.Size()))
}
