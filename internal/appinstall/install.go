package appinstall

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/ADIX7/alma2/internal/config"
)

// defaultInstallDir is used when the app mapping omits dir.
const defaultInstallDir = "~/.local/bin"

// Options carries the injectable collaborators for one installation.
type Options struct {
	HTTP    HTTP
	APIBase string
	Token   string
	Home    string
	Logf    func(format string, args ...any)
}

// InstalledFile is one installed binary and its SHA-256 digest.
type InstalledFile struct {
	Path     string
	Checksum string
}

// Result reports the installed release and files.
type Result struct {
	Version string
	Files   []InstalledFile
}

// ResolveVersion returns the release version an install would currently
// resolve to without downloading or writing anything.
func ResolveVersion(ctx context.Context, spec config.AppInstall, opts Options) (string, error) {
	if err := config.ValidateAppInstall(spec); err != nil {
		return "", err
	}
	release, err := FetchRelease(ctx, opts.HTTP, opts.APIBase, spec.Repo, spec.Version, opts.Token, boolOr(spec.Prerelease))
	if err != nil {
		return "", err
	}
	return release.TagName, nil
}

// Install fetches the resolved release, verifies and extracts the selected
// asset, and atomically replaces the requested binaries under the install
// directory.
func Install(ctx context.Context, spec config.AppInstall, opts Options) (Result, error) {
	if err := config.ValidateAppInstall(spec); err != nil {
		return Result{}, err
	}
	logf := opts.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}
	client := opts.HTTP
	if client == nil {
		client = &http.Client{}
	}
	release, err := FetchRelease(ctx, client, opts.APIBase, spec.Repo, spec.Version, opts.Token, boolOr(spec.Prerelease))
	if err != nil {
		return Result{}, err
	}
	asset, err := pickAsset(release.Assets, spec.Asset)
	if err != nil {
		return Result{}, err
	}
	directory, err := expandHome(valueOr(spec.Dir, defaultInstallDir), opts.Home)
	if err != nil {
		return Result{}, err
	}
	logf("Downloading %s %s (%s)...", spec.Repo, release.TagName, asset.Name)
	data, err := download(ctx, client, asset)
	if err != nil {
		return Result{}, err
	}
	checked, err := verifyChecksum(ctx, client, release.Assets, asset, data)
	if err != nil {
		return Result{}, err
	}
	if checked {
		logf("Verified SHA-256 checksum against %s.", checksumAssetName(release.Assets, asset))
	} else {
		logf("Warning: release has no checksum asset; integrity was not verified.")
	}
	wanted := spec.Binaries
	kind, err := classify(asset.Name)
	if err != nil {
		return Result{}, err
	}
	if kind != formatRaw {
		if len(wanted) == 0 {
			return Result{}, fmt.Errorf("install binaries are required for archive asset %s", asset.Name)
		}
	} else if len(wanted) == 0 {
		wanted = []string{repoBaseName(spec.Repo)}
	} else if len(wanted) > 1 {
		return Result{}, fmt.Errorf("raw asset %s carries one binary, not %d", asset.Name, len(wanted))
	}
	members := make(map[string]member, len(wanted))
	if kind == formatRaw {
		members[wanted[0]] = member{Name: wanted[0], Data: data}
	} else {
		archiveMembers, err := extract(data, kind)
		if err != nil {
			return Result{}, err
		}
		strip := 0
		if spec.Strip != nil {
			strip = *spec.Strip
		}
		members, err = selectMembers(archiveMembers, wanted, strip)
		if err != nil {
			return Result{}, err
		}
	}
	if err := os.MkdirAll(directory, 0o755); err != nil {
		return Result{}, fmt.Errorf("create install directory %s: %w", directory, err)
	}
	result := Result{Version: release.TagName}
	for _, name := range wanted {
		body := members[name].Data
		checksum := sha256.Sum256(body)
		dest := filepath.Join(directory, filepath.FromSlash(name))
		if err := writeBinary(dest, body); err != nil {
			return Result{}, err
		}
		logf("Installed %s.", dest)
		result.Files = append(result.Files, InstalledFile{Path: dest, Checksum: hex.EncodeToString(checksum[:])})
	}
	return result, nil
}

// pickAsset selects one release asset. A pattern is a glob over asset names;
// without it, exactly one non-auxiliary asset may be chosen.
func pickAsset(assets []Asset, pattern string) (Asset, error) {
	var candidates []Asset
	for _, asset := range assets {
		if pattern != "" {
			if ok, err := path.Match(pattern, asset.Name); err == nil && ok {
				candidates = append(candidates, asset)
			}
			continue
		}
		if !isAuxiliary(asset.Name) {
			candidates = append(candidates, asset)
		}
	}
	if len(candidates) == 0 {
		if pattern != "" {
			return Asset{}, fmt.Errorf("no release asset matches %q", pattern)
		}
		return Asset{}, fmt.Errorf("release has no usable asset")
	}
	if len(candidates) > 1 {
		names := make([]string, 0, len(candidates))
		for _, asset := range candidates {
			names = append(names, asset.Name)
		}
		return Asset{}, fmt.Errorf("release assets are ambiguous, set install asset: %s", strings.Join(names, ", "))
	}
	return candidates[0], nil
}

var auxiliarySuffixes = []string{".txt", ".sha256", ".sha512", ".sha", ".json", ".asc", ".sig", ".pem", ".cert", ".sbom"}

func isAuxiliary(name string) bool {
	lower := strings.ToLower(name)
	for _, suffix := range auxiliarySuffixes {
		if strings.HasSuffix(lower, suffix) {
			return true
		}
	}
	return false
}

// checksumAssetName returns the checksum asset used for verification, or "".
func checksumAssetName(assets []Asset, archive Asset) string {
	for _, asset := range assets {
		if strings.EqualFold(asset.Name, archive.Name+".sha256") || strings.EqualFold(asset.Name, "checksums.txt") {
			return asset.Name
		}
	}
	return ""
}

// verifyChecksum hard-fails on a mismatch or a missing entry; releases
// without a checksum asset are reported but not failed.
func verifyChecksum(ctx context.Context, client HTTP, assets []Asset, archive Asset, data []byte) (bool, error) {
	expected, found := "", false
	var checksumAsset *Asset
	for i, asset := range assets {
		if strings.EqualFold(asset.Name, archive.Name+".sha256") || strings.EqualFold(asset.Name, "checksums.txt") {
			checksumAsset = &assets[i]
			break
		}
	}
	if checksumAsset == nil {
		return false, nil
	}
	body, err := download(ctx, client, *checksumAsset)
	if err != nil {
		return false, err
	}
	actual := sha256.Sum256(data)
	actualHex := hex.EncodeToString(actual[:])
	if strings.EqualFold(checksumAsset.Name, archive.Name+".sha256") {
		fields := strings.Fields(string(body))
		if len(fields) == 0 {
			return false, fmt.Errorf("checksum file %s is empty", checksumAsset.Name)
		}
		expected, found = fields[0], true
	} else {
		for _, line := range strings.Split(string(body), "\n") {
			fields := strings.Fields(line)
			if len(fields) >= 2 && path.Base(strings.TrimPrefix(fields[1], "*")) == archive.Name {
				expected, found = fields[0], true
				break
			}
		}
	}
	if !found {
		return false, fmt.Errorf("%s does not list %s", checksumAsset.Name, archive.Name)
	}
	if !strings.EqualFold(expected, actualHex) {
		return false, fmt.Errorf("checksum mismatch for %s: expected %s, got %s", archive.Name, expected, actualHex)
	}
	return true, nil
}

// writeBinary replaces dest atomically via a sibling temporary file.
func writeBinary(dest string, data []byte) error {
	directory := filepath.Dir(dest)
	temporary, err := os.CreateTemp(directory, filepath.Base(dest)+".tmp-*")
	if err != nil {
		return fmt.Errorf("create temporary file for %s: %w", dest, err)
	}
	defer os.Remove(temporary.Name())
	if _, err := temporary.Write(data); err != nil {
		temporary.Close()
		return fmt.Errorf("write %s: %w", dest, err)
	}
	if err := temporary.Chmod(0o755); err != nil {
		temporary.Close()
		return fmt.Errorf("chmod %s: %w", dest, err)
	}
	if err := temporary.Close(); err != nil {
		return fmt.Errorf("write %s: %w", dest, err)
	}
	aside := dest + ".old"
	if _, err := os.Stat(dest); err == nil && runtime.GOOS == "windows" {
		// A running executable cannot be deleted on Windows, but it can be
		// renamed; alma can therefore replace itself. The stale copy is
		// removed when it is no longer locked.
		os.Remove(aside)
		if err := os.Rename(dest, aside); err != nil {
			return fmt.Errorf("set aside %s: %w", dest, err)
		}
	}
	if err := os.Rename(temporary.Name(), dest); err != nil {
		// Windows cannot rename over an existing file.
		if removeErr := os.Remove(dest); removeErr != nil {
			return fmt.Errorf("replace %s: %w", dest, err)
		}
		if err := os.Rename(temporary.Name(), dest); err != nil {
			return fmt.Errorf("replace %s: %w", dest, err)
		}
	}
	os.Remove(aside)
	return nil
}

func expandHome(dir, home string) (string, error) {
	if dir == "~" || strings.HasPrefix(dir, "~/") {
		if home == "" {
			return "", fmt.Errorf("home directory is not available for install dir %q", dir)
		}
		rest := strings.TrimPrefix(strings.TrimPrefix(dir, "~"), "/")
		return filepath.Join(home, filepath.FromSlash(rest)), nil
	}
	if !path.IsAbs(dir) && !(len(dir) >= 2 && dir[1] == ':' && runtime.GOOS == "windows") {
		return "", fmt.Errorf("install dir must be absolute or start with ~/: %q", dir)
	}
	return filepath.FromSlash(dir), nil
}

func boolOr(value *bool) bool {
	return value != nil && *value
}

func valueOr(value *string, fallback string) string {
	if value == nil {
		return fallback
	}
	return *value
}

func repoBaseName(repo string) string {
	if index := strings.LastIndex(repo, "/"); index >= 0 {
		return repo[index+1:]
	}
	return repo
}
