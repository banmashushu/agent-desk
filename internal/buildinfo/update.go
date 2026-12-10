package buildinfo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

// DefaultReleaseRepo is the GitHub owner/repo checked for new releases unless
// AGENT_DESK_RELEASE_REPO names another one.
const DefaultReleaseRepo = "banmashushu/agent-desk"

// ReleaseRepoEnv names the environment variable that points the update check
// at another owner/repo on github.com, such as a fork's releases.
const ReleaseRepoEnv = "AGENT_DESK_RELEASE_REPO"

// errNoRelease says the repository has no published (non-prerelease) release.
var errNoRelease = errors.New("no published release")

// errRateLimited says api.github.com rejected the request due to rate limiting
// or access restrictions (HTTP 403 / 429), so the web redirect fallback applies.
var errRateLimited = errors.New("github api rate limited")

// ReleaseAsset describes one downloadable file attached to a GitHub Release.
type ReleaseAsset struct {
	Name string `json:"name"`
	URL  string `json:"browser_download_url"`
}

// UpdateResult summarizes an update check against GitHub Releases or tags.
type UpdateResult struct {
	Current    string
	Latest     string
	ReleaseURL string
	// ReleaseNotes are the body of the GitHub Release offered, for an
	// update found as a release; empty for a version found only as a tag.
	ReleaseNotes string
	// AssetName, AssetURL and ChecksumURL name this platform's download of
	// the GitHub Release offered and its SHA256SUMS.txt. Like ReleaseNotes,
	// they are set only when that release is the update offered: never for
	// a version found only as a tag, a prerelease filtered out of a stable
	// build's check, or no update.
	AssetName   string
	AssetURL    string
	ChecksumURL string
	HasUpdate   bool
}

// semver is a parsed MAJOR.MINOR.PATCH[-PRERELEASE][+BUILD] version.
type semver struct {
	core [3]int
	pre  []string
}

var semverRE = regexp.MustCompile(`^v?(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(?:-([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?(?:\+[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?$`)

// parseSemver parses raw, with or without a leading "v". Tags that are not
// versions, such as "version-notes", do not parse.
func parseSemver(raw string) (semver, bool) {
	m := semverRE.FindStringSubmatch(strings.TrimSpace(raw))
	if m == nil {
		return semver{}, false
	}
	var v semver
	for i := range 3 {
		n, err := strconv.Atoi(m[i+1])
		if err != nil {
			return semver{}, false
		}
		v.core[i] = n
	}
	if m[4] != "" {
		v.pre = strings.Split(m[4], ".")
	}
	return v, true
}

func (v semver) prerelease() bool { return len(v.pre) > 0 }

// compare orders versions by semantic-versioning precedence: a prerelease
// comes before its release.
func (v semver) compare(o semver) int {
	for i := range 3 {
		if v.core[i] != o.core[i] {
			if v.core[i] < o.core[i] {
				return -1
			}
			return 1
		}
	}
	switch {
	case len(v.pre) == 0 && len(o.pre) == 0:
		return 0
	case len(v.pre) == 0:
		return 1
	case len(o.pre) == 0:
		return -1
	}
	for i := 0; i < len(v.pre) && i < len(o.pre); i++ {
		if c := comparePreID(v.pre[i], o.pre[i]); c != 0 {
			return c
		}
	}
	switch {
	case len(v.pre) < len(o.pre):
		return -1
	case len(v.pre) > len(o.pre):
		return 1
	}
	return 0
}

func comparePreID(a, b string) int {
	na, errA := strconv.Atoi(a)
	nb, errB := strconv.Atoi(b)
	switch {
	case errA == nil && errB == nil:
		switch {
		case na < nb:
			return -1
		case na > nb:
			return 1
		}
		return 0
	case errA == nil:
		return -1 // numeric identifiers sort before alphanumeric ones
	case errB == nil:
		return 1
	}
	return strings.Compare(a, b)
}

// CompareVersions compares two semantic versions ("v0.3.0" vs "0.4.0-rc.1"),
// returning -1 if a < b, 0 if equal, and +1 if a > b. A prerelease sorts
// before its release; a string that is not a version sorts before every
// version.
func CompareVersions(a, b string) int {
	va, okA := parseSemver(a)
	vb, okB := parseSemver(b)
	switch {
	case !okA && !okB:
		return 0
	case !okA:
		return -1
	case !okB:
		return 1
	}
	return va.compare(vb)
}

// ParseGitHubRepo extracts "owner/repo" from a github.com remote: an HTTPS
// URL, an SSH URL (git@github.com:owner/repo.git or
// ssh://git@github.com/owner/repo.git), or a personal SSH alias whose name
// starts with "gh-" (git@gh-personal:owner/repo.git). Hosts that merely
// contain "github", such as GitHub Enterprise servers, are not github.com and
// are not parsed.
func ParseGitHubRepo(rawURL string) (string, bool) {
	u := strings.TrimSuffix(strings.TrimSpace(rawURL), "/")
	u = strings.TrimSuffix(u, ".git")
	var host, slug string
	switch {
	case strings.HasPrefix(u, "https://") || strings.HasPrefix(u, "ssh://"):
		parsed, err := url.Parse(u)
		if err != nil {
			return "", false
		}
		host, slug = parsed.Hostname(), strings.TrimPrefix(parsed.Path, "/")
	case strings.HasPrefix(u, "git@"):
		var ok bool
		host, slug, ok = strings.Cut(strings.TrimPrefix(u, "git@"), ":")
		if !ok {
			return "", false
		}
	default:
		return "", false
	}
	host = strings.ToLower(host)
	if host != "github.com" && !strings.HasPrefix(host, "gh-") {
		return "", false
	}
	if !validSlug(slug) {
		return "", false
	}
	return slug, true
}

var slugRE = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]*[A-Za-z0-9])?/[A-Za-z0-9._-]+$`)

func validSlug(slug string) bool { return slugRE.MatchString(slug) && !strings.Contains(slug, "..") }

// ReleaseRepo is the github.com owner/repo whose releases are Agent Desk's:
// AGENT_DESK_RELEASE_REPO when it names one, else DefaultReleaseRepo. The
// directory the app was started in plays no part: it is usually another
// project.
func ReleaseRepo() (string, error) {
	slug := strings.TrimSpace(os.Getenv(ReleaseRepoEnv))
	if slug == "" {
		return DefaultReleaseRepo, nil
	}
	if parsed, ok := ParseGitHubRepo(slug); ok {
		return parsed, nil
	}
	if !validSlug(slug) {
		return "", fmt.Errorf("%s=%q is not an owner/repo on github.com", ReleaseRepoEnv, slug)
	}
	return slug, nil
}

// CheckForUpdates checks Agent Desk's releases on GitHub (ReleaseRepo) for a
// version newer than currentVersion. When the repository has no published
// release yet, it looks at the release repository's version tags: those of
// repoDir when repoDir is a checkout of that very repository, else those on
// GitHub. Tags of any other project in repoDir are never read, and a release
// service failure is reported rather than hidden.
func CheckForUpdates(ctx context.Context, currentVersion, repoDir string) (UpdateResult, error) {
	curVersion := strings.TrimPrefix(strings.TrimSpace(currentVersion), "v")
	cur := "v" + curVersion
	curSemver, curOK := parseSemver(curVersion)
	slug, err := ReleaseRepo()
	if err != nil {
		return UpdateResult{}, err
	}
	includePre := curOK && curSemver.prerelease()
	rel, err := latestGitHubRelease(ctx, cur, slug)
	latest, releaseURL, notes, assets := rel.Tag, rel.Page, rel.Notes, rel.Assets
	if err == nil && !includePre {
		// GitHub's "latest" is the newest release not marked as a
		// prerelease. A release candidate published unmarked, by mistake
		// or before releases were marked, is still not for a stable
		// build: look for the stable versions instead.
		if v, _ := parseSemver(latest); v.prerelease() {
			err = errNoRelease
		}
	}
	if errors.Is(err, errNoRelease) {
		if repoDir != "" && checkoutOf(ctx, repoDir) == slug {
			latest, err = latestLocalTag(ctx, repoDir, includePre)
		} else {
			latest, err = latestGitHubTag(ctx, cur, slug, includePre)
		}
		// A version found as a tag has no release of its own: neither the
		// notes nor the downloads of the release passed over belong to it.
		releaseURL, notes, assets = "", "", nil
		if err == nil && latest != "" {
			releaseURL = "https://github.com/" + slug + "/releases/tag/" + url.PathEscape(latest)
		}
	}
	if err != nil {
		return UpdateResult{}, err
	}
	res := newResult(cur, latest, releaseURL)
	if res.HasUpdate {
		res.ReleaseNotes = strings.TrimSpace(notes)
		asset, checksumURL := selectPlatformAsset(assets, runtime.GOOS, runtime.GOARCH)
		if asset.URL != "" {
			res.AssetName, res.AssetURL, res.ChecksumURL = asset.Name, asset.URL, checksumURL
		}
	}
	return res, nil
}

// newResult reports latest as an update only when it is newer than cur; it
// never offers an older or equal version, and then names the version running.
func newResult(cur, latest, releaseURL string) UpdateResult {
	if latest == "" || CompareVersions(cur, latest) >= 0 {
		return UpdateResult{Current: cur, Latest: cur}
	}
	return UpdateResult{Current: cur, Latest: latest, ReleaseURL: releaseURL, HasUpdate: true}
}

// checkoutOf is the github.com owner/repo of dir's origin remote, if any.
func checkoutOf(ctx context.Context, dir string) string {
	out, err := exec.CommandContext(ctx, "git", "-C", dir, "remote", "get-url", "origin").Output()
	if err != nil {
		return ""
	}
	slug, _ := ParseGitHubRepo(string(out))
	return slug
}

// latestLocalTag is the highest version among dir's tags, skipping tags
// that are not versions and, unless includePre, prereleases.
func latestLocalTag(ctx context.Context, dir string, includePre bool) (string, error) {
	out, err := exec.CommandContext(ctx, "git", "-C", dir, "tag", "--list", "v*").Output()
	if err != nil {
		return "", fmt.Errorf("listing tags: %w", err)
	}
	return highestVersion(strings.Split(string(out), "\n"), includePre), nil
}

// highestVersion is the highest of tags that are versions with a "v".
func highestVersion(tags []string, includePre bool) string {
	best, bestTag := semver{}, ""
	for _, raw := range tags {
		tag := strings.TrimSpace(raw)
		if !strings.HasPrefix(tag, "v") {
			continue
		}
		v, ok := parseSemver(tag)
		if !ok || (v.prerelease() && !includePre) {
			continue
		}
		if bestTag == "" || v.compare(best) > 0 {
			best, bestTag = v, tag
		}
	}
	return bestTag
}

// maxTagPages bounds how many pages of tags the fallback reads; a tag list
// longer than that is reported, not taken as read.
const maxTagPages = 20

// tagsPerPage is the page size the fallback asks for, GitHub's largest.
const tagsPerPage = 100

func githubGet(ctx context.Context, cur, path string, into any) error {
	_, err := githubGetPage(ctx, cur, "https://api.github.com"+path, into)
	return err
}

// githubGetPage decodes one page of the GitHub API at rawURL and returns the
// URL of the next page from its Link header, if any.
func githubGetPage(ctx context.Context, cur, rawURL string, into any) (string, error) {
	c, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(c, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "agent-desk/"+strings.TrimPrefix(cur, "v"))
	if tok := githubAPIToken(); tok != "" && strings.EqualFold(req.URL.Host, "api.github.com") {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return "", errNoRelease
	}
	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests {
		return "", fmt.Errorf("%w: HTTP %d", errRateLimited, resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(into); err != nil {
		return "", err
	}
	return nextLink(resp.Header.Get("Link")), nil
}

// nextLink is the rel="next" URL of an RFC 8288 Link header.
func nextLink(header string) string {
	for _, part := range strings.Split(header, ",") {
		target, params, ok := strings.Cut(strings.TrimSpace(part), ";")
		if !ok || !strings.HasPrefix(target, "<") || !strings.HasSuffix(target, ">") {
			continue
		}
		for _, p := range strings.Split(params, ";") {
			k, v, _ := strings.Cut(strings.TrimSpace(p), "=")
			if strings.EqualFold(k, "rel") && slices.Contains(strings.Fields(strings.Trim(v, `"`)), "next") {
				return strings.TrimSuffix(strings.TrimPrefix(target, "<"), ">")
			}
		}
	}
	return ""
}

// githubRelease is what the update check reads of a published release.
type githubRelease struct {
	Tag    string
	Page   string
	Notes  string
	Assets []ReleaseAsset
}

// githubAPIToken returns an optional GitHub token from the environment to raise
// api.github.com's rate limit from 60 to 5000 requests/hour when available.
func githubAPIToken() string {
	for _, k := range []string{"GITHUB_TOKEN", "GH_TOKEN"} {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	return ""
}

// latestGitHubRelease is slug's latest published release: its tag, page,
// notes and attached files; errNoRelease when it has none.
// When api.github.com returns HTTP 403/429 (common on shared office/proxy IPs
// hitting the 60 req/hr unauthenticated cap), it falls back transparently to
// github.com's unthrottled /releases/latest 302 redirect and SHA256SUMS.txt.
func latestGitHubRelease(ctx context.Context, cur, slug string) (githubRelease, error) {
	var payload struct {
		TagName string         `json:"tag_name"`
		HTMLURL string         `json:"html_url"`
		Body    string         `json:"body"`
		Assets  []ReleaseAsset `json:"assets"`
	}
	err := githubGet(ctx, cur, "/repos/"+slug+"/releases/latest", &payload)
	if errors.Is(err, errRateLimited) {
		webRel, webErr := latestGitHubReleaseWeb(ctx, cur, slug)
		if webErr == nil || errors.Is(webErr, errNoRelease) {
			return webRel, webErr
		}
		return githubRelease{}, err
	}
	if err != nil {
		return githubRelease{}, err
	}
	tag := strings.TrimSpace(payload.TagName)
	if _, ok := parseSemver(tag); !ok {
		return githubRelease{}, fmt.Errorf("latest release tag %q is not a version", tag)
	}
	return githubRelease{Tag: tag, Page: payload.HTMLURL, Notes: payload.Body, Assets: payload.Assets}, nil
}

// latestGitHubReleaseWeb resolves the latest release via github.com's web
// redirect (https://github.com/<slug>/releases/latest -> /releases/tag/<tag>),
// which does not count against api.github.com's 60 req/hr IP quota, and reads
// SHA256SUMS.txt from the release download path to discover exact platform assets.
func latestGitHubReleaseWeb(ctx context.Context, cur, slug string) (githubRelease, error) {
	c, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	latestURL := "https://github.com/" + slug + "/releases/latest"
	req, err := http.NewRequestWithContext(c, http.MethodGet, latestURL, nil)
	if err != nil {
		return githubRelease{}, err
	}
	req.Header.Set("User-Agent", "agent-desk/"+strings.TrimPrefix(cur, "v"))
	client := &http.Client{
		Transport: http.DefaultClient.Transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return githubRelease{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return githubRelease{}, errNoRelease
	}
	if resp.StatusCode < 300 || resp.StatusCode >= 400 {
		return githubRelease{}, fmt.Errorf("web latest release HTTP %d", resp.StatusCode)
	}
	loc := strings.TrimSpace(resp.Header.Get("Location"))
	if loc == "" {
		return githubRelease{}, fmt.Errorf("web latest release missing Location header")
	}
	base, err := url.Parse(latestURL)
	if err != nil {
		return githubRelease{}, err
	}
	target, err := base.Parse(loc)
	if err != nil {
		return githubRelease{}, err
	}
	if target.Scheme != "https" || !strings.EqualFold(target.Host, "github.com") {
		return githubRelease{}, fmt.Errorf("web latest redirect leaves github.com: %s", target.Host)
	}
	// When a repository has no published releases, GitHub redirects /releases/latest -> /<slug>/releases.
	cleanPath := strings.TrimSuffix(target.Path, "/")
	if strings.EqualFold(cleanPath, "/"+slug+"/releases") {
		return githubRelease{}, errNoRelease
	}
	tagPrefix := "/" + slug + "/releases/tag/"
	if len(cleanPath) <= len(tagPrefix) || !strings.EqualFold(cleanPath[:len(tagPrefix)], tagPrefix) {
		return githubRelease{}, fmt.Errorf("unexpected web latest redirect path: %s", target.Path)
	}
	rawTag := cleanPath[len(tagPrefix):]
	if strings.Contains(rawTag, "/") {
		return githubRelease{}, fmt.Errorf("unexpected web latest tag path: %s", target.Path)
	}
	tag, err := url.PathUnescape(rawTag)
	if err != nil {
		return githubRelease{}, err
	}
	tag = strings.TrimSpace(tag)
	if _, ok := parseSemver(tag); !ok {
		return githubRelease{}, fmt.Errorf("latest release tag %q is not a version", tag)
	}
	pageURL := "https://github.com/" + slug + "/releases/tag/" + url.PathEscape(tag)
	assets := fetchWebReleaseAssetsFromChecksums(ctx, cur, slug, tag)
	return githubRelease{Tag: tag, Page: pageURL, Assets: assets}, nil
}

// fetchWebReleaseAssetsFromChecksums reads SHA256SUMS.txt from the release's
// direct download URL and builds ReleaseAsset entries for every listed file so
// in-app self-update and checksum verification work even when api.github.com is 403.
func fetchWebReleaseAssetsFromChecksums(ctx context.Context, cur, slug, tag string) []ReleaseAsset {
	c, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	dlBase := "https://github.com/" + slug + "/releases/download/" + url.PathEscape(tag) + "/"
	sumsURL := dlBase + "SHA256SUMS.txt"
	req, err := http.NewRequestWithContext(c, http.MethodGet, sumsURL, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("User-Agent", "agent-desk/"+strings.TrimPrefix(cur, "v"))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	var buf strings.Builder
	// Cap read to 64 KiB so a broken proxy page can never consume unbounded memory.
	const maxSumsBytes = 64 << 10
	tmp := make([]byte, 4096)
	for buf.Len() < maxSumsBytes {
		n, rerr := resp.Body.Read(tmp)
		if n > 0 {
			rem := maxSumsBytes - buf.Len()
			if n > rem {
				n = rem
			}
			buf.Write(tmp[:n])
		}
		if rerr != nil {
			break
		}
	}
	return parseChecksumAssets(buf.String(), dlBase, sumsURL)
}

var sha256HexRE = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)

func parseChecksumAssets(body, dlBase, sumsURL string) []ReleaseAsset {
	var assets []ReleaseAsset
	seen := map[string]bool{}
	for _, line := range strings.Split(body, "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) < 2 || !sha256HexRE.MatchString(fields[0]) {
			continue
		}
		name := strings.TrimPrefix(fields[1], "*")
		if name == "" || strings.ContainsAny(name, `/\`) || strings.Contains(name, "..") || seen[name] {
			continue
		}
		seen[name] = true
		assets = append(assets, ReleaseAsset{
			Name: name,
			URL:  dlBase + url.PathEscape(name),
		})
	}
	if len(assets) == 0 {
		return nil
	}
	assets = append(assets, ReleaseAsset{Name: "SHA256SUMS.txt", URL: sumsURL})
	return assets
}

// latestGitHubTag is the highest version tag of slug on GitHub, reading the
// tag list page by page: the API lists tags by name, not by version, so a
// stable version may follow pages of newer release candidates.
//
// Next pages are not fetched from the Link header as given. GitHub names
// them by repository ID (/repositories/<id>/tags) or by name
// (/repos/<owner>/<repo>/tags); a link of either form on api.github.com
// gives only its page number, and the page is asked of slug's own tag list.
// A next page that cannot be followed this way, or a list longer than
// maxTagPages, is an error: a scan left unfinished never says "up to date".
func latestGitHubTag(ctx context.Context, cur, slug string, includePre bool) (string, error) {
	var tags []string
	for page := 1; ; {
		var payload []struct {
			Name string `json:"name"`
		}
		link, err := githubGetPage(ctx, cur, tagsPageURL(slug, page), &payload)
		if err != nil {
			if errors.Is(err, errNoRelease) {
				return "", fmt.Errorf("%s: %w", slug, err)
			}
			return "", err
		}
		for _, t := range payload {
			tags = append(tags, t.Name)
		}
		if link == "" {
			break
		}
		next, err := nextTagsPage(link, slug, page)
		if err != nil {
			return "", fmt.Errorf("%s tags: %w", slug, err)
		}
		if next > maxTagPages {
			return "", fmt.Errorf("%s tags: more than %d pages; not all tags were read", slug, maxTagPages)
		}
		page = next
	}
	return highestVersion(tags, includePre), nil
}

// tagsPageURL is page n of slug's tag list.
func tagsPageURL(slug string, n int) string {
	u := "https://api.github.com/repos/" + slug + "/tags?per_page=" + strconv.Itoa(tagsPerPage)
	if n > 1 {
		u += "&page=" + strconv.Itoa(n)
	}
	return u
}

var repoIDTagsRE = regexp.MustCompile(`^/repositories/[1-9][0-9]*/tags$`)

// nextTagsPage is the page number a rel="next" link of slug's tag list
// points to, after page cur. The link must be on api.github.com and name a
// tag list, slug's by name or one by repository ID (the page is then asked
// of slug's list by name, so the ID itself is never followed), and move
// forward.
func nextTagsPage(link, slug string, cur int) (int, error) {
	u, err := url.Parse(link)
	if err != nil {
		return 0, fmt.Errorf("unreadable next page link")
	}
	if u.Scheme != "https" || !strings.EqualFold(u.Host, "api.github.com") {
		return 0, fmt.Errorf("next page link leaves api.github.com: %s", u.Host)
	}
	if !strings.EqualFold(u.Path, "/repos/"+slug+"/tags") && !repoIDTagsRE.MatchString(u.Path) {
		return 0, fmt.Errorf("next page link is not this repository's tag list: %s", u.Path)
	}
	q := u.Query()
	if pp := q.Get("per_page"); pp != "" && pp != strconv.Itoa(tagsPerPage) {
		return 0, fmt.Errorf("next page link changes the page size to %s", pp)
	}
	n, err := strconv.Atoi(q.Get("page"))
	if err != nil || n <= cur {
		return 0, fmt.Errorf("next page link does not move past page %d", cur)
	}
	if n != cur+1 {
		return 0, fmt.Errorf("next page link skips from page %d to %d", cur, n)
	}
	return n, nil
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
	goarch = strings.ToLower(strings.TrimSpace(goarch))
	if goarch == "" {
		return ReleaseAsset{}, checksumURL
	}
	switch goos {
	case "darwin":
		if a, ok := pick(func(n string) bool { return strings.Contains(n, "darwin-"+goarch) && strings.HasSuffix(n, ".zip") }); ok {
			return a, checksumURL
		}
	case "windows":
		if a, ok := pick(func(n string) bool {
			return strings.Contains(n, "setup") && strings.Contains(n, "windows-"+goarch) && strings.HasSuffix(n, ".exe")
		}); ok {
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
