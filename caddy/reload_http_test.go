package caddy

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/spf13/viper"
)

func TestReloadCaddyViaAdminHTTP(t *testing.T) {
	var gotMethod, gotPath, gotContentType, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotContentType = r.Header.Get("Content-Type")
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	prevAPI := viper.GetString("caddy_api")
	prevDisable := viper.GetBool("disable_caddy")
	t.Cleanup(func() {
		viper.Set("caddy_api", prevAPI)
		viper.Set("disable_caddy", prevDisable)
	})
	viper.Set("caddy_api", srv.URL)
	viper.Set("disable_caddy", false)
	t.Setenv("HOME", t.TempDir())

	err := SyncRoutes(map[string]*SessionInfo{
		"alpha": {Name: "alpha", Ports: map[string]int{"WEB": 4001}, ProjectAlias: "devx"},
	})
	if err != nil {
		t.Fatalf("SyncRoutes failed: %v", err)
	}
	if gotMethod != http.MethodPost || gotPath != "/load" {
		t.Errorf("got %s %s, want POST /load", gotMethod, gotPath)
	}
	if !strings.HasPrefix(gotContentType, "application/json") {
		t.Errorf("Content-Type = %q, want application/json", gotContentType)
	}
	if !strings.Contains(gotBody, "devx-alpha-web.localhost") {
		t.Errorf("expected route hostname in posted config, got: %s", gotBody)
	}
}

func TestReloadCaddyViaAdminHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "invalid config", http.StatusBadRequest)
	}))
	defer srv.Close()

	prevAPI := viper.GetString("caddy_api")
	t.Cleanup(func() { viper.Set("caddy_api", prevAPI) })
	viper.Set("caddy_api", srv.URL)

	err := reloadCaddyHTTP([]byte(`{}`))
	if err == nil || !strings.Contains(err.Error(), "400") {
		t.Errorf("expected HTTP 400 error, got: %v", err)
	}
}
