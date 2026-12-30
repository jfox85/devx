package httpgzip

import (
	"compress/gzip"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"github.com/andybalholm/brotli"
)

const brotliQuality = 4

type streamCompressor interface {
	io.WriteCloser
	Flush() error
	Reset(io.Writer)
}

var gzipPool = sync.Pool{
	New: func() any {
		w, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
		return w
	},
}

var brotliPool = sync.Pool{
	New: func() any {
		return brotli.NewWriterLevel(io.Discard, brotliQuality)
	},
}

// Middleware compresses HTTP responses with Brotli or gzip when the client
// advertises support via Accept-Encoding. It skips WebSocket upgrades, HEAD
// requests, Range requests, already-encoded bodies, SSE streams, and
// pre-compressed binary content types.
func Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead ||
			strings.EqualFold(r.Header.Get("Upgrade"), "websocket") ||
			r.Header.Get("Range") != "" {
			next.ServeHTTP(w, r)
			return
		}
		enc := selectEncoding(r.Header.Get("Accept-Encoding"))
		if enc == "" {
			next.ServeHTTP(w, r)
			return
		}
		cw := &compressResponseWriter{ResponseWriter: w, encoding: enc}
		defer cw.Close()
		next.ServeHTTP(cw, r)
	})
}

func selectEncoding(header string) string {
	if header == "" {
		return ""
	}
	brExplicit := false
	gzipExplicit := false
	brQ := -1.0
	gzipQ := -1.0
	wildcardQ := -1.0
	for _, part := range strings.Split(header, ",") {
		item := strings.TrimSpace(part)
		if item == "" {
			continue
		}
		tok, params, _ := strings.Cut(item, ";")
		tok = strings.ToLower(strings.TrimSpace(tok))
		q := 1.0
		if params != "" {
			for _, p := range strings.Split(params, ";") {
				k, v, ok := strings.Cut(p, "=")
				if !ok || strings.ToLower(strings.TrimSpace(k)) != "q" {
					continue
				}
				parsed, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
				if err != nil || parsed < 0 || parsed > 1 {
					q = 0
				} else {
					q = parsed
				}
				break
			}
		}
		switch tok {
		case "br":
			brExplicit = true
			brQ = q
		case "gzip":
			gzipExplicit = true
			gzipQ = q
		case "*":
			wildcardQ = q
		}
	}
	if !brExplicit && !gzipExplicit && wildcardQ > 0 {
		return "gzip"
	}
	if !brExplicit {
		brQ = wildcardQ
	}
	if !gzipExplicit {
		gzipQ = wildcardQ
	}
	if brQ > 0 && brQ >= gzipQ {
		return "br"
	}
	if gzipQ > 0 {
		return "gzip"
	}
	return ""
}

func isCompressibleType(contentType string) bool {
	if contentType == "" {
		return false
	}
	mediaType, _, _ := strings.Cut(contentType, ";")
	mediaType = strings.ToLower(strings.TrimSpace(mediaType))
	switch {
	case mediaType == "text/event-stream",
		strings.HasPrefix(mediaType, "image/"),
		strings.HasPrefix(mediaType, "video/"),
		strings.HasPrefix(mediaType, "audio/"),
		mediaType == "font/woff2",
		mediaType == "application/pdf",
		mediaType == "application/zip",
		mediaType == "application/gzip",
		mediaType == "application/x-gzip",
		mediaType == "application/br",
		mediaType == "application/x-brotli":
		return false
	default:
		return true
	}
}

func addVaryAcceptEncoding(h http.Header) {
	for _, v := range h.Values("Vary") {
		for _, tok := range strings.Split(v, ",") {
			t := strings.TrimSpace(tok)
			if strings.EqualFold(t, "Accept-Encoding") || t == "*" {
				return
			}
		}
	}
	h.Add("Vary", "Accept-Encoding")
}

type compressResponseWriter struct {
	http.ResponseWriter
	encoding    string
	wroteHeader bool
	compress    bool
	cw          streamCompressor
}

func (c *compressResponseWriter) acquireWriter() streamCompressor {
	if c.encoding == "br" {
		w := brotliPool.Get().(*brotli.Writer)
		w.Reset(c.ResponseWriter)
		return w
	}
	w := gzipPool.Get().(*gzip.Writer)
	w.Reset(c.ResponseWriter)
	return w
}

func (c *compressResponseWriter) releaseWriter() {
	if c.cw == nil {
		return
	}
	_ = c.cw.Close()
	c.cw.Reset(io.Discard)
	if c.encoding == "br" {
		brotliPool.Put(c.cw)
	} else {
		gzipPool.Put(c.cw)
	}
	c.cw = nil
}

func (c *compressResponseWriter) WriteHeader(code int) {
	if c.wroteHeader {
		return
	}
	c.wroteHeader = true
	h := c.Header()
	if code >= 200 && code != http.StatusNoContent && code != http.StatusNotModified {
		addVaryAcceptEncoding(h)
		if code != http.StatusPartialContent &&
			h.Get("Content-Encoding") == "" &&
			isCompressibleType(h.Get("Content-Type")) {
			h.Set("Content-Encoding", c.encoding)
			h.Del("Content-Length")
			c.cw = c.acquireWriter()
			c.compress = true
		}
	}
	c.ResponseWriter.WriteHeader(code)
}

func (c *compressResponseWriter) Write(p []byte) (int, error) {
	if !c.wroteHeader {
		if c.Header().Get("Content-Type") == "" {
			c.Header().Set("Content-Type", http.DetectContentType(p))
		}
		c.WriteHeader(http.StatusOK)
	}
	if c.compress && c.cw != nil {
		return c.cw.Write(p)
	}
	return c.ResponseWriter.Write(p)
}

func (c *compressResponseWriter) Flush() {
	if !c.wroteHeader {
		c.WriteHeader(http.StatusOK)
	}
	if c.cw != nil {
		_ = c.cw.Flush()
	}
	if f, ok := c.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (c *compressResponseWriter) Unwrap() http.ResponseWriter {
	return c.ResponseWriter
}

func (c *compressResponseWriter) Close() {
	c.releaseWriter()
}
