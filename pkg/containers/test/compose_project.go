package containertest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/compose-spec/compose-go/v2/loader"
	composetypes "github.com/compose-spec/compose-go/v2/types"
	"gopkg.in/yaml.v3"

	"github.com/trueforge-org/forgetool/v4/pkg/healthcheck"
)

// File and directory names of a compose-tested app directory.
const (
	ComposeFileName      = "docker-compose.yaml"
	HealthchecksFileName = "healthchecks.yaml"
	CIDirName            = "ci"

	// DefaultScenario is the name of the scenario that runs the base compose
	// file alone, used when the app has no ci/ overlays.
	DefaultScenario = "default"

	// ModeService starts the stack and waits for the app to become healthy.
	ModeService = "service"
	// ModeOneshot runs the app service to completion and checks its output.
	ModeOneshot = "oneshot"

	forgetoolExtKey = "x-forgetool"

	// testUID and testGID own temporary bind mounts, matching the shared
	// "apps" user and group used by containerforge images.
	testUID = 568
	testGID = 568
)

// imageRepoPrefixes are the registries a containerforge image is published to.
// A service whose image is <prefix><app> is the image under test, whichever
// registry the compose file references.
var imageRepoPrefixes = []string{
	"ghcr.io/trueforge-org/",
	"ghcr.io/containerforge/",
	"quay.io/containerforge/",
	"oci.trueforge.org/containerforge/",
}

// ForgetoolExt is the test and tooling metadata kept under the top-level
// x-forgetool key of a compose file. Compose ignores x-* keys, so the file
// stays valid for plain `docker compose`.
type ForgetoolExt struct {
	// Service is the app service name. Defaults to the app directory name.
	Service string `yaml:"service"`
	// Skip, when non-empty, skips the scenario and states why.
	Skip string `yaml:"skip"`
	// UpstreamEnvURL is documentation only.
	UpstreamEnvURL string  `yaml:"upstream-env-url"`
	Test           TestExt `yaml:"test"`
}

// TestExt holds the test-only settings of a scenario.
type TestExt struct {
	// Mode is ModeService (default) or ModeOneshot.
	Mode string `yaml:"mode"`
	// TimeoutSeconds is the wait timeout; the runtime enforces a 180 second minimum.
	TimeoutSeconds int `yaml:"timeoutSeconds"`
	// ExpectedOutput is a substring the oneshot output must contain.
	ExpectedOutput string `yaml:"expectedOutput"`
	// ExitCode is the expected oneshot exit code (default 0).
	ExitCode *int `yaml:"exitCode"`
}

// Scenario is one test run: the base compose file, plus an optional overlay.
type Scenario struct {
	Name string
	// Overlay is the absolute path of the ci/ file, empty for the base alone.
	Overlay string
}

// ComposeApp is an app directory that is tested through compose files.
type ComposeApp struct {
	Dir       string
	Name      string
	Scenarios []Scenario
}

// IsComposeApp reports whether dir contains a docker-compose.yaml.
func IsComposeApp(dir string) bool {
	info, err := os.Stat(filepath.Join(dir, ComposeFileName))
	return err == nil && !info.IsDir()
}

// LoadComposeApp discovers the scenarios of an app directory. When ci/ holds
// files, every file is a scenario run on top of the base; otherwise the base
// alone is the single scenario.
func LoadComposeApp(dir string) (*ComposeApp, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if !IsComposeApp(abs) {
		return nil, fmt.Errorf("%s not found in %s", ComposeFileName, abs)
	}
	scenarios, err := discoverScenarios(abs)
	if err != nil {
		return nil, err
	}
	return &ComposeApp{Dir: abs, Name: filepath.Base(abs), Scenarios: scenarios}, nil
}

func discoverScenarios(appDir string) ([]Scenario, error) {
	ciDir := filepath.Join(appDir, CIDirName)
	entries, err := os.ReadDir(ciDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []Scenario{{Name: DefaultScenario}}, nil
		}
		return nil, err
	}
	var scenarios []Scenario
	seen := map[string]string{}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		ext := filepath.Ext(e.Name())
		if ext != ".yaml" && ext != ".yml" {
			continue
		}
		name := strings.TrimSuffix(e.Name(), ext)
		if prev, dup := seen[name]; dup {
			return nil, fmt.Errorf("scenario %q is defined by both %s and %s", name, prev, e.Name())
		}
		seen[name] = e.Name()
		scenarios = append(scenarios, Scenario{Name: name, Overlay: filepath.Join(ciDir, e.Name())})
	}
	if len(scenarios) == 0 {
		return []Scenario{{Name: DefaultScenario}}, nil
	}
	sort.Slice(scenarios, func(i, j int) bool { return scenarios[i].Name < scenarios[j].Name })
	return scenarios, nil
}

// Select returns the scenarios named in names, or all of them when names is empty.
func (a *ComposeApp) Select(names []string) ([]Scenario, error) {
	if len(names) == 0 {
		return a.Scenarios, nil
	}
	byName := make(map[string]Scenario, len(a.Scenarios))
	available := make([]string, 0, len(a.Scenarios))
	for _, s := range a.Scenarios {
		byName[s.Name] = s
		available = append(available, s.Name)
	}
	var out []Scenario
	for _, n := range names {
		s, ok := byName[n]
		if !ok {
			return nil, fmt.Errorf("unknown scenario %q (available: %s)", n, strings.Join(available, ", "))
		}
		out = append(out, s)
	}
	return out, nil
}

// LoadHealthchecks reads healthchecks.yaml from the app directory. A missing
// file is an empty config, so an app without probes still gets a start check.
func (a *ComposeApp) LoadHealthchecks() (healthcheck.Config, error) {
	path := filepath.Join(a.Dir, HealthchecksFileName)
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return healthcheck.Config{}, nil
	}
	return healthcheck.Load(path, true)
}

// BuildOptions parameterise BuildScenario.
type BuildOptions struct {
	// Image replaces the image of the app service and of every other service
	// built from the same repository.
	Image string
	// Env feeds compose interpolation (${VAR}). The process environment is
	// not used, so a scenario renders the same on every machine.
	Env map[string]string
	// ProjectName is the compose project name.
	ProjectName string
	// Health is the app's healthchecks.yaml; its ports are published so the
	// host can reach them.
	Health healthcheck.Config
	// TempDir creates a directory for a rewritten bind mount. Defaults to os.MkdirTemp.
	TempDir func() (string, error)
}

// BuiltScenario is a scenario ready to run.
type BuiltScenario struct {
	Scenario   Scenario
	Ext        ForgetoolExt
	AppService string
	// SkipReason is set when the scenario is skipped; Project is then nil.
	SkipReason string
	Project    *composetypes.Project

	tempDirs []string
}

// Cleanup removes the temporary directories created for bind mounts.
func (b *BuiltScenario) Cleanup() {
	for _, d := range b.tempDirs {
		_ = os.RemoveAll(d)
	}
	b.tempDirs = nil
}

// Render returns the transformed project as a compose document.
func (b *BuiltScenario) Render() ([]byte, error) {
	if b.Project == nil {
		return nil, errors.New("scenario is skipped, nothing to render")
	}
	return b.Project.MarshalYAML()
}

// EffectiveMode returns the test mode, defaulting to service.
func (e ForgetoolExt) EffectiveMode() string {
	if e.Test.Mode == "" {
		return ModeService
	}
	return e.Test.Mode
}

// Validate checks the extension values.
func (e ForgetoolExt) Validate() error {
	switch e.Test.Mode {
	case "", ModeService, ModeOneshot:
	default:
		return fmt.Errorf("x-forgetool.test.mode must be %q or %q, got %q", ModeService, ModeOneshot, e.Test.Mode)
	}
	if e.Test.TimeoutSeconds < 0 {
		return fmt.Errorf("x-forgetool.test.timeoutSeconds must not be negative")
	}
	if e.Test.Mode != ModeOneshot && (e.Test.ExpectedOutput != "" || e.Test.ExitCode != nil) {
		return fmt.Errorf("x-forgetool.test.expectedOutput and exitCode require mode %q", ModeOneshot)
	}
	return nil
}

// loadExtension reads and deep-merges the x-forgetool block of the given
// compose files, in order. Maps merge, lists and scalars replace (Helm-style).
func loadExtension(paths ...string) (ForgetoolExt, error) {
	merged := map[string]any{}
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil {
			return ForgetoolExt{}, err
		}
		var doc map[string]any
		if err := yaml.Unmarshal(data, &doc); err != nil {
			return ForgetoolExt{}, fmt.Errorf("parse %s: %w", p, err)
		}
		block, ok := doc[forgetoolExtKey]
		if !ok || block == nil {
			continue
		}
		m, ok := block.(map[string]any)
		if !ok {
			return ForgetoolExt{}, fmt.Errorf("%s: %s must be a mapping", p, forgetoolExtKey)
		}
		merged = deepMerge(merged, m)
	}

	raw, err := yaml.Marshal(merged)
	if err != nil {
		return ForgetoolExt{}, err
	}
	var ext ForgetoolExt
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(&ext); err != nil && !errors.Is(err, io.EOF) {
		return ForgetoolExt{}, fmt.Errorf("%s: %w", forgetoolExtKey, err)
	}
	if err := ext.Validate(); err != nil {
		return ForgetoolExt{}, err
	}
	return ext, nil
}

func deepMerge(dst, src map[string]any) map[string]any {
	out := make(map[string]any, len(dst)+len(src))
	for k, v := range dst {
		out[k] = v
	}
	for k, v := range src {
		if sm, ok := v.(map[string]any); ok {
			if dm, ok := out[k].(map[string]any); ok {
				out[k] = deepMerge(dm, sm)
				continue
			}
		}
		out[k] = v
	}
	return out
}

// BuildScenario merges the base and overlay, applies the test-mode transform
// and returns the result. The caller must call Cleanup on the result.
func (a *ComposeApp) BuildScenario(ctx context.Context, sc Scenario, o BuildOptions) (*BuiltScenario, error) {
	basePath := filepath.Join(a.Dir, ComposeFileName)
	paths := []string{basePath}
	if sc.Overlay != "" {
		paths = append(paths, sc.Overlay)
	}

	ext, err := loadExtension(paths...)
	if err != nil {
		return nil, err
	}
	built := &BuiltScenario{Scenario: sc, Ext: ext, AppService: ext.Service}
	if built.AppService == "" {
		built.AppService = a.Name
	}
	if ext.Skip != "" {
		built.SkipReason = ext.Skip
		return built, nil
	}

	files := make([]composetypes.ConfigFile, 0, len(paths))
	for _, p := range paths {
		content, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		files = append(files, composetypes.ConfigFile{Filename: p, Content: content})
	}
	env := composetypes.Mapping{}
	for k, v := range o.Env {
		env[k] = v
	}
	project, err := loader.LoadWithContext(ctx, composetypes.ConfigDetails{
		WorkingDir:  a.Dir,
		ConfigFiles: files,
		Environment: env,
	}, func(lo *loader.Options) {
		name := o.ProjectName
		if name == "" {
			name = a.Name
		}
		lo.SetProjectName(name, true)
	})
	if err != nil {
		return nil, fmt.Errorf("scenario %q: load compose: %w", sc.Name, err)
	}
	if _, ok := project.Services[built.AppService]; !ok {
		return nil, fmt.Errorf("scenario %q: app service %q not found in compose file (set x-forgetool.service)", sc.Name, built.AppService)
	}

	built.Project = project
	if err := transformProject(project, transformOptions{
		App:        a.Name,
		AppService: built.AppService,
		Image:      o.Image,
		Health:     o.Health,
		AppDir:     a.Dir,
		TempDir:    o.TempDir,
	}, built); err != nil {
		built.Cleanup()
		return nil, fmt.Errorf("scenario %q: %w", sc.Name, err)
	}
	return built, nil
}

type transformOptions struct {
	App        string
	AppService string
	Image      string
	Health     healthcheck.Config
	AppDir     string
	TempDir    func() (string, error)
}

// imageRepo returns an image reference without its tag or digest.
func imageRepo(image string) string {
	if i := strings.Index(image, "@"); i >= 0 {
		image = image[:i]
	}
	if slash := strings.LastIndex(image, "/"); strings.LastIndex(image, ":") > slash {
		image = image[:strings.LastIndex(image, ":")]
	}
	return image
}

func isAppImage(image, app string) bool {
	repo := imageRepo(image)
	for _, prefix := range imageRepoPrefixes {
		if repo == prefix+app {
			return true
		}
	}
	return false
}

// transformProject applies the test-mode rewrite described in the design doc:
// the image under test replaces the upstream reference, fixed names and host
// ports go away, bind mounts become temporary directories, and restarts are
// disabled.
func transformProject(p *composetypes.Project, o transformOptions, b *BuiltScenario) error {
	tempDir := o.TempDir
	if tempDir == nil {
		tempDir = func() (string, error) { return os.MkdirTemp("", "containertest-compose-*") }
	}

	for name, svc := range p.Services {
		if o.Image != "" && (name == o.AppService || isAppImage(svc.Image, o.App)) {
			svc.Image = o.Image
		}
		svc.ContainerName = ""
		svc.Restart = "no"

		// Random free host ports. They are not pinned to loopback: the test
		// reaches the daemon host through testcontainers, which may be a
		// remote or gateway address (as it is for the single-container runner).
		for i := range svc.Ports {
			svc.Ports[i].Published = ""
			svc.Ports[i].HostIP = ""
		}

		// The default CPU limit can exceed the CPUs of a small runner, which
		// makes the daemon refuse to create the container.
		if svc.Deploy != nil && svc.Deploy.Resources.Limits != nil {
			limits := *svc.Deploy.Resources.Limits
			limits.NanoCPUs = 0
			svc.Deploy.Resources.Limits = &limits
		}

		for i, v := range svc.Volumes {
			if v.Type != composetypes.VolumeTypeBind || !filepath.IsAbs(v.Source) {
				continue
			}
			if keepBindMount(v) {
				continue
			}
			dir, err := tempDir()
			if err != nil {
				return fmt.Errorf("service %q: create temp dir for %s: %w", name, v.Target, err)
			}
			b.tempDirs = append(b.tempDirs, dir)
			if err := makeWritable(dir); err != nil {
				return fmt.Errorf("service %q: prepare temp dir for %s: %w", name, v.Target, err)
			}
			v.Source = dir
			if v.Bind != nil {
				bind := *v.Bind
				bind.CreateHostPath = false
				v.Bind = &bind
			}
			svc.Volumes[i] = v
		}

		if name == o.AppService {
			svc.Ports = ensurePorts(svc.Ports, o.Health)
		}
		p.Services[name] = svc
	}
	return nil
}

// keepBindMount reports whether a bind mount points at something that should
// be used as is: an existing regular file (a fixture or config file), or an
// existing read-only mount. Everything else is replaced by an empty temp dir.
func keepBindMount(v composetypes.ServiceVolumeConfig) bool {
	info, err := os.Stat(v.Source)
	if err != nil {
		return false
	}
	return !info.IsDir() || v.ReadOnly
}

// makeWritable gives the shared apps user (568:568) ownership of dir, or
// opens the mode up when forgetool is not allowed to chown.
func makeWritable(dir string) error {
	if err := os.Lchown(dir, testUID, testGID); err == nil {
		return os.Chmod(dir, 0o775)
	}
	return os.Chmod(dir, 0o777)
}

// ensurePorts publishes every port that healthchecks.yaml probes, so the host
// can reach it even when the compose example does not publish it.
func ensurePorts(ports []composetypes.ServicePortConfig, h healthcheck.Config) []composetypes.ServicePortConfig {
	have := map[uint32]bool{}
	for _, p := range ports {
		if p.Protocol == "" || p.Protocol == "tcp" {
			have[p.Target] = true
		}
	}
	add := func(port string) {
		n, err := strconv.ParseUint(strings.TrimSpace(port), 10, 32)
		if err != nil || have[uint32(n)] {
			return
		}
		have[uint32(n)] = true
		ports = append(ports, composetypes.ServicePortConfig{
			Mode:     "ingress",
			Target:   uint32(n),
			Protocol: "tcp",
		})
	}
	for _, c := range h.TCP {
		add(c.Port)
	}
	for _, c := range h.HTTP {
		add(c.Port)
	}
	return ports
}
