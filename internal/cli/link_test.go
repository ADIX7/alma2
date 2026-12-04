package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ADIX7/alma2/internal/history"
	"github.com/ADIX7/alma2/internal/testutil"
	"gopkg.in/yaml.v3"
)

func linkFixture(t *testing.T) *testutil.Fixture {
	t.Helper()
	f := testutil.NewFixture(t)
	f.WriteFile(t, "config/alma/repository.yml", fmt.Sprintf("repositories:\n  - name: fixtures\n    repositoryPath: '%s'\n    linkPath: '%s'\n", filepath.ToSlash(f.Repository), filepath.ToSlash(f.Target)))
	return f
}

func TestLinkDryRunProposalsAndConflicts(t *testing.T) {
	f := linkFixture(t)
	f.WriteFile(t, "repository/mod/.alma.yml", "platforms: [{platform: default, links: [{source: move, target: renamed/move}]}]\n")
	f.WriteFile(t, "repository/mod/move", "renamed")
	f.WriteFile(t, "repository/mod/nested/file", "nested")
	f.WriteFile(t, "repository/mod/README.md", "excluded")
	f.WriteFile(t, "repository/mod/.alma-config.json", `{}`)
	f.WriteFile(t, "repository/mod/existing-file", "file")
	f.WriteFile(t, "repository/mod/existing-dir", "directory")
	f.WriteFile(t, "repository/mod/existing-link", "symlink")
	f.WriteFile(t, "repository/mod/broken-link", "broken")
	f.WriteFile(t, "target/existing-file", "keep")
	if err := os.Mkdir(filepath.Join(f.Target, "existing-dir"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(f.Repository, "mod", "existing-link"), filepath.Join(f.Target, "existing-link")); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	if err := os.Symlink(filepath.Join(f.Target, "absent"), filepath.Join(f.Target, "broken-link")); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	for _, flag := range []string{"-d", "--dry-run"} {
		status, output := runFixtureCLI(t, f, "link", "fixtures", "mod", flag, "ignored")
		if status != 0 || !strings.Contains(output, "Dry run.") || !strings.Contains(output, "Linking: '") || !strings.Contains(output, filepath.Join(f.Target, "renamed", "move")) || !strings.Contains(output, filepath.Join(f.Target, "nested", "file")) {
			t.Fatalf("dry run %s: %d %q", flag, status, output)
		}
		for _, name := range []string{"existing-file", "existing-dir", "existing-link", "broken-link"} {
			if !strings.Contains(output, "Item already exists: "+filepath.Join(f.Target, name)) {
				t.Fatalf("missing conflict %s in %q", name, output)
			}
		}
		for _, name := range []string{".alma.yml", ".alma-config.json", "README.md"} {
			if strings.Contains(output, filepath.Join(f.Repository, "mod", name)) {
				t.Fatalf("protected payload %q proposed: %q", name, output)
			}
		}
		for _, path := range []string{filepath.Join(f.DataBase, "alma"), filepath.Join(f.Target, "renamed"), filepath.Join(f.Target, "nested")} {
			if _, err := os.Lstat(path); !os.IsNotExist(err) {
				t.Fatalf("dry run wrote %q: %v", path, err)
			}
		}
	}
	content, err := os.ReadFile(filepath.Join(f.Target, "existing-file"))
	if err != nil || string(content) != "keep" {
		t.Fatalf("conflict changed: %q, %v", content, err)
	}
}

func TestLinkDryRunFailuresAreReadOnly(t *testing.T) {
	f := linkFixture(t)
	f.WriteFile(t, "repository/mod/.alma.yml", "platforms: [{platform: default, links: [{source: a, target: same}, {source: b, target: same}]}]\n")
	f.WriteFile(t, "repository/mod/a", "a")
	f.WriteFile(t, "repository/mod/b", "b")
	for _, tc := range []struct {
		args    []string
		message string
	}{
		{[]string{"link", "fixtures", "mod", "-d"}, "duplicate destination"},
		{[]string{"link", "fixtures", "absent", "-d"}, "module directory"},
		{[]string{"link", "absent", "mod", "-d"}, "unknown repository"},
		{[]string{"link", "fixtures", "../mod", "-d"}, "unsafe module"},
	} {
		status, output := runFixtureCLI(t, f, tc.args...)
		if status == 0 || !strings.Contains(output, tc.message) {
			t.Fatalf("%v: %d %q; want %q", tc.args, status, output, tc.message)
		}
		if _, err := os.Lstat(filepath.Join(f.DataBase, "alma")); !os.IsNotExist(err) {
			t.Fatalf("failed dry run wrote app data: %v", err)
		}
	}
	if _, err := os.Lstat(filepath.Join(f.Target, "same")); !os.IsNotExist(err) {
		t.Fatalf("collision wrote destination: %v", err)
	}
}

func TestLinkDryRunWorkingDirectoryAndUnavailableModule(t *testing.T) {
	f := linkFixture(t)
	f.WriteFile(t, "work/plain/file", "payload")
	for _, args := range [][]string{{"link", "plain", "-d"}, {"link", "plain"}} {
		status, output := runFixtureCLI(t, f, args...)
		if status != 0 || !strings.Contains(output, "No links to create.") {
			t.Fatalf("local run without a destination: %d %q", status, output)
		}
	}
	for _, path := range []string{filepath.Join(f.Root, "file"), filepath.Join(f.Work, "file")} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatalf("local run wrote to an implicit target %q: %v", path, err)
		}
	}
	f.WriteFile(t, "repository/unavailable/.alma.yml", "platforms: [{platform: never-supported}]\n")
	status, output := runFixtureCLI(t, f, "link", "fixtures", "unavailable", "-d")
	if status == 0 || !strings.Contains(output, "unavailable") {
		t.Fatalf("unavailable module was planned: %d %q", status, output)
	}
	if _, err := os.Lstat(filepath.Join(f.DataBase, "alma")); !os.IsNotExist(err) {
		t.Fatalf("dry run wrote app data: %v", err)
	}
}

func TestLinkLocalDestinationRules(t *testing.T) {
	f := linkFixture(t)
	f.WriteFile(t, "work/mod/nested/mapped", "explicit")
	f.WriteFile(t, "work/mod/nested/unmapped", "automatic")
	f.WriteFile(t, "work/mod/bundle/child", "directory payload")
	f.WriteFile(t, "work/mod/.alma.yml", fmt.Sprintf(`platforms:
  - platform: default
    links:
      - {source: nested/mapped, target: '~/mapped'}
      - {source: bundle, target: '%s'}
`, filepath.ToSlash(filepath.Join(f.Target, "bundle"))))
	status, output := runFixtureCLI(t, f, "link", "mod", "-d")
	if status != 0 || strings.Count(output, "Linking:") != 2 || !strings.Contains(output, filepath.Join(f.Home, "mapped")) || !strings.Contains(output, filepath.Join(f.Target, "bundle")) || strings.Contains(output, "unmapped") || strings.Contains(output, "child") {
		t.Fatalf("local explicit mappings: %d %q", status, output)
	}
	status, output = runFixtureCLI(t, f, "info", "", "mod")
	if status != 0 || !strings.Contains(output, "No default target directory is configured.") || !strings.Contains(output, filepath.Join(f.Home, "mapped")) {
		t.Fatalf("local module info: %d %q", status, output)
	}
	f.WriteFile(t, "work/mod/.alma.yml", `platforms:
  - platform: default
    links:
      - {source: nested/mapped, target: renamed}
`)
	for _, args := range [][]string{{"link", "mod"}, {"link", "mod", "-d"}, {"info", "", "mod"}} {
		status, output = runFixtureCLI(t, f, args...)
		if status == 0 || !strings.Contains(output, "must be absolute when no target directory is configured") {
			t.Fatalf("%v accepted a relative destination: %d %q", args, status, output)
		}
	}
	f.WriteFile(t, "work/mod/.alma.yml", `platforms:
  - platform: default
    target: '~/explicit-base'
    links:
      - {source: nested/mapped, target: renamed}
`)
	status, output = runFixtureCLI(t, f, "link", "mod", "-d")
	base := filepath.Join(f.Home, "explicit-base")
	if status != 0 || strings.Count(output, "Linking:") != 3 ||
		!strings.Contains(output, filepath.Join(base, "renamed")) ||
		!strings.Contains(output, filepath.Join(base, "nested", "unmapped")) ||
		!strings.Contains(output, filepath.Join(base, "bundle", "child")) {
		t.Fatalf("local explicit base: %d %q", status, output)
	}
	for _, path := range []string{base, filepath.Join(f.DataBase, "alma")} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatalf("planning wrote %q: %v", path, err)
		}
	}
}

func TestLinkRealCollisionAndPartialFailure(t *testing.T) {
	f := linkFixture(t)
	f.WriteFile(t, "repository/mod/.alma.yml", "platforms: [{platform: default, links: [{source: a, target: same}, {source: b, target: same}]}]\n")
	f.WriteFile(t, "repository/mod/a", "a")
	f.WriteFile(t, "repository/mod/b", "b")
	status, output := runFixtureCLI(t, f, "link", "fixtures", "mod")
	if status == 0 || !strings.Contains(output, "duplicate destination") {
		t.Fatalf("collision: %d %q", status, output)
	}
	if _, err := os.Lstat(filepath.Join(f.DataBase, "alma")); !os.IsNotExist(err) {
		t.Fatalf("collision created app data: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(f.Target, "same")); !os.IsNotExist(err) {
		t.Fatalf("collision created target: %v", err)
	}
	f.WriteFile(t, "repository/mod/.alma.yml", "platforms: [{platform: default, links: [{source: a, target: blocker/failed}, {source: b, target: good}]}]\n")
	f.WriteFile(t, "target/blocker", "file")
	status, output = runFixtureCLI(t, f, "link", "fixtures", "mod")
	if status == 0 || !strings.Contains(output, "create link") || !strings.Contains(output, "Linking:") {
		t.Fatalf("partial run: %d %q", status, output)
	}
	info, err := os.Lstat(filepath.Join(f.Target, "good"))
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("partial success not retained: %v", err)
	}
	record := loadCLIHistory(t, f, "mod")
	if len(record.Destinations) != 1 || record.Destinations[0] != filepath.Join(f.Target, "good") {
		t.Fatalf("partial history: %+v", record)
	}
}

func TestLinkUnconfiguredAndRealWrites(t *testing.T) {
	f := linkFixture(t)
	f.WriteFile(t, "repository/plain/README.md", "plain")
	f.WriteFile(t, "repository/plain/keep", "source")
	f.WriteFile(t, "target/keep", "pre-existing")
	f.WriteFile(t, "repository/plain/.alma-config.json", `{}`)
	status, output := runFixtureCLI(t, f, "link", "fixtures", "plain", "-d")
	if status != 0 || !strings.Contains(output, filepath.Join(f.Repository, "plain", "README.md")) || strings.Contains(output, filepath.Join(f.Repository, "plain", ".alma-config.json")) {
		t.Fatalf("unconfigured: %d %q", status, output)
	}
	probe := filepath.Join(f.Target, "probe")
	if err := os.Symlink(filepath.Join(f.Repository, "plain", "README.md"), probe); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	if err := os.Remove(probe); err != nil {
		t.Fatal(err)
	}
	status, output = runFixtureCLI(t, f, "link", "fixtures", "plain")
	if status != 0 || !strings.Contains(output, "Linking:") {
		t.Fatalf("real link failed: %d %q", status, output)
	}
	linked := filepath.Join(f.Target, "README.md")
	info, err := os.Lstat(linked)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("real link missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(f.DataBase, "alma")); err != nil {
		t.Fatalf("app data absent: %v", err)
	}
	status, output = runFixtureCLI(t, f, "link", "fixtures", "plain")
	if status != 0 || !strings.Contains(output, "Item already exists: "+linked) {
		t.Fatalf("repeat conflict: %d %q", status, output)
	}
	record := loadCLIHistory(t, f, "plain")
	if len(record.Destinations) != 1 || record.Destinations[0] != linked {
		t.Fatalf("pre-existing/repeat conflict adopted into history: %+v", record)
	}
	if content, err := os.ReadFile(filepath.Join(f.Target, "keep")); err != nil || string(content) != "pre-existing" {
		t.Fatalf("pre-existing target changed: %q, %v", content, err)
	}
}

func TestLinkEmptyHistoryDryRunAndPersistenceFailure(t *testing.T) {
	f := linkFixture(t)
	f.WriteFile(t, "repository/empty/.alma.yml", "platforms: [{platform: default}]\n")
	status, output := runFixtureCLI(t, f, "link", "fixtures", "empty", "-d")
	if status != 0 || !strings.Contains(output, "Dry run") {
		t.Fatalf("empty dry run: %d %q", status, output)
	}
	if _, err := os.Lstat(filepath.Join(f.DataBase, "alma")); !os.IsNotExist(err) {
		t.Fatalf("dry run wrote history: %v", err)
	}
	status, output = runFixtureCLI(t, f, "link", "fixtures", "empty")
	if status != 0 {
		t.Fatalf("empty real run: %d %q", status, output)
	}
	if got := loadCLIHistory(t, f, "empty"); len(got.Destinations) != 0 {
		t.Fatalf("empty history: %+v", got)
	}

	blocked := linkFixture(t)
	blocked.WriteFile(t, "repository/failure/file", "payload")
	blocked.WriteFile(t, "data/alma/history-v1", "not a directory")
	status, output = runFixtureCLI(t, blocked, "link", "fixtures", "failure")
	if status == 0 || !strings.Contains(output, "save link history") {
		t.Fatalf("persistence failure: %d %q", status, output)
	}
	info, err := os.Lstat(filepath.Join(blocked.Target, "file"))
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("link rolled back after history failure: %v", err)
	}
}

func TestLinkForcePreviewsAndReplacesExistingDestinations(t *testing.T) {
	f := linkFixture(t)
	f.WriteFile(t, "repository/mod/.alma.yml", "platforms: [{platform: default, links: [{source: folder, target: folder-link}]}]\n")
	f.WriteFile(t, "repository/mod/file", "payload")
	f.WriteFile(t, "repository/mod/folder/child", "child")
	fileSource := filepath.Join(f.Repository, "mod", "file")
	directorySource := filepath.Join(f.Repository, "mod", "folder")
	fileTarget := f.WriteFile(t, "target/file", "keep")
	foreign := f.WriteFile(t, "target/other", "other")
	linkTarget := filepath.Join(f.Target, "folder-link")
	if err := os.Symlink(foreign, linkTarget); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	replacements := []struct{ line, path string }{
		{"Overwritten file: '" + fileSource + "' '" + fileTarget + "'", fileTarget},
		{"Overwritten symlink: '" + directorySource + "' '" + linkTarget + "'", linkTarget},
	}
	linkedTo := map[string]string{fileTarget: fileSource, linkTarget: directorySource}
	status, output := runFixtureCLI(t, f, "link", "fixtures", "mod", "-d", "--force")
	if status != 0 {
		t.Fatalf("force dry run: %d %q", status, output)
	}
	for _, replacement := range replacements {
		if !strings.Contains(output, replacement.line) {
			t.Fatalf("force dry run missing %q in %q", replacement.line, output)
		}
	}
	if strings.Contains(output, "Linking:") || strings.Contains(output, "Item already exists:") {
		t.Fatalf("force dry run misreported replacements: %q", output)
	}
	if content, err := os.ReadFile(fileTarget); err != nil || string(content) != "keep" {
		t.Fatalf("force dry run replaced a file: %q, %v", content, err)
	}
	if linked, err := os.Readlink(linkTarget); err != nil || linked != foreign {
		t.Fatalf("force dry run replaced a link: %q, %v", linked, err)
	}
	if _, err := os.Lstat(filepath.Join(f.DataBase, "alma")); !os.IsNotExist(err) {
		t.Fatalf("force dry run wrote app data: %v", err)
	}

	status, output = runFixtureCLI(t, f, "link", "fixtures", "mod", "--force")
	if status != 0 {
		t.Fatalf("force run: %d %q", status, output)
	}
	for _, replacement := range replacements {
		if !strings.Contains(output, replacement.line) {
			t.Fatalf("force run missing %q in %q", replacement.line, output)
		}
	}
	if strings.Contains(output, "Linking:") || strings.Contains(output, "Item already exists:") {
		t.Fatalf("force run reported a replacement as an ordinary link: %q", output)
	}
	for target, source := range linkedTo {
		linked, err := os.Readlink(target)
		if err != nil || linked != source {
			t.Fatalf("destination %q not replaced by a link to %q: %q, %v", target, source, linked, err)
		}
	}
	record := loadCLIHistory(t, f, "mod")
	if len(record.Destinations) != 2 {
		t.Fatalf("replacements not recorded: %+v", record)
	}

	status, output = runFixtureCLI(t, f, "link", "fixtures", "mod", "--force")
	if status != 0 || strings.Count(output, "Already linked: '") != 2 ||
		strings.Contains(output, "Overwritten") || strings.Contains(output, "Linking:") ||
		strings.Contains(output, "Item already exists:") {
		t.Fatalf("repeated force run: %d %q", status, output)
	}
	for target, source := range linkedTo {
		if linked, err := os.Readlink(target); err != nil || linked != source {
			t.Fatalf("repeated force run changed %q: %q, %v", target, linked, err)
		}
	}
	if got := loadCLIHistory(t, f, "mod"); len(got.Destinations) != 2 {
		t.Fatalf("repeated force run history: %+v", got)
	}
	status, output = runFixtureCLI(t, f, "link", "fixtures", "mod")
	if status != 0 || strings.Count(output, "Item already exists: ") != 2 {
		t.Fatalf("plain repeat run: %d %q", status, output)
	}
}

func TestLinkForceDirsIsolatesDirectoryDestinations(t *testing.T) {
	f := linkFixture(t)
	f.WriteFile(t, "repository/mod/.alma.yml", "platforms: [{platform: default, links: [{source: folder, target: folder-link}]}]\n")
	f.WriteFile(t, "repository/mod/folder/child", "child")
	directorySource := filepath.Join(f.Repository, "mod", "folder")
	probe := filepath.Join(f.Temp, "probe")
	if err := os.Symlink(directorySource, probe); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	if err := os.Remove(probe); err != nil {
		t.Fatal(err)
	}
	directory := filepath.Join(f.Target, "folder-link")
	kept := f.WriteFile(t, "target/folder-link/kept", "keep")
	status, output := runFixtureCLI(t, f, "link", "fixtures", "mod", "-d", "--force-dirs")
	if status != 0 || !strings.Contains(output, "Overwritten directory: '"+directorySource+"' '"+directory+"'") {
		t.Fatalf("force-dirs dry run: %d %q", status, output)
	}
	if content, err := os.ReadFile(kept); err != nil || string(content) != "keep" {
		t.Fatalf("force-dirs dry run replaced a directory: %q, %v", content, err)
	}
	if _, err := os.Lstat(filepath.Join(f.DataBase, "alma")); !os.IsNotExist(err) {
		t.Fatalf("force-dirs dry run wrote app data: %v", err)
	}
	for _, args := range [][]string{
		{"link", "fixtures", "mod"},
		{"link", "fixtures", "mod", "--force"},
		{"link", "fixtures", "mod", "-d", "--force"},
	} {
		status, output := runFixtureCLI(t, f, args...)
		if status != 0 || !strings.Contains(output, "Item already exists: "+directory) {
			t.Fatalf("%v accepted a directory destination: %d %q", args, status, output)
		}
		if content, err := os.ReadFile(kept); err != nil || string(content) != "keep" {
			t.Fatalf("%v removed directory contents: %q, %v", args, content, err)
		}
	}
	status, output = runFixtureCLI(t, f, "link", "fixtures", "mod", "--force-dirs")
	if status != 0 || !strings.Contains(output, "Overwritten directory: '"+directorySource+"' '"+directory+"'") {
		t.Fatalf("force-dirs run: %d %q", status, output)
	}
	info, err := os.Lstat(directory)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("directory destination not replaced: %v", err)
	}
	if linked, err := os.Readlink(directory); err != nil || linked != directorySource {
		t.Fatalf("replaced directory link: %q, %v", linked, err)
	}
	if _, err := os.Lstat(kept); !os.IsNotExist(err) {
		t.Fatalf("replaced directory kept its contents: %v", err)
	}
	if got := loadCLIHistory(t, f, "mod"); len(got.Destinations) != 1 || got.Destinations[0] != directory {
		t.Fatalf("force-dirs history: %+v", got)
	}
}

func TestLinkStopsWhenADestinationOverlapsTheModuleSource(t *testing.T) {
	f := linkFixture(t)
	inside := filepath.ToSlash(filepath.Join(f.Repository, "mod", "inside"))
	f.WriteFile(t, "repository/mod/.alma.yml", fmt.Sprintf("platforms: [{platform: default, links: [{source: file, target: '%s'}, {source: other, target: 'ok'}]}]\n", inside))
	f.WriteFile(t, "repository/mod/file", "payload")
	f.WriteFile(t, "repository/mod/other", "payload")
	for _, args := range [][]string{
		{"link", "fixtures", "mod", "-d"},
		{"link", "fixtures", "mod"},
		{"link", "fixtures", "mod", "--force"},
		{"link", "fixtures", "mod", "--force-dirs"},
	} {
		status, output := runFixtureCLI(t, f, args...)
		if status == 0 || !strings.Contains(output, "overlaps module source") {
			t.Fatalf("%v accepted a destination inside the module: %d %q", args, status, output)
		}
		for _, path := range []string{filepath.Join(f.Target, "ok"), filepath.Join(f.Repository, "mod", "inside"), filepath.Join(f.DataBase, "alma")} {
			if _, err := os.Lstat(path); !os.IsNotExist(err) {
				t.Fatalf("%v wrote %q before stopping: %v", args, path, err)
			}
		}
	}
}

func loadCLIHistory(t *testing.T, f *testutil.Fixture, moduleName string) history.Record {
	t.Helper()
	recordFile, err := history.File(filepath.Join(f.DataBase, "alma"), filepath.Join(f.Repository, moduleName), f.Target)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(recordFile)
	if err != nil {
		t.Fatal(err)
	}
	var record history.Record
	if err := yaml.Unmarshal(data, &record); err != nil {
		t.Fatal(err)
	}
	return record
}
