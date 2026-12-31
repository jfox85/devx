package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/gorilla/websocket"
	"github.com/jfox85/devx/config"
)

// Voice dictation: the browser streams 24 kHz mono 16-bit PCM over one
// websocket, and DevX relays it to OpenAI's realtime transcription. The API key
// never reaches the browser. Without clean up (dictation_cleanup.go), only the
// audio leaves this machine.
//
// Client protocol: binary frames of audio, then the text frame "stop", or
// "stop+names" to fix misheard names, or "stop+rewrite" to tidy the wording.
// For those, a text frame {"context": "recent conversation", "before": "...",
// "after": "..."} comes earlier, best before any audio. The last two are the
// text on each side of the cursor.
// Replies: {"partial": "..."} while speaking, {"transcript": "..."} before
// cleaning up, then one final {"text": "..."}, with "cleanup": "failed" when
// that is
// still the transcript or "check" when a "not" came or went, or {"error": "busy" | "silence" | "failed"}.

const (
	dictationModel       = "gpt-live-transcribe"
	dictationBytesPerSec = 24000 * 2
	// The browser stops at ten minutes; the margin covers its last frames.
	dictationMaxBytes = dictationBytesPerSec * 605
	// Audio held while OpenAI is still connecting.
	dictationMaxPending   = dictationBytesPerSec * 15
	dictationChunk        = dictationBytesPerSec
	dictationMinBytes     = dictationBytesPerSec / 10
	dictationMaxText      = 32_000
	dictationWriteTimeout = 10 * time.Second
)

// Variables so tests can point the relay at a local server.
var (
	dictationURL           = "wss://api.openai.com/v1/realtime?intent=transcription"
	dictationReadyTimeout  = 15 * time.Second
	dictationRecordTimeout = 615 * time.Second
	dictationFinishTimeout = 30 * time.Second
	// A recording browser sends audio 20 times a second. One that goes quiet
	// has lost its connection, and OpenAI's must not stay open for it.
	dictationIdleTimeout = 15 * time.Second
	// Every start may cost money, so a runaway page cannot open them freely.
	// Holding a key to talk makes many short recordings.
	dictationStarts = newSimpleRateLimiter(30, time.Minute)
	// Recordings at the same time, across all of the owner's browsers.
	dictationSlots = make(chan struct{}, 3)
)

var dictationUpgrader = websocket.Upgrader{CheckOrigin: sameOriginRequest}

// dictationKey is the OpenAI key for dictation, or "" when it is off. It comes
// only from the owner's environment or config file: a project's config must
// not choose the account that receives the owner's voice.
func dictationKey() string {
	if key := strings.TrimSpace(os.Getenv("DEVX_DICTATION_API_KEY")); key != "" {
		return key
	}
	return strings.TrimSpace(config.OwnerConfig().GetString("dictation_api_key"))
}

func handleDictation(w http.ResponseWriter, r *http.Request) {
	key := dictationKey()
	if key == "" {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "dictation is not configured"})
		return
	}
	client, err := dictationUpgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer client.Close()
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	client.SetReadLimit(256 << 10)
	fromClient := readDictation(ctx, client)
	result := dictate(ctx, client, fromClient, key)
	if result == nil || writeDictation(client, result) != nil {
		return
	}
	_ = client.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
	// Read what the browser already sent until it hangs up: closing with unread
	// data resets the connection, and the browser may never see the reply.
	giveUp := time.After(time.Second)
	for {
		select {
		case frame := <-fromClient:
			if frame.err != nil {
				return
			}
		case <-giveUp:
			return
		}
	}
}

// dictate runs one recording and returns the final reply for the browser, or
// nil when the browser has gone.
func dictate(ctx context.Context, client *websocket.Conn, fromClient <-chan dictationFrame, key string) map[string]string {
	select {
	case dictationSlots <- struct{}{}:
		defer func() { <-dictationSlots }()
	default:
		return map[string]string{"error": "busy"}
	}
	if !dictationStarts.allow("dictation", time.Now()) {
		return map[string]string{"error": "busy"}
	}
	var cleanup dictationCleanup
	text, err := relayDictation(ctx, client, fromClient, key, &cleanup)
	switch {
	case errors.Is(err, errDictationCancelled):
		return nil
	case err != nil:
		logWebError("dictation: %v", err)
		return map[string]string{"error": "failed"}
	case text == "":
		return map[string]string{"error": "silence"}
	}
	if cleanup.mode != "" {
		// The browser has the words from here on, whatever happens next.
		if writeDictation(client, map[string]string{"transcript": text}) != nil {
			return nil
		}
		cleaned, err := cleanDictation(ctx, fromClient, key, text, cleanup)
		switch {
		case errors.Is(err, errDictationCancelled):
			return nil
		case err != nil:
			logWebError("dictation clean up: %v", err)
			return map[string]string{"text": text, "cleanup": "failed"}
		case negationChanged(text, cleaned):
			return map[string]string{"text": cleaned, "cleanup": "check"}
		}
		text = cleaned
	}
	return map[string]string{"text": text}
}

// dictationCleanup is what the browser asked for beside the transcript.
type dictationCleanup struct {
	hints   bool   // listen for the names in context, and those DevX knows
	context string // recent conversation, empty for a new session
	before  string // text in the box on each side of the cursor
	after   string
	mode    string // "names", "rewrite", or "" for the words as spoken
}

var errDictationCancelled = errors.New("cancelled")

type dictationFrame struct {
	kind int
	data []byte
	err  error
}

// readDictation forwards a connection's frames until it fails or ctx ends.
func readDictation(ctx context.Context, conn *websocket.Conn) <-chan dictationFrame {
	frames := make(chan dictationFrame)
	go func() {
		for {
			kind, data, err := conn.ReadMessage()
			select {
			case frames <- dictationFrame{kind, data, err}:
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()
	return frames
}

func writeDictation(conn *websocket.Conn, message any) error {
	_ = conn.SetWriteDeadline(time.Now().Add(dictationWriteTimeout))
	return conn.WriteJSON(message)
}

type dictationDial struct {
	conn *websocket.Conn
	err  error
}

// dialDictation connects in the background. If the relay has already ended,
// it closes the late connection itself.
func dialDictation(ctx context.Context, key string) <-chan dictationDial {
	dialed := make(chan dictationDial)
	url := dictationURL // read here: this goroutine can outlive a test that set it
	go func() {
		dialer := websocket.Dialer{Proxy: http.ProxyFromEnvironment, HandshakeTimeout: 10 * time.Second}
		conn, resp, err := dialer.DialContext(ctx, url, http.Header{"Authorization": {"Bearer " + key}})
		if err != nil && resp != nil {
			err = fmt.Errorf("OpenAI answered %s", resp.Status)
		}
		select {
		case dialed <- dictationDial{conn, err}:
		case <-ctx.Done():
			if conn != nil {
				conn.Close()
			}
		}
	}()
	return dialed
}

// relayDictation runs one recording and returns its transcript, "" for
// silence. This goroutine makes every write to both connections. A client
// that disconnects before "stop" never has its audio committed.
func relayDictation(parent context.Context, client *websocket.Conn, fromClient <-chan dictationFrame, key string, cleanup *dictationCleanup) (string, error) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	dialed := dialDictation(ctx, key)

	var (
		upstream     *websocket.Conn
		fromUpstream <-chan dictationFrame
		pending      bytes.Buffer // audio from before OpenAI was ready
		started      bool         // the browser has sent something
		ready        bool
		stopped      bool
		total        int
		partial      strings.Builder
	)
	defer func() {
		if upstream != nil {
			upstream.Close()
		}
	}()
	deadline := time.NewTimer(dictationReadyTimeout)
	defer deadline.Stop()
	idle := time.NewTimer(dictationIdleTimeout)
	defer idle.Stop()
	sendAudio := func(audio []byte) error {
		return writeDictation(upstream, map[string]any{"type": "input_audio_buffer.append", "audio": audio})
	}
	// Sent after the browser's first frame, and again when names to listen for
	// come later.
	configure := func() error {
		transcription := map[string]any{"model": dictationModel}
		if cleanup.hints {
			transcription["prompt"] = "A software developer dictating a message to a coding agent."
			transcription["keywords"] = dictationKeywords(dictationNames(), cleanup.context, dictationMaxKeywords)
		}
		return writeDictation(upstream, map[string]any{"type": "session.update", "session": map[string]any{
			"type": "transcription",
			"audio": map[string]any{"input": map[string]any{
				"format":         map[string]any{"type": "audio/pcm", "rate": 24000},
				"transcription":  transcription,
				"turn_detection": nil,
			}},
		}})
	}
	commit := func() error {
		return writeDictation(upstream, map[string]any{"type": "input_audio_buffer.commit"})
	}

	for {
		select {
		case <-deadline.C:
			return "", errors.New("timed out")

		case <-idle.C:
			if !stopped {
				return "", errors.New("the browser stopped sending audio")
			}

		case dial := <-dialed:
			if dial.err != nil {
				return "", fmt.Errorf("connect: %w", dial.err)
			}
			upstream = dial.conn
			upstream.SetReadLimit(512 << 10)
			fromUpstream = readDictation(ctx, upstream)
			if started {
				if err := configure(); err != nil {
					return "", fmt.Errorf("start: %w", err)
				}
			}

		case frame := <-fromClient:
			if frame.err != nil {
				return "", errDictationCancelled
			}
			if stopped {
				return "", errors.New("audio after stop")
			}
			var extra struct {
				Context *string `json:"context"`
				Before  string  `json:"before"`
				After   string  `json:"after"`
			}
			isContext := frame.kind == websocket.TextMessage && json.Unmarshal(frame.data, &extra) == nil && extra.Context != nil
			if isContext && cleanup.hints {
				return "", errors.New("a second context")
			}
			if isContext {
				cleanup.hints, cleanup.context = true, cleanDictationContext(*extra.Context)
				cleanup.before, cleanup.after = dictationAround(extra.Before, extra.After)
			}
			if !started || isContext {
				started = true
				if upstream != nil && !stopped {
					if err := configure(); err != nil {
						return "", fmt.Errorf("start: %w", err)
					}
				}
			}
			if isContext {
				continue
			}
			if frame.kind == websocket.BinaryMessage {
				idle.Reset(dictationIdleTimeout)
				total += len(frame.data)
				if len(frame.data) == 0 || len(frame.data)%2 != 0 || total > dictationMaxBytes || (!ready && total > dictationMaxPending) {
					return "", errors.New("invalid audio")
				}
				if !ready {
					pending.Write(frame.data)
				} else if err := sendAudio(frame.data); err != nil {
					return "", fmt.Errorf("send audio: %w", err)
				}
				continue
			}
			switch string(frame.data) {
			case "stop":
			case "stop+names":
				cleanup.mode = "names"
			case "stop+rewrite":
				cleanup.mode = "rewrite"
			default:
				return "", errors.New("unknown message")
			}
			// OpenAI rejects a commit of less than 100 ms.
			if total < dictationMinBytes {
				return "", nil
			}
			stopped = true
			deadline.Reset(dictationFinishTimeout)
			if ready {
				if err := commit(); err != nil {
					return "", fmt.Errorf("commit: %w", err)
				}
			}

		case frame := <-fromUpstream:
			if frame.err != nil {
				return "", fmt.Errorf("OpenAI connection: %w", frame.err)
			}
			var event struct {
				Type       string `json:"type"`
				Delta      string `json:"delta"`
				Transcript string `json:"transcript"`
				Error      struct {
					Type string `json:"type"`
					Code string `json:"code"`
				} `json:"error"`
			}
			if err := json.Unmarshal(frame.data, &event); err != nil {
				return "", errors.New("unreadable reply")
			}
			switch event.Type {
			case "session.updated":
				if ready {
					continue
				}
				ready = true
				flushed := time.Now().Add(dictationWriteTimeout)
				for pending.Len() > 0 {
					if time.Now().After(flushed) {
						return "", errors.New("sending the first audio took too long")
					}
					if err := sendAudio(pending.Next(dictationChunk)); err != nil {
						return "", fmt.Errorf("send audio: %w", err)
					}
				}
				if !stopped {
					deadline.Reset(dictationRecordTimeout)
				} else if err := commit(); err != nil {
					return "", fmt.Errorf("commit: %w", err)
				}
			case "conversation.item.input_audio_transcription.delta":
				if partial.Len()+len(event.Delta) > dictationMaxText {
					return "", errors.New("transcript too long")
				}
				partial.WriteString(event.Delta)
				if err := writeDictation(client, map[string]string{"partial": partial.String()}); err != nil {
					return "", errDictationCancelled
				}
			case "conversation.item.input_audio_transcription.completed":
				if !stopped || len(event.Transcript) > dictationMaxText {
					return "", errors.New("unexpected transcript")
				}
				return strings.TrimSpace(event.Transcript), nil
			case "conversation.item.input_audio_transcription.failed", "error":
				// The code only: the message can quote the request.
				return "", fmt.Errorf("OpenAI error %s %s", event.Error.Type, event.Error.Code)
			}
		}
	}
}
