package website

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestComposeFromAppComposePresent(t *testing.T) {
	root := t.TempDir()
	appDir := filepath.Join(root, "apps", "myapp")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	compose := `# yaml-language-server: $schema=../../schemas/compose-forgetool.schema.json
services:
  myapp:
    image: ghcr.io/trueforge-org/myapp:1.2.3
    environment:
      FOO: bar
`
	if err := os.WriteFile(filepath.Join(appDir, "docker-compose.yaml"), []byte(compose), 0o644); err != nil {
		t.Fatalf("write compose: %v", err)
	}
	// settings.yaml present too (not used when compose exists).
	if err := os.WriteFile(filepath.Join(appDir, "settings.yaml"), []byte("schema_version: 1\n"), 0o644); err != nil {
		t.Fatalf("write settings: %v", err)
	}

	p := containerPaths{compose: filepath.Join(appDir, "docker-compose.yaml")}
	out, found, err := composeFromApp(p)
	if err != nil {
		t.Fatalf("composeFromApp: %v", err)
	}
	if !found {
		t.Fatal("expected found=true")
	}
	if strings.Contains(out, "yaml-language-server") {
		t.Errorf("expected schema comment removed, got:\n%s", out)
	}
	if strings.HasPrefix(out, "\n") || strings.HasPrefix(out, "\r") {
		t.Errorf("expected no leading blank lines, got:\n%q", out)
	}
	if !strings.Contains(out, "image: ghcr.io/trueforge-org/myapp:1.2.3") {
		t.Errorf("expected compose content preserved, got:\n%s", out)
	}
}

func TestComposeFromAppNeitherFile(t *testing.T) {
	p := containerPaths{compose: filepath.Join(t.TempDir(), "docker-compose.yaml"), settings: filepath.Join(t.TempDir(), "settings.yaml")}
	out, found, err := composeFromApp(p)
	if err != nil {
		t.Fatalf("composeFromApp: %v", err)
	}
	if found {
		t.Fatal("expected found=false when neither file exists")
	}
	if out != "" {
		t.Errorf("expected empty yaml, got %q", out)
	}
}

func TestComposeFromAppOnlySettings(t *testing.T) {
	root := t.TempDir()
	appDir := filepath.Join(root, "apps", "myapp")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "settings.yaml"), []byte("schema_version: 1\n"), 0o644); err != nil {
		t.Fatalf("write settings: %v", err)
	}

	p := containerPaths{
		compose:  filepath.Join(appDir, "docker-compose.yaml"),
		settings: filepath.Join(appDir, "settings.yaml"),
	}
	out, found, err := composeFromApp(p)
	if err != nil {
		t.Fatalf("composeFromApp: %v", err)
	}
	if !found {
		t.Fatal("expected found=true when settings.yaml exists")
	}
	if out != "" {
		t.Errorf("expected empty yaml when only settings exists, got %q", out)
	}
}

func TestComposeFromAppUnreadablePath(t *testing.T) {
	// Reading a directory returns an error that is not "not exist".
	p := containerPaths{compose: filepath.Join(t.TempDir(), "adir"), settings: filepath.Join(t.TempDir(), "nospace")}
	if err := os.MkdirAll(p.compose, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	_, _, err := composeFromApp(p)
	if err == nil {
		t.Fatal("expected error for unreadable (directory) compose path")
	}
}

func TestWriteComposePageEmbedsComposeVerbatim(t *testing.T) {
	root := t.TempDir()
	app := "myapp"
	appDir := filepath.Join(root, "apps", app)
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	// A compose file with no trailing newline.
	compose := "services:\n  myapp:\n    image: example.com/myapp:latest"
	if err := os.WriteFile(filepath.Join(appDir, "docker-compose.yaml"), []byte(compose), 0o644); err != nil {
		t.Fatalf("write compose: %v", err)
	}
	// No settings.yaml -> the settings generator must not be used.
	tmplDir := filepath.Join(root, "templates")
	if err := os.MkdirAll(tmplDir, 0o755); err != nil {
		t.Fatalf("mkdir templates: %v", err)
	}
	tmplPath := filepath.Join(tmplDir, "docker-compose.md.tmpl")
	if err := os.WriteFile(tmplPath, []byte("---\ntitle: Compose\n---\n\n{{COMPOSE}}\n"), 0o644); err != nil {
		t.Fatalf("write template: %v", err)
	}

	prev, _ := os.Getwd()
	t.Cleanup(func() { _ = os.Chdir(prev) })
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}

	docsBase := filepath.Join(root, "website", "containerforge", "src", "content", "docs", "containers")
	docsDir := filepath.Join(docsBase, app)
	pagePath := filepath.Join(docsDir, "docker-compose.md")
	if err := writeComposePage(ContainerOptions{
		App:                 app,
		AppsDir:             "apps",
		ComposeTemplatePath: tmplPath,
		IconFallbackBaseURL: "http://127.0.0.1:1",
	}, containerPaths{
		appDir:   appDir,
		compose:  filepath.Join(appDir, "docker-compose.yaml"),
		settings: filepath.Join(appDir, "settings.yaml"),
		docsDir:  docsDir,
	}, nil); err != nil {
		t.Fatalf("writeComposePage: %v", err)
	}
	page, err := os.ReadFile(pagePath)
	if err != nil {
		t.Fatalf("read page: %v", err)
	}
	if !strings.Contains(string(page), "```yaml") {
		t.Errorf("expected yaml fence in page, got:\n%s", string(page))
	}
	// The compose content embedded verbatim (no schema comment existed here anyway).
	if !strings.Contains(string(page), "image: example.com/myapp:latest") {
		t.Errorf("expected compose embedded verbatim, got:\n%s", string(page))
	}
	// The fence ends with a newline before the closing ``` even though the file had
	// no trailing newline.
	if !strings.Contains(string(page), "latest\n```") {
		t.Errorf("expected fence to end with newline before closing backticks, got:\n%s", string(page))
	}
	// Settings generator not used: no ghcr.io generated image reference.
	if strings.Contains(string(page), "ghcr.io/trueforge-org/") {
		t.Errorf("expected no generated (settings-based) image reference, got:\n%s", string(page))
	}
}
