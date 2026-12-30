package httpgzip

import (
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/andybalholm/brotli"
)

func TestSelectEncoding(t *testing.T) {
	cases := []struct {
		header string
		want   string
	}{
		{"", ""},
		{"gzip", "gzip"},
		{"gzip, deflate, br", "br"},
		{"br;q=0.5, gzip;q=1.0", "gzip"},
		{"br;q=0.8, gzip;q=0.8", "br"},
		{"br;q=0, gzip", "gzip"},
		{"gzip;q=0, br", "br"},
		{"gzip;q=0, br;q=0", ""},
		{"gzip;q=0, br;q=0, *", ""},
		{"br;q=0, *;q=1, identity;q=0", "gzip"},
		{"gzip;q=0, *;q=1, identity;q=0", "br"},
		{"br;q=0.5, *;q=1", "gzip"},
		{"*", "gzip"},
		{"br;q=bad, gzip", "gzip"},
		{"br;q=1.5, gzip;q=0.5", "gzip"},
	}
	for _, tc := range cases {
		if got := selectEncoding(tc.header); got != tc.want {
			t.Errorf("selectEncoding(%q) = %q, want %q", tc.header, got, tc.want)
		}
	}
}

func TestMiddlewareBrotliAndGzipRoundTrip(t *testing.T) {
	body := `{"items":[` + strings.Repeat(`"hello-world",`, 200) + `"end"]}`
	h := Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, body)
		case "/sse":
			w.Header().Set("Content-Type", "text/event-stream")
			if err := http.NewResponseController(w).SetWriteDeadline(time.Time{}); err != nil && !errors.Is(err, http.ErrNotSupported) {
				t.Errorf("SetWriteDeadline through Unwrap failed: %v", err)
			}
			_, _ = io.WriteString(w, "event: ready\ndata: {}\n\n")
		case "/img":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte{137, 80, 78, 71})
		case "/font":
			w.Header().Set("Content-Type", "font/woff2")
			_, _ = w.Write([]byte("wOF2"))
		}
	}))

	// Brotli preferred over gzip.
	req := httptest.NewRequest(http.MethodGet, "/json", nil)
	req.Header.Set("Accept-Encoding", "gzip, deflate, br")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK || w.Header().Get("Content-Encoding") != "br" {
		t.Fatalf("expected br encoding, got code=%d enc=%q", w.Code, w.Header().Get("Content-Encoding"))
	}
	decoded, err := io.ReadAll(brotli.NewReader(bytes.NewReader(w.Body.Bytes())))
	if err != nil || string(decoded) != body {
		t.Fatalf("br decode mismatch: err=%v len=%d", err, len(decoded))
	}

	// Higher gzip q-value selects gzip.
	req = httptest.NewRequest(http.MethodGet, "/json", nil)
	req.Header.Set("Accept-Encoding", "br;q=0.5, gzip;q=1.0")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("expected gzip encoding, got %q", w.Header().Get("Content-Encoding"))
	}
	gz, err := gzip.NewReader(bytes.NewReader(w.Body.Bytes()))
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	decoded, err = io.ReadAll(gz)
	_ = gz.Close()
	if err != nil || string(decoded) != body {
		t.Fatalf("gzip decode mismatch: err=%v len=%d", err, len(decoded))
	}

	// Excluded types & WebSocket skipped even with br.
	for _, path := range []string{"/sse", "/img", "/font"} {
		req = httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Accept-Encoding", "br, gzip")
		w = httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if enc := w.Header().Get("Content-Encoding"); enc != "" {
			t.Errorf("%s should not be compressed, got %q", path, enc)
		}
	}
	req = httptest.NewRequest(http.MethodGet, "/json", nil)
	req.Header.Set("Accept-Encoding", "br, gzip")
	req.Header.Set("Upgrade", "websocket")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Header().Get("Content-Encoding") != "" {
		t.Fatalf("websocket upgrade should not be compressed, got %q", w.Header().Get("Content-Encoding"))
	}
}
