// Package apphistory persists GitHub release app install records so alma can
// list and update what it previously installed.
package apphistory

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"

	"gopkg.in/yaml.v3"
)

// directory is the application-data subdirectory holding app records.
const directory = "apps-v1"

// Binary is one installed file recorded at install time.
type Binary struct {
	Path     string `yaml:"path"`
	Checksum string `yaml:"checksum"`
}

// Record is the versioned app install ledger entry. Repository and Platform
// identify where the install came from; Repo is the GitHub repository.
type Record struct {
	Version          int      `yaml:"version"`
	Repository       string   `yaml:"repository"`
	Module           string   `yaml:"module"`
	Platform         string   `yaml:"platform"`
	Repo             string   `yaml:"repo"`
	InstalledVersion string   `yaml:"installedVersion"`
	InstalledAt      string   `yaml:"installedAt"`
	Binaries         []Binary `yaml:"binaries"`
}

// File locates the ledger file for one repository/module/platform triple.
func File(appDataRoot, repository, module, platform string) (string, error) {
	if module == "" || platform == "" {
		return "", fmt.Errorf("module and platform are required")
	}
	sum := sha256.Sum256([]byte(repository + "\x00" + module + "\x00" + platform))
	return filepath.Join(appDataRoot, directory, hex.EncodeToString(sum[:])+".yml"), nil
}

// Save writes one record atomically, replacing the record for the same
// identity. An existing file must carry the same identity.
func Save(appDataRoot string, record Record) error {
	if record.Version != 1 {
		return fmt.Errorf("unsupported app history version %d", record.Version)
	}
	if record.Module == "" || record.Platform == "" || record.Repo == "" || record.InstalledVersion == "" {
		return fmt.Errorf("module, platform, repo, and installedVersion are required")
	}
	recordFile, err := File(appDataRoot, record.Repository, record.Module, record.Platform)
	if err != nil {
		return err
	}
	if data, err := os.ReadFile(recordFile); err == nil {
		existing, err := decodeRecord(data, recordFile)
		if err != nil {
			return err
		}
		if existing.Repository != record.Repository || existing.Module != record.Module || existing.Platform != record.Platform {
			return fmt.Errorf("app history identity mismatch: %s", recordFile)
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("read app history %q: %w", recordFile, err)
	}
	data, err := yaml.Marshal(record)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(recordFile), 0o700); err != nil {
		return err
	}
	temporary, err := os.CreateTemp(filepath.Dir(recordFile), ".apps-*")
	if err != nil {
		return err
	}
	defer os.Remove(temporary.Name())
	if _, err := temporary.Write(data); err != nil {
		temporary.Close()
		return fmt.Errorf("write app history %q: %w", recordFile, err)
	}
	if err := temporary.Chmod(0o600); err != nil {
		temporary.Close()
		return fmt.Errorf("chmod app history %q: %w", recordFile, err)
	}
	if err := temporary.Close(); err != nil {
		return fmt.Errorf("write app history %q: %w", recordFile, err)
	}
	if err := os.Rename(temporary.Name(), recordFile); err != nil {
		return fmt.Errorf("replace app history %q: %w", recordFile, err)
	}
	return nil
}

// List returns every stored record sorted by repository, module, and platform.
// A missing ledger directory is an empty result, not an error.
func List(appDataRoot string) ([]Record, error) {
	entries, err := os.ReadDir(filepath.Join(appDataRoot, directory))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read app history directory: %w", err)
	}
	var records []Record
	for _, entry := range entries {
		if entry.IsDir() || len(entry.Name()) < 4 || entry.Name()[0] == '.' || entry.Name()[len(entry.Name())-4:] != ".yml" {
			continue
		}
		path := filepath.Join(appDataRoot, directory, entry.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read app history %q: %w", path, err)
		}
		record, err := decodeRecord(data, path)
		if err != nil {
			return nil, err
		}
		records = append(records, record)
	}
	sort.Slice(records, func(i, j int) bool {
		a, b := records[i], records[j]
		if a.Repository != b.Repository {
			return a.Repository < b.Repository
		}
		if a.Module != b.Module {
			return a.Module < b.Module
		}
		return a.Platform < b.Platform
	})
	return records, nil
}

func decodeRecord(data []byte, path string) (Record, error) {
	var record Record
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(&record); err != nil {
		return Record{}, fmt.Errorf("read app history %q: %w", path, err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			err = fmt.Errorf("multiple YAML documents")
		}
		return Record{}, fmt.Errorf("app history %q is invalid: %v", path, err)
	}
	if record.Version != 1 || record.Module == "" || record.Platform == "" || record.Repo == "" || record.InstalledVersion == "" {
		return Record{}, fmt.Errorf("app history %q has an invalid identity or version", path)
	}
	return record, nil
}
