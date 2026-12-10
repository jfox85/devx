package web

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLibraryLink(t *testing.T) {
	for _, raw := range []string{"https://agentlibrary.croutonhq.com/acme/demo/a/art_abc", "https://agentlibrary.croutonhq.com/#/p/prj_abc/a/art_xyz"} {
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
		body := `{"file":{"title":"Report","kind":"html"},"revision":{"rev":7,"mime":"text/html"}}`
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
	if w.Code != 200 || calls != 2 || !strings.Contains(w.Header().Get("Content-Security-Policy"), "sandbox;") {
		t.Fatalf("status %d calls %d", w.Code, calls)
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
