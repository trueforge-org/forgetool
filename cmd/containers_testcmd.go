package cmd

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"
	containertest "github.com/trueforge-org/forgetool/v4/pkg/containers/test"
)

var containersTestLongHelp = strings.TrimSpace(`
Run container tests.

With --dir, the app directory is tested through its compose files: the
docker-compose.yaml is the base, and every file in ci/ is a scenario that is
merged on top of it and run as its own compose project. Without ci/ files the
base runs alone. The image under test (--image) replaces the app's image, and
dependencies such as databases start from the same compose file. Checks come
from healthchecks.yaml next to the compose file.

With --config (legacy), a single container is started from the image and the
checks in the given container-test.yaml are run against it. Before any
configured checks are executed, the container must report healthy via Docker
HEALTHCHECK.
`)

var (
	containersTestImage        string
	containersTestConfigPath   string
	containersTestDir          string
	containersTestScenarios    []string
	containersTestRender       bool
	containersTestEnvPairs     []string
	containersTestRunChecksFn  = containertest.RunChecksFromYAML
	containersTestRunComposeFn = containertest.RunComposeApp
)

func parseContainersTestEnv(pairs []string) (map[string]string, error) {
	env := map[string]string{}
	for _, pair := range pairs {
		key, value, ok := strings.Cut(pair, "=")
		if !ok || strings.TrimSpace(key) == "" {
			return nil, fmt.Errorf("invalid --env value %q, expected KEY=VALUE", pair)
		}
		env[key] = value
	}
	return env, nil
}

func runContainersTest(ctx context.Context, image string, configPath string, envPairs []string) error {
	if strings.TrimSpace(image) == "" {
		return fmt.Errorf("--image is required")
	}
	if strings.TrimSpace(configPath) == "" {
		return fmt.Errorf("--config is required")
	}

	env, err := parseContainersTestEnv(envPairs)
	if err != nil {
		return err
	}

	config := &containertest.ContainerConfig{Env: env}
	if err := containersTestRunChecksFn(ctx, image, configPath, config); err != nil {
		return fmt.Errorf("check failed: %w", err)
	}

	return nil
}

// runContainersTestCompose tests an app directory through its compose files.
// With render set it only prints the transformed scenarios to out.
func runContainersTestCompose(ctx context.Context, out io.Writer, image, dir string, scenarios []string, render bool, envPairs []string) error {
	if !render && strings.TrimSpace(image) == "" {
		return fmt.Errorf("--image is required (unless --render is set)")
	}
	env, err := parseContainersTestEnv(envPairs)
	if err != nil {
		return err
	}
	opts := containertest.ComposeRunOptions{Image: image, Env: env, Scenarios: scenarios}
	if render {
		opts.Render = out
	}
	if err := containersTestRunComposeFn(ctx, dir, opts); err != nil {
		return fmt.Errorf("check failed: %w", err)
	}
	return nil
}

var containersTestCmd = &cobra.Command{
	Use:   "test",
	Short: "Run container tests from compose files or a YAML configuration",
	Example: `  forgetool containers test --image ghcr.io/trueforge-org/myimage:latest --dir ./apps/myimage
  forgetool containers test --dir ./apps/myimage --render
  forgetool containers test --image ghcr.io/trueforge-org/myimage:latest --config ./container-test.yaml`,
	Long: containersTestLongHelp,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		hasDir := strings.TrimSpace(containersTestDir) != ""
		hasConfig := strings.TrimSpace(containersTestConfigPath) != ""
		switch {
		case hasDir && hasConfig:
			return fmt.Errorf("--dir and --config cannot be used together")
		case hasDir:
			return runContainersTestCompose(cmd.Context(), cmd.OutOrStdout(), containersTestImage, containersTestDir, containersTestScenarios, containersTestRender, containersTestEnvPairs)
		case containersTestRender || len(containersTestScenarios) > 0:
			return fmt.Errorf("--render and --scenario require --dir")
		}
		return runContainersTest(cmd.Context(), containersTestImage, containersTestConfigPath, containersTestEnvPairs)
	},
}

func init() {
	containersTestCmd.Flags().StringVar(&containersTestImage, "image", "", "container image to run")
	containersTestCmd.Flags().StringVar(&containersTestConfigPath, "config", "", "path to a legacy container-test.yaml (single container)")
	containersTestCmd.Flags().StringVar(&containersTestDir, "dir", "", "app directory with docker-compose.yaml, healthchecks.yaml and an optional ci/ folder")
	containersTestCmd.Flags().StringArrayVar(&containersTestScenarios, "scenario", nil, "run only this ci/ scenario (with --dir), repeatable")
	containersTestCmd.Flags().BoolVar(&containersTestRender, "render", false, "print the transformed compose project of each scenario instead of running it (with --dir)")
	containersTestCmd.Flags().StringArrayVar(&containersTestEnvPairs, "env", nil, "KEY=VALUE, repeatable. With --config it is set in the container; with --dir it feeds compose interpolation (${KEY})")

	containersCmd.AddCommand(containersTestCmd)
}
