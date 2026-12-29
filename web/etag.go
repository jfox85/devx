package web

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

func etagMatches(headerVal, etag string) bool {
	if headerVal == "" || etag == "" {
		return false
	}
	target := strings.TrimPrefix(strings.TrimSpace(etag), "W/")
	for _, part := range strings.Split(headerVal, ",") {
		cand := strings.TrimSpace(part)
		if cand == "*" {
			return true
		}
		if strings.TrimPrefix(cand, "W/") == target {
			return true
		}
	}
	return false
}

func writeJSONWithETag(w http.ResponseWriter, r *http.Request, status int, v any) {
	data, err := json.Marshal(v)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to encode JSON"})
		return
	}
	sum := sha256.Sum256(data)
	etag := fmt.Sprintf(`W/"%x"`, sum[:8])
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "no-cache")
	if status == http.StatusOK && (r.Method == http.MethodGet || r.Method == http.MethodHead) && etagMatches(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(data)
}
