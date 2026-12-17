package containers

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuildComposeTemplateLeavesPassPlaceholders(t *testing.T) {
	settings := AppSettings{
		Env: []EnvSetting{
			{Name: "DB_PASSWORD", Default: "MYPOSTGRESPASS"},
		},
	}

	template, err := BuildComposeTemplate("myapp", "1.0.0", settings, nil)
	if err != nil {
		t.Fatalf("BuildComposeTemplate: %v", err)
	}
	if !strings.Contains(template, "MYPOSTGRESPASS") {
		t.Errorf("expected MYPOSTGRESPASS placeholder left in place, got:\n%s", template)
	}

	// BuildComposeYAML replaces it with a secret.
	old := randomSecretFn
	t.Cleanup(func() { randomSecretFn = old })
	randomSecretFn = func() (string, error) { return "deadbeef", nil }
	rendered, err := BuildComposeYAML("myapp", "1.0.0", settings, nil)
	if err != nil {
		t.Fatalf("BuildComposeYAML: %v", err)
	}
	if strings.Contains(rendered, "MYPOSTGRESPASS") {
		t.Errorf("expected placeholder replaced, got:\n%s", rendered)
	}
	if !strings.Contains(rendered, "deadbeef") {
		t.Errorf("expected secret deadbeef, got:\n%s", rendered)
	}
}

func TestBuildComposeTemplateDependencies(t *testing.T) {
	depSettings := AppSettings{
		Ports:   []PortSetting{{Port: 5432, Protocol: "tcp"}},
		Env:     []EnvSetting{{Name: "POSTGRES_PASSWORD", Default: "MYPOSTGRESPASS"}},
		Volumes: []VolumeSetting{{Path: "/var/lib/postgresql/data", Required: true}},
	}
	resolve := func(name string) (AppSettings, string, bool, error) {
		if name == "postgres" {
			return depSettings, "16.0", true, nil
		}
		return AppSettings{}, "", false, nil
	}

	settings := AppSettings{
		Dependencies: []Dependency{{Name: "postgres"}},
	}

	template, err := BuildComposeTemplate("myapp", "1.0.0", settings, resolve)
	if err != nil {
		t.Fatalf("BuildComposeTemplate: %v", err)
	}
	if !strings.Contains(template, "MYPOSTGRESPASS") {
		t.Errorf("expected placeholder left in template, got:\n%s", template)
	}
	if strings.Contains(template, "deadbeef") {
		t.Errorf("template must not contain secrets, got:\n%s", template)
	}
	if !strings.Contains(template, "postgres:") {
		t.Errorf("expected postgres service, got:\n%s", template)
	}
}

func TestParseSettingsRequiresKubernetesAndSkipContainerTests(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.yaml")
	if err := os.WriteFile(path, []byte(`schema_version: 1
requires-kubernetes: true
skip-container-tests: true
`), 0o644); err != nil {
		t.Fatalf("write settings.yaml: %v", err)
	}

	s, ok, err := ParseSettings(path)
	if err != nil {
		t.Fatalf("ParseSettings: %v", err)
	}
	if !ok {
		t.Fatal("expected ok=true")
	}
	if !s.RequiresKubernetes {
		t.Errorf("expected RequiresKubernetes=true")
	}
	if !s.SkipContainerTests {
		t.Errorf("expected SkipContainerTests=true")
	}
}

func TestParseSettingsRequiresKubernetesDefaultsFalse(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.yaml")
	if err := os.WriteFile(path, []byte(`schema_version: 1
`), 0o644); err != nil {
		t.Fatalf("write settings.yaml: %v", err)
	}

	s, ok, err := ParseSettings(path)
	if err != nil {
		t.Fatalf("ParseSettings: %v", err)
	}
	if !ok {
		t.Fatal("expected ok=true")
	}
	if s.RequiresKubernetes {
		t.Errorf("expected RequiresKubernetes=false by default")
	}
	if s.SkipContainerTests {
		t.Errorf("expected SkipContainerTests=false by default")
	}
}
