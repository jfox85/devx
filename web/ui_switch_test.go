package web

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/spf13/viper"
)

func uiFixture(t *testing.T) *http.ServeMux {
	t.Helper()
	oldNew, oldClassic := newUI, classicUI
	newUI = fstest.MapFS{
		"index.html":           {Data: []byte("NEW UI")},
		"assets/new-a.js":      {Data: []byte("new js")},
		"manifest.webmanifest": {Data: []byte("{}")},
	}
	classicUI = fstest.MapFS{
		"index.html":          {Data: []byte("CLASSIC UI")},
		"assets/classic-b.js": {Data: []byte("classic js")},
	}
	oldDefault := viper.GetString("web_ui")
	t.Cleanup(func() { newUI, classicUI = oldNew, oldClassic; viper.Set("web_ui", oldDefault) })
	viper.Set("web_ui", "")
	mux := http.NewServeMux()
	registerStaticRoutes(mux)
	return mux
}

func get(t *testing.T, mux *http.ServeMux, target string, cookie *http.Cookie) (*httptest.ResponseRecorder, string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	if cookie != nil {
		req.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	body, _ := io.ReadAll(w.Body)
	return w, string(body)
}

func TestTheUICookieChoosesBetweenTheNewAndClassicUI(t *testing.T) {
	mux := uiFixture(t)
	if _, body := get(t, mux, "/", nil); body != "NEW UI" {
		t.Fatalf("default = %q", body)
	}
	classic := &http.Cookie{Name: uiCookie, Value: "classic"}
	if _, body := get(t, mux, "/", classic); body != "CLASSIC UI" {
		t.Fatalf("classic cookie = %q", body)
	}
	// Client-side routes fall back to the chosen UI's index.
	if _, body := get(t, mux, "/some/route", classic); body != "CLASSIC UI" {
		t.Fatalf("classic fallback = %q", body)
	}
	// Each UI's hashed assets are served whichever is chosen, so a page loaded
	// just before a switch still finds its files.
	if _, body := get(t, mux, "/assets/new-a.js", classic); body != "new js" {
		t.Fatalf("new asset under classic = %q", body)
	}
	if _, body := get(t, mux, "/assets/classic-b.js", nil); body != "classic js" {
		t.Fatalf("classic asset under new = %q", body)
	}
	// An unknown value means the default.
	if _, body := get(t, mux, "/", &http.Cookie{Name: uiCookie, Value: "bogus"}); body != "NEW UI" {
		t.Fatalf("bogus cookie = %q", body)
	}
	// The index must not be cached across a switch.
	if w, _ := get(t, mux, "/", classic); !strings.Contains(w.Header().Get("Cache-Control"), "no-store") || !strings.Contains(w.Header().Get("Vary"), "Cookie") {
		t.Fatalf("headers %v", w.Header())
	}
}

func TestTheUISwitchRouteSetsTheCookieAndGoesHome(t *testing.T) {
	mux := uiFixture(t)
	w, _ := get(t, mux, "/ui/classic", nil)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/" {
		t.Fatalf("switch = %d %v", w.Code, w.Header())
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != uiCookie || cookies[0].Value != "classic" || !cookies[0].HttpOnly || cookies[0].Path != "/" {
		t.Fatalf("cookies = %+v", cookies)
	}
	w, _ = get(t, mux, "/ui/new", nil)
	if c := w.Result().Cookies(); len(c) != 1 || c[0].Value != "new" {
		t.Fatalf("back to new: %+v", c)
	}
	if w, _ := get(t, mux, "/ui/nonsense", nil); w.Code != http.StatusNotFound {
		t.Fatalf("unknown ui = %d", w.Code)
	}
}

func TestTheOwnerCanMakeClassicTheDefault(t *testing.T) {
	mux := uiFixture(t)
	viper.Set("web_ui", "classic")
	if _, body := get(t, mux, "/", nil); body != "CLASSIC UI" {
		t.Fatalf("web_ui: classic default = %q", body)
	}
	if _, body := get(t, mux, "/", &http.Cookie{Name: uiCookie, Value: "new"}); body != "NEW UI" {
		t.Fatalf("cookie must still win: %q", body)
	}
}
