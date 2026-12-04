package linkapply

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/ADIX7/alma2/internal/linkplan"
	"github.com/ADIX7/alma2/internal/testutil"
)

func mustSymlink(t *testing.T, source, target string) {
	t.Helper()
	if err := os.Symlink(source, target); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
}

func TestApplyCreatesLinksAndPreservesConflicts(t *testing.T) {
	f := testutil.NewFixture(t)
	source := f.WriteFile(t, "repository/mod/file", "payload")
	directory := filepath.Join(f.Repository, "mod")
	existing := f.WriteFile(t, "target/existing", "keep")
	candidates := []linkplan.Candidate{
		{Source: source, Target: filepath.Join(f.Target, "nested", "file")},
		{Source: directory, Target: filepath.Join(f.Target, "folder"), Directory: true},
		{Source: source, Target: existing},
	}
	var output bytes.Buffer
	created, err := Apply(candidates, Options{}, &output)
	if err != nil || len(created) != 2 || created[0].Target != candidates[0].Target || created[1].Target != candidates[1].Target || !strings.Contains(output.String(), "Item already exists") {
		t.Fatalf("result: %+v, %v, %q", created, err, output.String())
	}
	for _, candidate := range candidates[:2] {
		info, err := os.Lstat(candidate.Target)
		if err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("no symlink at %q: %v", candidate.Target, err)
		}
		linked, err := os.Readlink(candidate.Target)
		if err != nil || linked != candidate.Source {
			t.Fatalf("link target: %q, %v", linked, err)
		}
	}
	content, err := os.ReadFile(existing)
	if err != nil || string(content) != "keep" {
		t.Fatalf("conflict overwritten: %q, %v", content, err)
	}
	output.Reset()
	again, err := Apply(candidates, Options{}, &output)
	if err != nil || len(again) != 0 {
		t.Fatalf("repeat run: %+v, %v", again, err)
	}
}

func TestApplyForceReplacesFilesAndSymlinksButNotDirectories(t *testing.T) {
	f := testutil.NewFixture(t)
	source := f.WriteFile(t, "repository/mod/file", "payload")
	other := f.WriteFile(t, "repository/mod/other", "other")
	plain := f.WriteFile(t, "target/plain", "keep")
	broken := filepath.Join(f.Target, "broken")
	mustSymlink(t, filepath.Join(f.Target, "absent"), broken)
	foreign := filepath.Join(f.Target, "foreign")
	mustSymlink(t, other, foreign)
	identical := filepath.Join(f.Target, "identical")
	mustSymlink(t, source, identical)
	empty := filepath.Join(f.Target, "empty-dir")
	if err := os.Mkdir(empty, 0700); err != nil {
		t.Fatal(err)
	}
	occupied := filepath.Join(f.Target, "occupied-dir")
	if err := os.Mkdir(occupied, 0700); err != nil {
		t.Fatal(err)
	}
	kept := f.WriteFile(t, "target/occupied-dir/kept", "keep")
	candidates := []linkplan.Candidate{
		{Source: source, Target: plain},
		{Source: source, Target: broken},
		{Source: source, Target: foreign},
		{Source: source, Target: identical},
		{Source: source, Target: empty},
		{Source: source, Target: occupied},
	}
	var output bytes.Buffer
	created, err := Apply(candidates, Options{Force: true}, &output)
	if err != nil {
		t.Fatalf("force run failed: %v, %q", err, output.String())
	}
	text := output.String()
	for _, want := range []string{
		"Overwritten file: '" + source + "' '" + plain + "'",
		"Overwritten symlink: '" + source + "' '" + broken + "'",
		"Overwritten symlink: '" + source + "' '" + foreign + "'",
		"Already linked: '" + source + "' '" + identical + "'",
		"Item already exists: " + empty,
		"Item already exists: " + occupied,
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in %q", want, text)
		}
	}
	if strings.Contains(text, "Linking:") {
		t.Fatalf("replacement reported as an ordinary link: %q", text)
	}
	if len(created) != 3 || created[0].Target != plain || created[1].Target != broken || created[2].Target != foreign {
		t.Fatalf("replacements recorded: %+v", created)
	}
	for _, target := range []string{plain, broken, foreign, identical} {
		linked, err := os.Readlink(target)
		if err != nil || linked != source {
			t.Fatalf("not replaced by a link to the source: %q %q, %v", target, linked, err)
		}
	}
	if content, err := os.ReadFile(kept); err != nil || string(content) != "keep" {
		t.Fatalf("directory contents removed by force without force-dirs: %q, %v", content, err)
	}
	if info, err := os.Lstat(empty); err != nil || !info.IsDir() {
		t.Fatalf("empty directory replaced by force without force-dirs: %v", err)
	}
}

func TestApplyForceDirsReplacesDirectories(t *testing.T) {
	f := testutil.NewFixture(t)
	directory := filepath.Join(f.Repository, "mod")
	f.WriteFile(t, "repository/mod/payload", "payload")
	mustSymlink(t, directory, filepath.Join(f.Temp, "probe"))
	if err := os.Remove(filepath.Join(f.Temp, "probe")); err != nil {
		t.Fatal(err)
	}
	occupied := filepath.Join(f.Target, "occupied-dir")
	f.WriteFile(t, "target/occupied-dir/kept", "keep")
	empty := filepath.Join(f.Target, "empty-dir")
	if err := os.Mkdir(empty, 0700); err != nil {
		t.Fatal(err)
	}
	candidates := []linkplan.Candidate{
		{Source: directory, Target: occupied, Directory: true},
		{Source: directory, Target: empty, Directory: true},
	}
	var output bytes.Buffer
	created, err := Apply(candidates, Options{ForceDirs: true}, &output)
	if err != nil || len(created) != 2 {
		t.Fatalf("force-dirs run: %+v, %v, %q", created, err, output.String())
	}
	text := output.String()
	for _, target := range []string{occupied, empty} {
		if !strings.Contains(text, "Overwritten directory: '"+directory+"' '"+target+"'") {
			t.Fatalf("missing replacement of %q in %q", target, text)
		}
		info, err := os.Lstat(target)
		if err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("directory not replaced by a link: %q: %v", target, err)
		}
		if linked, err := os.Readlink(target); err != nil || linked != directory {
			t.Fatalf("replacement link target: %q, %v", linked, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(occupied, "kept")); !os.IsNotExist(err) {
		t.Fatalf("replaced directory kept its contents: %v", err)
	}
}

func TestApplyForceReportsAlreadyLinkedWithoutRecording(t *testing.T) {
	f := testutil.NewFixture(t)
	source := f.WriteFile(t, "repository/mod/file", "payload")
	linked := filepath.Join(f.Target, "linked")
	mustSymlink(t, source, linked)
	before, err := os.Readlink(linked)
	if err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	created, err := Apply([]linkplan.Candidate{{Source: source, Target: linked}}, Options{Force: true}, &output)
	if err != nil || len(created) != 0 {
		t.Fatalf("already linked recorded or failed: %+v, %v", created, err)
	}
	if !strings.Contains(output.String(), "Already linked: '"+source+"' '"+linked+"'") {
		t.Fatalf("already linked not reported: %q", output.String())
	}
	if after, err := os.Readlink(linked); err != nil || after != before {
		t.Fatalf("already linked destination changed: %q, %v", after, err)
	}
}

func TestApplyForceKeepsDestinationWhenSourceIsInvalid(t *testing.T) {
	f := testutil.NewFixture(t)
	present := f.WriteFile(t, "repository/mod/present", "payload")
	kept := f.WriteFile(t, "target/kept", "keep")
	alias := filepath.Join(f.Repository, "mod", "alias")
	mustSymlink(t, present, alias)
	candidates := []linkplan.Candidate{
		{Source: filepath.Join(f.Repository, "mod", "missing"), Target: kept},
		{Source: alias, Target: filepath.Join(f.Target, "alias")},
	}
	var output bytes.Buffer
	created, err := Apply(candidates, Options{Force: true}, &output)
	if err == nil || len(created) != 0 {
		t.Fatalf("unusable source accepted: %+v, %v", created, err)
	}
	if content, err := os.ReadFile(kept); err != nil || string(content) != "keep" {
		t.Fatalf("force removed a destination whose source was unusable: %q, %v", content, err)
	}
	if _, err := os.Lstat(candidates[1].Target); !os.IsNotExist(err) {
		t.Fatalf("symlinked source replaced a destination: %v", err)
	}
}

func TestApplyPermissionFailureWhenEnforced(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("permission test needs non-root POSIX filesystem enforcement")
	}
	f := testutil.NewFixture(t)
	source := f.WriteFile(t, "repository/mod/file", "payload")
	locked := filepath.Join(f.Target, "locked")
	if err := os.Mkdir(locked, 0500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0700) })
	if err := os.Chmod(locked, 0500); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(locked, "file")
	var output bytes.Buffer
	created, err := Apply([]linkplan.Candidate{{Source: source, Target: target}}, Options{}, &output)
	if err == nil {
		_ = os.Remove(target)
		t.Skip("filesystem did not enforce directory write restriction")
	}
	if len(created) != 0 {
		t.Fatalf("permission-denied item recorded: %+v", created)
	}
}

func TestApplyContinuesOnFailureAndRejectsChangedSource(t *testing.T) {
	f := testutil.NewFixture(t)
	a := f.WriteFile(t, "repository/mod/a", "a")
	b := f.WriteFile(t, "repository/mod/b", "b")
	f.WriteFile(t, "target/blocker", "not a directory")
	candidates := []linkplan.Candidate{
		{Source: a, Target: filepath.Join(f.Target, "blocker", "failed")},
		{Source: filepath.Join(f.Repository, "mod", "missing"), Target: filepath.Join(f.Target, "missing-source")},
		{Source: b, Target: filepath.Join(f.Target, "good")},
	}
	var output bytes.Buffer
	created, err := Apply(candidates, Options{}, &output)
	if err == nil || len(created) != 1 || created[0].Target != candidates[2].Target || !strings.Contains(output.String(), "create link") {
		t.Fatalf("partial run: %+v, %v, %q", created, err, output.String())
	}
	info, err := os.Lstat(candidates[2].Target)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("success not retained: %v", err)
	}
	if _, err := os.Lstat(candidates[1].Target); !os.IsNotExist(err) {
		t.Fatalf("missing source created link: %v", err)
	}
	mustSymlink(t, a, filepath.Join(f.Repository, "mod", "alias"))
	_, err = Apply([]linkplan.Candidate{{Source: filepath.Join(f.Repository, "mod", "alias"), Target: filepath.Join(f.Target, "alias")}}, Options{}, &output)
	if err == nil || !strings.Contains(err.Error(), "source type changed") {
		t.Fatalf("symlinked source accepted: %v", err)
	}
}

func TestInspectPreviewsEveryActionWithoutWrites(t *testing.T) {
	f := testutil.NewFixture(t)
	source := f.WriteFile(t, "repository/mod/file", "payload")
	other := f.WriteFile(t, "repository/mod/other", "other")
	plain := f.WriteFile(t, "target/plain", "keep")
	linked := filepath.Join(f.Target, "linked")
	mustSymlink(t, source, linked)
	foreign := filepath.Join(f.Target, "foreign")
	mustSymlink(t, other, foreign)
	directory := filepath.Join(f.Target, "directory")
	if err := os.Mkdir(directory, 0700); err != nil {
		t.Fatal(err)
	}
	candidates := []linkplan.Candidate{
		{Source: source, Target: filepath.Join(f.Target, "absent")},
		{Source: source, Target: plain},
		{Source: source, Target: linked},
		{Source: source, Target: foreign},
		{Source: source, Target: directory, Directory: true},
	}
	want := []Action{ActionCreate, ActionPreserve, ActionPreserve, ActionPreserve, ActionPreserve}
	for index, candidate := range candidates {
		outcome, err := Inspect(candidate, Options{})
		if err != nil || outcome.Action != want[index] || outcome.Kind != "" {
			t.Fatalf("plain inspect %q: %+v, %v; want %v", candidate.Target, outcome, err, want[index])
		}
	}
	want = []Action{ActionCreate, ActionOverwrite, ActionAlreadyLinked, ActionOverwrite, ActionPreserve}
	kinds := []string{"", "file", "", "symlink", ""}
	for index, candidate := range candidates {
		outcome, err := Inspect(candidate, Options{Force: true})
		if err != nil || outcome.Action != want[index] || outcome.Kind != kinds[index] {
			t.Fatalf("force inspect %q: %+v, %v; want %v/%q", candidate.Target, outcome, err, want[index], kinds[index])
		}
	}
	outcome, err := Inspect(candidates[4], Options{ForceDirs: true})
	if err != nil || outcome.Action != ActionOverwrite || outcome.Kind != "directory" {
		t.Fatalf("force-dirs inspect: %+v, %v", outcome, err)
	}
	for _, path := range []string{filepath.Join(f.Target, "absent")} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatalf("inspect wrote %q: %v", path, err)
		}
	}
	if content, err := os.ReadFile(plain); err != nil || string(content) != "keep" {
		t.Fatalf("inspect changed destination %q: %v", content, err)
	}
}
