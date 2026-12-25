package fleet

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	owner       = "owner_test_0123456789_0123456789_0123456789"
	mac         = "mac_test_0123456789_0123456789_0123456789"
	vm          = "vm_test_0123456789_0123456789_0123456789"
	sessionsURL = "/v1/sessions"
	reports     = "/v1/worker/sessions"
	heartbeat   = "/v1/worker/heartbeat"
	snapshot    = `{"generation":1,"sequence":1,"kind":"snapshot","sessions":[{"session_id":"a","name":"same","state":"working"}]}`
)

func fixture(t testing.TB, path string) (*Registry, http.Handler) {
	t.Helper()
	reg, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := reg.Close(); err != nil {
			t.Error(err)
		}
	})
	h, err := reg.Handler(Access{OwnerToken: owner, Workers: []WorkerKey{{"mac", mac}, {"vm", vm}}})
	if err != nil {
		t.Fatal(err)
	}
	return reg, h
}

func request(h http.Handler, token, path, body string) *httptest.ResponseRecorder {
	method := "GET"
	if body != "" {
		method = "POST"
	}
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func check(t testing.TB, h http.Handler, token, path, body string, want int, out any) {
	t.Helper()
	rec := request(h, token, path, body)
	if rec.Code != want {
		t.Fatalf("%s: got %d (%s), want %d", path, rec.Code, rec.Body, want)
	}
	if out != nil {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			t.Fatal(err)
		}
	}
}

func TestWorkerIsolationAndPagination(t *testing.T) {
	_, h := fixture(t, filepath.Join(t.TempDir(), "registry #1.db"))
	for _, key := range []string{vm, mac} {
		check(t, h, key, reports, snapshot, 200, nil)
	}
	var first, second Page
	check(t, h, owner, sessionsURL+"?limit=1", "", 200, &first)
	check(t, h, owner, sessionsURL+"?limit=1&cursor="+first.Next, "", 200, &second)
	if len(first.Sessions) != 1 || first.Next != "mac~a" || len(second.Sessions) != 1 || second.Sessions[0].ID != "vm~a" || second.Next != "" {
		t.Fatalf("pages %+v %+v", first, second)
	}
	check(t, h, mac, reports, `{"generation":1,"sequence":2,"kind":"delta","sessions":[{"session_id":"a","name":"new/name","state":"done","agent":"agy-chat","branch":"topic/test","project":"app"}]}`, 200, nil)
	var detail Session
	check(t, h, owner, sessionsURL+"/mac~a", "", 200, &detail)
	if detail.ID != "mac~a" || detail.Name != "new/name" || detail.Agent != "agy-chat" || detail.Branch != "topic/test" || !detail.Online {
		t.Fatal(detail)
	}
	var filtered Page
	check(t, h, owner, sessionsURL+"?worker=mac&state=working", "", 200, &filtered)
	if len(filtered.Sessions) != 0 {
		t.Fatal(filtered)
	}
	check(t, h, mac, reports, `{"generation":1,"sequence":3,"kind":"delta","removed":["a"],"sessions":[{"session_id":"b","name":"new/name","state":"idle"}]}`, 200, nil)
	check(t, h, owner, sessionsURL+"/mac~a", "", 404, nil)
	check(t, h, owner, sessionsURL+"/mac~b", "", 200, nil)
	check(t, h, mac, reports, `{"generation":1,"sequence":4,"kind":"snapshot","sessions":[]}`, 200, nil)
	check(t, h, owner, sessionsURL+"/mac~b", "", 404, nil)
	check(t, h, owner, sessionsURL+"?state=working&worker=vm", "", 200, &filtered)
	if len(filtered.Sessions) != 1 || filtered.Sessions[0].Name != "same" {
		t.Fatal(filtered)
	}
}

func TestReconciliationAndRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "registry.db")
	r, h := fixture(t, path)
	now := time.Unix(1760000000, 0)
	clock := func() time.Time { return now }
	r.now = clock
	var receipt Receipt
	hb := `{"generation":1}`
	check(t, h, mac, heartbeat, hb, 200, &receipt)
	if !receipt.SnapshotRequired || receipt.NextSequence != 1 {
		t.Fatal(receipt)
	}
	check(t, h, mac, reports, strings.Replace(snapshot, "snapshot", "delta", 1), 409, nil)
	check(t, h, mac, reports, snapshot, 200, nil)
	now = now.Add(time.Second)
	check(t, h, mac, heartbeat, hb, 200, nil)
	var row Session
	check(t, h, owner, sessionsURL+"/mac~a", "", 200, &row)
	if !row.LastSeen.Equal(now.Add(-time.Second)) {
		t.Error("heartbeat write was not coalesced")
	}
	now = now.Add(offlineAfter)
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	r, h = fixture(t, path)
	r.now = clock
	check(t, h, mac, reports, strings.Replace(snapshot, "same", "replay", 1), 200, &receipt)
	if receipt.NextSequence != 2 || receipt.SnapshotRequired {
		t.Fatal(receipt)
	}
	check(t, h, owner, sessionsURL+"/mac~a", "", 200, &row)
	if row.Name != "same" || row.Online {
		t.Fatal(row)
	}
	check(t, h, mac, heartbeat, hb, 200, nil)
	check(t, h, owner, sessionsURL+"/mac~a", "", 200, &row)
	if !row.Online || !row.LastSeen.Equal(now) {
		t.Fatal(row)
	}
	gap := `{"kind":"delta","generation":1,"sequence":3,"sessions":[],"removed":["a"]}`
	check(t, h, mac, reports, gap, 409, &receipt)
	if !receipt.SnapshotRequired || receipt.NextSequence != 2 {
		t.Fatal(receipt)
	}
	check(t, h, owner, sessionsURL+"/mac~a", "", 200, nil)
	check(t, h, mac, reports, `{"kind":"snapshot","generation":1,"sequence":3,"sessions":[]}`, 200, nil)
	check(t, h, mac, reports, snapshot, 200, nil)
	check(t, h, owner, sessionsURL+"/mac~a", "", 404, nil)
	check(t, h, mac, reports, strings.Replace(gap, "generation\":1", "generation\":2", 1), 409, nil)
	check(t, h, mac, reports, strings.Replace(snapshot, "generation\":1", "generation\":2", 1), 200, nil)
	check(t, h, mac, reports, snapshot, 409, &receipt)
	if receipt.Generation != 2 || receipt.NextSequence != 2 {
		t.Fatal(receipt)
	}
	check(t, h, mac, heartbeat, hb, 409, nil)
}

func TestSnapshotRollback(t *testing.T) {
	r, h := fixture(t, filepath.Join(t.TempDir(), "registry.db"))
	check(t, h, mac, reports, snapshot, 200, nil)
	_, err := r.db.Exec(`CREATE TRIGGER fail BEFORE INSERT ON sessions BEGIN SELECT RAISE(ABORT,'fixture'); END`)
	if err != nil {
		t.Fatal(err)
	}
	check(t, h, mac, reports, strings.Replace(snapshot, `"sequence":1`, `"sequence":2`, 1), 500, nil)
	check(t, h, owner, sessionsURL+"/mac~a", "", 200, nil)
	var result Receipt
	check(t, h, mac, heartbeat, `{"generation":1}`, 200, &result)
	if result.NextSequence != 2 {
		t.Fatal(result)
	}
}

func TestConcurrentReports(t *testing.T) {
	_, h := fixture(t, filepath.Join(t.TempDir(), "registry.db"))
	results := make(chan int, 20)
	for i := 1; i <= 20; i++ {
		go func() {
			body := fmt.Sprintf(`{"kind":"snapshot","generation":1,"sequence":%d,"sessions":[{"session_id":"a","name":"s%d","state":"idle"}]}`, i, i)
			results <- request(h, mac, reports, body).Code
		}()
	}
	for range 20 {
		if code := <-results; code != 200 {
			t.Error(code)
		}
	}
	var s Session
	check(t, h, owner, sessionsURL+"/mac~a", "", 200, &s)
	if s.Name != "s20" {
		t.Fatal(s)
	}
}

func TestAccessAndInput(t *testing.T) {
	reg, h := fixture(t, filepath.Join(t.TempDir(), "registry.db"))
	for _, bad := range []Access{
		{}, {OwnerToken: "weak"}, {OwnerToken: owner, Workers: []WorkerKey{{"mac", owner}}}, {OwnerToken: owner, Workers: []WorkerKey{{"bad~id", mac}}},
		{OwnerToken: owner, Workers: []WorkerKey{{"mac", mac}, {"mac", vm}}}, {OwnerToken: owner, Workers: []WorkerKey{{"mac", mac}, {"vm", mac}}},
	} {
		if _, err := reg.Handler(bad); err == nil {
			t.Error("invalid credentials accepted")
		}
	}
	check(t, h, "", sessionsURL, "", 401, nil)
	check(t, h, "invalid", reports, snapshot, 401, nil)
	check(t, h, owner, reports, snapshot, 403, nil)
	check(t, h, owner, heartbeat, `{}`, 403, nil)
	check(t, h, vm, sessionsURL, "", 403, nil)
	check(t, h, mac, sessionsURL+"/vm~a", "", 403, nil)
	check(t, h, mac, "/v1/worker/register", `{}`, 404, nil)
	check(t, h, mac, heartbeat, `{"generation":1,"worker":"vm"}`, 400, nil)
	for _, suffix := range []string{"?limit=0", "?limit=101", "?worker=mac&worker=vm", "?state=fake", "?cursor=bad", "?path=x", "/bad"} {
		check(t, h, owner, sessionsURL+suffix, "", 400, nil)
	}
	check(t, h, mac, reports, snapshot, 200, nil)
	for _, body := range []string{
		snapshot + "{}", `null`, `{"kind":"snapshot","generation":1,"sequence":2}`,
		`{"kind":"snapshot","generation":1,"sequence":2,"sessions":null}`,
		`{"kind":"snapshot","generation":1,"sequence":2,"sessions":[],"removed":["a"]}`,
		`{"kind":"delta","generation":1,"sequence":2,"sessions":[],"removed":["a","a"]}`,
		`{"kind":"delta","generation":1,"sequence":2,"sessions":[],"worker":"vm"}`,
		strings.Replace(snapshot, `"same"`, `"/absolute/path"`, 1),
		strings.Replace(snapshot, `"same"`, `"same","prompt":"sensitive"`, 1),
		strings.Replace(snapshot, `"same"`, `"https://example.org/?token=test"`, 1),
		strings.Replace(snapshot, `"same"`, `"same","route":"token"`, 1),
		strings.Replace(snapshot, `"working"`, `"invalid"`, 1),
	} {
		check(t, h, mac, reports, body, 400, nil)
	}
	check(t, h, mac, reports, strings.Repeat(" ", 4<<20)+snapshot, 413, nil)
	check(t, h, owner, sessionsURL+"/mac~a", "", 200, nil)
}

func BenchmarkDirectory(b *testing.B) {
	for _, n := range []int{500, 1000} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			_, h := fixture(b, filepath.Join(b.TempDir(), "registry.db"))
			p := Report{Kind: "snapshot", Generation: 1, Sequence: 1}
			for i := range n {
				p.Sessions = append(p.Sessions, Summary{SessionID: fmt.Sprintf("s%04d", i), Name: "topic", State: "idle"})
			}
			data, err := json.Marshal(p)
			if err != nil {
				b.Fatal(err)
			}
			check(b, h, mac, reports, string(data), 200, nil)
			b.ResetTimer()
			for range b.N {
				check(b, h, owner, sessionsURL+"?limit=50&cursor=mac~s0200", "", 200, nil)
			}
		})
	}
}
