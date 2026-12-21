package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/ADIX7/alma2/internal/apphistory"
	"github.com/ADIX7/alma2/internal/appinstall"
	"github.com/ADIX7/alma2/internal/operation"
	"github.com/ADIX7/alma2/internal/platform"
	"github.com/ADIX7/alma2/internal/startup"
)

// appOptions builds installer options from the environment. ALMA_GITHUB_API
// overrides the API base so tests can point at a local server.
func appOptions(logf func(string, ...any)) appinstall.Options {
	home, _ := os.UserHomeDir()
	return appinstall.Options{
		APIBase: os.Getenv("ALMA_GITHUB_API"),
		Token:   os.Getenv("GITHUB_TOKEN"),
		Home:    home,
		Logf:    logf,
	}
}

func appLogf(stdout io.Writer) func(string, ...any) {
	return func(format string, args ...any) { fmt.Fprintf(stdout, format+"\n", args...) }
}

// runAppInstall performs the native GitHub release install and records it.
func runAppInstall(stdout io.Writer, dirs startup.Directories, inv Invocation, module operation.Module) int {
	if err := dirs.Prepare(false); err != nil {
		fmt.Fprintln(stdout, err)
		return 1
	}
	result, err := appinstall.Install(context.Background(), *module.Settings.Install.App, appOptions(appLogf(stdout)))
	if err != nil {
		fmt.Fprintln(stdout, err)
		return 1
	}
	record := apphistory.Record{
		Version:          1,
		Repository:       inv.Repository,
		Module:           module.Name,
		Platform:         platform.Current(),
		Repo:             module.Settings.Install.App.Repo,
		InstalledVersion: result.Version,
		InstalledAt:      time.Now().UTC().Format(time.RFC3339),
	}
	for _, file := range result.Files {
		record.Binaries = append(record.Binaries, apphistory.Binary{Path: file.Path, Checksum: file.Checksum})
	}
	if err := apphistory.Save(dirs.AppDataRoot, record); err != nil {
		fmt.Fprintln(stdout, err)
		return 1
	}
	fmt.Fprintf(stdout, "Installed %s %s with %d binaries from GitHub releases.\n", module.Settings.Install.App.Repo, result.Version, len(result.Files))
	return 0
}
