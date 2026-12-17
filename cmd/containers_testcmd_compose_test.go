package cmd

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	containertest "github.com/trueforge-org/forgetool/v4/pkg/containers/test"
)

func TestRunContainersTestComposeImageRequiredUnlessRender(t *testing.T) {
	oldFn := containersTestRunComposeFn
	t.Cleanup(func() { containersTestRunComposeFn = oldFn })

	containersTestRunComposeFn = func(ctx context.Context, dir string, opts containertest.ComposeRunOptions) error {
		if opts.Image != "" {
			t.Fatalf("expected image to be empty when not rendering, got %q", opts.Image)
		}
		return nil
	}

	if err := runContainersTestCompose(context.Background(), nil, "", "dir", nil, false, nil); err == nil {
		t.Fatal("expected error when --image is missing and --render is not set")
	}
}

func TestRunContainersTestComposeRenderDoesNotRequireImage(t *testing.T) {
	oldFn := containersTestRunComposeFn
	t.Cleanup(func() { containersTestRunComposeFn = oldFn })

	containersTestRunComposeFn = func(ctx context.Context, dir string, opts containertest.ComposeRunOptions) error {
		if opts.Render == nil {
			t.Fatal("expected Render to be set")
		}
		return nil
	}

	if err := runContainersTestCompose(context.Background(), io.Discard, "", "dir", nil, true, nil); err != nil {
		t.Fatalf("expected no error when rendering without image, got %v", err)
	}
}

func TestRunContainersTestComposeBadEnvErrors(t *testing.T) {
	if err := runContainersTestCompose(context.Background(), io.Discard, "img", "dir", nil, false, []string{"INVALID"}); err == nil {
		t.Fatal("expected error for invalid --env value")
	}
}

func TestRunContainersTestComposeRenderPassesRender(t *testing.T) {
	oldFn := containersTestRunComposeFn
	t.Cleanup(func() { containersTestRunComposeFn = oldFn })

	wantImage := "ghcr.io/trueforge-org/app:latest"
	wantDir := "./apps/myapp"
	wantScenarios := []string{"a", "b"}
	containersTestRunComposeFn = func(ctx context.Context, dir string, opts containertest.ComposeRunOptions) error {
		if dir != wantDir {
			t.Fatalf("expected dir %q, got %q", wantDir, dir)
		}
		if opts.Image != wantImage {
			t.Fatalf("expected image %q, got %q", wantImage, opts.Image)
		}
		if len(opts.Scenarios) != len(wantScenarios) {
			t.Fatalf("expected scenarios %v, got %v", wantScenarios, opts.Scenarios)
		}
		for i, s := range opts.Scenarios {
			if s != wantScenarios[i] {
				t.Fatalf("expected scenario %q at %d, got %q", wantScenarios[i], i, s)
			}
		}
		if opts.Render == nil {
			t.Fatal("expected Render to be set")
		}
		return nil
	}

	if err := runContainersTestCompose(context.Background(), io.Discard, wantImage, wantDir, wantScenarios, true, nil); err != nil {
		t.Fatalf("runContainersTestCompose returned unexpected error: %v", err)
	}
}

func TestRunContainersTestComposeEnvPassedThrough(t *testing.T) {
	oldFn := containersTestRunComposeFn
	t.Cleanup(func() { containersTestRunComposeFn = oldFn })

	containersTestRunComposeFn = func(ctx context.Context, dir string, opts containertest.ComposeRunOptions) error {
		if got := opts.Env["KEY"]; got != "VALUE" {
			t.Fatalf("expected env KEY=VALUE, got %q", got)
		}
		return nil
	}

	if err := runContainersTestCompose(context.Background(), io.Discard, "img", "dir", nil, false, []string{"KEY=VALUE"}); err != nil {
		t.Fatalf("runContainersTestCompose returned unexpected error: %v", err)
	}
}

func TestRunContainersTestComposeWrapsRunnerError(t *testing.T) {
	oldFn := containersTestRunComposeFn
	t.Cleanup(func() { containersTestRunComposeFn = oldFn })

	containersTestRunComposeFn = func(ctx context.Context, dir string, opts containertest.ComposeRunOptions) error {
		return errors.New("boom")
	}

	if err := runContainersTestCompose(context.Background(), io.Discard, "img", "dir", nil, false, nil); err == nil {
		t.Fatal("expected error when runner fails")
	} else if !strings.Contains(err.Error(), "check failed:") {
		t.Fatalf("expected error wrapped with check failed:, got %v", err)
	}
}

func TestContainersTestCmdRunEDirAndConfigTogetherErrors(t *testing.T) {
	oldDir := containersTestDir
	oldConfig := containersTestConfigPath
	t.Cleanup(func() {
		containersTestDir = oldDir
		containersTestConfigPath = oldConfig
	})

	containersTestDir = "dir"
	containersTestConfigPath = "cfg.yaml"

	if err := containersTestCmd.RunE(containersTestCmd, nil); err == nil {
		t.Fatal("expected error when --dir and --config are used together")
	} else if !strings.Contains(err.Error(), "cannot be used together") {
		t.Fatalf("expected cannot-be-used-together error, got %v", err)
	}
}

func TestContainersTestCmdRunERenderWithoutDirErrors(t *testing.T) {
	oldRender := containersTestRender
	oldDir := containersTestDir
	t.Cleanup(func() {
		containersTestRender = oldRender
		containersTestDir = oldDir
	})

	containersTestRender = true
	containersTestDir = ""

	if err := containersTestCmd.RunE(containersTestCmd, nil); err == nil {
		t.Fatal("expected error when --render is set without --dir")
	} else if !strings.Contains(err.Error(), "require --dir") {
		t.Fatalf("expected require --dir error, got %v", err)
	}
}

func TestContainersTestCmdRunEDirDispatchesToComposeFn(t *testing.T) {
	oldFn := containersTestRunComposeFn
	oldDir := containersTestDir
	oldImage := containersTestImage
	oldScenarios := containersTestScenarios
	oldRender := containersTestRender
	oldEnv := containersTestEnvPairs
	t.Cleanup(func() {
		containersTestRunComposeFn = oldFn
		containersTestDir = oldDir
		containersTestImage = oldImage
		containersTestScenarios = oldScenarios
		containersTestRender = oldRender
		containersTestEnvPairs = oldEnv
	})

	called := false
	containersTestRunComposeFn = func(ctx context.Context, dir string, opts containertest.ComposeRunOptions) error {
		called = true
		if dir != "dir" {
			t.Fatalf("expected dir %q, got %q", "dir", dir)
		}
		if opts.Image != "img" {
			t.Fatalf("expected image %q, got %q", "img", opts.Image)
		}
		return nil
	}

	containersTestDir = "dir"
	containersTestImage = "img"
	containersTestScenarios = []string{"a"}
	containersTestRender = true
	containersTestEnvPairs = []string{"KEY=VALUE"}

	if err := containersTestCmd.RunE(containersTestCmd, nil); err != nil {
		t.Fatalf("unexpected RunE error: %v", err)
	}
	if !called {
		t.Fatalf("expected compose fn to be called from RunE")
	}
}
