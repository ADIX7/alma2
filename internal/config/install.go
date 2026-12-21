package config

import (
	"fmt"
	"path"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// InstallSpec is the install field of one platform section: either a trusted
// shell command string or a GitHub release app mapping, never both.
type InstallSpec struct {
	Shell *string
	App   *AppInstall
}

// AppInstall describes a GitHub release binary install. Zero values mean the
// field is unset in this section and inherits the value merged from less
// specific sections.
type AppInstall struct {
	Repo       string
	Asset      string
	Binaries   []string
	Strip      *int
	Dir        *string
	Version    string
	Prerelease *bool
}

var appInstallFields = []string{"repo", "asset", "binaries", "strip", "dir", "version", "prerelease"}

// UnmarshalYAML accepts the scalar shell form or the app mapping form.
// Node-level types are already validated by validatePlatformTypes before
// decoding; these checks keep direct decoding safe as well.
func (s *InstallSpec) UnmarshalYAML(node *yaml.Node) error {
	switch node.Kind {
	case yaml.ScalarNode:
		if node.Tag != "!!str" {
			return fmt.Errorf("install must be a string or an app mapping")
		}
		var command string
		if err := node.Decode(&command); err != nil {
			return err
		}
		s.Shell = &command
		return nil
	case yaml.MappingNode:
		app := AppInstall{}
		seen := map[string]bool{}
		for i := 0; i < len(node.Content); i += 2 {
			key, value := node.Content[i], node.Content[i+1]
			if seen[key.Value] {
				return fmt.Errorf("field %s already defined in install mapping", key.Value)
			}
			seen[key.Value] = true
			switch key.Value {
			case "repo", "asset", "version":
				var text string
				if err := value.Decode(&text); err != nil {
					return fmt.Errorf("install %s: %w", key.Value, err)
				}
				switch key.Value {
				case "repo":
					app.Repo = text
				case "asset":
					app.Asset = text
				case "version":
					app.Version = text
				}
			case "dir":
				var text string
				if err := value.Decode(&text); err != nil {
					return fmt.Errorf("install dir: %w", err)
				}
				app.Dir = &text
			case "strip":
				var count int
				if err := value.Decode(&count); err != nil {
					return fmt.Errorf("install strip: %w", err)
				}
				app.Strip = &count
			case "binaries":
				var names []string
				if err := value.Decode(&names); err != nil {
					return fmt.Errorf("install binaries: %w", err)
				}
				app.Binaries = names
			case "prerelease":
				var enabled bool
				if err := value.Decode(&enabled); err != nil {
					return fmt.Errorf("install prerelease: %w", err)
				}
				app.Prerelease = &enabled
			default:
				return fmt.Errorf("install field %s not found", key.Value)
			}
		}
		s.App = &app
		return nil
	}
	return fmt.Errorf("install must be a string or an app mapping")
}

// validateInstallNode checks the node shape of one section's install field.
func validateInstallNode(value *yaml.Node) error {
	if value.Kind == yaml.ScalarNode {
		if value.Tag != "!!str" {
			return fmt.Errorf("install must be a string")
		}
		return nil
	}
	if value.Kind != yaml.MappingNode {
		return fmt.Errorf("install must be a string or an app mapping")
	}
	for i := 0; i < len(value.Content); i += 2 {
		key, item := value.Content[i], value.Content[i+1]
		switch key.Value {
		case "repo", "asset", "dir", "version":
			if item.Kind != yaml.ScalarNode || item.Tag != "!!str" {
				return fmt.Errorf("install %s must be a string", key.Value)
			}
		case "strip":
			if item.Kind != yaml.ScalarNode || item.Tag != "!!int" {
				return fmt.Errorf("install strip must be an integer")
			}
			count, err := strconv.Atoi(item.Value)
			if err != nil || count < 0 {
				return fmt.Errorf("install strip must be a non-negative integer")
			}
		case "binaries":
			if item.Kind != yaml.SequenceNode {
				return fmt.Errorf("install binaries must be a sequence")
			}
			for _, entry := range item.Content {
				if entry.Kind != yaml.ScalarNode || entry.Tag != "!!str" {
					return fmt.Errorf("install binaries entries must be strings")
				}
			}
		case "prerelease":
			if item.Kind != yaml.ScalarNode || item.Tag != "!!bool" {
				return fmt.Errorf("prerelease must be a boolean")
			}
		default:
			return fmt.Errorf("install field %s not found", key.Value)
		}
	}
	return nil
}

// mergeInstall combines the install fields of the matching sections, least to
// most specific. Shell strings replace earlier strings; app mappings merge
// per field. Mixing the two forms is a configuration error.
func mergeInstall(sections []Platform) (*InstallSpec, error) {
	var shell *string
	var app *AppInstall
	for _, section := range sections {
		spec := section.Install
		if spec == nil {
			continue
		}
		if spec.Shell != nil {
			if app != nil {
				return nil, fmt.Errorf("config is not valid: install mixes a shell command and an app mapping across platform sections")
			}
			command := *spec.Shell
			shell = &command
			continue
		}
		if shell != nil {
			return nil, fmt.Errorf("config is not valid: install mixes a shell command and an app mapping across platform sections")
		}
		app = mergeAppInstall(app, spec.App)
	}
	if app != nil {
		if err := ValidateAppInstall(*app); err != nil {
			return nil, err
		}
		return &InstallSpec{App: app}, nil
	}
	if shell != nil {
		return &InstallSpec{Shell: shell}, nil
	}
	return nil, nil
}

func mergeAppInstall(dst, src *AppInstall) *AppInstall {
	if src == nil {
		return dst
	}
	if dst == nil {
		dst = &AppInstall{}
	}
	if src.Repo != "" {
		dst.Repo = src.Repo
	}
	if src.Asset != "" {
		dst.Asset = src.Asset
	}
	if src.Binaries != nil {
		dst.Binaries = append([]string(nil), src.Binaries...)
	}
	if src.Strip != nil {
		count := *src.Strip
		dst.Strip = &count
	}
	if src.Dir != nil {
		dir := *src.Dir
		dst.Dir = &dir
	}
	if src.Version != "" {
		dst.Version = src.Version
	}
	if src.Prerelease != nil {
		enabled := *src.Prerelease
		dst.Prerelease = &enabled
	}
	return dst
}

// ValidateAppInstall checks the effective (merged) app install fields.
func ValidateAppInstall(app AppInstall) error {
	if app.Repo == "" {
		return fmt.Errorf("config is not valid: install app requires repo")
	}
	segments := strings.Split(app.Repo, "/")
	if len(segments) != 2 {
		return fmt.Errorf("config is not valid: install app repo must be owner/name, got %q", app.Repo)
	}
	for _, segment := range segments {
		if segment == "" || segment == "." || segment == ".." {
			return fmt.Errorf("config is not valid: install app repo must be owner/name, got %q", app.Repo)
		}
	}
	if app.Dir != nil {
		dir := *app.Dir
		if err := yamlPath(dir); err != nil {
			return fmt.Errorf("config is not valid: install app dir: %w", err)
		}
		if !strings.HasPrefix(dir, "~/") && dir != "~" && !path.IsAbs(dir) && !(len(dir) >= 2 && dir[1] == ':') {
			return fmt.Errorf("config is not valid: install app dir must be absolute or start with ~/: %q", dir)
		}
	}
	if app.Strip != nil && *app.Strip < 0 {
		return fmt.Errorf("config is not valid: install app strip must be non-negative")
	}
	for _, name := range app.Binaries {
		if name == "" || strings.ContainsAny(name, `/\`) || name == "." || name == ".." {
			return fmt.Errorf("config is not valid: install app binaries must be plain file names, got %q", name)
		}
	}
	if app.Version != "" && (strings.ContainsAny(app.Version, " \t\n/") || strings.HasPrefix(app.Version, "-")) {
		return fmt.Errorf("config is not valid: install app version must be latest or a release tag, got %q", app.Version)
	}
	return nil
}
