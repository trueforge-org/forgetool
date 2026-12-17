package containertest

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/trueforge-org/forgetool/v4/pkg/healthcheck"
)

func TestComposeProjectName(t *testing.T) {
	first := composeProjectName("myapp", "default")
	second := composeProjectName("myapp", "default")

	for _, name := range []string{first, second} {
		if !strings.HasPrefix(name, "cf-") {
			t.Fatalf("expected project name to start with cf-, got %q", name)
		}
		for _, r := range name {
			if !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_') {
				t.Fatalf("expected project name to contain only [a-z0-9_-], got %q", name)
			}
		}
	}
	if first == second {
		t.Fatalf("expected two calls to differ, got %q both times", first)
	}
	if !strings.Contains(first, "myapp") || !strings.Contains(first, "default") {
		t.Fatalf("expected project name to contain app and scenario, got %q", first)
	}
}

func TestEffectiveTimeout(t *testing.T) {
	cases := []struct {
		seconds int
		want    time.Duration
	}{
		{0, 180 * time.Second},
		{60, 180 * time.Second},
		{300, 300 * time.Second},
	}
	for _, c := range cases {
		if got := effectiveTimeout(c.seconds); got != c.want {
			t.Errorf("effectiveTimeout(%d) = %v, want %v", c.seconds, got, c.want)
		}
	}
}

func TestServiceWaitStrategiesEmptyConfig(t *testing.T) {
	waits, err := serviceWaitStrategies(healthcheck.Config{}, 0)
	if err != nil {
		t.Fatalf("serviceWaitStrategies returned unexpected error: %v", err)
	}
	if waits != nil {
		t.Fatalf("expected no wait strategies, got %d", len(waits))
	}
}

func TestServiceWaitStrategiesTCPOnly(t *testing.T) {
	cfg := healthcheck.Config{TCP: []healthcheck.TCPCheck{{Port: "5432"}}}
	waits, err := serviceWaitStrategies(cfg, time.Second)
	if err != nil {
		t.Fatalf("serviceWaitStrategies returned unexpected error: %v", err)
	}
	if len(waits) == 0 {
		t.Fatal("expected wait strategies")
	}
	// health strategy first (docker healthcheck), then the tcp listen.
	if !strings.Contains(describeWaitStrategies(waits)[0], "health") {
		t.Fatalf("expected health wait first, got %v", describeWaitStrategies(waits))
	}
	if len(waits) < 2 || !strings.Contains(describeWaitStrategies(waits)[1], "tcp") {
		t.Fatalf("expected tcp wait second, got %v", describeWaitStrategies(waits))
	}
}

func TestServiceWaitStrategiesOrder(t *testing.T) {
	cfg := healthcheck.Config{
		TCP:            []healthcheck.TCPCheck{{Port: "5432"}},
		HTTP:           []healthcheck.HTTPCheck{{Port: "8080"}},
		FilePaths:      []string{"/data/db"},
		HealthCommands: []healthcheck.CommandCheck{{Command: "true"}},
	}
	waits, err := serviceWaitStrategies(cfg, time.Second)
	if err != nil {
		t.Fatalf("serviceWaitStrategies returned unexpected error: %v", err)
	}
	labels := describeWaitStrategies(waits)
	wantOrder := []string{"health", "tcp", "http", "file", "command"}
	gotOrder := []string{}
	for _, want := range wantOrder {
		for _, label := range labels {
			if strings.Contains(label, want) {
				gotOrder = append(gotOrder, want)
				break
			}
		}
	}
	if len(gotOrder) != len(wantOrder) {
		t.Fatalf("expected wait order %v, got labels %v", wantOrder, labels)
	}
	for i, want := range wantOrder {
		if gotOrder[i] != want {
			t.Fatalf("expected wait order %v, got %v", wantOrder, gotOrder)
		}
	}
}

func TestServiceWaitStrategiesInvalidHealthCommandErrors(t *testing.T) {
	cfg := healthcheck.Config{HealthCommands: []healthcheck.CommandCheck{{Command: ""}}}
	if _, err := serviceWaitStrategies(cfg, time.Second); err == nil {
		t.Fatal("expected error for empty healthCommand")
	}
}

func TestLabeledWaitStrategyString(t *testing.T) {
	// labeledWaitStrategy.String() returns the label when set.
	l := &labeledWaitStrategy{label: "my label"}
	if got := l.String(); got != "my label" {
		t.Fatalf("labeledWaitStrategy.String() = %q, want %q", got, "my label")
	}
}

func TestRunComposeAppMissingImageWithoutRenderErrors(t *testing.T) {
	dir := t.TempDir()
	if err := RunComposeApp(context.Background(), dir, ComposeRunOptions{}); err == nil {
		t.Fatal("expected error for missing image without render")
	}
}

func TestRunComposeAppNonComposeDirErrors(t *testing.T) {
	dir := t.TempDir()
	if err := RunComposeApp(context.Background(), dir, ComposeRunOptions{Image: "img"}); err == nil {
		t.Fatal("expected error for non-compose dir")
	}
}

func TestRunComposeAppUnknownScenarioErrors(t *testing.T) {
	dir := t.TempDir()
	writeComposeFile(t, dir, ComposeFileName, "services:\n  app:\n    image: example.com/app:latest\n")
	var out strings.Builder
	if err := RunComposeApp(context.Background(), dir, ComposeRunOptions{
		Image:     "img",
		Scenarios: []string{"nope"},
		Render:    &out,
	}); err == nil {
		t.Fatal("expected error for unknown scenario")
	}
}

func TestRunComposeAppRenderSkippedScenarioPrintsNothing(t *testing.T) {
	dir := t.TempDir()
	writeComposeFile(t, dir, ComposeFileName,
		`x-forgetool:
  skip: not now
services:
  app:
    image: example.com/app:latest
`)
	var out strings.Builder
	if err := RunComposeApp(context.Background(), dir, ComposeRunOptions{
		Image:  "img",
		Render: &out,
	}); err != nil {
		t.Fatalf("RunComposeApp render returned unexpected error: %v", err)
	}
	if out.String() != "" {
		t.Fatalf("expected skipped scenario to print nothing, got %q", out.String())
	}
}

func TestRunComposeAppRenderWritesScenarioAndImage(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "app")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir app: %v", err)
	}
	writeComposeFile(t, dir, ComposeFileName,
		`services:
  app:
    image: ghcr.io/trueforge-org/app:rolling
`)
	var out strings.Builder
	if err := RunComposeApp(context.Background(), dir, ComposeRunOptions{
		Image:  "example.com/under/test@sha256:abc",
		Render: &out,
	}); err != nil {
		t.Fatalf("RunComposeApp render returned unexpected error: %v", err)
	}
	if !strings.Contains(out.String(), "# scenario: default") {
		t.Fatalf("expected output to name the scenario, got:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "example.com/under/test@sha256:abc") {
		t.Fatalf("expected output to contain replaced image, got:\n%s", out.String())
	}
}
