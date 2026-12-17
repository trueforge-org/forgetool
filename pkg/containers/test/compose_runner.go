package containertest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/compose"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/trueforge-org/forgetool/v4/pkg/healthcheck"
)

const (
	// composeSetupSlack is extra time on top of the wait timeout for pulling
	// images and creating the stack, which the wait timeout does not cover.
	composeSetupSlack  = 5 * time.Minute
	composeDownTimeout = 3 * time.Minute
)

// ComposeRunOptions parameterise RunComposeApp.
type ComposeRunOptions struct {
	// Image is the image under test. It replaces the upstream image of the
	// app service.
	Image string
	// Env feeds compose interpolation.
	Env map[string]string
	// Scenarios limits the run to these ci/ scenarios (all when empty).
	Scenarios []string
	// Render, when set, prints each transformed scenario to it instead of
	// running anything. It does not need Docker.
	Render io.Writer
}

var composeProjectNameRE = regexp.MustCompile(`[^a-z0-9_-]+`)

func composeProjectName(app, scenario string) string {
	var suffix [3]byte
	_, _ = rand.Read(suffix[:])
	name := strings.ToLower(fmt.Sprintf("cf-%s-%s-%s", app, scenario, hex.EncodeToString(suffix[:])))
	return composeProjectNameRE.ReplaceAllString(name, "-")
}

// RunComposeApp tests an app directory through its compose files. Every
// scenario (docker-compose.yaml plus one ci/ overlay, or the base alone) runs
// as its own compose project, one after the other. All scenarios run even when
// one fails, and the failures are reported together.
func RunComposeApp(ctx context.Context, dir string, opts ComposeRunOptions) error {
	if strings.TrimSpace(opts.Image) == "" && opts.Render == nil {
		return errors.New("an image is required")
	}
	app, err := LoadComposeApp(dir)
	if err != nil {
		return err
	}
	health, err := app.LoadHealthchecks()
	if err != nil {
		return err
	}
	scenarios, err := app.Select(opts.Scenarios)
	if err != nil {
		return err
	}

	env := map[string]string{}
	if v := os.Getenv("VERSION"); v != "" {
		env["VERSION"] = v
	}
	for k, v := range opts.Env {
		env[k] = v
	}

	logInfo("Compose test: app=%s dir=%s scenarios=%d", app.Name, app.Dir, len(scenarios))

	var errs []error
	for _, sc := range scenarios {
		if err := runComposeScenario(ctx, app, sc, health, env, opts); err != nil {
			logError("Scenario %s failed: %v", sc.Name, err)
			errs = append(errs, fmt.Errorf("scenario %s: %w", sc.Name, err))
		}
	}
	return errors.Join(errs...)
}

func runComposeScenario(ctx context.Context, app *ComposeApp, sc Scenario, health healthcheck.Config, env map[string]string, opts ComposeRunOptions) (err error) {
	logSection(fmt.Sprintf("Scenario %s/%s", app.Name, sc.Name))

	projectName := composeProjectName(app.Name, sc.Name)
	built, err := app.BuildScenario(ctx, sc, BuildOptions{
		Image:       opts.Image,
		Env:         env,
		ProjectName: projectName,
		Health:      health,
	})
	if err != nil {
		return err
	}
	defer built.Cleanup()

	if built.SkipReason != "" {
		logWarn("Skipping scenario %s: %s", sc.Name, built.SkipReason)
		return nil
	}

	rendered, err := built.Render()
	if err != nil {
		return err
	}
	if opts.Render != nil {
		_, err = fmt.Fprintf(opts.Render, "# scenario: %s\n%s\n", sc.Name, rendered)
		return err
	}

	tmp, err := os.MkdirTemp("", "containertest-project-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	composeFile := filepath.Join(tmp, ComposeFileName)
	if err := os.WriteFile(composeFile, rendered, 0o600); err != nil {
		return err
	}

	timeout := effectiveTimeout(built.Ext.Test.TimeoutSeconds)
	runCtx, cancel := context.WithTimeout(ctx, timeout+composeSetupSlack)
	defer cancel()

	stack, err := compose.NewDockerComposeWith(compose.WithStackFiles(composeFile), compose.StackIdentifier(projectName))
	if err != nil {
		return fmt.Errorf("create compose stack: %w", err)
	}
	defer func() {
		if shouldDumpContainerLogs(err != nil) {
			dumpStackLogs(ctx, stack)
		}
		downCtx, downCancel := context.WithTimeout(context.WithoutCancel(ctx), composeDownTimeout)
		defer downCancel()
		if downErr := stack.Down(downCtx, compose.RemoveOrphans(true), compose.RemoveVolumes(true)); downErr != nil {
			logWarn("Failed to tear down compose project %s: %v", projectName, downErr)
			if err == nil {
				err = fmt.Errorf("tear down compose project: %w", downErr)
			}
		}
	}()

	logInfo("Starting compose project %s (mode=%s, services=%s)", projectName, built.Ext.EffectiveMode(), strings.Join(serviceNames(built), ", "))
	if err := stack.Up(runCtx, compose.RemoveOrphans(true)); err != nil {
		return fmt.Errorf("start stack: %w", err)
	}

	appContainer, err := stack.ServiceContainer(runCtx, built.AppService)
	if err != nil {
		return fmt.Errorf("find app service %q: %w", built.AppService, err)
	}

	switch built.Ext.EffectiveMode() {
	case ModeOneshot:
		return checkOneshot(runCtx, appContainer, built.Ext.Test, timeout)
	default:
		return checkService(runCtx, appContainer, built.AppService, health, timeout)
	}
}

func serviceNames(b *BuiltScenario) []string {
	names := make([]string, 0, len(b.Project.Services))
	for name := range b.Project.Services {
		names = append(names, name)
	}
	return names
}

func effectiveTimeout(seconds int) time.Duration {
	if seconds < minYAMLTimeoutSeconds {
		if seconds > 0 {
			logWarn("timeoutSeconds=%d is very low for container startup; using minimum %d seconds", seconds, minYAMLTimeoutSeconds)
		}
		seconds = minYAMLTimeoutSeconds
	}
	return time.Duration(seconds) * time.Second
}

// serviceWaitStrategies builds the waits for a running app service from
// healthchecks.yaml, in the established order: Docker health first, then TCP
// listens, HTTP requests, file checks and health commands.
func serviceWaitStrategies(cfg healthcheck.Config, timeout time.Duration) ([]wait.Strategy, error) {
	httpConfigs := make([]HTTPTestConfig, 0, len(cfg.HTTP))
	for _, h := range cfg.HTTP {
		httpConfigs = append(httpConfigs, HTTPTestConfig{Port: h.Port, Path: h.Path, StatusCode: h.StatusCode})
	}
	tcpConfigs := make([]TCPTestConfig, 0, len(cfg.TCP))
	for _, t := range cfg.TCP {
		tcpConfigs = append(tcpConfigs, TCPTestConfig{Port: t.Port})
	}

	portsSet := map[string]struct{}{}
	var tcpWaits, httpWaits, fileWaits []wait.Strategy
	var err error
	if tcpWaits, httpWaits, err = appendHTTPWaitStrategies(httpConfigs, portsSet, tcpWaits, httpWaits, timeout); err != nil {
		return nil, err
	}
	if tcpWaits, err = appendTCPWaitStrategies(tcpConfigs, portsSet, tcpWaits, timeout); err != nil {
		return nil, err
	}
	if fileWaits, err = appendFileExecWaitStrategies(cfg.FilePaths, fileWaits); err != nil {
		return nil, err
	}
	var commandWaits []wait.Strategy
	for i, c := range cfg.HealthCommands {
		w, err := healthCommandWait(HealthCommandTestConfig{
			Command:          c.Command,
			ExpectedExitCode: c.ExpectedExitCode,
			ExpectedContent:  c.ExpectedContent,
			MatchContent:     c.MatchContent,
		}, i)
		if err != nil {
			return nil, err
		}
		commandWaits = append(commandWaits, w)
	}

	var waits []wait.Strategy
	if len(httpConfigs)+len(tcpConfigs)+len(fileWaits)+len(commandWaits) > 0 {
		waits = append(waits, withWaitLabel("health wait docker healthcheck", wait.ForHealthCheck().WithStartupTimeout(timeout)))
	}
	waits = append(waits, tcpWaits...)
	waits = append(waits, httpWaits...)
	waits = append(waits, fileWaits...)
	waits = append(waits, commandWaits...)
	return withWaitOrderLabels(waits), nil
}

// checkService waits for the app service to pass its healthchecks, and checks
// that it is still running afterwards.
func checkService(ctx context.Context, c testcontainers.Container, service string, cfg healthcheck.Config, timeout time.Duration) error {
	waits, err := serviceWaitStrategies(cfg, timeout)
	if err != nil {
		return err
	}
	logWaitStrategiesStart("service "+service, waits)
	for _, w := range waits {
		if err := w.WaitUntilReady(ctx, c); err != nil {
			return fmt.Errorf("service %s: %w", service, err)
		}
	}

	state, err := c.State(ctx)
	if err != nil {
		return fmt.Errorf("service %s: read state: %w", service, err)
	}
	if !state.Running {
		return fmt.Errorf("service %s is not running after the checks (status %q, exit code %d)", service, state.Status, state.ExitCode)
	}
	logOK("Service %s is healthy", service)
	return nil
}

// checkOneshot waits for the app service to exit, then verifies its exit code
// and output.
func checkOneshot(ctx context.Context, c testcontainers.Container, t TestExt, timeout time.Duration) error {
	if err := wait.ForExit().WithExitTimeout(timeout).WaitUntilReady(ctx, c); err != nil {
		return fmt.Errorf("wait for exit: %w", err)
	}
	expectedExit := 0
	if t.ExitCode != nil {
		expectedExit = *t.ExitCode
	}
	if err := assertExitCode(ctx, c, "oneshot run", expectedExit); err != nil {
		return err
	}
	if strings.TrimSpace(t.ExpectedOutput) == "" {
		return nil
	}
	output, err := readContainerLogs(ctx, c)
	if err != nil {
		return fmt.Errorf("read output: %w", err)
	}
	if !strings.Contains(output, strings.TrimSpace(t.ExpectedOutput)) {
		return fmt.Errorf("expected output %q not found in %q", strings.TrimSpace(t.ExpectedOutput), strings.TrimSpace(output))
	}
	logOK("Oneshot output contains %q", strings.TrimSpace(t.ExpectedOutput))
	return nil
}

// dumpStackLogs prints the logs of every service in the stack, so a failure in
// a dependency is as visible as one in the app.
func dumpStackLogs(ctx context.Context, stack compose.ComposeStack) {
	logCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	for _, name := range stack.Services() {
		c, err := stack.ServiceContainer(logCtx, name)
		if err != nil {
			logWarn("Cannot read logs of service %s: %v", name, err)
			continue
		}
		dumpContainerLogs(logCtx, c, "service "+name)
	}
}
