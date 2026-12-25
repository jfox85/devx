package web

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestLibraryLink(t *testing.T) {
	if project, _, err := libraryLink("https://agentlibrary.croutonhq.com/p/team/a/art_abc"); err != nil || project != "p/team" {
		t.Fatal("team named p must stay a slug path", project, err)
	}
	for _, raw := range []string{"https://agentlibrary.croutonhq.com/acme/demo/a/art_abc", "https://agentlibrary.croutonhq.com/#/p/prj_abc/a/art_xyz", "https://agentlibrary.croutonhq.com/acme/demo/a/art_abc/preview"} {
		if _, _, err := libraryLink(raw); err != nil {
			t.Fatal(err)
		}
	}
	for _, raw := range []string{"https://evil.com/acme/demo/a/art_abc", "https://agentlibrary.croutonhq.com:444/a/b/a/art_a", "https://user@agentlibrary.croutonhq.com/a/b/a/art_a", "http://agentlibrary.croutonhq.com/a/b/a/art_a", "https://agentlibrary.croutonhq.com/a/%2e%2e/a/art_a"} {
		if _, _, err := libraryLink(raw); err == nil {
			t.Fatal(raw)
		}
	}
}

type libraryTransport func(*http.Request) (*http.Response, error)

func (f libraryTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestLibraryProxyPinsRevisionAndSandboxes(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("AL_CONFIG_DIR", dir)
	if err := os.WriteFile(filepath.Join(dir, "profiles.json"), []byte(`{"default":{"host":"https://mcp.agentlibrary.croutonhq.com","token":"test-secret"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	old := libraryHTTP
	t.Cleanup(func() { libraryHTTP = old })
	calls := 0
	libraryHTTP = &http.Client{Transport: libraryTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Host != "mcp.agentlibrary.croutonhq.com" || r.Header.Get("Authorization") != "Bearer test-secret" {
			t.Fatal("unsafe request")
		}
		body := `{"file":{"title":"../../Report\r\n","kind":"html"},"revision":{"rev":7,"mime":"text/html"}}`
		mime := "application/json"
		if strings.HasSuffix(r.URL.Path, "/content") {
			if r.URL.Query().Get("revision") != "7" {
				t.Fatal("unpinned content")
			}
			body = "<script>alert(1)</script>"
			mime = "text/html"
		} else if r.URL.Query().Get("revision") != "7" {
			t.Fatal("unpinned metadata")
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{mime}}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	req := httptest.NewRequest("GET", "/api/agent-library/file?url="+url.QueryEscape("https://agentlibrary.croutonhq.com/#/p/prj_test/a/art_test")+"&content=1&revision=7", nil)
	w := httptest.NewRecorder()
	handleLibraryFile(w, req)
	if runtime.GOOS == "windows" {
		if w.Code != http.StatusNotImplemented || calls != 0 || !strings.Contains(w.Body.String(), "ACL validation") {
			t.Fatalf("Windows must fail closed: status %d calls %d body %q", w.Code, calls, w.Body.String())
		}
		return
	}
	if w.Code != 200 || calls != 2 || !strings.Contains(w.Header().Get("Content-Security-Policy"), "sandbox;") {
		t.Fatalf("status %d calls %d", w.Code, calls)
	}

	rangeReq := req.Clone(req.Context())
	rangeReq.Header.Set("Range", "bytes=0-3")
	rangeRes := httptest.NewRecorder()
	handleLibraryFile(rangeRes, rangeReq)
	if rangeRes.Code != 206 || rangeRes.Body.String() != "<scr" || rangeRes.Header().Get("Content-Range") != "bytes 0-3/25" {
		t.Fatalf("range: %d %q %q", rangeRes.Code, rangeRes.Body.String(), rangeRes.Header().Get("Content-Range"))
	}
	invalid := req.Clone(req.Context())
	invalid.Header.Set("Range", "bytes=500-600")
	bad := httptest.NewRecorder()
	handleLibraryFile(bad, invalid)
	if bad.Code != 416 {
		t.Fatalf("invalid range %d", bad.Code)
	}
	download := req.Clone(req.Context())
	download.URL.RawQuery += "&download=1"
	dw := httptest.NewRecorder()
	handleLibraryFile(dw, download)
	if dw.Header().Get("Content-Disposition") != "attachment; filename=Report.html" {
		t.Fatalf("unsafe download name %q", dw.Header().Get("Content-Disposition"))
	}
	if strings.Contains(w.Body.String(), "test-secret") {
		t.Fatal("credential leaked")
	}
	if w.Header().Get("X-Content-Type-Options") != "nosniff" || w.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatal("missing security headers")
	}
}

func TestLibraryRequiresDevXAuth(t *testing.T) {
	called := false
	handler := authMiddleware("secret", http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest("GET", "/api/agent-library/file?url=x", nil))
	if called || w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthorized request reached library: %d", w.Code)
	}
}
func TestLibraryRedirectsAreRejected(t *testing.T) {
	if err := libraryHTTP.CheckRedirect(&http.Request{}, nil); err != http.ErrUseLastResponse {
		t.Fatal("redirect policy changed")
	}
}

type libraryBrokenBody struct{}

func (libraryBrokenBody) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }
func (libraryBrokenBody) Close() error             { return nil }
func TestLibraryInterruptedDownload(t *testing.T) {
	old := libraryHTTP
	t.Cleanup(func() { libraryHTTP = old })
	libraryHTTP = &http.Client{Transport: libraryTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: libraryBrokenBody{}}, nil
	})}
	_, _, err := libraryFetch(context.Background(), "/v1/projects", "test")
	if err == nil || !strings.Contains(err.Error(), "interrupted") || strings.Contains(err.Error(), "32 MB") {
		t.Fatalf("misleading read error: %v", err)
	}
}
