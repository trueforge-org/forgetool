package migrate

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	containertest "github.com/trueforge-org/forgetool/v4/pkg/containers/test"
	"github.com/trueforge-org/forgetool/v4/pkg/healthcheck"
)

func writeAppFiles(t *testing.T, appDir string, settings, containerTest string) {
	t.Helper()
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", appDir, err)
	}
	if settings != "" {
		if err := os.WriteFile(filepath.Join(appDir, legacySettingsFile), []byte(settings), 0o644); err != nil {
			t.Fatalf("write settings.yaml: %v", err)
		}
	}
	if containerTest != "" {
		if err := os.WriteFile(filepath.Join(appDir, legacyTestFile), []byte(containerTest), 0o644); err != nil {
			t.Fatalf("write container-test.yaml: %v", err)
		}
	}
}

func migrateApp(t *testing.T, appsDir, app string, opts Options) *Result {
	t.Helper()
	opts.AppsDir = appsDir
	opts.App = app
	res, err := Migrate(opts)
	if err != nil {
		t.Fatalf("Migrate(%q): %v", app, err)
	}
	return res
}

func TestMigrateSimpleApp(t *testing.T) {
	root := t.TempDir()
	appsDir := filepath.Join(root, "apps")
	app := "postgresql-test"

	settings := `schema_version: 1
upstream_env_url: "https://example.com/postgresql/env"
ports:
  - port: 5432
    protocol: tcp
    required: true
env:
  - name: POSTGRES_PASSWORD
    default: MYPOSTGRESPASSWORD
    required: true
volumes:
  - path: /var/lib/postgresql/data
    required: true
`
	containerTest := `timeoutSeconds: 60
tcp:
  - port: "5432"
healthCommands:
  - command: pg_isready
    expectedExitCode: 0
`
	writeAppFiles(t, filepath.Join(appsDir, app), settings, containerTest)

	res := migrateApp(t, appsDir, app, Options{RemoveLegacy: true})

	if res.Skipped != "" {
		t.Fatalf("expected migration, got skip: %q", res.Skipped)
	}

	compose := string(res.Files[containertest.ComposeFileName])
	if !strings.Contains(compose, "# yaml-language-server: $schema="+composeSchemaURL) {
		t.Errorf("compose missing schema comment:\n%s", compose)
	}
	if !strings.Contains(compose, "x-forgetool:") {
		t.Errorf("compose missing x-forgetool block:\n%s", compose)
	}
	if !strings.Contains(compose, "upstream-env-url") {
		t.Errorf("compose missing upstream-env-url:\n%s", compose)
	}
	if strings.Contains(compose, "skip:") {
		t.Errorf("compose should not have skip for simple app:\n%s", compose)
	}

	// Placeholder rendering: run the code and assert on the produced pattern.
	placeholder := "${POSTGRESQL_TEST_POSTGRES_PASSWORD:-changeme}"
	if !strings.Contains(compose, placeholder) {
		t.Errorf("compose missing placeholder %q, got:\n%s", placeholder, compose)
	}
	if strings.Contains(compose, "MYPOSTGRESPASSWORD") {
		t.Errorf("compose should not keep the raw placeholder:\n%s", compose)
	}

	hc := string(res.Files[containertest.HealthchecksFileName])
	if !strings.HasPrefix(hc, "# yaml-language-server: $schema="+healthchecksSchemaURL) {
		t.Errorf("healthchecks missing schema comment:\n%s", hc)
	}
	if _, err := healthcheck.Parse([]byte(hc), true); err != nil {
		t.Fatalf("healthchecks.yaml does not parse strict: %v", err)
	}
	if !strings.Contains(hc, "tcp:") || !strings.Contains(hc, "5432") {
		t.Errorf("healthchecks dropped tcp probe:\n%s", hc)
	}
	if !strings.Contains(hc, "healthCommands:") || !strings.Contains(hc, "pg_isready") {
		t.Errorf("healthchecks dropped healthCommands:\n%s", hc)
	}
	for _, dropped := range []string{"timeoutSeconds:", "runners:", "mainRunner:", "mounts:", "readOnlyRootfs:"} {
		if strings.Contains(hc, dropped) {
			t.Errorf("healthchecks should drop %q:\n%s", dropped, hc)
		}
	}

	// No ci/ files for a simple app with no runners/main customisation.
	for p := range res.Files {
		if strings.HasPrefix(p, containertest.CIDirName+"/") {
			t.Errorf("unexpected ci file %s for simple app", p)
		}
	}

	// RemoveLegacy lists both legacy files.
	if len(res.Remove) != 2 || res.Remove[0] != legacySettingsFile || res.Remove[1] != legacyTestFile {
		t.Errorf("Remove = %v, want [%s %s]", res.Remove, legacySettingsFile, legacyTestFile)
	}

	// Round-trip the generated compose as YAML and check indentation.
	var doc map[string]any
	if err := yaml.Unmarshal([]byte(compose), &doc); err != nil {
		t.Fatalf("compose does not round-trip: %v", err)
	}
	xft, ok := doc["x-forgetool"].(map[string]any)
	if !ok {
		t.Fatalf("expected x-forgetool mapping, got %T", doc["x-forgetool"])
	}
	if xft["upstream-env-url"] != "https://example.com/postgresql/env" {
		t.Errorf("unexpected upstream-env-url: %v", xft["upstream-env-url"])
	}
	// 2-space indentation: no top-level child key under x-forgetool at 4 spaces.
	for _, line := range strings.Split(compose, "\n") {
		if strings.HasPrefix(line, "    x-forgetool:") || strings.HasPrefix(line, "    test:") || strings.HasPrefix(line, "      upstream-env-url:") {
			t.Errorf("compose has 4-space indented x-forgetool content:\n%s", compose)
		}
	}

	// Integration: the written app dir is loadable and every scenario builds.
	if err := res.Write(appsDir); err != nil {
		t.Fatalf("Write: %v", err)
	}
	appDirAfter := filepath.Join(appsDir, app)
	ca, err := containertest.LoadComposeApp(appDirAfter)
	if err != nil {
		t.Fatalf("LoadComposeApp: %v", err)
	}
	for _, sc := range ca.Scenarios {
		_, err := ca.BuildScenario(context.Background(), sc, containertest.BuildOptions{
			Image:       "example.com/x@sha256:1",
			ProjectName: "t",
			TempDir:     func() (string, error) { return t.TempDir(), nil },
		})
		if err != nil && !strings.Contains(err.Error(), "skip") {
			t.Fatalf("BuildScenario(%q): %v", sc.Name, err)
		}
	}
}

func TestMigrateAppWithDependenciesSkip(t *testing.T) {
	root := t.TempDir()
	appsDir := filepath.Join(root, "apps")
	app := "myapp"
	appDir := filepath.Join(appsDir, app)

	// Dependency apps must exist for their settings (and thus services) to be resolved.
	for _, dep := range []string{"postgres", "redis"} {
		depDir := filepath.Join(appsDir, dep)
		if err := os.MkdirAll(depDir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", depDir, err)
		}
		if err := os.WriteFile(filepath.Join(depDir, legacySettingsFile), []byte(`schema_version: 1
ports:
  - port: 5432
    protocol: tcp
`), 0o644); err != nil {
			t.Fatalf("write %s settings: %v", dep, err)
		}
	}

	writeAppFiles(t, appDir,
		`schema_version: 1
dependencies:
  - name: postgres
  - name: redis
`,
		`runners:
  - entrypoint: echo hi
`)

	res := migrateApp(t, appsDir, app, Options{})
	compose := string(res.Files[containertest.ComposeFileName])
	if !strings.Contains(compose, "skip:") {
		t.Errorf("expected skip in compose for app with dependencies:\n%s", compose)
	}
	if !strings.Contains(compose, "dependencies not wired yet: postgres, redis") {
		t.Errorf("expected skip listing deps in compose:\n%s", compose)
	}
	if !strings.Contains(compose, "postgres:") || !strings.Contains(compose, "redis:") {
		t.Errorf("compose should still contain dependency services:\n%s", compose)
	}

	// ci/ overlay exists for the runner.
	if _, ok := res.Files[filepath.Join(containertest.CIDirName, "echo-hi.yaml")]; !ok {
		t.Errorf("expected ci/echo-hi.yaml, got %v", res.Files)
	}

	if len(res.Warnings) == 0 {
		t.Errorf("expected warnings about dependencies")
	}
}

func TestMigrateRequiresKubernetesAndSkipContainerTests(t *testing.T) {
	root := t.TempDir()
	appsDir := filepath.Join(root, "apps")

	checkSkip := func(app, want string) {
		t.Helper()
		res := migrateApp(t, appsDir, app, Options{})
		compose := string(res.Files[containertest.ComposeFileName])
		if !strings.Contains(compose, "skip: "+want) && !strings.Contains(compose, "skip: '"+want+"'") {
			t.Errorf("%s: expected compose skip %q, got:\n%s", app, want, compose)
		}
	}

	writeAppFiles(t, filepath.Join(appsDir, "k8s-app"),
		`schema_version: 1
requires-kubernetes: true
`,
		`tcp:
  - port: "8080"
`)
	checkSkip("k8s-app", "requires-kubernetes")

	writeAppFiles(t, filepath.Join(appsDir, "skip-app"),
		`schema_version: 1
skip-container-tests: true
requires-kubernetes: true
`,
		`tcp:
  - port: "8080"
`)
	checkSkip("skip-app", "requires-kubernetes")

	writeAppFiles(t, filepath.Join(appsDir, "skip-app2"),
		`schema_version: 1
skip-container-tests: true
`,
		`tcp:
  - port: "8080"
`)
	checkSkip("skip-app2", "skip-container-tests")

	// Skip wins over dependencies.
	writeAppFiles(t, filepath.Join(appsDir, "skip-dep"),
		`schema_version: 1
skip-container-tests: true
dependencies:
  - name: postgres
`,
		`tcp:
  - port: "8080"
`)
	checkSkip("skip-dep", "skip-container-tests")
}

func TestMigrateMainRunnerDisabled(t *testing.T) {
	root := t.TempDir()
	appsDir := filepath.Join(root, "apps")

	// disabled mainRunner, no runners -> skip (skip in compose header).
	writeAppFiles(t, filepath.Join(appsDir, "disabled"),
		`schema_version: 1
`,
		`mainRunner:
  enabled: false
tcp:
  - port: "8080"
`)
	res := migrateApp(t, appsDir, "disabled", Options{})
	compose := string(res.Files[containertest.ComposeFileName])
	if !strings.Contains(compose, "mainRunner was disabled") {
		t.Errorf("expected compose skip containing 'mainRunner was disabled', got:\n%s", compose)
	}

	// disabled mainRunner WITH runners -> no skip, no ci/main.yaml.
	writeAppFiles(t, filepath.Join(appsDir, "disabled-with-runners"),
		`schema_version: 1
`,
		`mainRunner:
  enabled: false
runners:
  - entrypoint: echo hi
`)
	res = migrateApp(t, appsDir, "disabled-with-runners", Options{})
	if res.Skipped != "" {
		t.Errorf("expected no skip when runners exist, got %q", res.Skipped)
	}
	if _, ok := res.Files[filepath.Join(containertest.CIDirName, "main.yaml")]; ok {
		t.Errorf("expected no ci/main.yaml when mainRunner disabled with runners")
	}
	if _, ok := res.Files[filepath.Join(containertest.CIDirName, "echo-hi.yaml")]; !ok {
		t.Errorf("expected ci/echo-hi.yaml, got %v", res.Files)
	}
}

func TestMigrateRunners(t *testing.T) {
	root := t.TempDir()
	appsDir := filepath.Join(root, "apps")
	app := "myapp"
	appDir := filepath.Join(appsDir, app)

	writeAppFiles(t, appDir,
		`schema_version: 1
`,
		`timeoutSeconds: 240
http:
  - port: "8080"
    path: /
mounts:
  - path: /data
readOnlyRootfs: true
runners:
  - entrypoint: test -f /usr/local/bin/yq
  - expectedOutput: ready
    exitCode: 0
  - env:
      GREETING: hi
  - entrypoint: this is a very long command that should be truncated to forty characters at most
  - entrypoint: test -f /usr/local/bin/yq
  - {} # runner with nothing -> warning
`)
	res := migrateApp(t, appsDir, app, Options{})
	if res.Skipped != "" {
		t.Fatalf("expected no skip, got %q", res.Skipped)
	}

	// Collect ci files.
	ciFiles := map[string]string{}
	for p, c := range res.Files {
		if strings.HasPrefix(p, containertest.CIDirName+"/") {
			ciFiles[p] = string(c)
		}
	}
	if len(ciFiles) == 0 {
		t.Fatalf("expected ci/ files, got %v", res.Files)
	}

	// yq runner: entrypoint [test], command [-f, /usr/local/bin/yq], mode oneshot.
	foundYQ := false
	for name, content := range ciFiles {
		if strings.Contains(content, "test -f /usr/local/bin/yq") || strings.Contains(content, "/usr/local/bin/yq") {
			foundYQ = true
			if !strings.Contains(content, "entrypoint:") || !strings.Contains(content, "test") {
				t.Errorf("yq runner missing entrypoint [test] in %s:\n%s", name, content)
			}
			if !strings.Contains(content, "command:") || !strings.Contains(content, "/usr/local/bin/yq") {
				t.Errorf("yq runner missing command [-f, /usr/local/bin/yq] in %s:\n%s", name, content)
			}
			if !strings.Contains(content, "mode: oneshot") {
				t.Errorf("yq runner missing mode oneshot in %s:\n%s", name, content)
			}
		}
	}
	if !foundYQ {
		t.Errorf("expected a ci file referencing /usr/local/bin/yq, got %v", ciFiles)
	}

	// expectedOutput + exitCode runner.
	foundEO := false
	for _, content := range ciFiles {
		if strings.Contains(content, "expectedOutput: ready") {
			foundEO = true
			if !strings.Contains(content, "exitCode: 0") {
				t.Errorf("expectedOutput runner missing exitCode:\n%s", content)
			}
		}
	}
	if !foundEO {
		t.Errorf("expected a ci file with expectedOutput: ready, got %v", ciFiles)
	}

	// env-only runner -> mode service with environment.
	foundEnv := false
	for _, content := range ciFiles {
		if strings.Contains(content, "GREETING: hi") {
			foundEnv = true
			if !strings.Contains(content, "mode: service") {
				t.Errorf("env-only runner missing mode service:\n%s", content)
			}
		}
	}
	if !foundEnv {
		t.Errorf("expected a ci file with GREETING: hi, got %v", ciFiles)
	}

	// runner with nothing -> warning.
	hadNothingWarning := false
	for _, w := range res.Warnings {
		if strings.Contains(w, "no env, command or expected output") {
			hadNothingWarning = true
		}
	}
	if !hadNothingWarning {
		t.Errorf("expected warning for runner with nothing, got %v", res.Warnings)
	}

	// two identical runners -> unique file names.
	countYQ := 0
	for name := range ciFiles {
		if strings.Contains(name, "test-f-usr-local-bin-yq") {
			countYQ++
		}
	}
	if countYQ < 2 {
		t.Errorf("expected two unique files for identical yq runners, got %d: %v", countYQ, ciFiles)
	}

	// long command -> slug at most 40 chars.
	for p := range ciFiles {
		base := filepath.Base(p)
		name := strings.TrimSuffix(base, filepath.Ext(base))
		if name == "main" {
			continue
		}
		if len(name) > 40 {
			t.Errorf("ci slug %q longer than 40 chars", name)
		}
	}

	// timeoutSeconds in compose header.
	compose := string(res.Files[containertest.ComposeFileName])
	if !strings.Contains(compose, "timeoutSeconds: 240") {
		t.Errorf("compose missing timeoutSeconds: 240:\n%s", compose)
	}
	// mounts add a volume for the path.
	if !strings.Contains(compose, "/data") {
		t.Errorf("compose missing mount volume /data:\n%s", compose)
	}
	// readOnlyRootfs -> read_only: true on app service.
	if !strings.Contains(compose, "read_only: true") {
		t.Errorf("compose missing read_only: true:\n%s", compose)
	}

	// ci/main.yaml exists (probes + runners present, mainRunner not disabled).
	main := string(res.Files[filepath.Join(containertest.CIDirName, "main.yaml")])
	if !strings.Contains(main, "mode: service") {
		t.Errorf("ci/main.yaml missing mode service:\n%s", main)
	}
}

func TestMigrateMainRunnerEnvWithoutRunners(t *testing.T) {
	root := t.TempDir()
	appsDir := filepath.Join(root, "apps")
	app := "myapp"
	appDir := filepath.Join(appsDir, app)

	writeAppFiles(t, appDir,
		`schema_version: 1
`,
		`mainRunner:
  env:
    FOO: bar
tcp:
  - port: "8080"
`)
	res := migrateApp(t, appsDir, app, Options{})
	if res.Skipped != "" {
		t.Fatalf("expected no skip, got %q", res.Skipped)
	}
	main := string(res.Files[filepath.Join(containertest.CIDirName, "main.yaml")])
	if !strings.Contains(main, "FOO: bar") {
		t.Errorf("ci/main.yaml missing mainRunner env:\n%s", main)
	}
	if !strings.Contains(main, "mode: service") {
		t.Errorf("ci/main.yaml missing mode service:\n%s", main)
	}
}

func TestMigrateExistingComposeSkipped(t *testing.T) {
	root := t.TempDir()
	appsDir := filepath.Join(root, "apps")
	app := "existing"
	appDir := filepath.Join(appsDir, app)

	os.MkdirAll(appDir, 0o755)
	os.WriteFile(filepath.Join(appDir, containertest.ComposeFileName), []byte("services:\n  app:\n    image: example.com/app:latest\n"), 0o644)
	os.WriteFile(filepath.Join(appDir, legacySettingsFile), []byte("schema_version: 1\n"), 0o644)

	res := migrateApp(t, appsDir, app, Options{})
	if res.Skipped == "" || !strings.Contains(res.Skipped, containertest.ComposeFileName+" already exists") {
		t.Errorf("expected skip for existing compose, got %q", res.Skipped)
	}
	if res.Remove != nil {
		t.Errorf("expected no Remove for skipped, got %v", res.Remove)
	}

	// Force rewrites.
	res = migrateApp(t, appsDir, app, Options{Force: true})
	if res.Skipped != "" {
		t.Errorf("expected no skip with Force, got %q", res.Skipped)
	}
}

func TestMigrateMissingSettingsAndTestFile(t *testing.T) {
	root := t.TempDir()
	appsDir := filepath.Join(root, "apps")

	// missing settings.yaml -> Skipped.
	os.MkdirAll(filepath.Join(appsDir, "no-settings"), 0o755)
	res := migrateApp(t, appsDir, "no-settings", Options{})
	if res.Skipped == "" || !strings.Contains(res.Skipped, legacySettingsFile+" not found") {
		t.Errorf("expected skip for missing settings, got %q", res.Skipped)
	}

	// missing container-test.yaml -> Warning + healthchecks.yaml is just header.
	os.MkdirAll(filepath.Join(appsDir, "no-test"), 0o755)
	os.WriteFile(filepath.Join(appsDir, "no-test", legacySettingsFile), []byte("schema_version: 1\n"), 0o644)
	res = migrateApp(t, appsDir, "no-test", Options{})
	if res.Skipped != "" {
		t.Fatalf("expected migration, got skip %q", res.Skipped)
	}
	hadWarning := false
	for _, w := range res.Warnings {
		if strings.Contains(w, legacyTestFile+" not found") {
			hadWarning = true
		}
	}
	if !hadWarning {
		t.Errorf("expected warning for missing container-test.yaml, got %v", res.Warnings)
	}
	hc := string(res.Files[containertest.HealthchecksFileName])
	if hc != "# yaml-language-server: $schema="+healthchecksSchemaURL+"\n\n" {
		t.Errorf("expected healthchecks to be just the header, got:\n%s", hc)
	}
}

func TestMigrateWriteAndNoOpForSkipped(t *testing.T) {
	root := t.TempDir()
	appsDir := filepath.Join(root, "apps")
	app := "write-app"
	appDir := filepath.Join(appsDir, app)

	writeAppFiles(t, appDir,
		`schema_version: 1
ports:
  - port: 8080
    protocol: tcp
`,
		`tcp:
  - port: "8080"
runners:
  - entrypoint: echo hi
`)
	res := migrateApp(t, appsDir, app, Options{RemoveLegacy: true})
	if res.Skipped != "" {
		t.Fatalf("expected migration, got skip %q", res.Skipped)
	}

	if err := res.Write(appsDir); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if _, err := os.Stat(filepath.Join(appDir, containertest.ComposeFileName)); err != nil {
		t.Fatalf("expected docker-compose.yaml to be written: %v", err)
	}
	if _, err := os.Stat(filepath.Join(appDir, containertest.HealthchecksFileName)); err != nil {
		t.Fatalf("expected healthchecks.yaml to be written: %v", err)
	}
	ciDir := filepath.Join(appDir, containertest.CIDirName)
	entries, err := os.ReadDir(ciDir)
	if err != nil {
		t.Fatalf("expected ci/ dir to be created: %v", err)
	}
	if len(entries) == 0 {
		t.Fatal("expected at least one ci/ file")
	}
	// Legacy files removed.
	if _, err := os.Stat(filepath.Join(appDir, legacySettingsFile)); !os.IsNotExist(err) {
		t.Fatalf("expected settings.yaml to be removed")
	}
	if _, err := os.Stat(filepath.Join(appDir, legacyTestFile)); !os.IsNotExist(err) {
		t.Fatalf("expected container-test.yaml to be removed")
	}

	// Skipped result is a no-op for Write.
	skipped := &Result{App: "skip", Skipped: "already done", Remove: []string{legacySettingsFile}}
	if err := skipped.Write(appsDir); err != nil {
		t.Fatalf("Write on skipped should be no-op: %v", err)
	}
}

func TestMigrateIntegrationLoadable(t *testing.T) {
	root := t.TempDir()
	appsDir := filepath.Join(root, "apps")
	app := "integ-app"
	appDir := filepath.Join(appsDir, app)

	writeAppFiles(t, appDir,
		`schema_version: 1
upstream_env_url: "https://example.com/x/env"
ports:
  - port: 8080
    protocol: tcp
env:
  - name: APP_HOME
    default: "/config"
volumes:
  - path: /config
    required: true
`,
		`timeoutSeconds: 100
http:
  - port: "8080"
    path: /
healthCommands:
  - command: true
runners:
  - entrypoint: test -f /usr/local/bin/yq
`)
	res := migrateApp(t, appsDir, app, Options{RemoveLegacy: true})
	if err := res.Write(appsDir); err != nil {
		t.Fatalf("Write: %v", err)
	}

	ca, err := containertest.LoadComposeApp(appDir)
	if err != nil {
		t.Fatalf("LoadComposeApp: %v", err)
	}
	if len(ca.Scenarios) != 2 {
		t.Fatalf("expected 2 scenarios (default + runner), got %d", len(ca.Scenarios))
	}
	for _, sc := range ca.Scenarios {
		built, err := ca.BuildScenario(context.Background(), sc, containertest.BuildOptions{
			Image:       "example.com/x@sha256:1",
			ProjectName: "t",
			TempDir:     func() (string, error) { return t.TempDir(), nil },
		})
		if err != nil {
			t.Fatalf("BuildScenario(%q): %v", sc.Name, err)
		}
		if built.SkipReason != "" {
			t.Logf("scenario %q skipped: %s", sc.Name, built.SkipReason)
			continue
		}
		if _, err := built.Render(); err != nil {
			t.Fatalf("Render(%q): %v", sc.Name, err)
		}
		built.Cleanup()
	}
}
