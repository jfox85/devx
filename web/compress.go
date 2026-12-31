package web

import (
	"net/http"

	"github.com/jfox85/devx/internal/httpgzip"
)

// GzipMiddleware compresses eligible HTTP responses with gzip.
func GzipMiddleware(next http.Handler) http.Handler {
	return httpgzip.Middleware(next)
}
