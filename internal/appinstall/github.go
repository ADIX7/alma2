// Package appinstall downloads GitHub release binaries and installs them
// atomically, replacing shell pipelines against api.github.com.
package appinstall

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// DefaultAPIBase is the public GitHub REST API root.
const DefaultAPIBase = "https://api.github.com"

// maxDownloadSize bounds a single downloaded asset (512 MiB).
const maxDownloadSize = 512 << 20

// HTTP is the subset of *http.Client used for API calls and downloads.
type HTTP interface {
	Do(request *http.Request) (*http.Response, error)
}

// Asset is one downloadable file attached to a release.
type Asset struct {
	Name        string
	DownloadURL string
}

// Release is the subset of a GitHub release used by the installer.
type Release struct {
	TagName string
	Assets  []Asset
}

type releaseResponse struct {
	TagName string `json:"tag_name"`
	Assets  []struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
	} `json:"assets"`
}

// FetchRelease retrieves the latest release, or the named tag when version is
// set to something other than latest. A GitHub token is optional and only
// raises rate limits.
func FetchRelease(ctx context.Context, client HTTP, apiBase, repo, version, token string) (Release, error) {
	if client == nil {
		client = &http.Client{}
	}
	if apiBase == "" {
		apiBase = DefaultAPIBase
	}
	endpoint := "latest"
	if version != "" && !strings.EqualFold(version, "latest") {
		endpoint = "tags/" + url.PathEscape(version)
	}
	requestURL := strings.TrimRight(apiBase, "/") + "/repos/" + repo + "/releases/" + endpoint
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL, nil)
	if err != nil {
		return Release{}, fmt.Errorf("invalid GitHub release URL: %w", err)
	}
	request.Header.Set("Accept", "application/vnd.github+json")
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	response, err := client.Do(request)
	if err != nil {
		return Release{}, fmt.Errorf("GitHub release lookup for %s: %w", repo, err)
	}
	defer closeResponse(response)
	if response.StatusCode == http.StatusNotFound {
		return Release{}, fmt.Errorf("no release %s found for %s", versionOrLatest(version), repo)
	}
	if response.StatusCode != http.StatusOK {
		return Release{}, fmt.Errorf("GitHub release lookup for %s: unexpected status %s", repo, response.Status)
	}
	var payload releaseResponse
	if err := json.NewDecoder(io.LimitReader(response.Body, maxDownloadSize)).Decode(&payload); err != nil {
		return Release{}, fmt.Errorf("GitHub release lookup for %s: invalid JSON: %w", repo, err)
	}
	release := Release{TagName: payload.TagName}
	for _, asset := range payload.Assets {
		release.Assets = append(release.Assets, Asset{Name: asset.Name, DownloadURL: asset.BrowserDownloadURL})
	}
	return release, nil
}

func versionOrLatest(version string) string {
	if version == "" || strings.EqualFold(version, "latest") {
		return "latest"
	}
	return version
}

// download retrieves one asset body into memory with a size bound.
func download(ctx context.Context, client HTTP, asset Asset) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, asset.DownloadURL, nil)
	if err != nil {
		return nil, fmt.Errorf("invalid download URL for %s: %w", asset.Name, err)
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", asset.Name, err)
	}
	defer closeResponse(response)
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download %s: unexpected status %s", asset.Name, response.Status)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxDownloadSize+1))
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", asset.Name, err)
	}
	if int64(len(data)) > maxDownloadSize {
		return nil, fmt.Errorf("download %s: asset exceeds %d bytes", asset.Name, maxDownloadSize)
	}
	return data, nil
}

func closeResponse(response *http.Response) {
	if response != nil && response.Body != nil {
		response.Body.Close()
	}
}
