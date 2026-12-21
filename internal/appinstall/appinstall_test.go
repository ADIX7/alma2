package appinstall

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/ADIX7/alma2/internal/config"
)

// server serves one fake GitHub repository. Test handlers mutate releases and
// assets before each call.
type server struct {
	*httptest.Server
	assets     map[string][]byte
	checksum   []byte // optional checksums.txt body
	tag        string
	requests   []string
	draftFirst bool // list endpoint leads with a draft release
}

func newServer(t *testing.T) *server {
	t.Helper()
	s := &server{assets: map[string][]byte{}, tag: "v1.2.3"}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.requests = append(s.requests, r.URL.RequestURI())
		switch {
		case r.URL.Path == "/repos/owner/prereleases/releases" && r.URL.Query().Get("per_page") == "100":
			w.Header().Set("Content-Type", "application/json")
			if s.draftFirst {
				fmt.Fprint(w, `[{"tag_name":"v3.0.0-draft","draft":true,"assets":[]},{"tag_name":"v2.0.0-beta.1","assets":[{"name":"tool.tar.gz","browser_download_url":"`+s.URL+`/files/tool.tar.gz"}]}]`)
				return
			}
			fmt.Fprint(w, `[{"tag_name":"v2.0.0-beta.1","assets":[{"name":"tool.tar.gz","browser_download_url":"`+s.URL+`/files/tool.tar.gz"}]},{"tag_name":"v1.9.0","assets":[]}]`)
		case r.URL.Path == "/repos/owner/prereleases/releases/latest":
			w.WriteHeader(http.StatusNotFound)
		case r.URL.Path == "/repos/owner/emptyrel/releases":
			fmt.Fprint(w, "[]")
		case strings.HasSuffix(r.URL.Path, "/releases/tags/v1.0.0"):
			previous := s.tag
			s.tag = "v1.0.0"
			defer func() { s.tag = previous }()
			s.release(w)
		case strings.Contains(r.URL.Path, "/releases/") && strings.Contains(r.URL.Path, "missing"):
			w.WriteHeader(http.StatusNotFound)
		case strings.Contains(r.URL.Path, "/releases/") && strings.Contains(r.URL.Path, "bad"):
			fmt.Fprint(w, "not json")
		case strings.Contains(r.URL.Path, "/releases/") && strings.Contains(r.URL.Path, "noauth"):
			if r.Header.Get("Authorization") != "Bearer secret" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			s.release(w)
		case strings.HasSuffix(r.URL.Path, "/releases/latest"):
			s.release(w)
		default:
			if filepath.Base(r.URL.Path) == "checksums.txt" && s.checksum != nil {
				w.Write(s.checksum)
				return
			}
			body, ok := s.assets[filepath.Base(r.URL.Path)]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Write(body)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *server) release(w http.ResponseWriter) {
	type asset struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
	}
	response := struct {
		TagName string  `json:"tag_name"`
		Assets  []asset `json:"assets"`
	}{TagName: s.tag}
	for name, body := range s.assets {
		_ = body
		response.Assets = append(response.Assets, asset{Name: name, BrowserDownloadURL: s.URL + "/files/" + name})
	}
	if s.checksum != nil {
		response.Assets = append(response.Assets, asset{Name: "checksums.txt", BrowserDownloadURL: s.URL + "/files/checksums.txt"})
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(response)
}

func (s *server) options(home string) Options {
	return Options{HTTP: s.Client(), APIBase: s.URL, Home: home}
}

func mustDir(t *testing.T) string {
	t.Helper()
	return t.TempDir()
}

func tarGz(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buffer bytes.Buffer
	gzipWriter := gzip.NewWriter(&buffer)
	tarWriter := tar.NewWriter(gzipWriter)
	for name, body := range files {
		if err := tarWriter.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		tarWriter.Write(body)
	}
	tarWriter.Close()
	gzipWriter.Close()
	return buffer.Bytes()
}

func zipFile(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	for name, body := range files {
		entry, err := writer.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		entry.Write(body)
	}
	writer.Close()
	return buffer.Bytes()
}

func checksumLine(name string, body []byte) string {
	sum := sha256.Sum256(body)
	return fmt.Sprintf("%s  %s\n", hex.EncodeToString(sum[:]), name)
}

func strPtr(value string) *string { return &value }
func intPtr(value int) *int       { return &value }

func TestInstallTarGzWithChecksums(t *testing.T) {
	s := newServer(t)
	archive := tarGz(t, map[string][]byte{"tool-1.2.3-linux/README": []byte("docs"), "tool-1.2.3-linux/tool": []byte("#!/bin/sh\necho tool")})
	s.assets["tool_1.2.3_linux_x86_64.tar.gz"] = archive
	s.checksum = []byte(checksumLine("tool_1.2.3_linux_x86_64.tar.gz", archive))
	dir := mustDir(t)
	spec := config.AppInstall{Repo: "owner/tool", Asset: "*linux_x86_64.tar.gz", Binaries: []string{"tool"}, Strip: intPtr(1), Dir: strPtr(filepath.ToSlash(dir))}
	result, err := Install(context.Background(), spec, s.options("/unused-home"))
	if err != nil {
		t.Fatal(err)
	}
	if result.Version != "v1.2.3" || len(result.Files) != 1 {
		t.Fatalf("result: %+v", result)
	}
	body, err := os.ReadFile(result.Files[0].Path)
	if err != nil || string(body) != "#!/bin/sh\necho tool" {
		t.Fatalf("installed body %q, %v", body, err)
	}
	info, err := os.Stat(result.Files[0].Path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o755 {
		t.Fatalf("mode: %v", info)
	}
	if result.Files[0].Checksum != checksumHex(body) {
		t.Fatalf("recorded checksum %s", result.Files[0].Checksum)
	}
}

func checksumHex(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

func TestInstallReplacesExistingBinary(t *testing.T) {
	s := newServer(t)
	dir := mustDir(t)
	dest := filepath.Join(dir, "tool")
	os.WriteFile(dest, []byte("old"), 0o644)
	archive := tarGz(t, map[string][]byte{"tool": []byte("new")})
	s.assets["tool.tar.gz"] = archive
	spec := config.AppInstall{Repo: "owner/tool", Binaries: []string{"tool"}, Dir: strPtr(filepath.ToSlash(dir))}
	if _, err := Install(context.Background(), spec, s.options("")); err != nil {
		t.Fatal(err)
	}
	body, _ := os.ReadFile(dest)
	if string(body) != "new" {
		t.Fatalf("replacement content: %q", body)
	}
}

func TestInstallRawBinaryDefaultsToRepoName(t *testing.T) {
	s := newServer(t)
	s.assets["posh-linux-amd64"] = []byte("binary")
	dir := mustDir(t)
	spec := config.AppInstall{Repo: "owner/oh-my-posh", Asset: "posh-linux-amd64", Dir: strPtr(filepath.ToSlash(dir))}
	result, err := Install(context.Background(), spec, s.options(""))
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(result.Files[0].Path) != "oh-my-posh" {
		t.Fatalf("default binary name: %s", result.Files[0].Path)
	}
}

func TestInstallChecksumFailure(t *testing.T) {
	for _, tt := range []struct {
		name     string
		checksum string
		message  string
	}{
		{"mismatch", fmt.Sprintf("%s  tool.tar.gz\n", string(make([]byte, 64))), "checksum mismatch"},
		{"missing entry", "otherfile  other.tar.gz\n", "does not list"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := newServer(t)
			s.assets["tool.tar.gz"] = tarGz(t, map[string][]byte{"tool": []byte("x")})
			s.checksum = []byte(tt.checksum)
			spec := config.AppInstall{Repo: "owner/tool", Binaries: []string{"tool"}, Dir: strPtr(filepath.ToSlash(mustDir(t)))}
			_, err := Install(context.Background(), spec, s.options(""))
			if err == nil || !contains(err.Error(), tt.message) {
				t.Fatalf("error = %v; want %q", err, tt.message)
			}
		})
	}
}

func contains(haystack, needle string) bool {
	return len(haystack) >= len(needle) && (func() bool {
		for i := 0; i+len(needle) <= len(haystack); i++ {
			if haystack[i:i+len(needle)] == needle {
				return true
			}
		}
		return false
	})()
}

func TestInstallAssetSelectionErrors(t *testing.T) {
	t.Run("ambiguous", func(t *testing.T) {
		s := newServer(t)
		s.assets["tool_linux.tar.gz"] = []byte("a")
		s.assets["tool_windows.zip"] = []byte("b")
		spec := config.AppInstall{Repo: "owner/tool", Binaries: []string{"tool"}, Dir: strPtr(filepath.ToSlash(mustDir(t)))}
		_, err := Install(context.Background(), spec, s.options(""))
		if err == nil || !contains(err.Error(), "ambiguous") {
			t.Fatalf("error = %v", err)
		}
	})
	t.Run("no match", func(t *testing.T) {
		s := newServer(t)
		s.assets["tool_linux.tar.gz"] = []byte("a")
		spec := config.AppInstall{Repo: "owner/tool", Asset: "*windows*", Binaries: []string{"tool"}, Dir: strPtr(filepath.ToSlash(mustDir(t)))}
		_, err := Install(context.Background(), spec, s.options(""))
		if err == nil || !contains(err.Error(), "no release asset matches") {
			t.Fatalf("error = %v", err)
		}
	})
	t.Run("archive needs binaries", func(t *testing.T) {
		s := newServer(t)
		s.assets["tool.tar.gz"] = tarGz(t, map[string][]byte{"tool": []byte("x")})
		spec := config.AppInstall{Repo: "owner/tool", Dir: strPtr(filepath.ToSlash(mustDir(t)))}
		_, err := Install(context.Background(), spec, s.options(""))
		if err == nil || !contains(err.Error(), "binaries are required") {
			t.Fatalf("error = %v", err)
		}
	})
	t.Run("unsupported format", func(t *testing.T) {
		s := newServer(t)
		s.assets["tool.tar.zst"] = []byte("x")
		spec := config.AppInstall{Repo: "owner/tool", Binaries: []string{"tool"}, Dir: strPtr(filepath.ToSlash(mustDir(t)))}
		_, err := Install(context.Background(), spec, s.options(""))
		if err == nil || !contains(err.Error(), "unsupported") {
			t.Fatalf("error = %v", err)
		}
	})
	t.Run("missing member", func(t *testing.T) {
		s := newServer(t)
		s.assets["tool.tar.gz"] = tarGz(t, map[string][]byte{"other": []byte("x")})
		spec := config.AppInstall{Repo: "owner/tool", Binaries: []string{"tool"}, Dir: strPtr(filepath.ToSlash(mustDir(t)))}
		_, err := Install(context.Background(), spec, s.options(""))
		if err == nil || !contains(err.Error(), "contains no tool") {
			t.Fatalf("error = %v", err)
		}
	})
}

func TestInstallZipAndStrip(t *testing.T) {
	s := newServer(t)
	s.assets["tool.zip"] = zipFile(t, map[string][]byte{"tool-1.2.3/bin/tool": []byte("zipbin"), "tool-1.2.3/LICENSE": []byte("lic")})
	dir := mustDir(t)
	spec := config.AppInstall{Repo: "owner/tool", Binaries: []string{"tool"}, Strip: intPtr(2), Dir: strPtr(filepath.ToSlash(dir))}
	result, err := Install(context.Background(), spec, s.options(""))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := os.ReadFile(result.Files[0].Path)
	if string(body) != "zipbin" {
		t.Fatalf("zip member: %q", body)
	}
}

func TestResolveVersionPinnedAndLatest(t *testing.T) {
	s := newServer(t)
	s.assets["tool.tar.gz"] = []byte("x")
	latest, err := ResolveVersion(context.Background(), config.AppInstall{Repo: "owner/tool"}, s.options(""))
	if err != nil || latest != "v1.2.3" {
		t.Fatalf("latest: %q, %v", latest, err)
	}
	pinned, err := ResolveVersion(context.Background(), config.AppInstall{Repo: "owner/tool", Version: "v1.0.0"}, s.options(""))
	if err != nil || pinned != "v1.0.0" {
		t.Fatalf("pinned: %q, %v", pinned, err)
	}
}

func TestPrereleaseResolution(t *testing.T) {
	s := newServer(t)
	s.assets["tool.tar.gz"] = tarGz(t, map[string][]byte{"tool": []byte("beta")})
	yes, no := true, false

	// Latest without the flag must not see pre-releases.
	if _, err := FetchRelease(context.Background(), s.Client(), s.URL, "owner/prereleases", "", "", false); err == nil || !contains(err.Error(), "no release latest found") {
		t.Fatalf("latest without prerelease should 404: %v", err)
	}

	// With the flag the newest listed release wins, even a pre-release.
	release, err := FetchRelease(context.Background(), s.Client(), s.URL, "owner/prereleases", "", "", true)
	if err != nil {
		t.Fatal(err)
	}
	if release.TagName != "v2.0.0-beta.1" || len(release.Assets) != 1 {
		t.Fatalf("prerelease selection: %+v", release)
	}

	dir := mustDir(t)
	spec := config.AppInstall{Repo: "owner/prereleases", Asset: "tool.tar.gz", Binaries: []string{"tool"}, Dir: strPtr(filepath.ToSlash(dir)), Prerelease: &yes}
	result, err := Install(context.Background(), spec, s.options(""))
	if err != nil {
		t.Fatal(err)
	}
	if result.Version != "v2.0.0-beta.1" {
		t.Fatalf("install prerelease version: %+v", result)
	}
	if !contains(strings.Join(s.requests, " "), "/repos/owner/prereleases/releases?per_page=100") {
		t.Fatalf("prerelease must use the releases list endpoint: %v", s.requests)
	}

	// A pinned tag ignores the flag and keeps the tags endpoint.
	s.requests = nil
	if _, err := FetchRelease(context.Background(), s.Client(), s.URL, "owner/prereleases", "v1.0.0", "", true); err != nil {
		t.Fatal(err)
	}
	if !contains(strings.Join(s.requests, " "), "/releases/tags/v1.0.0") || contains(strings.Join(s.requests, " "), "per_page") {
		t.Fatalf("pinned tag must use the tags endpoint: %v", s.requests)
	}

	// An empty listing is a clear error.
	if _, err := FetchRelease(context.Background(), s.Client(), s.URL, "owner/emptyrel", "", "", true); err == nil || !contains(err.Error(), "no release found for owner/emptyrel") {
		t.Fatalf("empty listing: %v", err)
	}

	// Explicit false matches the default behavior.
	specFalse := spec
	specFalse.Prerelease = &no
	if _, err := ResolveVersion(context.Background(), specFalse, s.options("")); err == nil {
		t.Fatal("prerelease false must not see the pre-release")
	}
}

func TestPrereleaseSkipsDrafts(t *testing.T) {
	s := newServer(t)
	s.assets["tool.tar.gz"] = tarGz(t, map[string][]byte{"tool": []byte("x")})
	s.draftFirst = true
	release, err := FetchRelease(context.Background(), s.Client(), s.URL, "owner/prereleases", "", "", true)
	if err != nil {
		t.Fatal(err)
	}
	if release.TagName != "v2.0.0-beta.1" {
		t.Fatalf("draft leaked into selection: %+v", release)
	}
}

func TestFetchReleaseErrorsAndToken(t *testing.T) {
	s := newServer(t)
	if _, err := FetchRelease(context.Background(), s.Client(), s.URL, "owner/missing", "", "", false); err == nil || !contains(err.Error(), "no release latest found") {
		t.Fatalf("404 error: %v", err)
	}
	if _, err := FetchRelease(context.Background(), s.Client(), s.URL, "owner/bad", "", "", false); err == nil || !contains(err.Error(), "invalid JSON") {
		t.Fatalf("json error: %v", err)
	}
	if _, err := FetchRelease(context.Background(), s.Client(), s.URL, "owner/noauth", "", "", false); err == nil || !contains(err.Error(), "403") {
		t.Fatalf("missing token should fail: %v", err)
	}
	if _, err := FetchRelease(context.Background(), s.Client(), s.URL, "owner/noauth", "", "secret", false); err != nil {
		t.Fatalf("token auth: %v", err)
	}
}

func TestInstallUsesHomeExpansion(t *testing.T) {
	s := newServer(t)
	s.assets["tool.tar.gz"] = tarGz(t, map[string][]byte{"tool": []byte("x")})
	home := mustDir(t)
	spec := config.AppInstall{Repo: "owner/tool", Binaries: []string{"tool"}} // default dir ~/.local/bin
	result, err := Install(context.Background(), spec, s.options(home))
	if err != nil {
		t.Fatal(err)
	}
	if result.Files[0].Path != filepath.Join(home, ".local", "bin", "tool") {
		t.Fatalf("home expansion: %s", result.Files[0].Path)
	}
}
