package appinstall

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"path"
	"strings"
)

type format int

const (
	formatRaw format = iota
	formatTar
	formatTarGz
	formatZip
)

// classify maps an asset name onto a supported archive format. Known
// compressed formats that this build cannot extract are rejected rather than
// installed as a raw binary.
func classify(name string) (format, error) {
	lower := strings.ToLower(name)
	switch {
	case strings.HasSuffix(lower, ".tar.gz"), strings.HasSuffix(lower, ".tgz"):
		return formatTarGz, nil
	case strings.HasSuffix(lower, ".tar"):
		return formatTar, nil
	case strings.HasSuffix(lower, ".zip"):
		return formatZip, nil
	}
	for _, unsupported := range []string{".zst", ".xz", ".bz2", ".lzma", ".lz4", ".7z", ".rar"} {
		if strings.HasSuffix(lower, unsupported) {
			return formatRaw, fmt.Errorf("archive format %s is unsupported: %s", unsupported, name)
		}
	}
	return formatRaw, nil
}

// member is one extracted file from an archive.
type member struct {
	Name string
	Data []byte
}

// extract returns the regular files of the archive data.
func extract(data []byte, kind format) ([]member, error) {
	switch kind {
	case formatTar:
		return extractTar(data, false)
	case formatTarGz:
		return extractTar(data, true)
	case formatZip:
		return extractZip(data)
	default:
		return nil, fmt.Errorf("raw assets carry a single binary")
	}
}

func extractTar(data []byte, gzipped bool) ([]member, error) {
	reader := io.Reader(bytes.NewReader(data))
	if gzipped {
		gzipReader, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return nil, fmt.Errorf("read gzip: %w", err)
		}
		defer gzipReader.Close()
		reader = gzipReader
	}
	tarReader := tar.NewReader(reader)
	var members []member
	for {
		header, err := tarReader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read tar: %w", err)
		}
		if header.Typeflag != tar.TypeReg {
			continue
		}
		body, err := io.ReadAll(tarReader)
		if err != nil {
			return nil, fmt.Errorf("read tar member %s: %w", header.Name, err)
		}
		members = append(members, member{Name: path.Clean(filepathToSlash(header.Name)), Data: body})
	}
	return members, nil
}

func extractZip(data []byte) ([]member, error) {
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("read zip: %w", err)
	}
	var members []member
	for _, file := range reader.File {
		if file.FileInfo().IsDir() {
			continue
		}
		rc, err := file.Open()
		if err != nil {
			return nil, fmt.Errorf("open zip member %s: %w", file.Name, err)
		}
		body, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			return nil, fmt.Errorf("read zip member %s: %w", file.Name, err)
		}
		members = append(members, member{Name: path.Clean(filepathToSlash(file.Name)), Data: body})
	}
	return members, nil
}

func filepathToSlash(name string) string {
	return strings.ReplaceAll(name, `\`, "/")
}

// selectMembers returns, for each wanted name, the unique member whose path
// equals the wanted name after dropping strip leading components.
func selectMembers(members []member, wanted []string, strip int) (map[string]member, error) {
	selected := make(map[string]member, len(wanted))
	for _, name := range wanted {
		var matches []member
		for _, candidate := range members {
			if stripPath(candidate.Name, strip) == name {
				matches = append(matches, candidate)
			}
		}
		if len(matches) == 0 {
			return nil, fmt.Errorf("archive contains no %s", name)
		}
		if len(matches) > 1 {
			return nil, fmt.Errorf("archive contains multiple candidates for %s", name)
		}
		selected[name] = matches[0]
	}
	return selected, nil
}

func stripPath(name string, strip int) string {
	parts := strings.Split(name, "/")
	if len(parts) <= strip {
		return ""
	}
	return strings.Join(parts[strip:], "/")
}
