// Package appinstall downloads GitHub release binaries and installs them
// atomically, replacing shell pipelines against api.github.com.
package appinstall

import (
	"context"
	"encoding/json"
	"errors"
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
	Draft   bool   `json:"draft"`
	Assets  []struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
	} `json:"assets"`
}

// FetchRelease retrieves the latest release, or the named tag when version is
// set to something other than latest. GitHub excludes pre-releases from the
// latest endpoint; prerelease switches to the releases list so the newest
// release of any kind is selected. A GitHub token is optional and only raises
// rate limits.
func FetchRelease(ctx context.Context, client HTTP, apiBase, repo, version, token string, prerelease bool) (Release, error) {
	if client == nil {
		client = &http.Client{}
	}
	if apiBase == "" {
		apiBase = DefaultAPIBase
	}
	requestURL, list, err := releaseURL(apiBase, repo, version, prerelease)
	if err != nil {
		return Release{}, err
	}
	if list {
		return fetchReleaseList(ctx, client, requestURL, repo, token)
	}
	response, err := getJSON(ctx, client, requestURL, token)
	if err != nil {
		if errors.Is(err, errNotFound) {
			return Release{}, fmt.Errorf("no release %s found for %s", versionOrLatest(version), repo)
		}
		return Release{}, fmt.Errorf("GitHub release lookup for %s: %w", repo, err)
	}
	defer closeResponse(response)
	var payload releaseResponse
	if err := json.NewDecoder(io.LimitReader(response.Body, maxDownloadSize)).Decode(&payload); err != nil {
		return Release{}, fmt.Errorf("GitHub release lookup for %s: invalid JSON: %w", repo, err)
	}
	if payload.Draft {
		// An authorized token can see draft releases; they are unpublished
		// work in progress and their assets are not downloadable anonymously.
		return Release{}, fmt.Errorf("no release %s found for %s", versionOrLatest(version), repo)
	}
	return toRelease(payload), nil
}

// releaseURL picks the endpoint for a release lookup; list is true when the
// pre-release-aware releases listing is required.
func releaseURL(apiBase, repo, version string, prerelease bool) (string, bool, error) {
	base := strings.TrimRight(apiBase, "/")
	if version != "" && !strings.EqualFold(version, "latest") {
		return base + "/repos/" + repo + "/releases/tags/" + url.PathEscape(version), false, nil
	}
	if prerelease {
		return base + "/repos/" + repo + "/releases?per_page=100", true, nil
	}
	return base + "/repos/" + repo + "/releases/latest", false, nil
}

// fetchReleaseList selects the newest listed release, which GitHub returns
// newest-created first and which includes pre-releases.
func fetchReleaseList(ctx context.Context, client HTTP, requestURL, repo, token string) (Release, error) {
	response, err := getJSON(ctx, client, requestURL, token)
	if err != nil {
		if errors.Is(err, errNotFound) {
			return Release{}, fmt.Errorf("no release found for %s", repo)
		}
		return Release{}, fmt.Errorf("GitHub release lookup for %s: %w", repo, err)
	}
	defer closeResponse(response)
	var payloads []releaseResponse
	if err := json.NewDecoder(io.LimitReader(response.Body, maxDownloadSize)).Decode(&payloads); err != nil {
		return Release{}, fmt.Errorf("GitHub release listing for %s: invalid JSON: %w", repo, err)
	}
	for _, payload := range payloads {
		if payload.TagName == "" || payload.Draft {
			continue
		}
		return toRelease(payload), nil
	}
	return Release{}, fmt.Errorf("no release found for %s", repo)
}

var errNotFound = errors.New("not found")

func versionOrLatest(version string) string {
	if version == "" || strings.EqualFold(version, "latest") {
		return "latest"
	}
	return version
}

func getJSON(ctx context.Context, client HTTP, requestURL, token string) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL, nil)
	if err != nil {
		return nil, fmt.Errorf("invalid GitHub release URL: %w", err)
	}
	request.Header.Set("Accept", "application/vnd.github+json")
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("GitHub API request failed: %w", err)
	}
	if response.StatusCode == http.StatusNotFound {
		closeResponse(response)
		return nil, errNotFound
	}
	if response.StatusCode != http.StatusOK {
		defer closeResponse(response)
		return nil, fmt.Errorf("GitHub API returned unexpected status %s", response.Status)
	}
	return response, nil
}

func toRelease(payload releaseResponse) Release {
	release := Release{TagName: payload.TagName}
	for _, asset := range payload.Assets {
		release.Assets = append(release.Assets, Asset{Name: asset.Name, DownloadURL: asset.BrowserDownloadURL})
	}
	return release
}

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
