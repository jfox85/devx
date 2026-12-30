package web

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/jfox85/devx/internal/managed"
	"github.com/jfox85/devx/session"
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

func TestPiChatImageBinaryNegotiation(t *testing.T) {
	wantBytes, err := base64.StdEncoding.DecodeString(testChatPNG)
	if err != nil {
		t.Fatal(err)
	}
	for _, isManaged := range []bool{false, true} {
		t.Run(map[bool]string{false: "human", true: "managed"}[isManaged], func(t *testing.T) {
			f := setupPiChat(t)
			var a *accessServer
			var grantToken string
			if isManaged {
				f.sess.InstanceID = "si_0123456789abcdef01234567"
				f.registry.SessionInstance = f.sess.InstanceID
				f.writeRegistry(t)
				store := &session.SessionStore{Sessions: map[string]*session.Session{f.sess.Name: f.sess}}
				if err := store.Overwrite(); err != nil {
					t.Fatal(err)
				}
				pub, key, _ := ed25519.GenerateKey(nil)
				const issuer = "https://manager.invalid:8444"
				a = &accessServer{Config: managed.Config{Manager: issuer, Worker: "mac", Endpoint: managed.Endpoint{Origin: "https://mac.invalid", Enrollment: "first"}, PublicKeys: []ed25519.PublicKey{pub}}, status: managed.Status{Epoch: "e"}, streams: map[*http.Request]context.CancelFunc{}}
				now := time.Now()
				g := managed.Grant{RegisteredClaims: jwt.RegisteredClaims{Issuer: issuer, Audience: jwt.ClaimStrings{"mac"}, Subject: f.sess.InstanceID, IssuedAt: jwt.NewNumericDate(now), ExpiresAt: jwt.NewNumericDate(now.Add(time.Minute))}, WorkerOrigin: a.Endpoint.Origin, Enrollment: "first", Epoch: "e", Login: "l", Scope: "chat"}
				grantToken, err = g.Sign(key)
				if err != nil {
					t.Fatal(err)
				}
			}
			send := func(accept string) *httptest.ResponseRecorder {
				req := httptest.NewRequest(http.MethodGet, imageTarget(f), nil)
				if accept != "" {
					req.Header.Set("Accept", accept)
				}
				w := httptest.NewRecorder()
				if isManaged {
					req.Header.Set("Origin", a.Manager)
					req.Header.Set("Authorization", "Bearer "+grantToken)
					a.ServeHTTP(w, req)
				} else {
					piChatMux().ServeHTTP(w, req)
				}
				return w
			}

			// Default, */*, mismatched image MIME, higher-q JSON, and exact-match q overriding image/* must stay JSON with Vary: Accept.
			for _, accept := range []string{"", "*/*", "application/json", "image/jpeg", "application/json, image/*;q=0.5", "image/png;q=0, image/*;q=1, application/json;q=0.9", "image/png;q=0.5, image/*;q=1, application/json;q=0.9"} {
				w := send(accept)
				if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") || w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(strings.Join(w.Header().Values("Vary"), ", "), "Accept") {
					t.Fatalf("accept=%q expected JSON no-store Vary:Accept, got %d %v", accept, w.Code, w.Header())
				}
			}

			// Explicit image/* returns raw decoded bytes + identity headers.
			w := send("image/*, application/json;q=0.9")
			if w.Code != 200 || w.Header().Get("Content-Type") != "image/png" || w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(strings.Join(w.Header().Values("Vary"), ", "), "Accept") {
				t.Fatalf("expected binary image/png, got %d %v", w.Code, w.Header())
			}
			if !bytes.Equal(w.Body.Bytes(), wantBytes) {
				t.Fatalf("binary bytes mismatch: got %x want %x", w.Body.Bytes(), wantBytes)
			}
			if w.Header().Get("X-Pi-Chat-Instance") != "launch-a" ||
				w.Header().Get("X-Pi-Chat-Session-Id") != "pi-session-a" ||
				w.Header().Get("X-Pi-Chat-History-Generation") != "0" ||
				w.Header().Get("X-Pi-Chat-Message-Id") != "m1" ||
				w.Header().Get("X-Pi-Chat-Image-Index") != "0" {
				t.Fatalf("missing/wrong identity headers: %v", w.Header())
			}
			if isManaged && !strings.Contains(w.Header().Get("Access-Control-Expose-Headers"), "X-Pi-Chat-Instance") {
				t.Fatalf("managed CORS must expose X-Pi-Chat-* headers: %v", w.Header())
			}
		})
	}
}
