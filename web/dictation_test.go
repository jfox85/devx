package web

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/spf13/viper"
)

// fakeOpenAI records what the relay sends and answers like the realtime
// transcription API. It closes got when the relay disconnects.
func fakeOpenAI(t *testing.T, transcript string) (got chan map[string]any, auth chan string) {
	t.Helper()
	got, auth = make(chan map[string]any, 64), make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth <- r.Header.Get("Authorization")
		conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		defer close(got)
		for {
			var message map[string]any
			if err := conn.ReadJSON(&message); err != nil {
				return
			}
			got <- message
			switch message["type"] {
			case "session.update":
				_ = conn.WriteJSON(map[string]any{"type": "session.updated"})
			case "input_audio_buffer.append":
				_ = conn.WriteJSON(map[string]any{"type": "conversation.item.input_audio_transcription.delta", "delta": "hi "})
			case "input_audio_buffer.commit":
				_ = conn.WriteJSON(map[string]any{"type": "conversation.item.input_audio_transcription.completed", "transcript": transcript})
			}
		}
	}))
	old := dictationURL
	dictationURL = "ws" + strings.TrimPrefix(srv.URL, "http")
	t.Cleanup(func() { srv.Close(); dictationURL = old })
	return got, auth
}

func dictationServer(t *testing.T) string {
	t.Helper()
	old := dictationStarts
	dictationStarts = newSimpleRateLimiter(12, time.Minute)
	mux := http.NewServeMux()
	registerAPIRoutes(mux)
	srv := httptest.NewServer(GzipMiddleware(authMiddleware("tok", mux)))
	t.Cleanup(func() { srv.Close(); dictationStarts = old })
	return srv.URL
}

func dialDevx(t *testing.T, base string) *websocket.Conn {
	t.Helper()
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(base, "http")+"/api/dictation/live", http.Header{"Cookie": {"devx_token=tok"}, "Origin": {base}})
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	t.Cleanup(func() { conn.Close() })
	return conn
}

// lastReply reads past partials to the final reply.
func lastReply(t *testing.T, conn *websocket.Conn) (final map[string]string, partials []string) {
	t.Helper()
	for {
		var reply map[string]string
		if err := conn.ReadJSON(&reply); err != nil {
			t.Fatalf("no final reply: %v", err)
		}
		partial, ok := reply["partial"]
		if !ok {
			return reply, partials
		}
		partials = append(partials, partial)
	}
}

func TestDictationRelaysAudioAndReturnsTheTranscript(t *testing.T) {
	t.Setenv("DEVX_DICTATION_API_KEY", "sk-test")
	got, auth := fakeOpenAI(t, " Hello there. ")
	conn := dialDevx(t, dictationServer(t))
	audio := make([]byte, dictationMinBytes)
	audio[0] = 7
	if err := conn.WriteMessage(websocket.BinaryMessage, audio); err != nil {
		t.Fatal(err)
	}
	if err := conn.WriteMessage(websocket.TextMessage, []byte("stop")); err != nil {
		t.Fatal(err)
	}
	final, partials := lastReply(t, conn)
	if final["text"] != "Hello there." {
		t.Fatalf("final = %v", final)
	}
	if len(partials) != 1 || partials[0] != "hi " {
		t.Fatalf("partials = %v", partials)
	}
	if key := <-auth; key != "Bearer sk-test" {
		t.Fatalf("Authorization = %q", key)
	}
	var types []string
	for message := range got {
		types = append(types, message["type"].(string))
		if message["type"] == "input_audio_buffer.append" && message["audio"] != base64.StdEncoding.EncodeToString(audio) {
			t.Fatal("audio changed on the way")
		}
	}
	if want := "session.update input_audio_buffer.append input_audio_buffer.commit"; strings.Join(types, " ") != want {
		t.Fatalf("sent %v", types)
	}
}

func TestCancelledDictationIsNeverCommitted(t *testing.T) {
	t.Setenv("DEVX_DICTATION_API_KEY", "sk-test")
	got, _ := fakeOpenAI(t, "x")
	conn := dialDevx(t, dictationServer(t))
	if err := conn.WriteMessage(websocket.BinaryMessage, make([]byte, dictationMinBytes)); err != nil {
		t.Fatal(err)
	}
	var partial map[string]string
	if err := conn.ReadJSON(&partial); err != nil {
		t.Fatal(err)
	}
	conn.Close()
	timeout := time.After(5 * time.Second)
	for {
		select {
		case message, open := <-got:
			if !open {
				return
			}
			if message["type"] == "input_audio_buffer.commit" {
				t.Fatal("a cancelled recording was committed")
			}
		case <-timeout:
			t.Fatal("the OpenAI connection stayed open")
		}
	}
}

func TestDictationReportsSilenceBadAudioAndBusy(t *testing.T) {
	t.Setenv("DEVX_DICTATION_API_KEY", "sk-test")
	fakeOpenAITolerant(t)
	base := dictationServer(t)

	conn := dialDevx(t, base)
	_ = conn.WriteMessage(websocket.TextMessage, []byte("stop"))
	if final, _ := lastReply(t, conn); final["error"] != "silence" {
		t.Fatalf("no audio: %v", final)
	}

	conn = dialDevx(t, base)
	_ = conn.WriteMessage(websocket.BinaryMessage, []byte{1, 2, 3})
	if final, _ := lastReply(t, conn); final["error"] != "failed" {
		t.Fatalf("odd audio: %v", final)
	}

	dictationStarts = newSimpleRateLimiter(0, time.Minute)
	if final, _ := lastReply(t, dialDevx(t, base)); final["error"] != "busy" {
		t.Fatalf("over the limit: %v", final)
	}
}

// fakeOpenAITolerant accepts any number of connections and never answers.
func fakeOpenAITolerant(t *testing.T) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}))
	old := dictationURL
	dictationURL = "ws" + strings.TrimPrefix(srv.URL, "http")
	t.Cleanup(func() { srv.Close(); dictationURL = old })
}

func TestDictationRefusesOtherOriginsAndStrangers(t *testing.T) {
	t.Setenv("DEVX_DICTATION_API_KEY", "sk-test")
	base := dictationServer(t)
	url := "ws" + strings.TrimPrefix(base, "http") + "/api/dictation/live"
	for name, tc := range map[string]struct {
		header http.Header
		status int
	}{
		"other origin": {http.Header{"Cookie": {"devx_token=tok"}, "Origin": {"https://evil.example"}}, http.StatusForbidden},
		"no origin":    {http.Header{"Cookie": {"devx_token=tok"}}, http.StatusForbidden},
		"no login":     {http.Header{"Origin": {base}}, http.StatusUnauthorized},
	} {
		_, resp, err := websocket.DefaultDialer.Dial(url, tc.header)
		if err == nil || resp == nil || resp.StatusCode != tc.status {
			t.Errorf("%s: err %v, resp %v", name, err, resp)
		}
	}
}

// scriptedOpenAI runs script on the relay's connection.
func scriptedOpenAI(t *testing.T, script func(*websocket.Conn)) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		script(conn)
	}))
	old := dictationURL
	dictationURL = "ws" + strings.TrimPrefix(srv.URL, "http")
	t.Cleanup(func() { srv.Close(); dictationURL = old })
}

func TestDictationKeepsAudioAndStopFromBeforeOpenAIIsReady(t *testing.T) {
	t.Setenv("DEVX_DICTATION_API_KEY", "sk-test")
	stopSent := make(chan struct{})
	scriptedOpenAI(t, func(conn *websocket.Conn) {
		var message map[string]any
		_ = conn.ReadJSON(&message)
		<-stopSent
		time.Sleep(50 * time.Millisecond)
		_ = conn.WriteJSON(map[string]any{"type": "session.updated"})
		var audio []byte
		for conn.ReadJSON(&message) == nil {
			if message["type"] == "input_audio_buffer.commit" {
				_ = conn.WriteJSON(map[string]any{"type": "conversation.item.input_audio_transcription.completed", "transcript": string(audio[:4])})
				continue
			}
			chunk, _ := base64.StdEncoding.DecodeString(message["audio"].(string))
			audio = append(audio, chunk...)
		}
	})
	conn := dialDevx(t, dictationServer(t))
	_ = conn.WriteMessage(websocket.BinaryMessage, []byte("ab"))
	_ = conn.WriteMessage(websocket.BinaryMessage, append([]byte("cd"), make([]byte, dictationMinBytes)...))
	_ = conn.WriteMessage(websocket.TextMessage, []byte("stop"))
	close(stopSent)
	if final, _ := lastReply(t, conn); final["text"] != "abcd" {
		t.Fatalf("final = %v", final)
	}
}

func TestDictationEndsWhenTheBrowserGoesQuiet(t *testing.T) {
	t.Setenv("DEVX_DICTATION_API_KEY", "sk-test")
	old := dictationIdleTimeout
	dictationIdleTimeout = 100 * time.Millisecond
	t.Cleanup(func() { dictationIdleTimeout = old })
	fakeOpenAITolerant(t)
	if final, _ := lastReply(t, dialDevx(t, dictationServer(t))); final["error"] != "failed" {
		t.Fatalf("final = %v", final)
	}
}

func TestDictationHidesOpenAIErrors(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home) // Windows
	t.Setenv("DEVX_DICTATION_API_KEY", "sk-test")
	scriptedOpenAI(t, func(conn *websocket.Conn) {
		_ = conn.WriteJSON(map[string]any{"type": "error", "error": map[string]any{"code": "bad_key", "message": "private detail sk-test"}})
		_, _, _ = conn.ReadMessage()
		_, _, _ = conn.ReadMessage()
	})
	final, _ := lastReply(t, dialDevx(t, dictationServer(t)))
	if len(final) != 1 || final["error"] != "failed" {
		t.Fatalf("final = %v", final)
	}
	log, _ := os.ReadFile(filepath.Join(home, ".devx", "web.log"))
	if !strings.Contains(string(log), "bad_key") || strings.Contains(string(log), "private detail") {
		t.Fatalf("log = %q", log)
	}
}

// The reply must arrive even though the browser is still sending audio.
func TestDictationLimitsRecordingsAtOnce(t *testing.T) {
	t.Setenv("DEVX_DICTATION_API_KEY", "sk-test")
	fakeOpenAITolerant(t)
	base := dictationServer(t)
	for range cap(dictationSlots) {
		dictationSlots <- struct{}{}
	}
	conn := dialDevx(t, base)
	for range 20 {
		_ = conn.WriteMessage(websocket.BinaryMessage, make([]byte, 2400))
	}
	final, _ := lastReply(t, conn)
	for range cap(dictationSlots) {
		<-dictationSlots
	}
	if final["error"] != "busy" {
		t.Fatalf("final = %v", final)
	}
}

// A cloned repository must not choose the account that hears the owner.
func TestDictationKeyComesOnlyFromTheOwner(t *testing.T) {
	t.Setenv("DEVX_DICTATION_API_KEY", "")
	setOwnerYAML(t, "")
	old := viper.Get("dictation_api_key")
	viper.Set("dictation_api_key", "sk-project")
	t.Cleanup(func() { viper.Set("dictation_api_key", old) })
	if key := dictationKey(); key != "" {
		t.Fatalf("project key used: %q", key)
	}
	w := httptest.NewRecorder()
	handleDictation(w, httptest.NewRequest("GET", "/api/dictation/live", nil))
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("unconfigured: %d", w.Code)
	}

	setOwnerYAML(t, "dictation_api_key: sk-owner\n")
	if key := dictationKey(); key != "sk-owner" {
		t.Fatalf("owner key = %q", key)
	}
	w = httptest.NewRecorder()
	(&Server{}).handleSettings(w, httptest.NewRequest("GET", "/api/settings", nil))
	var settings map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &settings); err != nil {
		t.Fatal(err)
	}
	if settings["dictation_enabled"] != true || strings.Contains(w.Body.String(), "sk-owner") {
		t.Fatalf("settings = %s", w.Body.String())
	}
}
