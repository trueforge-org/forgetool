// Command forge-healthcheck is the in-container health probe. Images declare
// it as their Docker HEALTHCHECK. It reads healthchecks.yaml and exits 0 when
// every configured probe passes.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/trueforge-org/forgetool/v4/pkg/healthcheck"
)

const probeTimeout = 30 * time.Second

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, os.Getenv))
}

func run(args []string, stdout, stderr io.Writer, getenv func(string) string) int {
	fs := flag.NewFlagSet("forge-healthcheck", flag.ContinueOnError)
	fs.SetOutput(stderr)
	validate := fs.Bool("validate", false, "parse the config and print the number of checks, without probing")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	path, ok := configPath(fs.Arg(0), getenv)
	if !ok {
		fmt.Fprintln(stderr, "forge-healthcheck: no config found (looked for", healthcheck.DefaultConfigPath, "and", healthcheck.LegacyConfigPath+")")
		return 1
	}

	cfg, err := healthcheck.Load(path, *validate)
	if err != nil {
		fmt.Fprintln(stderr, "forge-healthcheck:", err)
		return 1
	}

	if *validate {
		if !cfg.HasProbes() {
			fmt.Fprintln(stdout, "no-probe")
			return 0
		}
		fmt.Fprintf(stdout, "checks=%d\n", cfg.CheckCount())
		return 0
	}

	ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
	defer cancel()
	if err := (healthcheck.Prober{Getenv: getenv}).Run(ctx, cfg); err != nil {
		fmt.Fprintln(stderr, "forge-healthcheck:", err)
		return 1
	}
	return 0
}

// configPath picks the config file: an explicit argument, then
// $HEALTHCHECK_CONFIG, then healthchecks.yaml, then the legacy
// container-test.yaml.
func configPath(arg string, getenv func(string) string) (string, bool) {
	if arg != "" {
		return arg, true
	}
	if v := getenv("HEALTHCHECK_CONFIG"); v != "" {
		return v, true
	}
	for _, p := range []string{healthcheck.DefaultConfigPath, healthcheck.LegacyConfigPath} {
		if _, err := os.Stat(p); err == nil {
			return p, true
		}
	}
	return "", false
}
