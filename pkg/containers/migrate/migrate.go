// Package migrate converts a containerforge app directory from the legacy
// settings.yaml + container-test.yaml pair to the compose-based layout:
//
//	docker-compose.yaml   user-facing example and test base
//	healthchecks.yaml     probes (shared with the in-container forge-healthcheck)
//	ci/*.yaml             one overlay per test scenario
//
// The conversion is mechanical. Wiring an app to its dependencies (database
// host, user, password) is not something the legacy files describe, so apps
// with dependencies are marked x-forgetool.skip until someone wires them.
package migrate

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/trueforge-org/forgetool/v4/pkg/containers"
	containertest "github.com/trueforge-org/forgetool/v4/pkg/containers/test"
	"github.com/trueforge-org/forgetool/v4/pkg/healthcheck"
)

const (
	composeSchemaURL      = "https://raw.githubusercontent.com/trueforge-org/forgetool/refs/heads/main/schemas/compose-forgetool.schema.json"
	healthchecksSchemaURL = "https://raw.githubusercontent.com/trueforge-org/forgetool/refs/heads/main/schemas/healthchecks.schema.json"

	legacySettingsFile = "settings.yaml"
	legacyTestFile     = "container-test.yaml"
)

// Result is the outcome of migrating one app. Nothing is written until Write.
type Result struct {
	App string
	// Files maps a path relative to the app directory to its content.
	Files map[string][]byte
	// Remove lists legacy files, relative to the app directory, to delete.
	Remove []string
	// Warnings are things a human should look at.
	Warnings []string
	// Skipped is set (with the reason) when the app was left untouched.
	Skipped string
}

// Options parameterise Migrate.
type Options struct {
	// AppsDir contains one directory per app; it is also where dependency
	// settings are looked up.
	AppsDir string
	App     string
	// RemoveLegacy deletes settings.yaml and container-test.yaml on Write.
	RemoveLegacy bool
	// Force rewrites an app that already has a docker-compose.yaml.
	Force bool
}

// Migrate computes the new files for one app.
func Migrate(opts Options) (*Result, error) {
	appDir := filepath.Join(opts.AppsDir, opts.App)
	res := &Result{App: opts.App, Files: map[string][]byte{}}

	if _, err := os.Stat(filepath.Join(appDir, containertest.ComposeFileName)); err == nil && !opts.Force {
		res.Skipped = containertest.ComposeFileName + " already exists"
		return res, nil
	}

	settings, ok, err := containers.ParseSettings(filepath.Join(appDir, legacySettingsFile))
	if err != nil {
		return nil, err
	}
	if !ok {
		res.Skipped = legacySettingsFile + " not found"
		return res, nil
	}

	legacyPath := filepath.Join(appDir, legacyTestFile)
	var legacy containertest.ContainerTestYAML
	var legacyRaw []byte
	if data, err := os.ReadFile(legacyPath); err == nil {
		legacyRaw = data
		if legacy, err = containertest.LoadContainerTestYAML(legacyPath); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	} else {
		res.Warnings = append(res.Warnings, legacyTestFile+" not found; healthchecks.yaml is empty")
	}

	plan := planScenarios(opts.App, legacy, res)
	applyLegacyToSettings(&settings, legacy)

	composeBody, err := containers.BuildComposeTemplate(opts.App, "", settings, dependencyResolver(opts.AppsDir))
	if err != nil {
		return nil, fmt.Errorf("%s: build compose: %w", opts.App, err)
	}
	composeBody = replacePassPlaceholders(composeBody, opts.App)

	skip := skipReason(settings, plan)
	header, err := composeHeader(settings, skip, plan.timeoutSeconds)
	if err != nil {
		return nil, err
	}
	res.Files[containertest.ComposeFileName] = []byte(header + composeBody)

	hc, err := healthchecksYAML(legacyRaw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", opts.App, err)
	}
	res.Files[containertest.HealthchecksFileName] = hc

	for name, content := range plan.overlays {
		res.Files[filepath.Join(containertest.CIDirName, name+".yaml")] = content
	}

	if len(settings.Dependencies) > 0 {
		res.Warnings = append(res.Warnings, "dependencies are present as services but not wired to the app: "+depNames(settings))
	}
	if opts.RemoveLegacy {
		res.Remove = []string{legacySettingsFile, legacyTestFile}
	}
	return res, nil
}

// Write stores the result in appsDir/<app> and removes legacy files.
func (r *Result) Write(appsDir string) error {
	if r.Skipped != "" {
		return nil
	}
	appDir := filepath.Join(appsDir, r.App)
	paths := make([]string, 0, len(r.Files))
	for p := range r.Files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		full := filepath.Join(appDir, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(full, r.Files[p], 0o644); err != nil {
			return err
		}
	}
	for _, p := range r.Remove {
		if err := os.Remove(filepath.Join(appDir, p)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// scenarioPlan is what the legacy runners translate to.
type scenarioPlan struct {
	overlays       map[string][]byte
	timeoutSeconds int
	// mainDisabledNoRunners is true when the legacy config disabled the main
	// runner and had nothing else to run, so nothing was tested before.
	mainDisabledNoRunners bool
}

// planScenarios translates mainRunner and runners into ci/ overlays.
func planScenarios(app string, legacy containertest.ContainerTestYAML, res *Result) scenarioPlan {
	plan := scenarioPlan{overlays: map[string][]byte{}, timeoutSeconds: legacy.TimeoutSeconds}

	mainDisabled := legacy.MainRunner != nil && legacy.MainRunner.Enabled != nil && !*legacy.MainRunner.Enabled
	hasWaits := len(legacy.HTTP)+len(legacy.TCP)+len(legacy.FilePaths)+len(legacy.HealthCommands) > 0
	hasRunners := len(legacy.Runners) > 0
	mainCustom := legacy.MainRunner != nil && (len(legacy.MainRunner.Env) > 0 || legacy.MainRunner.Entrypoint != "" || legacy.MainRunner.Cmd != "")

	if mainDisabled && !hasRunners {
		plan.mainDisabledNoRunners = true
	}

	// The probes only run in a service-mode scenario. With runners present,
	// the base alone no longer runs, so the main run needs its own overlay.
	if !mainDisabled && (mainCustom || (hasRunners && hasWaits)) {
		plan.overlays["main"] = overlay(app, legacy.MainRunner, false, "", nil)
	}

	used := map[string]bool{"main": len(plan.overlays["main"]) > 0}
	for i, r := range legacy.Runners {
		oneshot := strings.TrimSpace(r.Entrypoint) != "" || strings.TrimSpace(r.Cmd) != "" || strings.TrimSpace(r.ExpectedOutput) != "" || r.ExitCode != nil
		name := uniqueName(runnerSlug(r, i+1), used)
		rr := r
		plan.overlays[name] = overlay(app, &rr, oneshot, r.ExpectedOutput, r.ExitCode)
		if !oneshot && len(r.Env) == 0 {
			res.Warnings = append(res.Warnings, fmt.Sprintf("runner %d has no env, command or expected output; it only started the container before", i+1))
		}
	}
	return plan
}

// overlay renders a ci/ file for a runner.
func overlay(app string, r *containertest.RunnerConfig, oneshot bool, expectedOutput string, exitCode *int) []byte {
	svc := map[string]any{}
	if r != nil {
		if len(r.Env) > 0 {
			svc["environment"] = r.Env
		}
		// The legacy runner joined entrypoint and cmd and used the first word
		// as the entrypoint, the rest as its arguments.
		fields := strings.Fields(strings.TrimSpace(r.Entrypoint + " " + r.Cmd))
		if len(fields) > 0 {
			svc["entrypoint"] = []string{fields[0]}
			if len(fields) > 1 {
				svc["command"] = fields[1:]
			}
		}
	}
	test := map[string]any{}
	if oneshot {
		test["mode"] = containertest.ModeOneshot
		if strings.TrimSpace(expectedOutput) != "" {
			test["expectedOutput"] = strings.TrimSpace(expectedOutput)
		}
		if exitCode != nil {
			test["exitCode"] = *exitCode
		}
	} else {
		test["mode"] = containertest.ModeService
	}
	doc := map[string]any{"x-forgetool": map[string]any{"test": test}}
	if len(svc) > 0 {
		doc["services"] = map[string]any{app: svc}
	}
	out, _ := marshalIndent2(doc)
	return []byte("# yaml-language-server: $schema=" + composeSchemaURL + "\n" + string(out))
}

// marshalIndent2 marshals with two-space indentation, matching the rest of
// the generated files.
func marshalIndent2(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

var nonSlugRE = regexp.MustCompile(`[^a-z0-9]+`)

func runnerSlug(r containertest.RunnerConfig, n int) string {
	cmd := strings.TrimSpace(r.Entrypoint + " " + r.Cmd)
	slug := strings.Trim(nonSlugRE.ReplaceAllString(strings.ToLower(cmd), "-"), "-")
	if len(slug) > 40 {
		slug = strings.Trim(slug[:40], "-")
	}
	if slug == "" {
		return fmt.Sprintf("runner-%d", n)
	}
	return slug
}

func uniqueName(name string, used map[string]bool) string {
	candidate := name
	for i := 2; used[candidate]; i++ {
		candidate = fmt.Sprintf("%s-%d", name, i)
	}
	used[candidate] = true
	return candidate
}

// applyLegacyToSettings folds the legacy test-only runtime settings that map
// onto a service field into the settings used to generate the base compose.
func applyLegacyToSettings(s *containers.AppSettings, legacy containertest.ContainerTestYAML) {
	for _, m := range legacy.Mounts {
		path := strings.TrimSpace(m.Path)
		if path == "" {
			continue
		}
		exists := false
		for _, v := range s.Volumes {
			if v.Path == path {
				exists = true
				break
			}
		}
		if !exists {
			s.Volumes = append(s.Volumes, containers.VolumeSetting{Path: path})
		}
	}
	if legacy.ReadOnlyRootfs {
		s.Compose.ReadOnly = true
	}
}

func skipReason(s containers.AppSettings, plan scenarioPlan) string {
	switch {
	case s.RequiresKubernetes:
		return "requires-kubernetes"
	case s.SkipContainerTests:
		return "skip-container-tests"
	case len(s.Dependencies) > 0:
		return "dependencies not wired yet: " + depNames(s)
	case plan.mainDisabledNoRunners:
		return "mainRunner was disabled in container-test.yaml"
	}
	return ""
}

func depNames(s containers.AppSettings) string {
	names := make([]string, 0, len(s.Dependencies))
	for _, d := range s.Dependencies {
		names = append(names, d.Name)
	}
	return strings.Join(names, ", ")
}

func composeHeader(s containers.AppSettings, skip string, timeoutSeconds int) (string, error) {
	ext := map[string]any{}
	if s.UpstreamEnvURL != "" {
		ext["upstream-env-url"] = s.UpstreamEnvURL
	}
	if skip != "" {
		ext["skip"] = skip
	}
	if timeoutSeconds > 0 {
		ext["test"] = map[string]any{"timeoutSeconds": timeoutSeconds}
	}
	var b strings.Builder
	b.WriteString("# yaml-language-server: $schema=" + composeSchemaURL + "\n")
	b.WriteString("# Generated by `forgetool containers migrate-compose` from settings.yaml and container-test.yaml.\n")
	if len(s.Dependencies) > 0 {
		b.WriteString("# Dependencies are listed as services, but connecting the app to them (host, user,\n")
		b.WriteString("# password) still has to be completed. Remove x-forgetool.skip when the stack starts.\n")
	}
	if len(ext) > 0 {
		out, err := marshalIndent2(map[string]any{"x-forgetool": ext})
		if err != nil {
			return "", err
		}
		b.Write(out)
	}
	return b.String(), nil
}

var passRE = regexp.MustCompile(`MY([A-Z0-9_]+?)PASS(?:WORD)?`)

// replacePassPlaceholders turns the generator's MY<NAME>PASS placeholders into
// ${VAR:-changeme} references, so the value is overridable and identical on
// both sides of a connection.
func replacePassPlaceholders(in, app string) string {
	prefix := strings.ToUpper(nonVarRE.ReplaceAllString(app, "_"))
	return passRE.ReplaceAllStringFunc(in, func(m string) string {
		name := passRE.FindStringSubmatch(m)[1]
		return "${" + prefix + "_" + name + "_PASSWORD:-changeme}"
	})
}

var nonVarRE = regexp.MustCompile(`[^A-Za-z0-9]+`)

var probeKeys = map[string]bool{"http": true, "tcp": true, "healthCommands": true, "filePaths": true}

// healthchecksYAML derives healthchecks.yaml from the legacy file: probe
// sections are kept (with their comments), test-only keys are dropped.
func healthchecksYAML(legacy []byte) ([]byte, error) {
	header := "# yaml-language-server: $schema=" + healthchecksSchemaURL + "\n\n"
	if len(bytes.TrimSpace(legacy)) == 0 {
		return []byte(header), nil
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(legacy, &doc); err != nil {
		return nil, fmt.Errorf("parse %s: %w", legacyTestFile, err)
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return []byte(header), nil
	}
	root := doc.Content[0]
	kept := root.Content[:0:0]
	for i := 0; i+1 < len(root.Content); i += 2 {
		if probeKeys[root.Content[i].Value] {
			kept = append(kept, root.Content[i], root.Content[i+1])
		}
	}
	root.Content = kept
	doc.HeadComment = ""
	if len(kept) == 0 {
		return []byte(header), nil
	}
	if len(kept) > 0 {
		kept[0].HeadComment = stripSchemaComment(kept[0].HeadComment)
	}

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	out := []byte(header + buf.String())
	// The result must be a valid healthchecks.yaml.
	if _, err := healthcheck.Parse(out, true); err != nil {
		return nil, fmt.Errorf("migrated %s is invalid: %w", containertest.HealthchecksFileName, err)
	}
	return out, nil
}

func stripSchemaComment(c string) string {
	var keep []string
	for _, line := range strings.Split(c, "\n") {
		if strings.Contains(line, "yaml-language-server") {
			continue
		}
		keep = append(keep, line)
	}
	return strings.TrimSpace(strings.Join(keep, "\n"))
}

// dependencyResolver finds a dependency's settings next to the app. Versions
// are not pinned in the checked-in compose file, so the tag is "rolling".
func dependencyResolver(appsDir string) containers.DependencyResolver {
	return func(name string) (containers.AppSettings, string, bool, error) {
		settings, ok, err := containers.ParseSettings(filepath.Join(appsDir, name, legacySettingsFile))
		if err != nil || !ok {
			return containers.AppSettings{}, "", false, err
		}
		return settings, "", true, nil
	}
}
