package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/ADIX7/alma2/internal/apphistory"
	"github.com/ADIX7/alma2/internal/appinstall"
	"github.com/ADIX7/alma2/internal/config"
	"github.com/ADIX7/alma2/internal/operation"
	"github.com/ADIX7/alma2/internal/pathresolve"
	"github.com/ADIX7/alma2/internal/platform"
	"github.com/ADIX7/alma2/internal/startup"
)

// runUpdate refreshes tracked GitHub release installs. With All it visits
// every ledger entry for the current platform; otherwise it targets one
// repository/module pair. Dry runs only report version drift.
func runUpdate(inv Invocation, stdout io.Writer) int {
	cwd, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(stdout, err)
		return 1
	}
	dirs := startup.Resolve(startup.CurrentInputs(cwd))
	for _, warning := range dirs.Warnings {
		fmt.Fprintln(stdout, warning)
	}
	repositories, err := config.LoadRepositories(dirs.ConfigRoot)
	if err != nil {
		fmt.Fprintln(stdout, err)
		return 1
	}
	records, err := apphistory.List(dirs.AppDataRoot)
	if err != nil {
		fmt.Fprintln(stdout, err)
		return 1
	}
	current := platform.Current()
	var selected []apphistory.Record
	for _, record := range records {
		if record.Platform != current {
			continue
		}
		if !inv.All {
			if record.Module != inv.Module || (inv.Repository != "" && record.Repository != inv.Repository) {
				continue
			}
		}
		selected = append(selected, record)
	}
	if len(selected) == 0 {
		if inv.All {
			fmt.Fprintln(stdout, "No apps have been installed on this platform.")
			return 0
		}
		fmt.Fprintf(stdout, "No tracked app install was found for module '%s'.\n", inv.Module)
		return 1
	}
	if err := dirs.Prepare(inv.DryRun); err != nil {
		fmt.Fprintln(stdout, err)
		return 1
	}
	ctx := context.Background()
	failed := false
	for _, record := range selected {
		label := fmt.Sprintf("%s (%s)", record.Module, record.Repo)
		if record.Repository != "" {
			label = fmt.Sprintf("%s/%s (%s)", record.Repository, record.Module, record.Repo)
		}
		module, err := operation.ResolveModule(dirs, pathresolve.Current(), repositories, record.Repository, record.Module, current)
		if err != nil {
			fmt.Fprintf(stdout, "%s: %v\n", label, err)
			failed = true
			continue
		}
		if !module.Settings.Available || module.Settings.Install == nil || module.Settings.Install.App == nil {
			fmt.Fprintf(stdout, "%s: no app install is configured; skipped\n", label)
			continue
		}
		spec := *module.Settings.Install.App
		version, err := appinstall.ResolveVersion(ctx, spec, appOptions(appLogf(stdout)))
		if err != nil {
			fmt.Fprintf(stdout, "%s: %v\n", label, err)
			failed = true
			continue
		}
		if version == record.InstalledVersion {
			fmt.Fprintf(stdout, "%s: %s is up to date\n", label, version)
			continue
		}
		if inv.DryRun {
			fmt.Fprintf(stdout, "%s: %s -> %s (dry run, nothing installed)\n", label, record.InstalledVersion, version)
			continue
		}
		result, err := appinstall.Install(ctx, spec, appOptions(appLogf(stdout)))
		if err != nil {
			fmt.Fprintf(stdout, "%s: %v\n", label, err)
			failed = true
			continue
		}
		updated := record
		updated.Repo = spec.Repo
		updated.InstalledVersion = result.Version
		updated.InstalledAt = time.Now().UTC().Format(time.RFC3339)
		updated.Binaries = nil
		for _, file := range result.Files {
			updated.Binaries = append(updated.Binaries, apphistory.Binary{Path: file.Path, Checksum: file.Checksum})
		}
		if err := apphistory.Save(dirs.AppDataRoot, updated); err != nil {
			fmt.Fprintf(stdout, "%s: %v\n", label, err)
			failed = true
			continue
		}
		fmt.Fprintf(stdout, "%s: updated %s -> %s\n", label, record.InstalledVersion, result.Version)
	}
	if failed {
		return 1
	}
	return 0
}
