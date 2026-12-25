package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/viper"
)

func TestHyphenatedServiceEnvironment(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", "")
	t.Setenv("USERPROFILE", dir)
	t.Setenv("HOME", dir)
	ports := map[string]int{"auth-service": 4001}
	if err := GenerateEnvrc(dir, EnvrcData{Name: "demo", Ports: ports}); err != nil {
		t.Fatal(err)
	}
	if err := GenerateTmuxpConfig(dir, TmuxpData{Name: "demo", Path: dir, Ports: ports}, dir); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{".envrc", ".tmuxp.yaml"} {
		got, err := os.ReadFile(filepath.Join(dir, file))
		if err != nil || !strings.Contains(string(got), "export AUTH_SERVICE_PORT=4001") {
			t.Errorf("%s: expected normalized port variable, got %q (%v)", file, got, err)
		}
	}
}

func TestServiceVariableCollision(t *testing.T) {
	for _, names := range [][]string{{"auth-service", "auth_service"}, {"api", "API"}, {"3d-ui"}, {"foo.bar"}} {
		if _, err := AllocatePorts(names); err == nil {
			t.Errorf("accepted conflicting names: %v", names)
		}
	}
}

func TestTemplatePrecedence(t *testing.T) {
	home, project := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("DEVX_TMUXP_TEMPLATE", "")
	viper.Reset()
	t.Cleanup(viper.Reset)
	write := func(path, value string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want string) {
		t.Helper()
		got, err := loadTmuxpTemplate(project)
		if err != nil || got != want {
			t.Errorf("want %q, got %q (%v)", want, got, err)
		}
	}
	write(filepath.Join(home, ".config", "devx", "session.yaml.tmpl"), "global")
	write(filepath.Join(home, "alternate.tmpl"), "configured")
	viper.Set("tmuxp_template", "~/alternate.tmpl")
	check("configured")
	write(filepath.Join(project, ".devx", "config.yaml"), "tmuxp_template: custom.tmpl\n")
	write(filepath.Join(project, "custom.tmpl"), "relative")
	check("relative")
	write(filepath.Join(project, ".devx", "session.yaml.tmpl"), "project")
	check("project")
}

func TestTemplateOutsideInvokingProject(t *testing.T) {
	home, other, selected := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("DEVX_TMUXP_TEMPLATE", "")
	viper.Reset()
	t.Cleanup(viper.Reset)
	for dir, value := range map[string]string{filepath.Join(home, ".config", "devx"): "global", filepath.Join(other, ".devx"): "foreign"} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte("tmuxp_template: ~/"+value+".tmpl\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(home, value+".tmpl"), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	viper.SetConfigFile(filepath.Join(other, ".devx", "config.yaml"))
	if err := viper.ReadInConfig(); err != nil {
		t.Fatal(err)
	}
	if got, err := loadTmuxpTemplate(selected); err != nil || got != "global" {
		t.Fatalf("foreign template leaked into selected project: %q %v", got, err)
	}
	t.Setenv("DEVX_TMUXP_TEMPLATE", "~/foreign.tmpl")
	if got, err := loadTmuxpTemplate(selected); err != nil || got != "foreign" {
		t.Fatalf("explicit env override: %q %v", got, err)
	}
}
