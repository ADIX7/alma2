package linkplan

import (
	"fmt"
	"path"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/ADIX7/alma2/internal/config"
	"github.com/ADIX7/alma2/internal/pathresolve"
)

// Plan applies mappings and source exclusions, then rejects duplicate final
// destinations. It is read-only; callers must finish planning before creating
// app-data, target directories, links, or history.
func Plan(moduleRoot, targetRoot string, settings config.Settings, paths pathresolve.Resolver) ([]Candidate, error) {
	if !settings.Available {
		return nil, fmt.Errorf("module is unavailable on this platform")
	}
	candidates, err := Mapped(moduleRoot, targetRoot, settings.Links, paths)
	if err != nil {
		return nil, err
	}
	exclusions := make([]string, 0, len(settings.Exclude))
	for _, excluded := range settings.Exclude {
		if err := config.ValidateSourcePath(excluded); err != nil {
			return nil, fmt.Errorf("exclude: %w", err)
		}
		exclusions = append(exclusions, path.Clean(excluded))
	}
	filtered := make([]Candidate, 0, len(candidates))
	for _, candidate := range candidates {
		relative := candidate.RelativeSource
		// Configuration files are never eligible, even if explicitly mapped.
		if protectedConfig(path.Base(relative)) || (settings.ExcludeReadme && !candidate.Directory && rootReadme(relative)) {
			continue
		}
		excluded := false
		for _, name := range exclusions {
			if name == "." || relative == name || strings.HasPrefix(relative, name+"/") {
				excluded = true
				break
			}
		}
		if !excluded {
			filtered = append(filtered, candidate)
		}
	}
	if err := ValidateDestinations(filtered); err != nil {
		return nil, err
	}
	if err := ValidateSourceOverlap(moduleRoot, filtered); err != nil {
		return nil, err
	}
	return filtered, nil
}

// ValidateSourceOverlap rejects any planned destination that is the module
// source directory, lies inside it, or contains it. Such a plan would link the
// module onto itself, and a containing destination would delete the whole
// module when forced replacement removes a directory. It runs on the final
// candidate set so no write, target directory, app-data, or history happens
// while any single link overlaps its own module; dry runs share this rejection.
func ValidateSourceOverlap(moduleRoot string, candidates []Candidate) error {
	root, err := filepath.Abs(moduleRoot)
	if err != nil {
		return fmt.Errorf("module root %q: %w", moduleRoot, err)
	}
	root = filepath.Clean(root)
	for _, candidate := range candidates {
		target, err := filepath.Abs(candidate.Target)
		if err != nil {
			return fmt.Errorf("candidate destination %q: %w", candidate.Target, err)
		}
		target = filepath.Clean(target)
		if containsPath(root, target) || containsPath(target, root) {
			return fmt.Errorf("destination %q overlaps module source %q", target, root)
		}
	}
	return nil
}

// containsPath reports whether descendant is root or lies beneath it. Comparison
// is case-insensitive on Windows, whose paths are not case-sensitive; unrelated
// volumes and shared name prefixes such as "mod" and "mod-extra" do not match.
func containsPath(root, descendant string) bool {
	if runtime.GOOS == "windows" {
		root, descendant = strings.ToLower(root), strings.ToLower(descendant)
	}
	relative, err := filepath.Rel(root, descendant)
	if err != nil {
		return false
	}
	return relative == "." ||
		(relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)))
}

func protectedConfig(name string) bool {
	return name == ".alma.yml" || name == ".alma-config.json"
}

func rootReadme(relative string) bool {
	return relative == "README.md" || relative == "README.txt" || relative == "README"
}
