package web

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jfox85/devx/session"
)

type flushRecorder struct {
	*httptest.ResponseRecorder
	flushed chan struct{}
}

func (f *flushRecorder) Flush() {
	f.ResponseRecorder.Flush()
	select {
	case f.flushed <- struct{}{}:
	default:
	}
}

func readSSEChunk(t *testing.T, r *bufio.Reader) string {
	t.Helper()
	var b strings.Builder
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			t.Fatalf("read SSE: %v (got %q)", err, b.String())
		}
		b.WriteString(line)
		if strings.HasSuffix(b.String(), "\n\n") {
			return b.String()
		}
	}
}

func TestSSEHubShowReplay(t *testing.T) {
	now := time.Unix(1000, 0)
	h := newSSEHub()
	h.now = func() time.Time { return now }

	// Initial events while disconnected.
	h.broadcast(`{"url":"/uploads/a.png","name":"a.png"}`) // id=1
	h.broadcastEvent("flag", `{"session":"s1","flagged":true}`)
	h.broadcast(`{"url":"/uploads/b.png","name":"b.png"}`) // id=3

	// Fresh connect (no since_id) gets no replay, only ready metadata.
	chFresh, replayFresh, seqFresh, epochFresh := h.subscribeSince(0, false, "")
	defer h.unsubscribe(chFresh)
	if len(replayFresh) != 0 || seqFresh != 3 || epochFresh == "" {
		t.Fatalf("unexpected fresh subscribe: replay=%d seq=%d epoch=%q", len(replayFresh), seqFresh, epochFresh)
	}

	// Reconnect from since_id=0 replays only show events (not flag).
	ch0, replay0, seq0, _ := h.subscribeSince(0, true, epochFresh)
	defer h.unsubscribe(ch0)
	if len(replay0) != 2 || seq0 != 3 {
		t.Fatalf("expected 2 replayed show events, got %d (seq=%d): %v", len(replay0), seq0, replay0)
	}
	if !strings.Contains(replay0[0], "a.png") || !strings.Contains(replay0[1], "b.png") {
		t.Fatalf("unexpected replay payloads: %v", replay0)
	}

	// Reconnect from id=1 replays only id=3; live broadcast delivers id=4 without dupes.
	ch1, replay1, _, _ := h.subscribeSince(1, true, epochFresh)
	defer h.unsubscribe(ch1)
	if len(replay1) != 1 || !strings.Contains(replay1[0], "b.png") {
		t.Fatalf("expected only b.png, got %v", replay1)
	}
	h.broadcast(`{"url":"/uploads/c.png","name":"c.png"}`) // id=4
	select {
	case live := <-ch1:
		if !strings.Contains(live, "id: 4\n") || !strings.Contains(live, "c.png") {
			t.Fatalf("expected live id=4 c.png, got %q", live)
		}
	default:
		t.Fatal("expected live event on subscriber channel")
	}

	// Mismatched epoch suppresses replay.
	chWrong, replayWrong, _, _ := h.subscribeSince(0, true, "wrong-epoch")
	defer h.unsubscribe(chWrong)
	if len(replayWrong) != 0 {
		t.Fatalf("expected no replay for mismatched epoch, got %v", replayWrong)
	}

	// Cap at maxShowReplayEvents (32).
	for i := 0; i < maxShowReplayEvents+10; i++ {
		h.broadcast(fmt.Sprintf(`{"url":"/uploads/%d.png","name":"%d.png"}`, i, i))
	}
	chCap, replayCap, _, _ := h.subscribeSince(0, true, epochFresh)
	defer h.unsubscribe(chCap)
	if len(replayCap) != maxShowReplayEvents {
		t.Fatalf("expected %d capped replay events, got %d", maxShowReplayEvents, len(replayCap))
	}
	if !strings.Contains(replayCap[0], `"10.png"`) {
		t.Fatalf("expected oldest retained event to be 10.png, got %q", replayCap[0])
	}

	// Expire entries older than maxShowReplayAge.
	now = now.Add(maxShowReplayAge + time.Second)
	chExp, replayExp, _, _ := h.subscribeSince(0, true, epochFresh)
	defer h.unsubscribe(chExp)
	if len(replayExp) != 0 {
		t.Fatalf("expected expired replay buffer, got %d events", len(replayExp))
	}
}

func TestHandleEventsReplaysShowAndEmitsReady(t *testing.T) {
	h := newSSEHub()
	h.broadcast(`{"url":"/uploads/missed.png","name":"missed.png"}`) // id=1

	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodGet, "/api/events?since_id=0&since_epoch="+h.epoch, nil).WithContext(ctx)
	rec := &flushRecorder{ResponseRecorder: httptest.NewRecorder(), flushed: make(chan struct{}, 4)}
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.handleEvents(rec, req)
	}()

	select {
	case <-rec.flushed:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for SSE flush")
	}
	cancel()
	<-done

	reader := bufio.NewReader(strings.NewReader(rec.Body.String()))
	retryBlock := readSSEChunk(t, reader)
	if retryBlock != "retry: 1500\n\n" {
		t.Fatalf("unexpected retry block: %q", retryBlock)
	}
	showBlock := readSSEChunk(t, reader)
	if !strings.Contains(showBlock, "event: show\nid: 1\n") || !strings.Contains(showBlock, "missed.png") {
		t.Fatalf("unexpected show replay block: %q", showBlock)
	}
	readyBlock := readSSEChunk(t, reader)
	if !strings.Contains(readyBlock, "event: ready\nid: 1\n") {
		t.Fatalf("unexpected ready block: %q", readyBlock)
	}
	var ready struct {
		Epoch string `json:"epoch"`
		Seq   uint64 `json:"seq"`
	}
	for _, line := range strings.Split(readyBlock, "\n") {
		if strings.HasPrefix(line, "data: ") {
			if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &ready); err != nil {
				t.Fatal(err)
			}
		}
	}
	if ready.Epoch != h.epoch || ready.Seq != 1 {
		t.Fatalf("unexpected ready payload: %+v", ready)
	}

	// Verify Last-Event-ID takes precedence over a stale since_id query param
	// (native EventSource reconnects reuse the initial URL while updating the header).
	ctx2, cancel2 := context.WithCancel(context.Background())
	req2 := httptest.NewRequest(http.MethodGet, "/api/events?since_id=0&since_epoch="+h.epoch, nil).WithContext(ctx2)
	req2.Header.Set("Last-Event-ID", "1")
	rec2 := &flushRecorder{ResponseRecorder: httptest.NewRecorder(), flushed: make(chan struct{}, 4)}
	done2 := make(chan struct{})
	go func() {
		defer close(done2)
		h.handleEvents(rec2, req2)
	}()
	select {
	case <-rec2.flushed:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Last-Event-ID flush")
	}
	cancel2()
	<-done2
	if strings.Contains(rec2.Body.String(), "missed.png") {
		t.Fatalf("expected Last-Event-ID=1 to override stale since_id=0, got %q", rec2.Body.String())
	}
}

func TestWindowAndArtifactMutationsBroadcastSSE(t *testing.T) {
	sess := setupArtifactAPITest(t)
	store := &session.SessionStore{Sessions: map[string]*session.Session{sess.Name: sess}}
	if err := store.Overwrite(); err != nil {
		t.Fatal(err)
	}
	oldRun := execTmuxRun
	execTmuxRun = func(args ...string) error { return nil }
	t.Cleanup(func() { execTmuxRun = oldRun })

	hub := newSSEHub()
	ch := hub.subscribe()
	defer hub.unsubscribe(ch)

	mux := http.NewServeMux()
	registerAPIRoutesWithHub(mux, hub)
	registerArtifactRoutesWithHub(mux, hub)

	// Switch window broadcasts event: windows.
	sw := httptest.NewRecorder()
	mux.ServeHTTP(sw, httptest.NewRequest(http.MethodPost, "/api/switch-window?name="+sess.Name+"&window=2", nil))
	if sw.Code != http.StatusNoContent {
		t.Fatalf("switch-window code=%d body=%s", sw.Code, sw.Body.String())
	}
	select {
	case msg := <-ch:
		if !strings.Contains(msg, "event: windows\n") || !strings.Contains(msg, `"window":2`) {
			t.Fatalf("unexpected windows SSE message: %q", msg)
		}
	default:
		t.Fatal("expected windows SSE event")
	}

	// Upload + remove artifact broadcast event: artifact.
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	_ = mw.WriteField("title", "Notes")
	_ = mw.WriteField("text", "hello world")
	_ = mw.WriteField("type", "report")
	_ = mw.Close()
	upReq := httptest.NewRequest(http.MethodPost, "/api/artifacts/upload?session="+sess.Name, &body)
	upReq.Header.Set("Content-Type", mw.FormDataContentType())
	uw := httptest.NewRecorder()
	mux.ServeHTTP(uw, upReq)
	if uw.Code != http.StatusCreated {
		t.Fatalf("upload code=%d body=%s", uw.Code, uw.Body.String())
	}
	var upResp struct {
		Artifacts []struct {
			ID string `json:"id"`
		} `json:"artifacts"`
	}
	if err := json.Unmarshal(uw.Body.Bytes(), &upResp); err != nil || len(upResp.Artifacts) != 1 {
		t.Fatalf("unexpected upload response: err=%v body=%s", err, uw.Body.String())
	}
	select {
	case msg := <-ch:
		if !strings.Contains(msg, "event: artifact\n") || !strings.Contains(msg, upResp.Artifacts[0].ID) {
			t.Fatalf("unexpected upload artifact SSE message: %q", msg)
		}
	default:
		t.Fatal("expected artifact upload SSE event")
	}

	rw := httptest.NewRecorder()
	mux.ServeHTTP(rw, httptest.NewRequest(http.MethodDelete, "/api/artifacts/item?session="+sess.Name+"&id="+upResp.Artifacts[0].ID, nil))
	if rw.Code != http.StatusNoContent {
		t.Fatalf("remove code=%d body=%s", rw.Code, rw.Body.String())
	}
	select {
	case msg := <-ch:
		if !strings.Contains(msg, "event: artifact\n") || !strings.Contains(msg, upResp.Artifacts[0].ID) {
			t.Fatalf("unexpected remove artifact SSE message: %q", msg)
		}
	default:
		t.Fatal("expected artifact remove SSE event")
	}
}
