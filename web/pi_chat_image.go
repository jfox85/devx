package web

import (
	"encoding/base64"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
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

func validPiChatImage(image piChatImageResponse) bool {
	if len(image.Data) == 0 || len(image.Data) > 4*((piChatImageBytes+2)/3) {
		return false
	}
	switch image.MIMEType {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
	default:
		return false
	}
	data, err := base64.StdEncoding.Strict().DecodeString(image.Data)
	return err == nil && len(data) > 0 && len(data) <= piChatImageBytes && base64.StdEncoding.EncodeToString(data) == image.Data && http.DetectContentType(data) == image.MIMEType
}

func handlePiChatImage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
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
	if image.Instance != conn.registry.Instance || image.SessionID != conn.registry.SessionID || image.HistoryGeneration != generation || image.MessageID != query.Get("message_id") || image.Index != index || !validPiChatImage(image) {
		writeJSON(w, 409, map[string]string{"error": "Image identity or content changed"})
		return
	}
	writeJSON(w, 200, image)
}
