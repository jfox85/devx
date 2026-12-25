package cmd

import (
	"reflect"
	"testing"

	"github.com/jfox85/devx/session"
)

func TestSessionContextServiceURLs(t *testing.T) {
	item := buildSessionContextItem("demo", &session.Session{
		Path:   t.TempDir(),
		Ports:  map[string]int{"db": 5432},
		Routes: map[string]string{"api": "api.localhost", "ui": "https://ui.localhost"},
	})
	want := []agentSessionService{
		{Name: "api", URL: "http://api.localhost"},
		{Name: "db", Port: 5432},
		{Name: "ui", URL: "https://ui.localhost"},
	}
	if !reflect.DeepEqual(item.Services, want) {
		t.Fatalf("services = %+v, want %+v", item.Services, want)
	}
}
