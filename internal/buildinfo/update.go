package buildinfo

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// DefaultReleaseRepo is the GitHub owner/repo checked for new releases when
// neither AGENT_DESK_RELEASE_REPO nor a local GitHub remote overrides it.
const DefaultReleaseRepo = "banmashushu/agent-desk"

// ReleaseAsset describes one downloadable file attached to a GitHub Release.
type ReleaseAsset struct {
	Name string `json:"name"`
	URL  string `json:"browser_download_url"`
}

// UpdateResult summarizes an update check against GitHub Releases or local git tags.
type UpdateResult struct {
	Current      string
	Latest       string
	ReleaseURL   string
	ReleaseNotes string
	AssetName    string
	AssetURL     string
	ChecksumURL  string
	HasUpdate    bool
}

// CompareVersions compares two semantic versions ("v0.3.0" vs "0.2.1"),
// returning -1 if a < b, 0 if equal, and +1 if a > b.
func CompareVersions(a, b string) int {
	pa, pb := parseSemver(a), parseSemver(b)
	for i := range 3 {
		if pa[i] < pb[i] {
			return -1
		}
		if pa[i] > pb[i] {
			return 1
		}
	}
	return 0
}

func parseSemver(raw string) [3]int {
	s := strings.TrimSpace(strings.TrimPrefix(raw, "v"))
	if idx := strings.IndexAny(s, "-+"); idx >= 0 {
		s = s[:idx]
	}
	parts := strings.Split(s, ".")
	var out [3]int
	for i := 0; i < len(parts) && i < 3; i++ {
		n, _ := strconv.Atoi(parts[i])
		out[i] = n
	}
	return out
}

// ParseGitHubRepo extracts "owner/repo" from a GitHub HTTPS URL, standard SSH
// URL (git@github.com:owner/repo.git), or personal SSH host alias such as
// git@gh-personal:owner/repo.git.
func ParseGitHubRepo(rawURL string) (string, bool) {
	u := strings.TrimSpace(rawURL)
	u = strings.TrimSuffix(u, ".git")
	switch {
	case strings.HasPrefix(u, "https://github.com/"):
		slug := strings.TrimPrefix(u, "https://github.com/")
		if strings.Count(slug, "/") == 1 {
			return slug, true
		}
	case strings.HasPrefix(u, "git@"):
		host, slug, ok := strings.Cut(strings.TrimPrefix(u, "git@"), ":")
		if !ok {
			return "", false
		}
		lowerHost := strings.ToLower(host)
		if (lowerHost == "github.com" || strings.Contains(lowerHost, "github") || strings.HasPrefix(lowerHost, "gh-")) && strings.Count(slug, "/") == 1 {
			return slug, true
		}
	}
	return "", false
}

// CheckForUpdates checks for a newer release via GitHub Releases (using
// AGENT_DESK_RELEASE_REPO, the repository's origin remote, or DefaultReleaseRepo),
// falling back to local git v* tags if the GitHub release is not published yet
// or unreachable from a local checkout.
func CheckForUpdates(ctx context.Context, currentVersion, repoDir string) (UpdateResult, error) {
	cur := "v" + strings.TrimPrefix(strings.TrimSpace(currentVersion), "v")
	slug := strings.TrimSpace(os.Getenv("AGENT_DESK_RELEASE_REPO"))
	if slug == "" && repoDir != "" {
		if out, err := exec.CommandContext(ctx, "git", "-C", repoDir, "remote", "get-url", "origin").Output(); err == nil {
			if parsed, ok := ParseGitHubRepo(string(out)); ok {
				slug = parsed
			}
		}
	}
	if slug == "" {
		slug = DefaultReleaseRepo
	}
	var ghErr error
	if slug != "" {
		res, err := checkGitHubRelease(ctx, cur, slug)
		if err == nil {
			return res, nil
		}
		ghErr = err
	}
	if repoDir != "" {
		if out, err := exec.CommandContext(ctx, "git", "-C", repoDir, "tag", "--list", "v*", "--sort=-v:refname").Output(); err == nil {
			for _, line := range strings.Split(string(out), "\n") {
				tag := strings.TrimSpace(line)
				if tag != "" {
					return UpdateResult{
						Current:   cur,
						Latest:    tag,
						HasUpdate: CompareVersions(cur, tag) < 0,
					}, nil
				}
			}
		}
	}
	if ghErr != nil {
		return UpdateResult{}, ghErr
	}
	return UpdateResult{Current: cur, Latest: cur, HasUpdate: false}, nil
}

func checkGitHubRelease(ctx context.Context, cur, slug string) (UpdateResult, error) {
	c, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(c, http.MethodGet, "https://api.github.com/repos/"+slug+"/releases/latest", nil)
	if err != nil {
		return UpdateResult{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "agent-desk/"+strings.TrimPrefix(cur, "v"))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return UpdateResult{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return UpdateResult{}, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var payload struct {
		TagName string         `json:"tag_name"`
		HTMLURL string         `json:"html_url"`
		Body    string         `json:"body"`
		Assets  []ReleaseAsset `json:"assets"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return UpdateResult{}, err
	}
	latest := strings.TrimSpace(payload.TagName)
	if latest == "" {
		latest = cur
	}
	asset, checksumURL := selectPlatformAsset(payload.Assets, runtime.GOOS, runtime.GOARCH)
	return UpdateResult{
		Current:      cur,
		Latest:       latest,
		ReleaseURL:   payload.HTMLURL,
		ReleaseNotes: strings.TrimSpace(payload.Body),
		AssetName:    asset.Name,
		AssetURL:     asset.URL,
		ChecksumURL:  checksumURL,
		HasUpdate:    CompareVersions(cur, latest) < 0,
	}, nil
}

// selectPlatformAsset picks the best self-update archive/installer for goos/goarch
// along with SHA256SUMS.txt if attached to the release.
func selectPlatformAsset(assets []ReleaseAsset, goos, goarch string) (best ReleaseAsset, checksumURL string) {
	for _, a := range assets {
		if strings.EqualFold(a.Name, "SHA256SUMS.txt") {
			checksumURL = a.URL
		}
	}
	pick := func(match func(lower string) bool) (ReleaseAsset, bool) {
		for _, a := range assets {
			if match(strings.ToLower(a.Name)) {
				return a, true
			}
		}
		return ReleaseAsset{}, false
	}
	switch goos {
	case "darwin":
		if a, ok := pick(func(n string) bool { return strings.Contains(n, "darwin-"+goarch) && strings.HasSuffix(n, ".zip") }); ok {
			return a, checksumURL
		}
		if a, ok := pick(func(n string) bool { return strings.Contains(n, "darwin") && strings.HasSuffix(n, ".zip") }); ok {
			return a, checksumURL
		}
	case "windows":
		if a, ok := pick(func(n string) bool { return strings.Contains(n, "setup") && strings.HasSuffix(n, ".exe") }); ok {
			return a, checksumURL
		}
		if a, ok := pick(func(n string) bool { return strings.Contains(n, "windows-"+goarch) && strings.HasSuffix(n, ".zip") }); ok {
			return a, checksumURL
		}
	case "linux":
		if a, ok := pick(func(n string) bool { return strings.Contains(n, "linux-"+goarch) && strings.HasSuffix(n, ".tar.gz") }); ok {
			return a, checksumURL
		}
	}
	return ReleaseAsset{}, checksumURL
}
