package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const libraryOrigin = "https://mcp.agentlibrary.croutonhq.com"

var librarySegment = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

func libraryLink(raw string) (string, string, error) {
	u, e := url.Parse(raw)
	if e != nil || u.Scheme != "https" || u.Host != "agentlibrary.croutonhq.com" || u.User != nil {
		return "", "", errors.New("invalid Agent Library URL")
	}
	path := u.Path
	legacyHash := strings.HasPrefix(u.Fragment, "/p/")
	if legacyHash {
		path = u.Fragment
	}
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) == 5 && parts[4] == "preview" {
		parts = parts[:4]
	}
	if len(parts) != 4 || parts[2] != "a" || !strings.HasPrefix(parts[3], "art_") {
		return "", "", errors.New("not an artifact URL")
	}
	for _, p := range parts {
		if !librarySegment.MatchString(p) {
			return "", "", errors.New("invalid artifact path")
		}
	}
	project := parts[0] + "/" + parts[1]
	if legacyHash {
		project = parts[1]
	}
	return project, parts[3], nil
}

type libraryProfile struct {
	Host  string `json:"host"`
	Token string `json:"token"`
}

var errLibraryWindowsUnsupported = errors.New("Agent Library previews are unavailable on Windows: credential file ACL validation is not implemented")

func libraryCredentials() (string, error) {
	// Windows FileMode does not expose ACL permissions. Fail closed rather than
	// pretending chmod 0600 verifies privacy of the saved Agent Library token.
	if runtime.GOOS == "windows" {
		return "", errLibraryWindowsUnsupported
	}
	dir := os.Getenv("AL_CONFIG_DIR")
	if dir == "" {
		base, e := os.UserConfigDir()
		if e != nil {
			return "", e
		}
		dir = filepath.Join(base, "agent-library")
	}
	path := filepath.Join(dir, "profiles.json")
	info, e := os.Lstat(path)
	if e != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return "", errors.New("Sign in with al auth login on the DevX host to preview Agent Library files")
	}
	b, e := os.ReadFile(path)
	if e != nil {
		return "", e
	}
	var profiles map[string]libraryProfile
	if json.Unmarshal(b, &profiles) != nil {
		return "", errors.New("invalid Agent Library profile")
	}
	p := profiles["default"]
	if strings.TrimRight(p.Host, "/") != libraryOrigin || p.Token == "" {
		return "", errors.New("Sign in to agentlibrary.croutonhq.com with al auth login")
	}
	return p.Token, nil
}

var libraryHTTP = &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func libraryFetch(ctx context.Context, path, token string) ([]byte, string, error) {
	req, e := http.NewRequestWithContext(ctx, "GET", libraryOrigin+path, nil)
	if e != nil {
		return nil, "", e
	}
	req.Header.Set("Authorization", "Bearer "+token)
	res, e := libraryHTTP.Do(req)
	if e != nil {
		return nil, "", errors.New("Agent Library is unavailable")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, "", fmt.Errorf("Agent Library returned %d", res.StatusCode)
	}
	b, e := io.ReadAll(io.LimitReader(res.Body, 32<<20+1))
	if e != nil {
		return nil, "", errors.New("Agent Library preview download was interrupted")
	}
	if len(b) > 32<<20 {
		return nil, "", errors.New("preview exceeds 32 MB")
	}
	return b, res.Header.Get("Content-Type"), nil
}
func handleLibraryFile(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	project, id, e := libraryLink(r.URL.Query().Get("url"))
	if e != nil {
		http.Error(w, e.Error(), 400)
		return
	}
	token, e := libraryCredentials()
	if e != nil {
		if errors.Is(e, errLibraryWindowsUnsupported) {
			http.Error(w, e.Error(), http.StatusNotImplemented)
			return
		}
		http.Error(w, e.Error(), 503)
		return
	}
	if strings.Contains(project, "/") {
		b, _, err := libraryFetch(r.Context(), "/v1/projects", token)
		if err != nil {
			http.Error(w, err.Error(), 502)
			return
		}
		var data struct {
			Projects []struct {
				ID   string `json:"id"`
				Path string `json:"path"`
			} `json:"projects"`
		}
		if json.Unmarshal(b, &data) != nil {
			http.Error(w, "Invalid library response", 502)
			return
		}
		found := ""
		for _, p := range data.Projects {
			if p.Path == project {
				found = p.ID
				break
			}
		}
		if found == "" {
			http.Error(w, "Project unavailable to this account", 404)
			return
		}
		project = found
	}
	base := "/v1/projects/" + url.PathEscape(project) + "/files/" + url.PathEscape(id)
	if revision := r.URL.Query().Get("revision"); revision != "" {
		n, err := strconv.Atoi(revision)
		if err != nil || n < 1 {
			http.Error(w, "Invalid revision", 400)
			return
		}
		base += "?revision=" + strconv.Itoa(n)
	}
	b, _, e := libraryFetch(r.Context(), base, token)
	if e != nil {
		http.Error(w, e.Error(), 502)
		return
	}
	var meta struct {
		File struct {
			Title string `json:"title"`
			Kind  string `json:"kind"`
		} `json:"file"`
		Revision struct {
			Rev  int    `json:"rev"`
			MIME string `json:"mime"`
		} `json:"revision"`
	}
	if json.Unmarshal(b, &meta) != nil || meta.Revision.Rev < 1 {
		http.Error(w, "Invalid library metadata", 502)
		return
	}
	if r.URL.Query().Get("content") == "" {
		writeJSON(w, 200, map[string]any{"title": meta.File.Title, "kind": meta.File.Kind, "mime": meta.Revision.MIME, "revision": meta.Revision.Rev})
		return
	}
	content, contentType, e := libraryFetch(r.Context(), fmt.Sprintf("%s/content?revision=%d", strings.Split(base, "?")[0], meta.Revision.Rev), token)
	if e != nil {
		http.Error(w, e.Error(), 502)
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	// All active content has an opaque origin and cannot run scripts, forms or
	// network subresources. Images embedded as data URLs remain available.
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'; img-src data:; style-src 'unsafe-inline'")
	if r.URL.Query().Get("download") == "1" {
		filename := filepath.Base(strings.ReplaceAll(meta.File.Title, "\\", "/"))
		filename = strings.Map(func(r rune) rune {
			if r < 32 || r == 127 {
				return -1
			}
			return r
		}, filename)
		if filename == "" || filename == "." || filename == "/" {
			filename = "artifact"
		}
		extensions := map[string]string{"text/markdown": ".md", "text/html": ".html", "application/pdf": ".pdf", "image/png": ".png", "image/jpeg": ".jpg", "image/webp": ".webp", "image/gif": ".gif", "video/mp4": ".mp4", "video/webm": ".webm"}
		if ext := extensions[strings.Split(contentType, ";")[0]]; ext != "" && !strings.HasSuffix(strings.ToLower(filename), ext) {
			filename += ext
		}
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filename}))
	}
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(content))
}
