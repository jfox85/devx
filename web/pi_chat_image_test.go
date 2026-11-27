package web

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

const testChatPNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jRZkAAAAASUVORK5CYII="

func imageTarget(f *piChatFixture) string {
	return f.target("/api/pi-chat/image") + "&instance=launch-a&session_id=pi-session-a&history_generation=0&message_id=m1&index=0"
}
func TestPiChatImageReadIsBoundedPinnedAndReadOnlyCompatible(t *testing.T) {
	for _, managed := range []bool{false, true} {
		t.Run(map[bool]string{false: "human", true: "managed"}[managed], func(t *testing.T) {
			var f *piChatFixture
			if managed {
				f = managedChatFixture(t, true)
			} else {
				f = setupPiChat(t)
			}
			w := piChatRequest(t, "GET", imageTarget(f), "")
			if w.Code != 200 || !strings.Contains(w.Body.String(), testChatPNG) || w.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			if f.calls.Load() != 0 {
				t.Fatal("read reached writer")
			}
			for _, change := range []string{"instance=old", "session_id=wrong", "history_generation=1", "message_id=wrong", "index=1"} {
				key := strings.Split(change, "=")[0]
				url := imageTarget(f)
				old := map[string]string{"instance": "launch-a", "session_id": "pi-session-a", "history_generation": "0", "message_id": "m1", "index": "0"}[key]
				w = piChatRequest(t, "GET", strings.Replace(url, key+"="+old, change, 1), "")
				if w.Code == 200 {
					t.Fatalf("mismatched %s admitted", change)
				}
			}
		})
	}
}
func TestPiChatImageRejectsUnsafeQueriesAndMalformedContent(t *testing.T) {
	f := setupPiChat(t)
	for _, suffix := range []string{"&path=/etc/passwd", "&index=1", "&message_id=other"} {
		if w := piChatRequest(t, "GET", imageTarget(f)+suffix, ""); w.Code != 400 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	}
	for _, body := range []string{`{"instance":"launch-a","session_id":"pi-session-a","history_generation":0,"message_id":"m1","index":0,"mime_type":"image/svg+xml","data":"PHN2Zz4="}`, `{"instance":"launch-a","session_id":"pi-session-a","history_generation":0,"message_id":"m1","index":0,"mime_type":"image/png","data":"bm90LXBuZw=="}`} {
		f.image.Store(body)
		if w := piChatRequest(t, "GET", imageTarget(f), ""); w.Code != 409 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	}
	if validPiChatImage(piChatImageResponse{MIMEType: "image/png", Data: base64.StdEncoding.EncodeToString(make([]byte, piChatImageBytes+1))}) {
		t.Fatal("oversized image admitted")
	}
	var message piChatMessage
	if err := json.Unmarshal([]byte(`{"id":"m1","role":"user","text":"","images":[{"index":0,"mime_type":"image/png"}]}`), &message); err != nil {
		t.Fatal(err)
	}
	if len(message.Images) != 1 || message.Images[0].MIMEType != "image/png" {
		t.Fatal("image-only DTO lost")
	}
}

func TestPiChatAttachmentOnlySendPreservesExplicitEmptyTextAtPrivateBridge(t *testing.T) {
	for _, attachment := range []string{`"images":[{"type":"image","mimeType":"image/png","data":"` + testChatPNG + `"}]`, `"attachments":[{"name":"notes.txt","mimeType":"text/plain","text":"attached notes"}]`} {
		f := setupPiChat(t)
		body := `{"instance":"launch-a","session_id":"pi-session-a","request_id":"11111111-1111-4111-8111-111111111111","action":"send","text":"",` + attachment + `}`
		w := piChatRequest(t, "POST", f.target("/api/pi-chat/commands"), body)
		if w.Code != 200 || f.calls.Load() != 1 {
			t.Fatalf("attachment-only send not admitted: %d", w.Code)
		}
		forwarded := f.lastCommand.Load().(map[string]any)
		text, present := forwarded["text"]
		if !present || text != "" {
			t.Fatal("private Pi bridge must receive explicit string text even for an attachment-only message")
		}
	}
}

func TestPiChatEmptyQueueEditPreservesTextAndControlIdentity(t *testing.T) {
	f := setupPiChat(t)
	body := `{"instance":"launch-a","session_id":"pi-session-a","request_id":"11111111-1111-4111-8111-111111111111","action":"queue_update","queue_id":"22222222-2222-4222-8222-222222222222","expected_version":2,"text":""}`
	w := piChatRequest(t, "POST", f.target("/api/pi-chat/commands"), body)
	if w.Code != 200 || f.calls.Load() != 1 {
		t.Fatalf("queue edit rejected: %d", w.Code)
	}
	forwarded := f.lastCommand.Load().(map[string]any)
	text, present := forwarded["text"]
	if !present || text != "" || forwarded["action"] != "queue_update" || forwarded["expected_version"] != float64(2) {
		t.Fatal("queue edit lost empty text or its control identity")
	}
}
