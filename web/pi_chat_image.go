package web

import (
	"encoding/base64"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

const piChatImageBytes = 2 << 20

var piChatImageMessageID = regexp.MustCompile(`^[A-Za-z0-9:._-]{1,256}$`)

type piChatMessageImage struct {
	Index    int    `json:"index"`
	MIMEType string `json:"mime_type"`
}
type piChatImageResponse struct {
	Instance          string `json:"instance"`
	SessionID         string `json:"session_id"`
	HistoryGeneration int64  `json:"history_generation"`
	MessageID         string `json:"message_id"`
	Index             int    `json:"index"`
	MIMEType          string `json:"mime_type"`
	Data              string `json:"data"`
}

func decodeValidPiChatImage(image piChatImageResponse) ([]byte, bool) {
	if len(image.Data) == 0 || len(image.Data) > 4*((piChatImageBytes+2)/3) {
		return nil, false
	}
	switch image.MIMEType {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
	default:
		return nil, false
	}
	data, err := base64.StdEncoding.Strict().DecodeString(image.Data)
	if err != nil || len(data) == 0 || len(data) > piChatImageBytes || base64.StdEncoding.EncodeToString(data) != image.Data || http.DetectContentType(data) != image.MIMEType {
		return nil, false
	}
	return data, true
}

func validPiChatImage(image piChatImageResponse) bool {
	_, ok := decodeValidPiChatImage(image)
	return ok
}

func wantsBinaryImage(accept, mimeType string) bool {
	if accept == "" {
		return false
	}
	target := strings.ToLower(strings.TrimSpace(mimeType))
	exactQ := -1.0
	imageWildQ := -1.0
	octetQ := -1.0
	jsonQ := -1.0
	for _, part := range strings.Split(accept, ",") {
		item := strings.TrimSpace(part)
		if item == "" {
			continue
		}
		mediaType, params, _ := strings.Cut(item, ";")
		mediaType = strings.ToLower(strings.TrimSpace(mediaType))
		q := 1.0
		if params != "" {
			for _, p := range strings.Split(params, ";") {
				k, v, ok := strings.Cut(p, "=")
				if !ok || strings.ToLower(strings.TrimSpace(k)) != "q" {
					continue
				}
				parsed, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
				if err != nil || math.IsNaN(parsed) || parsed < 0 || parsed > 1 {
					q = 0
				} else {
					q = parsed
				}
				break
			}
		}
		switch mediaType {
		case target:
			if q > exactQ {
				exactQ = q
			}
		case "image/*":
			if q > imageWildQ {
				imageWildQ = q
			}
		case "application/octet-stream":
			if q > octetQ {
				octetQ = q
			}
		case "application/json":
			if q > jsonQ {
				jsonQ = q
			}
		}
	}
	binaryQ := math.Max(imageWildQ, octetQ)
	if exactQ >= 0 {
		binaryQ = exactQ
	}
	return binaryQ > 0 && binaryQ >= jsonQ
}

func addVaryHeader(h http.Header, value string) {
	for _, existing := range h.Values("Vary") {
		for _, tok := range strings.Split(existing, ",") {
			t := strings.TrimSpace(tok)
			if strings.EqualFold(t, value) || t == "*" {
				return
			}
		}
	}
	h.Add("Vary", value)
}

func handlePiChatImage(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	addVaryHeader(h, "Accept")
	query := r.URL.Query()
	allowed := map[string]bool{"name": true, "window": true, "instance": true, "session_id": true, "history_generation": true, "message_id": true, "index": true}
	for key, values := range query {
		if !allowed[key] || len(values) != 1 {
			writeJSON(w, 400, map[string]string{"error": "invalid image query"})
			return
		}
	}
	index, indexErr := strconv.Atoi(query.Get("index"))
	generation, generationErr := strconv.ParseInt(query.Get("history_generation"), 10, 64)
	if indexErr != nil || index < 0 || index > 7 || generationErr != nil || generation < 0 || generation > 9007199254740991 || !piChatImageMessageID.MatchString(query.Get("message_id")) || !piChatStableID.MatchString(query.Get("session_id")) {
		writeJSON(w, 400, map[string]string{"error": "invalid image target"})
		return
	}
	conn, ok := piChatReadConnection(w, r)
	if !ok {
		return
	}
	if conn.registry.SessionID != query.Get("session_id") {
		writeJSON(w, 409, map[string]string{"error": "Pi conversation changed"})
		return
	}
	params := url.Values{"instance": {conn.registry.Instance}, "session_id": {conn.registry.SessionID}, "history_generation": {strconv.FormatInt(generation, 10)}, "message_id": {query.Get("message_id")}, "index": {strconv.Itoa(index)}}
	var image piChatImageResponse
	status, err := conn.request(r.Context(), "GET", "/image?"+params.Encode(), nil, &image)
	if status == 404 {
		writeJSON(w, 404, map[string]string{"error": "Image is unavailable"})
		return
	}
	if err != nil {
		code := 502
		if status == 409 {
			code = 409
		}
		writeJSON(w, code, map[string]string{"error": "Image is unavailable or the Pi connection changed"})
		return
	}
	if image.Instance != conn.registry.Instance || image.SessionID != conn.registry.SessionID || image.HistoryGeneration != generation || image.MessageID != query.Get("message_id") || image.Index != index {
		writeJSON(w, 409, map[string]string{"error": "Image identity or content changed"})
		return
	}
	raw, ok := decodeValidPiChatImage(image)
	if !ok {
		writeJSON(w, 409, map[string]string{"error": "Image identity or content changed"})
		return
	}
	if wantsBinaryImage(r.Header.Get("Accept"), image.MIMEType) {
		h.Set("Content-Type", image.MIMEType)
		h.Set("Content-Length", strconv.Itoa(len(raw)))
		h.Set("X-Pi-Chat-Instance", image.Instance)
		h.Set("X-Pi-Chat-Session-Id", image.SessionID)
		h.Set("X-Pi-Chat-History-Generation", strconv.FormatInt(image.HistoryGeneration, 10))
		h.Set("X-Pi-Chat-Message-Id", image.MessageID)
		h.Set("X-Pi-Chat-Image-Index", strconv.Itoa(image.Index))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(raw)
		return
	}
	writeJSON(w, 200, image)
}
