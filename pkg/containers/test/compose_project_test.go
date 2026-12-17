package containertest

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/compose-spec/compose-go/v2/types"
	"github.com/trueforge-org/forgetool/v4/pkg/healthcheck"
)

func writeComposeFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	return path
}

// appDir creates a temp directory with a fixed name so the app's default
// service (derived from the directory name) is "app".
func appDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "app")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir app: %v", err)
	}
	return dir
}

func TestLoadComposeAppNoCiDirSingleDefaultScenario(t *testing.T) {
	dir := appDir(t)
	writeComposeFile(t, dir, ComposeFileName, "services:\n  app:\n    image: example.com/app:latest\n")

	app, err := LoadComposeApp(dir)
	if err != nil {
		t.Fatalf("LoadComposeApp returned unexpected error: %v", err)
	}
	if app.Name != "app" {
		t.Fatalf("expected app name %q, got %q", "app", app.Name)
	}
	if len(app.Scenarios) != 1 {
		t.Fatalf("expected 1 scenario, got %d", len(app.Scenarios))
	}
	if app.Scenarios[0].Name != DefaultScenario {
		t.Fatalf("expected scenario %q, got %q", DefaultScenario, app.Scenarios[0].Name)
	}
	if app.Scenarios[0].Overlay != "" {
		t.Fatalf("expected empty overlay, got %q", app.Scenarios[0].Overlay)
	}
}

func TestDiscoverScenariosCiDirSortedYamlOnly(t *testing.T) {
	dir := appDir(t)
	writeComposeFile(t, dir, ComposeFileName, "services:\n  app:\n    image: example.com/app:latest\n")
	ci := filepath.Join(dir, CIDirName)
	if err := os.MkdirAll(ci, 0o755); err != nil {
		t.Fatalf("mkdir ci: %v", err)
	}
	// b.yaml should sort after a.yml.
	writeComposeFile(t, ci, "b.yaml", "services:\n  app:\n    environment:\n      B: 1\n")
	writeComposeFile(t, ci, "a.yml", "services:\n  app:\n    environment:\n      A: 1\n")
	// notes.txt must be ignored; subdir must be ignored.
	if err := os.WriteFile(filepath.Join(ci, "notes.txt"), []byte("not a scenario"), 0o644); err != nil {
		t.Fatalf("write notes: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(ci, "subdir"), 0o755); err != nil {
		t.Fatalf("mkdir subdir: %v", err)
	}

	app, err := LoadComposeApp(dir)
	if err != nil {
		t.Fatalf("LoadComposeApp returned unexpected error: %v", err)
	}
	if len(app.Scenarios) != 2 {
		t.Fatalf("expected 2 scenarios, got %d", len(app.Scenarios))
	}
	if app.Scenarios[0].Name != "a" || app.Scenarios[1].Name != "b" {
		t.Fatalf("expected scenarios [a b], got %v", app.Scenarios)
	}
	if app.Scenarios[0].Overlay != filepath.Join(ci, "a.yml") {
		t.Fatalf("expected overlay a.yml, got %q", app.Scenarios[0].Overlay)
	}
}

func TestDiscoverScenariosDuplicateNameErrors(t *testing.T) {
	dir := appDir(t)
	writeComposeFile(t, dir, ComposeFileName, "services:\n  app:\n    image: example.com/app:latest\n")
	ci := filepath.Join(dir, CIDirName)
	if err := os.MkdirAll(ci, 0o755); err != nil {
		t.Fatalf("mkdir ci: %v", err)
	}
	writeComposeFile(t, ci, "a.yaml", "services:\n  app:\n    environment:\n      A: 1\n")
	writeComposeFile(t, ci, "a.yml", "services:\n  app:\n    environment:\n      A: 2\n")

	if _, err := LoadComposeApp(dir); err == nil {
		t.Fatal("expected duplicate scenario error")
	} else if !strings.Contains(err.Error(), "scenario \"a\" is defined by both") {
		t.Fatalf("unexpected duplicate error: %v", err)
	}
}

func TestDiscoverScenariosEmptyCiDirDefault(t *testing.T) {
	dir := appDir(t)
	writeComposeFile(t, dir, ComposeFileName, "services:\n  app:\n    image: example.com/app:latest\n")
	if err := os.MkdirAll(filepath.Join(dir, CIDirName), 0o755); err != nil {
		t.Fatalf("mkdir ci: %v", err)
	}

	app, err := LoadComposeApp(dir)
	if err != nil {
		t.Fatalf("LoadComposeApp returned unexpected error: %v", err)
	}
	if len(app.Scenarios) != 1 || app.Scenarios[0].Name != DefaultScenario {
		t.Fatalf("expected single default scenario, got %+v", app.Scenarios)
	}
}

func TestLoadComposeAppMissingComposeFileErrors(t *testing.T) {
	dir := t.TempDir()
	if _, err := LoadComposeApp(dir); err == nil {
		t.Fatal("expected error for missing docker-compose.yaml")
	} else if !strings.Contains(err.Error(), ComposeFileName) {
		t.Fatalf("expected error to mention %s, got %v", ComposeFileName, err)
	}
}

func TestSelectEmptyNamesReturnsAll(t *testing.T) {
	app := &ComposeApp{Scenarios: []Scenario{{Name: "b"}, {Name: "a"}}}
	out, err := app.Select(nil)
	if err != nil {
		t.Fatalf("Select(nil) returned unexpected error: %v", err)
	}
	if len(out) != 2 {
		t.Fatalf("expected all scenarios, got %d", len(out))
	}
}

func TestSelectUnknownNameErrorsListingAvailable(t *testing.T) {
	app := &ComposeApp{Scenarios: []Scenario{{Name: "a"}, {Name: "b"}}}
	out, err := app.Select([]string{"nope"})
	if err == nil {
		t.Fatal("expected unknown scenario error")
	} else if out != nil {
		t.Fatalf("expected no output on error, got %+v", out)
	}
	if !strings.Contains(err.Error(), "unknown scenario") || !strings.Contains(err.Error(), "a, b") {
		t.Fatalf("expected error listing available scenarios, got %v", err)
	}
}

func TestLoadExtensionNoXForgetoolZeroValue(t *testing.T) {
	dir := appDir(t)
	path := writeComposeFile(t, dir, "docker-compose.yaml", "services:\n  app:\n    image: example.com/app:latest\n")
	ext, err := loadExtension(path)
	if err != nil {
		t.Fatalf("loadExtension returned unexpected error: %v", err)
	}
	if ext.Service != "" || ext.Skip != "" || ext.Test.Mode != "" {
		t.Fatalf("expected zero value, got %+v", ext)
	}
	if got := ext.EffectiveMode(); got != ModeService {
		t.Fatalf("expected EffectiveMode %q, got %q", ModeService, got)
	}
}

func TestLoadExtensionXForgetoolNotMappingErrors(t *testing.T) {
	dir := appDir(t)
	path := writeComposeFile(t, dir, "docker-compose.yaml", "x-forgetool: just a string\nservices:\n  app:\n    image: example.com/app:latest\n")
	if _, err := loadExtension(path); err == nil {
		t.Fatal("expected error when x-forgetool is not a mapping")
	} else if !strings.Contains(err.Error(), "must be a mapping") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestLoadExtensionUnknownKeyErrors(t *testing.T) {
	dir := appDir(t)
	path := writeComposeFile(t, dir, "docker-compose.yaml",
		"x-forgetool:\n  test:\n    mode: service\n  nope: value\nservices:\n  app:\n    image: example.com/app:latest\n")
	if _, err := loadExtension(path); err == nil {
		t.Fatal("expected error for unknown key under x-forgetool")
	}
}

func TestLoadExtensionInvalidModeErrors(t *testing.T) {
	dir := appDir(t)
	path := writeComposeFile(t, dir, "docker-compose.yaml",
		"x-forgetool:\n  test:\n    mode: bogus\nservices:\n  app:\n    image: example.com/app:latest\n")
	if _, err := loadExtension(path); err == nil {
		t.Fatal("expected error for invalid mode")
	} else if !strings.Contains(err.Error(), "x-forgetool.test.mode") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestLoadExtensionExpectedOutputRequiresOneshot(t *testing.T) {
	dir := appDir(t)
	path := writeComposeFile(t, dir, "docker-compose.yaml",
		"x-forgetool:\n  test:\n    expectedOutput: hi\nservices:\n  app:\n    image: example.com/app:latest\n")
	if _, err := loadExtension(path); err == nil {
		t.Fatal("expected error for expectedOutput in service mode")
	} else if !strings.Contains(err.Error(), "mode \"oneshot\"") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestLoadExtensionNegativeTimeoutErrors(t *testing.T) {
	dir := appDir(t)
	path := writeComposeFile(t, dir, "docker-compose.yaml",
		"x-forgetool:\n  test:\n    timeoutSeconds: -5\nservices:\n  app:\n    image: example.com/app:latest\n")
	if _, err := loadExtension(path); err == nil {
		t.Fatal("expected error for negative timeout")
	} else if !strings.Contains(err.Error(), "timeoutSeconds") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestLoadExtensionDeepMerge(t *testing.T) {
	dir := appDir(t)
	base := writeComposeFile(t, dir, "docker-compose.yaml",
		"x-forgetool:\n  test:\n    timeoutSeconds: 300\nservices:\n  app:\n    image: example.com/app:latest\n")
	ci := filepath.Join(dir, CIDirName)
	if err := os.MkdirAll(ci, 0o755); err != nil {
		t.Fatalf("mkdir ci: %v", err)
	}
	overlay := filepath.Join(ci, "a.yaml")
	if err := os.WriteFile(overlay, []byte("x-forgetool:\n  test:\n    mode: oneshot\n"), 0o644); err != nil {
		t.Fatalf("write overlay: %v", err)
	}

	ext, err := loadExtension(base, overlay)
	if err != nil {
		t.Fatalf("loadExtension returned unexpected error: %v", err)
	}
	if ext.Test.TimeoutSeconds != 300 {
		t.Fatalf("expected timeoutSeconds 300 kept, got %d", ext.Test.TimeoutSeconds)
	}
	if ext.Test.Mode != ModeOneshot {
		t.Fatalf("expected mode oneshot merged, got %q", ext.Test.Mode)
	}
	if got := ext.EffectiveMode(); got != ModeOneshot {
		t.Fatalf("expected EffectiveMode %q, got %q", ModeOneshot, got)
	}
}

func TestBuildScenarioBasicTransforms(t *testing.T) {
	dir := appDir(t)
	writeComposeFile(t, dir, ComposeFileName,
		`services:
  app:
    image: ghcr.io/trueforge-org/app:rolling
    container_name: myapp
    restart: unless-stopped
    ports:
      - "127.0.0.1:8080:80"
    volumes:
      - /mnt/tank/apps/x/config:/config
    environment:
      GREETING: ${GREETING:-hello}
    deploy:
      resources:
        limits:
          cpus: "4"
          memory: 1G
  db:
    image: postgres:17
    healthcheck:
      test: ["CMD-SHELL", "pg_isready"]
  worker:
    image: quay.io/containerforge/app:rolling
`)
	app, err := LoadComposeApp(dir)
	if err != nil {
		t.Fatalf("LoadComposeApp: %v", err)
	}

	sc := app.Scenarios[0]
	built, err := app.BuildScenario(context.Background(), sc, BuildOptions{
		Image:   "example.com/under/test@sha256:abc",
		Env:     map[string]string{"GREETING": "bye"},
		TempDir: func() (string, error) { return os.MkdirTemp(dir, "bind-*") },
	})
	if err != nil {
		t.Fatalf("BuildScenario returned unexpected error: %v", err)
	}
	defer built.Cleanup()

	appSvc := built.Project.Services["app"]
	if appSvc.Image != "example.com/under/test@sha256:abc" {
		t.Fatalf("expected app image replaced, got %q", appSvc.Image)
	}
	if appSvc.ContainerName != "" {
		t.Fatalf("expected container_name emptied, got %q", appSvc.ContainerName)
	}
	if appSvc.Restart != "no" {
		t.Fatalf("expected restart no, got %q", appSvc.Restart)
	}
	for _, p := range appSvc.Ports {
		if p.Published != "" {
			t.Fatalf("expected Published emptied, got %q", p.Published)
		}
		if p.HostIP != "" {
			t.Fatalf("expected HostIP emptied, got %q", p.HostIP)
		}
	}

	// worker shares the app repo prefix -> replaced; db (postgres) unchanged.
	if built.Project.Services["worker"].Image != "example.com/under/test@sha256:abc" {
		t.Fatalf("expected worker image replaced, got %q", built.Project.Services["worker"].Image)
	}
	if built.Project.Services["db"].Image != "postgres:17" {
		t.Fatalf("expected db image unchanged, got %q", built.Project.Services["db"].Image)
	}
	if built.Project.Services["db"].Restart != "no" {
		t.Fatalf("expected db restart no, got %q", built.Project.Services["db"].Restart)
	}

	// cpu limit zeroed, memory kept.
	limits := built.Project.Services["app"].Deploy.Resources.Limits
	if limits == nil || limits.NanoCPUs != 0 {
		t.Fatalf("expected NanoCPUs zeroed, got %+v", limits)
	}
	if limits.MemoryBytes == 0 {
		t.Fatal("expected memory limit kept")
	}

	// bind mount to a non-existent absolute source replaced by a temp dir under TempDir.
	var configVol *types.ServiceVolumeConfig
	for i := range appSvc.Volumes {
		if appSvc.Volumes[i].Target == "/config" {
			configVol = &appSvc.Volumes[i]
		}
	}
	if configVol == nil {
		t.Fatal("expected /config volume")
	}
	if !strings.HasPrefix(configVol.Source, dir) {
		t.Fatalf("expected bind source under %q, got %q", dir, configVol.Source)
	}
	if configVol.Bind == nil || configVol.Bind.CreateHostPath != false {
		t.Fatalf("expected CreateHostPath false, got %+v", configVol.Bind)
	}

	// environment interpolation uses BuildOptions.Env.
	if got := appSvc.Environment["GREETING"]; got == nil || *got != "bye" {
		t.Fatalf("expected GREETING=bye, got %v", got)
	}
}

func TestBuildScenarioProcessEnvDoesNotLeak(t *testing.T) {
	dir := appDir(t)
	writeComposeFile(t, dir, ComposeFileName,
		`services:
  app:
    image: ghcr.io/trueforge-org/app:rolling
    environment:
      GREETING: ${GREETING:-hello}
`)
	app, err := LoadComposeApp(dir)
	if err != nil {
		t.Fatalf("LoadComposeApp: %v", err)
	}

	t.Setenv("GREETING", "leak")
	built, err := app.BuildScenario(context.Background(), app.Scenarios[0], BuildOptions{
		Image: "example.com/under/test@sha256:abc",
		Env:   map[string]string{},
	})
	if err != nil {
		t.Fatalf("BuildScenario: %v", err)
	}
	defer built.Cleanup()

	if got := built.Project.Services["app"].Environment["GREETING"]; got == nil || *got != "hello" {
		t.Fatalf("expected GREETING to default to hello (process env must not leak), got %v", got)
	}
}

func TestBuildScenarioExistingBindMountsKept(t *testing.T) {
	dir := appDir(t)
	existingFile := filepath.Join(dir, "config.txt")
	if err := os.WriteFile(existingFile, []byte("hi"), 0o644); err != nil {
		t.Fatalf("write file: %v", err)
	}
	existingDir := filepath.Join(dir, "rodir")
	if err := os.MkdirAll(existingDir, 0o755); err != nil {
		t.Fatalf("mkdir dir: %v", err)
	}

	writeComposeFile(t, dir, ComposeFileName,
		`services:
  app:
    image: ghcr.io/trueforge-org/app:rolling
    volumes:
      - /mnt/tank/apps/x/config:/config
      - `+existingFile+`:/configfile
      - `+existingDir+`:/rodir:ro
`)
	app, err := LoadComposeApp(dir)
	if err != nil {
		t.Fatalf("LoadComposeApp: %v", err)
	}
	built, err := app.BuildScenario(context.Background(), app.Scenarios[0], BuildOptions{
		Image:   "example.com/under/test@sha256:abc",
		TempDir: func() (string, error) { return os.MkdirTemp(dir, "bind-*") },
	})
	if err != nil {
		t.Fatalf("BuildScenario: %v", err)
	}
	defer built.Cleanup()

	volumes := built.Project.Services["app"].Volumes
	var config, configfile, rodir *types.ServiceVolumeConfig
	for i := range volumes {
		switch volumes[i].Target {
		case "/config":
			config = &volumes[i]
		case "/configfile":
			configfile = &volumes[i]
		case "/rodir":
			rodir = &volumes[i]
		}
	}
	if config == nil || !strings.HasPrefix(config.Source, dir) {
		t.Fatalf("expected /config replaced by temp dir, got %+v", config)
	}
	if configfile == nil || configfile.Source != existingFile {
		t.Fatalf("expected regular file bind kept, got %+v", configfile)
	}
	if rodir == nil || rodir.Source != existingDir || !rodir.ReadOnly {
		t.Fatalf("expected read-only dir bind kept, got %+v", rodir)
	}
}

func TestBuildScenarioEnsurePorts(t *testing.T) {
	dir := appDir(t)
	writeComposeFile(t, dir, ComposeFileName,
		`services:
  app:
    image: ghcr.io/trueforge-org/app:rolling
    ports:
      - "8080:80"
`)
	app, err := LoadComposeApp(dir)
	if err != nil {
		t.Fatalf("LoadComposeApp: %v", err)
	}

	// healthchecks.yaml probes tcp 9000 and http 8080.
	health := healthcheck.Config{
		TCP:  []healthcheck.TCPCheck{{Port: "9000"}},
		HTTP: []healthcheck.HTTPCheck{{Port: "8080"}},
	}
	built, err := app.BuildScenario(context.Background(), app.Scenarios[0], BuildOptions{
		Image:  "example.com/under/test@sha256:abc",
		Health: health,
	})
	if err != nil {
		t.Fatalf("BuildScenario: %v", err)
	}
	defer built.Cleanup()

	targets := map[uint32]bool{}
	for _, p := range built.Project.Services["app"].Ports {
		targets[p.Target] = true
	}
	if !targets[8080] {
		t.Fatal("expected existing target 8080 kept")
	}
	if !targets[9000] {
		t.Fatal("expected healthcheck tcp port 9000 published")
	}
	// 8080 must not be duplicated.
	count := 0
	for _, p := range built.Project.Services["app"].Ports {
		if p.Target == 8080 {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("expected 8080 published once, got %d", count)
	}
}

func TestBuildScenarioSkip(t *testing.T) {
	dir := appDir(t)
	writeComposeFile(t, dir, ComposeFileName,
		`x-forgetool:
  skip: broken image
services:
  app:
    image: ghcr.io/trueforge-org/app:rolling
`)
	app, err := LoadComposeApp(dir)
	if err != nil {
		t.Fatalf("LoadComposeApp: %v", err)
	}
	built, err := app.BuildScenario(context.Background(), app.Scenarios[0], BuildOptions{
		Image: "example.com/under/test@sha256:abc",
	})
	if err != nil {
		t.Fatalf("BuildScenario returned unexpected error: %v", err)
	}
	if built.SkipReason != "broken image" {
		t.Fatalf("expected SkipReason, got %q", built.SkipReason)
	}
	if built.Project != nil {
		t.Fatal("expected Project to be nil for skipped scenario")
	}
	if _, err := built.Render(); err == nil {
		t.Fatal("expected Render on skipped scenario to error")
	}
}

func TestBuildScenarioUnknownAppServiceErrors(t *testing.T) {
	dir := appDir(t)
	writeComposeFile(t, dir, ComposeFileName,
		`x-forgetool:
  service: nosuchservice
services:
  app:
    image: ghcr.io/trueforge-org/app:rolling
`)
	app, err := LoadComposeApp(dir)
	if err != nil {
		t.Fatalf("LoadComposeApp: %v", err)
	}
	if _, err := app.BuildScenario(context.Background(), app.Scenarios[0], BuildOptions{
		Image: "example.com/under/test@sha256:abc",
	}); err == nil {
		t.Fatal("expected error for unknown app service")
	} else if !strings.Contains(err.Error(), "x-forgetool.service") {
		t.Fatalf("expected error to mention x-forgetool.service, got %v", err)
	}
}

func TestBuildScenarioServiceOverride(t *testing.T) {
	dir := appDir(t)
	writeComposeFile(t, dir, ComposeFileName,
		`x-forgetool:
  service: worker
services:
  app:
    image: ghcr.io/trueforge-org/app:rolling
  worker:
    image: quay.io/containerforge/app:rolling
`)
	app, err := LoadComposeApp(dir)
	if err != nil {
		t.Fatalf("LoadComposeApp: %v", err)
	}
	built, err := app.BuildScenario(context.Background(), app.Scenarios[0], BuildOptions{
		Image: "example.com/under/test@sha256:abc",
	})
	if err != nil {
		t.Fatalf("BuildScenario: %v", err)
	}
	defer built.Cleanup()
	if built.AppService != "worker" {
		t.Fatalf("expected AppService worker, got %q", built.AppService)
	}
	if built.Project.Services["worker"].Image != "example.com/under/test@sha256:abc" {
		t.Fatalf("expected worker image replaced, got %q", built.Project.Services["worker"].Image)
	}
}

func TestBuildScenarioOverlayMerge(t *testing.T) {
	dir := appDir(t)
	writeComposeFile(t, dir, ComposeFileName,
		`services:
  app:
    image: ghcr.io/trueforge-org/app:rolling
    environment:
      GREETING: hello
      FOO: bar
`)
	ci := filepath.Join(dir, CIDirName)
	if err := os.MkdirAll(ci, 0o755); err != nil {
		t.Fatalf("mkdir ci: %v", err)
	}
	writeComposeFile(t, ci, "a.yaml",
		`services:
  app:
    environment:
      GREETING: bye
`)
	app, err := LoadComposeApp(dir)
	if err != nil {
		t.Fatalf("LoadComposeApp: %v", err)
	}
	sc, err := app.Select([]string{"a"})
	if err != nil {
		t.Fatalf("Select: %v", err)
	}
	built, err := app.BuildScenario(context.Background(), sc[0], BuildOptions{
		Image: "example.com/under/test@sha256:abc",
	})
	if err != nil {
		t.Fatalf("BuildScenario: %v", err)
	}
	defer built.Cleanup()
	env := built.Project.Services["app"].Environment
	greeting := env["GREETING"]
	foo := env["FOO"]
	if greeting == nil || *greeting != "bye" {
		t.Fatalf("expected overlay env GREETING=bye, got %v", greeting)
	}
	if foo == nil || *foo != "bar" {
		t.Fatalf("expected base env FOO=bar kept, got %v", foo)
	}
}

func TestBuildScenarioRender(t *testing.T) {
	dir := appDir(t)
	writeComposeFile(t, dir, ComposeFileName,
		`services:
  app:
    image: ghcr.io/trueforge-org/app:rolling
`)
	app, err := LoadComposeApp(dir)
	if err != nil {
		t.Fatalf("LoadComposeApp: %v", err)
	}
	built, err := app.BuildScenario(context.Background(), app.Scenarios[0], BuildOptions{
		Image: "example.com/under/test@sha256:abc",
	})
	if err != nil {
		t.Fatalf("BuildScenario: %v", err)
	}
	out, err := built.Render()
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if !strings.Contains(string(out), "example.com/under/test@sha256:abc") {
		t.Fatalf("expected rendered YAML to contain replaced image, got:\n%s", string(out))
	}
}

func TestImageRepo(t *testing.T) {
	cases := []struct {
		image string
		repo  string
	}{
		{"ghcr.io/trueforge-org/myapp:1", "ghcr.io/trueforge-org/myapp"},
		{"ghcr.io/trueforge-org/myapp@sha256:abc", "ghcr.io/trueforge-org/myapp"},
		{"localhost:5000/x/y:1", "localhost:5000/x/y"},
		{"quay.io/containerforge/myapp:rolling", "quay.io/containerforge/myapp"},
		{"registry.example.com/other:1", "registry.example.com/other"},
	}
	for _, c := range cases {
		if got := imageRepo(c.image); got != c.repo {
			t.Errorf("imageRepo(%q) = %q, want %q", c.image, got, c.repo)
		}
	}
}

func TestIsAppImage(t *testing.T) {
	app := "myapp"
	cases := []struct {
		image string
		want  bool
	}{
		{"ghcr.io/trueforge-org/myapp:1", true},
		{"ghcr.io/trueforge-org/myapp@sha256:abc", true},
		{"quay.io/containerforge/myapp:rolling", true},
		{"oci.trueforge.org/containerforge/myapp:1", true},
		{"ghcr.io/containerforge/myapp:1", true},
		{"ghcr.io/trueforge-org/other:1", false},
		{"postgres:17", false},
		{"example.com/under/test@sha256:abc", false},
	}
	for _, c := range cases {
		if got := isAppImage(c.image, app); got != c.want {
			t.Errorf("isAppImage(%q, %q) = %v, want %v", c.image, app, got, c.want)
		}
	}
}
