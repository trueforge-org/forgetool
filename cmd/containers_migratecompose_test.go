package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeApp(t *testing.T, root, app, settings, containerTest string) string {
	t.Helper()
	appDir := filepath.Join(root, "apps", app)
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", appDir, err)
	}
	if settings != "" {
		if err := os.WriteFile(filepath.Join(appDir, "settings.yaml"), []byte(settings), 0o644); err != nil {
			t.Fatalf("write settings.yaml: %v", err)
		}
	}
	if containerTest != "" {
		if err := os.WriteFile(filepath.Join(appDir, "container-test.yaml"), []byte(containerTest), 0o644); err != nil {
			t.Fatalf("write container-test.yaml: %v", err)
		}
	}
	return appDir
}

func TestRunContainersMigrateComposeRequiresAppsDir(t *testing.T) {
	outFn := func(format string, args ...any) {}
	if err := runContainersMigrateCompose(outFn, "", nil, false, false, false); err == nil {
		t.Fatal("expected error for empty --apps-dir")
	} else if !strings.Contains(err.Error(), "--apps-dir is required") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestRunContainersMigrateComposeDiscoversApps(t *testing.T) {
	root := t.TempDir()
	appsDir := filepath.Join(root, "apps")
	writeApp(t, root, "alpha", "schema_version: 1\n", `tcp:
  - port: "8080"`)
	writeApp(t, root, "beta", "schema_version: 1\n", `tcp:
  - port: "9090"`)
	// gamma has no settings.yaml -> must not be discovered.
	if err := os.MkdirAll(filepath.Join(appsDir, "gamma"), 0o755); err != nil {
		t.Fatalf("mkdir gamma: %v", err)
	}

	var out strings.Builder
	outFn := func(format string, args ...any) { _, _ = out.WriteString(fmt.Sprintf(format+"\n", args...)) }
	if err := runContainersMigrateCompose(outFn, appsDir, nil, false, false, false); err != nil {
		t.Fatalf("runContainersMigrateCompose: %v", err)
	}
	if !strings.Contains(out.String(), "migrated 2 apps") {
		t.Fatalf("expected 'migrated 2 apps', got:\n%s", out.String())
	}

	// Both apps got docker-compose.yaml.
	for _, app := range []string{"alpha", "beta"} {
		if _, err := os.Stat(filepath.Join(appsDir, app, "docker-compose.yaml")); err != nil {
			t.Errorf("expected docker-compose.yaml for %s: %v", app, err)
		}
	}
	// gamma untouched.
	if _, err := os.Stat(filepath.Join(appsDir, "gamma", "docker-compose.yaml")); !os.IsNotExist(err) {
		t.Errorf("gamma should not have been migrated")
	}
}

func TestRunContainersMigrateComposeSpecificApps(t *testing.T) {
	root := t.TempDir()
	appsDir := filepath.Join(root, "apps")
	writeApp(t, root, "alpha", "schema_version: 1\n", `tcp:
  - port: "8080"`)
	writeApp(t, root, "beta", "schema_version: 1\n", `tcp:
  - port: "9090"`)

	var out strings.Builder
	outFn := func(format string, args ...any) { _, _ = out.WriteString(fmt.Sprintf(format+"\n", args...)) }
	if err := runContainersMigrateCompose(outFn, appsDir, []string{"alpha"}, false, false, false); err != nil {
		t.Fatalf("runContainersMigrateCompose: %v", err)
	}
	if !strings.Contains(out.String(), "migrated 1 apps") {
		t.Fatalf("expected 'migrated 1 apps', got:\n%s", out.String())
	}
	if _, err := os.Stat(filepath.Join(appsDir, "alpha", "docker-compose.yaml")); err != nil {
		t.Errorf("expected alpha migrated: %v", err)
	}
	if _, err := os.Stat(filepath.Join(appsDir, "beta", "docker-compose.yaml")); !os.IsNotExist(err) {
		t.Errorf("beta should not have been migrated")
	}
}

func TestRunContainersMigrateComposeDryRunWritesNothing(t *testing.T) {
	root := t.TempDir()
	appsDir := filepath.Join(root, "apps")
	writeApp(t, root, "alpha", "schema_version: 1\nports:\n  - port: 8080\n    protocol: tcp\n", `tcp:
  - port: "8080"`)

	var out strings.Builder
	outFn := func(format string, args ...any) { _, _ = out.WriteString(fmt.Sprintf(format+"\n", args...)) }
	if err := runContainersMigrateCompose(outFn, appsDir, []string{"alpha"}, false, false, true); err != nil {
		t.Fatalf("runContainersMigrateCompose dry-run: %v", err)
	}
	if !strings.Contains(out.String(), "would migrate 1 apps") {
		t.Fatalf("expected 'would migrate 1 apps', got:\n%s", out.String())
	}
	if _, err := os.Stat(filepath.Join(appsDir, "alpha", "docker-compose.yaml")); !os.IsNotExist(err) {
		t.Errorf("dry-run should write nothing")
	}
}

func TestRunContainersMigrateComposeRealRunAndRemoveLegacy(t *testing.T) {
	root := t.TempDir()
	appsDir := filepath.Join(root, "apps")
	writeApp(t, root, "alpha", "schema_version: 1\nports:\n  - port: 8080\n    protocol: tcp\n", `tcp:
  - port: "8080"`)

	var out strings.Builder
	outFn := func(format string, args ...any) { _, _ = out.WriteString(fmt.Sprintf(format+"\n", args...)) }
	if err := runContainersMigrateCompose(outFn, appsDir, []string{"alpha"}, true, false, false); err != nil {
		t.Fatalf("runContainersMigrateCompose: %v", err)
	}
	if !strings.Contains(out.String(), "migrated 1 apps") {
		t.Fatalf("expected 'migrated 1 apps', got:\n%s", out.String())
	}
	if _, err := os.Stat(filepath.Join(appsDir, "alpha", "settings.yaml")); !os.IsNotExist(err) {
		t.Errorf("expected settings.yaml removed with --remove-legacy")
	}
	if _, err := os.Stat(filepath.Join(appsDir, "alpha", "container-test.yaml")); !os.IsNotExist(err) {
		t.Errorf("expected container-test.yaml removed with --remove-legacy")
	}
	if _, err := os.Stat(filepath.Join(appsDir, "alpha", "docker-compose.yaml")); err != nil {
		t.Errorf("expected docker-compose.yaml written: %v", err)
	}
}

func TestRunContainersMigrateComposeDependencyResolvedBeforeWrite(t *testing.T) {
	root := t.TempDir()
	appsDir := filepath.Join(root, "apps")
	// postgres dependency first.
	writeApp(t, root, "postgres", "schema_version: 1\nports:\n  - port: 5432\n    protocol: tcp\n", `tcp:
  - port: "5432"`)
	// dependent app.
	writeApp(t, root, "myapp", "schema_version: 1\nports:\n  - port: 8080\n    protocol: tcp\ndependencies:\n  - name: postgres\n", `tcp:
  - port: "8080"`)

	var out strings.Builder
	outFn := func(format string, args ...any) { _, _ = out.WriteString(fmt.Sprintf(format+"\n", args...)) }
	if err := runContainersMigrateCompose(outFn, appsDir, nil, true, false, false); err != nil {
		t.Fatalf("runContainersMigrateCompose: %v", err)
	}
	if !strings.Contains(out.String(), "migrated 2 apps") {
		t.Fatalf("expected 'migrated 2 apps', got:\n%s", out.String())
	}
	// The dependent app's compose must contain the postgres service (dependency resolved
	// before anything is written, even with removeLegacy in the same run).
	compose, err := os.ReadFile(filepath.Join(appsDir, "myapp", "docker-compose.yaml"))
	if err != nil {
		t.Fatalf("read myapp compose: %v", err)
	}
	if !strings.Contains(string(compose), "postgres:") {
		t.Errorf("myapp compose missing postgres service:\n%s", compose)
	}
	// Legacy files removed for both.
	for _, app := range []string{"postgres", "myapp"} {
		if _, err := os.Stat(filepath.Join(appsDir, app, "settings.yaml")); !os.IsNotExist(err) {
			t.Errorf("expected %s settings.yaml removed", app)
		}
	}
}

func TestRunContainersMigrateComposeErrorAbortsBeforeWrite(t *testing.T) {
	root := t.TempDir()
	appsDir := filepath.Join(root, "apps")
	writeApp(t, root, "good", "schema_version: 1\nports:\n  - port: 8080\n    protocol: tcp\n", `tcp:
  - port: "8080"`)
	// bad app with unparseable settings.yaml.
	writeApp(t, root, "bad", "schema_version: 1\nports:\n  - port: 8080\n", `tcp:
  - port: "8080"`)
	if err := os.WriteFile(filepath.Join(appsDir, "bad", "settings.yaml"), []byte("not: [valid: yaml\n"), 0o644); err != nil {
		t.Fatalf("write bad settings: %v", err)
	}

	var out strings.Builder
	outFn := func(format string, args ...any) { _, _ = out.WriteString(fmt.Sprintf(format+"\n", args...)) }
	err := runContainersMigrateCompose(outFn, appsDir, nil, true, false, false)
	if err == nil {
		t.Fatal("expected error for unparseable settings")
	}
	// Nothing should have been written (error aborts before any Write).
	if _, err := os.Stat(filepath.Join(appsDir, "good", "docker-compose.yaml")); !os.IsNotExist(err) {
		t.Errorf("expected no writes when one app errors")
	}
	if _, err := os.Stat(filepath.Join(appsDir, "bad", "docker-compose.yaml")); !os.IsNotExist(err) {
		t.Errorf("expected no writes when one app errors")
	}
	_ = out
}
