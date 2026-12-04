// Package linkapply creates planned symlinks under caller-selected targets.
package linkapply

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/ADIX7/alma2/internal/linkplan"
)

// Options selects how Apply treats destinations that already exist. The zero
// value preserves every existing item, which is the ordinary link behavior.
type Options struct {
	// Force replaces an existing regular file or symbolic link, including a
	// broken one. Directories are still preserved.
	Force bool
	// ForceDirs additionally replaces an existing directory, deleting its
	// contents. It implies Force.
	ForceDirs bool
}

// Action is the read-only decision Apply makes for one planned destination.
type Action int

const (
	// ActionCreate creates the link because nothing occupies the destination.
	ActionCreate Action = iota
	// ActionOverwrite removes the existing item and then creates the link.
	ActionOverwrite
	// ActionAlreadyLinked preserves a symbolic link that already points at the
	// planned source.
	ActionAlreadyLinked
	// ActionPreserve keeps an existing item that force does not replace.
	ActionPreserve
)

// Outcome is the decision Inspect reports for one candidate.
type Outcome struct {
	Action Action
	// Kind names a replaced item as "file", "symlink", or "directory". It is
	// empty for every other action.
	Kind string
}

// replacing reports whether Apply may remove an existing destination.
func (o Options) replacing() bool { return o.Force || o.ForceDirs }

// Replaceable reports whether an existing item may be replaced under opts.
// Symbolic links (including broken ones) and regular files need Force;
// directories additionally need ForceDirs. Other item types are never
// replaced.
func Replaceable(info os.FileInfo, opts Options) bool {
	if !opts.replacing() {
		return false
	}
	switch {
	case info.Mode()&os.ModeSymlink != 0, info.Mode().IsRegular():
		return true
	case info.IsDir():
		return opts.ForceDirs
	default:
		return false
	}
}

// Inspect reads a destination without changing it and reports what Apply would
// do. Dry runs use it so their preview matches the decision taken on a real
// run. Callers must finish planning before calling it.
func Inspect(candidate linkplan.Candidate, opts Options) (Outcome, error) {
	info, err := inspect(candidate.Target)
	if err != nil {
		return Outcome{}, err
	}
	return decide(candidate, info, opts), nil
}

// Apply creates the planned links and continues after each filesystem failure.
// A candidate whose source is missing or has the wrong type fails before its
// destination is inspected, so a bad source never costs an existing item.
// An existing destination is preserved unless opts enables replacement, in
// which case only the final path component is ever removed. Created contains
// newly created and newly replaced symlinks for S18 persistence; preserved
// items are never adopted. Callers must validate the final plan before calling
// Apply, which is where linkplan rejects destinations that overlap the module
// source.
func Apply(candidates []linkplan.Candidate, opts Options, stdout io.Writer) ([]linkplan.Candidate, error) {
	var created []linkplan.Candidate
	var failures []error
	ordered := candidates
	if opts.replacing() {
		// Replacement deletes items, so shallower destinations are handled first.
		ordered = shallowestFirst(candidates)
	}
	for _, candidate := range ordered {
		sourceInfo, err := os.Lstat(candidate.Source)
		if err != nil {
			failures = append(failures, report(stdout, candidate, err))
			continue
		}
		if sourceInfo.Mode()&os.ModeSymlink != 0 || sourceInfo.IsDir() != candidate.Directory || (!sourceInfo.IsDir() && !sourceInfo.Mode().IsRegular()) {
			failures = append(failures, report(stdout, candidate, fmt.Errorf("source type changed or is a symlink")))
			continue
		}
		info, err := inspect(candidate.Target)
		if err != nil {
			failures = append(failures, report(stdout, candidate, err))
			continue
		}
		outcome := decide(candidate, info, opts)
		switch outcome.Action {
		case ActionAlreadyLinked:
			fmt.Fprintf(stdout, "Already linked: '%s' '%s'\n", candidate.Source, candidate.Target)
			continue
		case ActionPreserve:
			fmt.Fprintf(stdout, "Item already exists: %s\n", candidate.Target)
			continue
		case ActionOverwrite:
			if err := removeExisting(candidate.Target, info); err != nil {
				failures = append(failures, report(stdout, candidate, err))
				continue
			}
		case ActionCreate:
		}
		if err := os.MkdirAll(filepath.Dir(candidate.Target), 0755); err != nil {
			failures = append(failures, report(stdout, candidate, err))
			continue
		}
		if err := os.Symlink(candidate.Source, candidate.Target); err != nil {
			// Without a preceding removal, a destination created concurrently
			// is still a non-overwriting conflict. Never adopt it into newly
			// created history. A destination that reappeared after force
			// removed it is reported as a failure instead.
			if outcome.Action != ActionOverwrite {
				if _, statErr := os.Lstat(candidate.Target); statErr == nil {
					fmt.Fprintf(stdout, "Item already exists: %s\n", candidate.Target)
					continue
				}
			}
			failures = append(failures, report(stdout, candidate, err))
			continue
		}
		if outcome.Action == ActionOverwrite {
			fmt.Fprintf(stdout, "Overwritten %s: '%s' '%s'\n", outcome.Kind, candidate.Source, candidate.Target)
		} else {
			fmt.Fprintf(stdout, "Linking: '%s' '%s'\n", candidate.Source, candidate.Target)
		}
		created = append(created, candidate)
	}
	return created, errors.Join(failures...)
}

// inspect returns the existing destination, or nil when it is absent.
func inspect(target string) (os.FileInfo, error) {
	info, err := os.Lstat(target)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return info, nil
}

// decide turns an inspected destination into the action Apply takes.
func decide(candidate linkplan.Candidate, info os.FileInfo, opts Options) Outcome {
	if info == nil {
		return Outcome{Action: ActionCreate}
	}
	if opts.replacing() && sameLink(candidate, info) {
		return Outcome{Action: ActionAlreadyLinked}
	}
	if !Replaceable(info, opts) {
		return Outcome{Action: ActionPreserve}
	}
	return Outcome{Action: ActionOverwrite, Kind: kind(info)}
}

// sameLink reports an existing symbolic link that already points at the source.
func sameLink(candidate linkplan.Candidate, info os.FileInfo) bool {
	if info.Mode()&os.ModeSymlink == 0 {
		return false
	}
	linked, err := os.Readlink(candidate.Target)
	return err == nil && linked == candidate.Source
}

// kind names an existing item for replacement reporting.
func kind(info os.FileInfo) string {
	switch {
	case info.Mode()&os.ModeSymlink != 0:
		return "symlink"
	case info.IsDir():
		return "directory"
	default:
		return "file"
	}
}

// removeExisting deletes a validated destination. Only ForceDirs reaches a
// real directory, whose contents are deleted with it.
func removeExisting(target string, info os.FileInfo) error {
	if !info.IsDir() {
		return os.Remove(target)
	}
	return os.RemoveAll(target)
}

// shallowestFirst orders candidates by destination depth so a replaced
// directory link is created before the links that live beneath it, and a later
// removal cannot delete an item reported as created. Ordering is stable,
// keeping configuration order within one depth.
func shallowestFirst(candidates []linkplan.Candidate) []linkplan.Candidate {
	ordered := append([]linkplan.Candidate(nil), candidates...)
	sort.SliceStable(ordered, func(i, j int) bool {
		return depth(ordered[i].Target) < depth(ordered[j].Target)
	})
	return ordered
}

func depth(target string) int {
	return strings.Count(target, string(filepath.Separator)) + strings.Count(target, "/")
}

func report(stdout io.Writer, candidate linkplan.Candidate, err error) error {
	failure := fmt.Errorf("create link %q -> %q: %w", candidate.Target, candidate.Source, err)
	fmt.Fprintln(stdout, failure)
	if runtime.GOOS == "windows" {
		fmt.Fprintln(stdout, "On Windows symlinks may require Administrator privileges or Developer Mode.")
	}
	return failure
}
