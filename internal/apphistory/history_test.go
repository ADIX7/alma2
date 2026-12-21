package apphistory

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func record(repository, module, platform string) Record {
	return Record{
		Version: 1, Repository: repository, Module: module, Platform: platform,
		Repo: "owner/tool", InstalledVersion: "v1.0.0", InstalledAt: "2025-01-01T00:00:00Z",
		Binaries: []Binary{{Path: "/home/u/.local/bin/tool", Checksum: "abc"}},
	}
}

func TestSaveListRoundTrip(t *testing.T) {
	root := t.TempDir()
	if err := Save(root, record("dotfiles", "tool", "linux-x64")); err != nil {
		t.Fatal(err)
	}
	updated := record("dotfiles", "tool", "linux-x64")
	updated.InstalledVersion = "v1.1.0"
	if err := Save(root, updated); err != nil {
		t.Fatal(err)
	}
	if err := Save(root, record("", "other", "linux-x64")); err != nil {
		t.Fatal(err)
	}
	records, err := List(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 2 {
		t.Fatalf("records: %+v", records)
	}
	// Sorted by repository ("" first) then module.
	if records[0].Module != "other" || records[1].Module != "tool" || records[1].InstalledVersion != "v1.1.0" {
		t.Fatalf("list: %+v", records)
	}
	entries, _ := os.ReadDir(filepath.Join(root, "apps-v1"))
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".yml") {
			t.Fatalf("stray ledger file: %s", entry.Name())
		}
	}
}

func TestSaveRejectsInvalid(t *testing.T) {
	root := t.TempDir()
	bad := record("dotfiles", "tool", "linux-x64")
	bad.Version = 2
	if err := Save(root, bad); err == nil {
		t.Fatal("accepted unknown version")
	}
	bad = record("dotfiles", "tool", "linux-x64")
	bad.Repo = ""
	if err := Save(root, bad); err == nil {
		t.Fatal("accepted missing repo")
	}
}

func TestListRejectsCorruptLedger(t *testing.T) {
	root := t.TempDir()
	if err := Save(root, record("dotfiles", "tool", "linux-x64")); err != nil {
		t.Fatal(err)
	}
	directory := filepath.Join(root, "apps-v1")
	entries, _ := os.ReadDir(directory)
	if err := os.WriteFile(filepath.Join(directory, entries[0].Name()), []byte("version: 1\nunknown: x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := List(root); err == nil {
		t.Fatal("accepted corrupt ledger")
	}
}

func TestFileIdentityCollision(t *testing.T) {
	root := t.TempDir()
	first, err := File(root, "a", "b", "c")
	if err != nil {
		t.Fatal(err)
	}
	second, err := File(root, "a", "b", "d")
	if err != nil {
		t.Fatal(err)
	}
	if first == second {
		t.Fatal("platform must change the ledger file")
	}
	if err := Save(root, record("a", "b", "c")); err != nil {
		t.Fatal(err)
	}
	// Same file path, different identity must be rejected.
	bad := record("a", "b", "c")
	recordFile, _ := File(root, "a", "b", "c")
	if err := os.WriteFile(recordFile, []byte("version: 1\nrepository: a\nmodule: hijack\nplatform: c\nrepo: owner/tool\ninstalledVersion: v0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Save(root, bad); err == nil || !strings.Contains(err.Error(), "identity mismatch") {
		t.Fatalf("error = %v", err)
	}
}
