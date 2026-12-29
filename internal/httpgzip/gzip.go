package httpgzip

import (
	"compress/gzip"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
)

var writerPool = sync.Pool{
	New: func() any {
		w, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
		return w
	},
}

// Middleware compresses HTTP responses with gzip when the client advertises
// support via Accept-Encoding. It skips WebSocket upgrades, HEAD requests,
// Range requests, already-encoded bodies, SSE streams, and pre-compressed
// binary content types.
func Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead ||
			strings.EqualFold(r.Header.Get("Upgrade"), "websocket") ||
			r.Header.Get("Range") != "" ||
			!acceptsGzip(r.Header.Get("Accept-Encoding")) {
			next.ServeHTTP(w, r)
			return
		}
		gw := &gzipResponseWriter{ResponseWriter: w}
		defer gw.Close()
		next.ServeHTTP(gw, r)
	})
}

func acceptsGzip(header string) bool {
	if header == "" {
		return false
	}
	gzipExplicit := false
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
				if err != nil {
					q = 0
				} else {
					q = parsed
				}
				break
			}
		}
		switch tok {
		case "gzip":
			gzipExplicit = true
			gzipQ = q
		case "*":
			wildcardQ = q
		}
	}
	if gzipExplicit {
		return gzipQ > 0
	}
	return wildcardQ > 0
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
		mediaType == "application/x-gzip":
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

type gzipResponseWriter struct {
	http.ResponseWriter
	wroteHeader bool
	compress    bool
	gz          *gzip.Writer
}

func (g *gzipResponseWriter) WriteHeader(code int) {
	if g.wroteHeader {
		return
	}
	g.wroteHeader = true
	h := g.Header()
	if code >= 200 && code != http.StatusNoContent && code != http.StatusNotModified {
		addVaryAcceptEncoding(h)
		if code != http.StatusPartialContent &&
			h.Get("Content-Encoding") == "" &&
			isCompressibleType(h.Get("Content-Type")) {
			h.Set("Content-Encoding", "gzip")
			h.Del("Content-Length")
			gz := writerPool.Get().(*gzip.Writer)
			gz.Reset(g.ResponseWriter)
			g.gz = gz
			g.compress = true
		}
	}
	g.ResponseWriter.WriteHeader(code)
}

func (g *gzipResponseWriter) Write(p []byte) (int, error) {
	if !g.wroteHeader {
		if g.Header().Get("Content-Type") == "" {
			g.Header().Set("Content-Type", http.DetectContentType(p))
		}
		g.WriteHeader(http.StatusOK)
	}
	if g.compress && g.gz != nil {
		return g.gz.Write(p)
	}
	return g.ResponseWriter.Write(p)
}

func (g *gzipResponseWriter) Flush() {
	if !g.wroteHeader {
		g.WriteHeader(http.StatusOK)
	}
	if g.gz != nil {
		_ = g.gz.Flush()
	}
	if f, ok := g.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (g *gzipResponseWriter) Unwrap() http.ResponseWriter {
	return g.ResponseWriter
}

func (g *gzipResponseWriter) Close() {
	if g.gz != nil {
		_ = g.gz.Close()
		g.gz.Reset(io.Discard)
		writerPool.Put(g.gz)
		g.gz = nil
	}
}
