package web

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jfox85/devx/session"
)

func TestGzipMiddlewareCompressesEligibleAndSkipsExcluded(t *testing.T) {
	mux := http.NewServeMux()
	largeJSON := `{"data":"` + strings.Repeat("abcdefghij", 100) + `"}`
	mux.HandleFunc("GET /json", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, largeJSON)
	})
	mux.HandleFunc("GET /sse", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "event: ping\ndata: ok\n\n")
	})
	mux.HandleFunc("GET /img", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte{137, 80, 78, 71, 13, 10, 26, 10})
	})
	handler := GzipMiddleware(mux)

	// Gzip accepted -> JSON compressed.
	req := httptest.NewRequest(http.MethodGet, "/json", nil)
	req.Header.Set("Accept-Encoding", "gzip, deflate")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Code != http.StatusOK || w.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("expected gzip JSON, got code=%d enc=%q", w.Code, w.Header().Get("Content-Encoding"))
	}
	if !strings.Contains(w.Header().Get("Vary"), "Accept-Encoding") {
		t.Fatalf("expected Vary: Accept-Encoding, got %v", w.Header().Values("Vary"))
	}
	gz, err := gzip.NewReader(bytes.NewReader(w.Body.Bytes()))
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	decoded, err := io.ReadAll(gz)
	_ = gz.Close()
	if err != nil || string(decoded) != largeJSON {
		t.Fatalf("decompressed mismatch: err=%v len=%d", err, len(decoded))
	}
	if w.Body.Len() >= len(largeJSON) {
		t.Fatalf("expected smaller gzipped body: gz=%d raw=%d", w.Body.Len(), len(largeJSON))
	}

	// gzip q=0 with br -> Brotli compressed.
	req = httptest.NewRequest(http.MethodGet, "/json", nil)
	req.Header.Set("Accept-Encoding", "gzip;q=0, br")
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Header().Get("Content-Encoding") != "br" {
		t.Fatalf("expected br body for gzip;q=0, br, got enc=%q", w.Header().Get("Content-Encoding"))
	}

	// Both gzip and br rejected -> uncompressed.
	req = httptest.NewRequest(http.MethodGet, "/json", nil)
	req.Header.Set("Accept-Encoding", "gzip;q=0, br;q=0")
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Header().Get("Content-Encoding") != "" || w.Body.String() != largeJSON {
		t.Fatalf("expected uncompressed body for gzip;q=0, br;q=0, got enc=%q", w.Header().Get("Content-Encoding"))
	}

	// SSE never compressed.
	req = httptest.NewRequest(http.MethodGet, "/sse", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Header().Get("Content-Encoding") != "" || !strings.Contains(w.Body.String(), "event: ping") {
		t.Fatalf("SSE should not be compressed: enc=%q body=%q", w.Header().Get("Content-Encoding"), w.Body.String())
	}

	// Image never compressed.
	req = httptest.NewRequest(http.MethodGet, "/img", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Header().Get("Content-Encoding") != "" {
		t.Fatalf("image/png should not be compressed: enc=%q", w.Header().Get("Content-Encoding"))
	}

	// WebSocket upgrade passes through untouched.
	req = httptest.NewRequest(http.MethodGet, "/json", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	req.Header.Set("Upgrade", "websocket")
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Header().Get("Content-Encoding") != "" {
		t.Fatalf("websocket upgrade should not be compressed: enc=%q", w.Header().Get("Content-Encoding"))
	}
}

func TestSessionsETagAndCompactStaleSummary(t *testing.T) {
	setupEmptySessionStoreForTest(t)
	invalidateSessionListCache()
	store := &session.SessionStore{Sessions: map[string]*session.Session{
		"s1": {Name: "s1", Branch: "main", Path: t.TempDir(), CreatedAt: time.Now(), UpdatedAt: time.Now()},
	}, NumberedSlots: map[int]string{}}
	if err := store.Overwrite(); err != nil {
		t.Fatal(err)
	}

	mux := http.NewServeMux()
	registerAPIRoutes(mux)

	w1 := httptest.NewRecorder()
	mux.ServeHTTP(w1, httptest.NewRequest(http.MethodGet, "/api/sessions", nil))
	if w1.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w1.Code, w1.Body.String())
	}
	etag := w1.Header().Get("ETag")
	if etag == "" {
		t.Fatal("expected ETag on GET /api/sessions")
	}
	var raw struct {
		StaleSummary map[string]any `json:"stale_summary"`
	}
	if err := json.Unmarshal(w1.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	if _, hasStatuses := raw.StaleSummary["statuses"]; hasStatuses {
		t.Fatalf("GET /api/sessions should omit duplicate stale_summary.statuses: %#v", raw.StaleSummary)
	}
	if raw.StaleSummary["total"] != float64(1) {
		t.Fatalf("expected stale_summary.total=1, got %#v", raw.StaleSummary["total"])
	}

	req2 := httptest.NewRequest(http.MethodGet, "/api/sessions", nil)
	req2.Header.Set("If-None-Match", etag)
	w2 := httptest.NewRecorder()
	mux.ServeHTTP(w2, req2)
	if w2.Code != http.StatusNotModified || w2.Body.Len() != 0 {
		t.Fatalf("expected 304 empty body, got %d len=%d", w2.Code, w2.Body.Len())
	}

	// Windows ETag / 304.
	oldOut := execTmuxOutput
	oldRun := execTmuxRun
	execTmuxRun = func(args ...string) error { return nil }
	execTmuxOutput = func(args ...string) ([]byte, error) { return []byte("0\tpi\t1\n"), nil }
	t.Cleanup(func() { execTmuxOutput, execTmuxRun = oldOut, oldRun })

	ww1 := httptest.NewRecorder()
	mux.ServeHTTP(ww1, httptest.NewRequest(http.MethodGet, "/api/windows?name=s1", nil))
	if ww1.Code != http.StatusOK || ww1.Header().Get("ETag") == "" {
		t.Fatalf("expected 200 with ETag on /api/windows, got %d %v", ww1.Code, ww1.Header())
	}
	rwin := httptest.NewRequest(http.MethodGet, "/api/windows?name=s1", nil)
	rwin.Header.Set("If-None-Match", ww1.Header().Get("ETag"))
	ww2 := httptest.NewRecorder()
	mux.ServeHTTP(ww2, rwin)
	if ww2.Code != http.StatusNotModified {
		t.Fatalf("expected 304 on /api/windows, got %d", ww2.Code)
	}
}
