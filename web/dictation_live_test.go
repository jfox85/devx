package web

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// Checks the real OpenAI protocol. Opt-in, because it needs a key and costs a
// little. Make the audio on a Mac with:
//
//	say -v Samantha -o /tmp/d.wav --data-format=LEI16@24000 "Run the tests and fix what fails"
//	DEVX_DICTATION_LIVE_WAV=/tmp/d.wav DEVX_DICTATION_API_KEY=... go test ./web -run DictationLive -v
func TestDictationLiveOpenAI(t *testing.T) {
	path := os.Getenv("DEVX_DICTATION_LIVE_WAV")
	if path == "" {
		t.Skip("set DEVX_DICTATION_LIVE_WAV to run")
	}
	audio, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	at := strings.Index(string(audio), "data")
	if at < 0 {
		t.Fatal("not a WAV file")
	}
	audio = audio[at+8:]
	conn := dialDevx(t, dictationServer(t))
	_ = conn.SetReadDeadline(time.Now().Add(time.Minute))
	const frame = dictationBytesPerSec / 20
	for ; len(audio) >= frame; audio = audio[frame:] {
		if err := conn.WriteMessage(websocket.BinaryMessage, audio[:frame]); err != nil {
			t.Fatal(err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	_ = conn.WriteMessage(websocket.TextMessage, []byte("stop"))
	stopped := time.Now()
	final, partials := lastReply(t, conn)
	t.Logf("%d partials, final %v after stop: %v", len(partials), time.Since(stopped).Round(time.Millisecond), final)
	if !strings.Contains(strings.ToLower(final["text"]), "tests") {
		t.Fatalf("final = %v", final)
	}
}
