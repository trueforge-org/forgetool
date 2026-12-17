package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"
	"github.com/trueforge-org/forgetool/v4/pkg/containers/migrate"
)

var containersMigrateComposeLongHelp = strings.TrimSpace(`
Convert apps from settings.yaml and container-test.yaml to the compose-based
layout: docker-compose.yaml, healthchecks.yaml and ci/*.yaml.

All results are computed before anything is written, because dependency
settings are read from the other apps. Apps that already have a
docker-compose.yaml are skipped unless --force is set. Legacy files are kept
unless --remove-legacy is set.
`)

var (
	containersMigrateAppsDir      string
	containersMigrateApps         []string
	containersMigrateRemoveLegacy bool
	containersMigrateForce        bool
	containersMigrateDryRun       bool
)

func listMigratableApps(appsDir string) ([]string, error) {
	entries, err := os.ReadDir(appsDir)
	if err != nil {
		return nil, err
	}
	var apps []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if _, err := os.Stat(filepath.Join(appsDir, e.Name(), "settings.yaml")); err == nil {
			apps = append(apps, e.Name())
		}
	}
	sort.Strings(apps)
	return apps, nil
}

func runContainersMigrateCompose(out func(format string, args ...any), appsDir string, apps []string, removeLegacy, force, dryRun bool) error {
	if strings.TrimSpace(appsDir) == "" {
		return fmt.Errorf("--apps-dir is required")
	}
	if len(apps) == 0 {
		var err error
		if apps, err = listMigratableApps(appsDir); err != nil {
			return err
		}
	}

	results := make([]*migrate.Result, 0, len(apps))
	for _, app := range apps {
		res, err := migrate.Migrate(migrate.Options{AppsDir: appsDir, App: app, RemoveLegacy: removeLegacy, Force: force})
		if err != nil {
			return fmt.Errorf("%s: %w", app, err)
		}
		results = append(results, res)
	}

	migrated, skipped, warned := 0, 0, 0
	for _, res := range results {
		if res.Skipped != "" {
			skipped++
			out("skip %s: %s", res.App, res.Skipped)
			continue
		}
		for _, w := range res.Warnings {
			warned++
			out("warning %s: %s", res.App, w)
		}
		if !dryRun {
			if err := res.Write(appsDir); err != nil {
				return fmt.Errorf("%s: write: %w", res.App, err)
			}
		}
		migrated++
	}
	verb := "migrated"
	if dryRun {
		verb = "would migrate"
	}
	out("%s %d apps, skipped %d, %d warnings", verb, migrated, skipped, warned)
	return nil
}

var containersMigrateComposeCmd = &cobra.Command{
	Use:     "migrate-compose",
	Short:   "Convert apps to docker-compose.yaml, healthchecks.yaml and ci/ scenarios",
	Example: "forgetool containers migrate-compose --apps-dir ./apps --remove-legacy",
	Long:    containersMigrateComposeLongHelp,
	Args:    cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		w := cmd.OutOrStdout()
		return runContainersMigrateCompose(func(format string, a ...any) { _, _ = fmt.Fprintf(w, format+"\n", a...) },
			containersMigrateAppsDir, containersMigrateApps, containersMigrateRemoveLegacy, containersMigrateForce, containersMigrateDryRun)
	},
}

func init() {
	f := containersMigrateComposeCmd.Flags()
	f.StringVar(&containersMigrateAppsDir, "apps-dir", "apps", "directory with one folder per app")
	f.StringArrayVar(&containersMigrateApps, "app", nil, "migrate only this app (repeatable); all apps when empty")
	f.BoolVar(&containersMigrateRemoveLegacy, "remove-legacy", false, "delete settings.yaml and container-test.yaml after migrating")
	f.BoolVar(&containersMigrateForce, "force", false, "rewrite apps that already have a docker-compose.yaml")
	f.BoolVar(&containersMigrateDryRun, "dry-run", false, "compute and report, but write nothing")

	containersCmd.AddCommand(containersMigrateComposeCmd)
}
