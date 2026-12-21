package e2e

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/ADIX7/alma2/internal/testutil"
)

// fakeGitHub serves the subset of the releases API used by alma install.
type fakeGitHub struct {
	*httptest.Server
	assetBody []byte
	tag       string
}

func newFakeGitHub(t *testing.T) *fakeGitHub {
	t.Helper()
	fake := &fakeGitHub{tag: "v1.0.0"}
	mux := http.NewServeMux()
	mux.HandleFunc("/repos/owner/tool/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"tag_name": fake.tag,
			"assets": []map[string]string{
				{"name": "tool_linux_x86_64.tar.gz", "browser_download_url": fake.URL + "/files/tool_linux_x86_64.tar.gz"},
				{"name": "checksums.txt", "browser_download_url": fake.URL + "/files/checksums.txt"},
			},
		})
	})
	mux.HandleFunc("/files/tool_linux_x86_64.tar.gz", func(w http.ResponseWriter, r *http.Request) {
		w.Write(fake.assetBody)
	})
	mux.HandleFunc("/files/checksums.txt", func(w http.ResponseWriter, r *http.Request) {
		sum := sha256.Sum256(fake.assetBody)
		fmt.Fprintf(w, "%x  tool_linux_x86_64.tar.gz\n", sum)
	})
	fake.Server = httptest.NewServer(mux)
	t.Cleanup(fake.Close)
	return fake
}

func tarGzTool(body string) []byte {
	var buffer bytes.Buffer
	gzipWriter := gzip.NewWriter(&buffer)
	tarWriter := tar.NewWriter(gzipWriter)
	tarWriter.WriteHeader(&tar.Header{Name: "tool-1.0/README", Mode: 0o644, Size: 4, Typeflag: tar.TypeReg})
	tarWriter.Write([]byte("docs"))
	tool := []byte(body)
	tarWriter.WriteHeader(&tar.Header{Name: "tool-1.0/tool", Mode: 0o755, Size: int64(len(tool)), Typeflag: tar.TypeReg})
	tarWriter.Write(tool)
	tarWriter.Close()
	gzipWriter.Close()
	return buffer.Bytes()
}

func TestAppInstallUpdateLifecycle(t *testing.T) {
	f := testutil.NewFixture(t)
	fake := newFakeGitHub(t)
	fake.assetBody = tarGzTool("echo tool v1")
	fixtureFile(t, f, "repository.yml", "config/alma/repository.yml")
	f.WriteFile(t, "repository/tool/.alma.yml", `platforms:
  - platform: default
    install:
      repo: owner/tool
      asset: "*_linux_x86_64.tar.gz"
      binaries: [tool]
      strip: 1
`)
	f.ExtraEnv = []string{"ALMA_GITHUB_API=" + fake.URL}
	binary := buildFixtureCLI(t, f)

	install := invoke(t, f, binary, "install", "fixtures", "tool")
	if !strings.Contains(install, "Installed owner/tool v1.0.0") {
		t.Fatalf("install output: %q", install)
	}
	installed := filepath.Join(f.Home, ".local", "bin", "tool")
	body, err := os.ReadFile(installed)
	if err != nil || string(body) != "echo tool v1" {
		t.Fatalf("installed binary %q, %v", body, err)
	}
	info, err := os.Stat(installed)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o755 {
		t.Fatalf("mode: %v", info)
	}

	// Ledger round-trips through update as up-to-date.
	upToDate := invoke(t, f, binary, "update", "--all")
	if !strings.Contains(upToDate, "v1.0.0 is up to date") {
		t.Fatalf("up to date: %q", upToDate)
	}

	// A new release is reported by the dry run and applied by the real one.
	fake.assetBody = tarGzTool("echo tool v2")
	fake.tag = "v2.0.0"
	dryRun := invoke(t, f, binary, "update", "--all", "--dry-run")
	if !strings.Contains(dryRun, "v1.0.0 -> v2.0.0") || !strings.Contains(dryRun, "nothing installed") {
		t.Fatalf("dry run: %q", dryRun)
	}
	if body, _ := os.ReadFile(installed); string(body) != "echo tool v1" {
		t.Fatalf("dry run installed: %q", body)
	}
	updated := invoke(t, f, binary, "update", "fixtures", "tool")
	if !strings.Contains(updated, "updated v1.0.0 -> v2.0.0") {
		t.Fatalf("update: %q", updated)
	}
	if body, _ := os.ReadFile(installed); string(body) != "echo tool v2" {
		t.Fatalf("updated binary: %q", body)
	}

	// The ledger records the new version for future runs.
	repeat := invoke(t, f, binary, "update", "--all")
	if !strings.Contains(repeat, "v2.0.0 is up to date") {
		t.Fatalf("repeat: %q", repeat)
	}
}

func TestAppInstallChecksumTamperFails(t *testing.T) {
	f := testutil.NewFixture(t)
	fake := newFakeGitHub(t)
	fake.assetBody = tarGzTool("echo tool")
	fixtureFile(t, f, "repository.yml", "config/alma/repository.yml")
	f.WriteFile(t, "repository/tool/.alma.yml", `platforms:
  - platform: default
    install:
      repo: owner/tool
      binaries: [tool]
      strip: 1
`)
	// Break the checksum: the served archive changes after the checksum was
	// computed by intercepting with a fixed, wrong digest.
	fake.Server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/owner/tool/releases/latest":
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]any{
				"tag_name": fake.tag,
				"assets": []map[string]string{
					{"name": "tool_linux_x86_64.tar.gz", "browser_download_url": fake.URL + "/files/tool_linux_x86_64.tar.gz"},
					{"name": "checksums.txt", "browser_download_url": fake.URL + "/files/checksums.txt"},
				},
			})
		case "/files/tool_linux_x86_64.tar.gz":
			w.Write(fake.assetBody)
		case "/files/checksums.txt":
			fmt.Fprint(w, "0000000000000000000000000000000000000000000000000000000000000000  tool_linux_x86_64.tar.gz\n")
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	f.ExtraEnv = []string{"ALMA_GITHUB_API=" + fake.URL}
	binary := buildFixtureCLI(t, f)
	result, err := f.RunCLI(binary, "install", "fixtures", "tool")
	if err != nil {
		t.Fatal(err)
	}
	if result.ExitCode == 0 || !strings.Contains(result.Stdout, "checksum mismatch") {
		t.Fatalf("tampered install: %+v", result)
	}
	tampered := filepath.Join(f.Home, ".local", "bin", "tool")
	if _, err := os.Stat(tampered); !os.IsNotExist(err) {
		t.Fatalf("tampered binary installed: %v", err)
	}
}

// TestAppInstallPrereleaseTracking verifies the opt-in prerelease flag: the
// releases list endpoint (which includes pre-releases) replaces the 404-ing
// latest endpoint, and update follows newly published pre-releases.
func TestAppInstallPrereleaseTracking(t *testing.T) {
	f := testutil.NewFixture(t)
	var tags []string
	mux := http.NewServeMux()
	var server *httptest.Server
	asset := tarGzTool("echo beta")
	mux.HandleFunc("/repos/owner/pretarget/releases", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("per_page") != "100" || len(tags) == 0 {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		releases := make([]map[string]any, 0, len(tags))
		for _, tag := range tags {
			releases = append(releases, map[string]any{
				"tag_name": tag,
				"assets": []map[string]string{
					{"name": "tool_linux_x86_64.tar.gz", "browser_download_url": server.URL + "/files/tool_linux_x86_64.tar.gz"},
				},
			})
		}
		json.NewEncoder(w).Encode(releases)
	})
	mux.HandleFunc("/repos/owner/pretarget/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound) // pre-releases are invisible here
	})
	mux.HandleFunc("/files/tool_linux_x86_64.tar.gz", func(w http.ResponseWriter, r *http.Request) {
		w.Write(asset)
	})
	server = httptest.NewServer(mux)
	t.Cleanup(server.Close)

	fixtureFile(t, f, "repository.yml", "config/alma/repository.yml")
	f.WriteFile(t, "repository/pretarget/.alma.yml", `platforms:
  - platform: default
    install:
      repo: owner/pretarget
      asset: "*_linux_x86_64.tar.gz"
      binaries: [tool]
      strip: 1
      prerelease: true
`)
	f.ExtraEnv = []string{"ALMA_GITHUB_API=" + server.URL}
	binary := buildFixtureCLI(t, f)

	tags = []string{"v2.0.0-beta.1", "v1.9.0"}
	install := invoke(t, f, binary, "install", "fixtures", "pretarget")
	if !strings.Contains(install, "Installed owner/pretarget v2.0.0-beta.1") {
		t.Fatalf("install: %q", install)
	}
	installed := filepath.Join(f.Home, ".local", "bin", "tool")
	if body, _ := os.ReadFile(installed); string(body) != "echo beta" {
		t.Fatalf("installed body: %q", body)
	}

	// A newer pre-release becomes visible through the list endpoint.
	asset = tarGzTool("echo beta2")
	tags = []string{"v2.1.0-beta.1", "v2.0.0-beta.1", "v1.9.0"}
	updated := invoke(t, f, binary, "update", "--all")
	if !strings.Contains(updated, "updated v2.0.0-beta.1 -> v2.1.0-beta.1") {
		t.Fatalf("update: %q", updated)
	}
	if body, _ := os.ReadFile(installed); string(body) != "echo beta2" {
		t.Fatalf("updated body: %q", body)
	}
}
