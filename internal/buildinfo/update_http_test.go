package buildinfo

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

type fakeTransport func(*http.Request) (*http.Response, error)

func (f fakeTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// fakeGitHub answers api.github.com requests from handle; nothing leaves
// the process.
func fakeGitHub(t *testing.T, handle func(*http.Request) (int, string, http.Header)) *[]string {
	t.Helper()
	var calls []string
	prev := http.DefaultClient
	http.DefaultClient = &http.Client{Transport: fakeTransport(func(r *http.Request) (*http.Response, error) {
		calls = append(calls, r.URL.String())
		if r.URL.Host != "api.github.com" {
			return nil, fmt.Errorf("unexpected host %s", r.URL.Host)
		}
		status, body, h := handle(r)
		return &http.Response{StatusCode: status, Header: h, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	t.Cleanup(func() { http.DefaultClient = prev })
	return &calls
}

func TestNextLink(t *testing.T) {
	h := `<https://api.github.com/repos/a/b/tags?page=1>; rel="prev", <https://api.github.com/repos/a/b/tags?per_page=100&page=3>; rel="next", <https://api.github.com/repos/a/b/tags?page=9>; rel="last"`
	if got := nextLink(h); got != "https://api.github.com/repos/a/b/tags?per_page=100&page=3" {
		t.Fatalf("next=%q", got)
	}
	if got := nextLink(`<https://x/y>; rel="last"`); got != "" {
		t.Fatalf("no next: %q", got)
	}
}

// tagPages serves the default repository's tags: pages[i] is page i+1's
// body, and link(i+1) its Link header ("" for none).
func tagPages(t *testing.T, pages []string, link func(page int) string) *[]string {
	t.Helper()
	return fakeGitHub(t, func(r *http.Request) (int, string, http.Header) {
		switch r.URL.Path {
		case "/repos/" + DefaultReleaseRepo + "/releases/latest":
			return 404, `{}`, nil
		case "/repos/" + DefaultReleaseRepo + "/tags":
		default:
			t.Errorf("request outside the release repository: %s", r.URL)
			return 404, `{}`, nil
		}
		page := 1
		if p := r.URL.Query().Get("page"); p != "" {
			page, _ = strconv.Atoi(p)
		}
		if page < 1 || page > len(pages) {
			t.Errorf("page %d asked", page)
			return 400, `{}`, nil
		}
		h := http.Header{}
		if l := link(page); l != "" {
			h.Set("Link", l)
		}
		return 200, pages[page-1], h
	})
}

func rcPage(n int) string {
	var b strings.Builder
	b.WriteString("[")
	for i := range 100 {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, `{"name":"v0.9.0-rc.%d"}`, n*100+i)
	}
	b.WriteString("]")
	return b.String()
}

// Both forms GitHub uses for the next page, by name and by repository ID,
// are read, and asked of the release repository by name.
func TestTagFallbackFollowsNameAndIDLinks(t *testing.T) {
	t.Setenv(ReleaseRepoEnv, "")
	for name, base := range map[string]string{
		"name": "https://api.github.com/repos/" + DefaultReleaseRepo + "/tags",
		"id":   "https://api.github.com/repositories/1048576/tags",
	} {
		t.Run(name, func(t *testing.T) {
			pages := []string{rcPage(3), rcPage(2), rcPage(1), `[{"name":"v0.4.0"},{"name":"notes"}]`}
			calls := tagPages(t, pages, func(p int) string {
				if p == len(pages) {
					return ""
				}
				return fmt.Sprintf(`<%s?per_page=100&page=%d>; rel="next", <%s?per_page=100&page=%d>; rel="last"`, base, p+1, base, len(pages))
			})
			res, err := CheckForUpdates(context.Background(), "0.3.0", "")
			if err != nil || !res.HasUpdate || res.Latest != "v0.4.0" || len(*calls) != 5 {
				t.Fatalf("res=%+v err=%v calls=%v", res, err, *calls)
			}
		})
	}
}

// A next page that cannot be followed safely, or a list longer than the
// pages read, fails the check: it is never "up to date".
func TestTagFallbackUnfinishedScanIsAnError(t *testing.T) {
	t.Setenv(ReleaseRepoEnv, "")
	same := "https://api.github.com/repos/" + DefaultReleaseRepo + "/tags"
	for name, link := range map[string]string{
		"other host":       `<https://api.example.com/repos/` + DefaultReleaseRepo + `/tags?page=2>; rel="next"`,
		"http":             `<http://api.github.com/repos/` + DefaultReleaseRepo + `/tags?page=2>; rel="next"`,
		"other repository": `<https://api.github.com/repos/other/project/tags?per_page=100&page=2>; rel="next"`,
		"other endpoint":   `<https://api.github.com/repositories/1048576/releases?page=2>; rel="next"`,
		"same page again":  `<` + same + `?per_page=100&page=1>; rel="next"`,
		"no page":          `<` + same + `?per_page=100>; rel="next"`,
		"skips pages":      `<` + same + `?per_page=100&page=5>; rel="next"`,
		"other page size":  `<` + same + `?per_page=1&page=2>; rel="next"`,
	} {
		t.Run(name, func(t *testing.T) {
			calls := tagPages(t, []string{`[{"name":"v0.3.0"}]`}, func(int) string { return link })
			res, err := CheckForUpdates(context.Background(), "0.3.0", "")
			if err == nil || len(*calls) != 2 {
				t.Fatalf("res=%+v err=%v calls=%v", res, err, *calls)
			}
		})
	}
	t.Run("more pages than read", func(t *testing.T) {
		pages := make([]string, maxTagPages)
		for i := range pages {
			pages[i] = rcPage(i)
		}
		tagPages(t, pages, func(p int) string {
			return fmt.Sprintf(`<%s?per_page=100&page=%d>; rel="next"`, same, p+1)
		})
		res, err := CheckForUpdates(context.Background(), "0.3.0", "")
		if err == nil || !strings.Contains(err.Error(), "not all tags were read") {
			t.Fatalf("res=%+v err=%v", res, err)
		}
	})
}

func TestUnmarkedReleaseCandidateLatest(t *testing.T) {
	t.Setenv(ReleaseRepoEnv, "")
	fakeGitHub(t, func(r *http.Request) (int, string, http.Header) {
		if strings.HasSuffix(r.URL.Path, "/releases/latest") {
			return 200, `{"tag_name":"v0.4.0-rc.1","html_url":"https://github.com/x/releases/tag/v0.4.0-rc.1","prerelease":false}`, nil
		}
		return 200, `[{"name":"v0.4.0-rc.1"},{"name":"v0.3.1"}]`, nil
	})
	// A stable build skips it and takes the highest stable tag instead.
	if res, err := CheckForUpdates(context.Background(), "0.3.0", ""); err != nil || res.Latest != "v0.3.1" || !res.HasUpdate {
		t.Fatalf("stable: %+v %v", res, err)
	}
	// A prerelease build is still offered the newer release candidate.
	if res, err := CheckForUpdates(context.Background(), "0.4.0-beta.1", ""); err != nil || res.Latest != "v0.4.0-rc.1" || !res.HasUpdate {
		t.Fatalf("prerelease: %+v %v", res, err)
	}
	// And a release candidate build is offered the stable release.
	fakeGitHub(t, func(r *http.Request) (int, string, http.Header) {
		return 200, `{"tag_name":"v0.4.0","html_url":"u"}`, nil
	})
	if res, err := CheckForUpdates(context.Background(), "0.4.0-rc.1", ""); err != nil || res.Latest != "v0.4.0" || !res.HasUpdate {
		t.Fatalf("rc to stable: %+v %v", res, err)
	}
}

func TestReleaseNotesOnlyForTheReleaseOffered(t *testing.T) {
	t.Setenv(ReleaseRepoEnv, "")
	body := `{"tag_name":"v0.4.0","html_url":"u","body":"  notes for 0.4.0  "}`
	fakeGitHub(t, func(r *http.Request) (int, string, http.Header) {
		if strings.HasSuffix(r.URL.Path, "/releases/latest") {
			return 200, body, nil
		}
		return 200, `[{"name":"v0.5.0"}]`, nil
	})
	if res, _ := CheckForUpdates(context.Background(), "0.3.0", ""); res.ReleaseNotes != "notes for 0.4.0" {
		t.Fatalf("update: %+v", res)
	}
	if res, _ := CheckForUpdates(context.Background(), "0.4.0", ""); res.ReleaseNotes != "" || res.HasUpdate {
		t.Fatalf("up to date: %+v", res)
	}
	// An unmarked RC skipped by a stable build lends its notes to nothing.
	body = `{"tag_name":"v0.5.0-rc.1","html_url":"u","body":"rc notes"}`
	if res, _ := CheckForUpdates(context.Background(), "0.3.0", ""); res.Latest != "v0.5.0" || res.ReleaseNotes != "" {
		t.Fatalf("tag fallback: %+v", res)
	}
}

// releaseWithAssets is a GitHub release payload for tag with this
// platform's download and SHA256SUMS.txt attached.
func releaseWithAssets(tag string) string {
	asset := "agent-desk-" + strings.TrimPrefix(tag, "v") + "-" + runtime.GOOS + "-" + runtime.GOARCH
	switch runtime.GOOS {
	case "windows":
		asset = "agent-desk-setup-" + strings.TrimPrefix(tag, "v") + "-windows-" + runtime.GOARCH + ".exe"
	case "linux":
		asset += ".tar.gz"
	default:
		asset += ".zip"
	}
	return `{"tag_name":"` + tag + `","html_url":"https://github.com/x/releases/tag/` + tag + `","body":"notes",` +
		`"assets":[{"name":"` + asset + `","browser_download_url":"https://dl.example.invalid/` + tag + `/` + asset + `"},` +
		`{"name":"SHA256SUMS.txt","browser_download_url":"https://dl.example.invalid/` + tag + `/SHA256SUMS.txt"}]}`
}

// The downloads, like the notes, belong only to the release offered: never
// to a version found as a tag, a release candidate a stable build passes
// over, or a release that is not newer.
func TestReleaseAssetsOnlyForTheReleaseOffered(t *testing.T) {
	t.Setenv(ReleaseRepoEnv, "")
	body := releaseWithAssets("v0.4.0")
	fakeGitHub(t, func(r *http.Request) (int, string, http.Header) {
		if strings.HasSuffix(r.URL.Path, "/releases/latest") {
			return 200, body, nil
		}
		return 200, `[{"name":"v0.5.0"},{"name":"v0.5.0-rc.1"}]`, nil
	})
	res, err := CheckForUpdates(context.Background(), "0.3.0", "")
	if err != nil || !res.HasUpdate || res.Latest != "v0.4.0" ||
		!strings.Contains(res.AssetURL, "/v0.4.0/") || res.AssetName == "" ||
		res.ChecksumURL != "https://dl.example.invalid/v0.4.0/SHA256SUMS.txt" {
		t.Fatalf("offered release lacks its download: %+v %v", res, err)
	}
	if res, _ := CheckForUpdates(context.Background(), "0.4.0", ""); res.HasUpdate || res.AssetURL != "" || res.AssetName != "" || res.ChecksumURL != "" {
		t.Fatalf("no update yet a download: %+v", res)
	}
	// An unmarked RC skipped by a stable build: v0.5.0 is found only as a
	// tag and has no release, so nothing is offered for download.
	body = releaseWithAssets("v0.5.0-rc.1")
	res, err = CheckForUpdates(context.Background(), "0.3.0", "")
	if err != nil || res.Latest != "v0.5.0" || res.AssetURL != "" || res.AssetName != "" || res.ChecksumURL != "" {
		t.Fatalf("filtered RC lends its download: %+v %v", res, err)
	}
	// A prerelease build is offered that RC's own download.
	res, err = CheckForUpdates(context.Background(), "0.5.0-beta.1", "")
	if err != nil || res.Latest != "v0.5.0-rc.1" || !strings.Contains(res.AssetURL, "/v0.5.0-rc.1/") {
		t.Fatalf("prerelease build: %+v %v", res, err)
	}
}

// With no release at all, the version found as a tag has no download.
func TestTagOnlyUpdateHasNoAssets(t *testing.T) {
	t.Setenv(ReleaseRepoEnv, "")
	tagPages(t, []string{`[{"name":"v0.4.0"}]`}, func(int) string { return "" })
	res, err := CheckForUpdates(context.Background(), "0.3.0", "")
	if err != nil || !res.HasUpdate || res.Latest != "v0.4.0" || res.AssetURL != "" || res.ChecksumURL != "" || res.ReleaseNotes != "" {
		t.Fatalf("tag-only: %+v %v", res, err)
	}
}

// fakeGitHubAll intercepts both api.github.com and github.com without touching the network.
func fakeGitHubAll(t *testing.T, handle func(*http.Request) (int, string, http.Header)) *[]string {
	t.Helper()
	var calls []string
	prev := http.DefaultClient
	http.DefaultClient = &http.Client{Transport: fakeTransport(func(r *http.Request) (*http.Response, error) {
		calls = append(calls, r.URL.String())
		status, body, h := handle(r)
		if h == nil {
			h = http.Header{}
		}
		return &http.Response{StatusCode: status, Header: h, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})}
	t.Cleanup(func() { http.DefaultClient = prev })
	return &calls
}

func TestRateLimitedAPIFallsBackToWebRedirectAndChecksums(t *testing.T) {
	t.Setenv(ReleaseRepoEnv, "")
	t.Setenv("GITHUB_TOKEN", "")
	t.Setenv("GH_TOKEN", "")

	for _, code := range []int{http.StatusForbidden, http.StatusTooManyRequests} {
		t.Run(fmt.Sprintf("HTTP_%d", code), func(t *testing.T) {
			tag := "v0.7.18"
			asset := "agent-desk-0.7.18-" + runtime.GOOS + "-" + runtime.GOARCH
			switch runtime.GOOS {
			case "windows":
				asset = "agent-desk-setup-0.7.18-windows-" + runtime.GOARCH + ".exe"
			case "linux":
				asset += ".tar.gz"
			default:
				asset += ".zip"
			}
			fakeHash := strings.Repeat("a", 64)
			sumsBody := fakeHash + "  " + asset + "\n" + fakeHash + "  agent-desk-0.7.18-darwin-arm64.dmg\n"

			fakeGitHubAll(t, func(r *http.Request) (int, string, http.Header) {
				switch {
				case r.URL.Host == "api.github.com" && r.URL.Path == "/repos/"+DefaultReleaseRepo+"/releases/latest":
					return code, `{"message":"API rate limit exceeded"}`, nil
				case r.URL.Host == "github.com" && r.URL.Path == "/"+DefaultReleaseRepo+"/releases/latest":
					h := http.Header{}
					h.Set("Location", "https://github.com/"+DefaultReleaseRepo+"/releases/tag/"+tag)
					return http.StatusFound, "", h
				case r.URL.Host == "github.com" && r.URL.Path == "/"+DefaultReleaseRepo+"/releases/download/"+tag+"/SHA256SUMS.txt":
					return http.StatusOK, sumsBody, nil
				default:
					t.Errorf("unexpected request: %s", r.URL)
					return http.StatusNotFound, "", nil
				}
			})

			res, err := CheckForUpdates(context.Background(), "0.7.17", "")
			if err != nil {
				t.Fatalf("CheckForUpdates failed under API %d: %v", code, err)
			}
			wantAssetURL := "https://github.com/" + DefaultReleaseRepo + "/releases/download/" + tag + "/" + asset
			wantSumsURL := "https://github.com/" + DefaultReleaseRepo + "/releases/download/" + tag + "/SHA256SUMS.txt"
			if !res.HasUpdate || res.Latest != tag || res.AssetName != asset || res.AssetURL != wantAssetURL || res.ChecksumURL != wantSumsURL {
				t.Fatalf("unexpected fallback result: %+v", res)
			}
			if res.ReleaseURL != "https://github.com/"+DefaultReleaseRepo+"/releases/tag/"+tag {
				t.Fatalf("ReleaseURL = %q", res.ReleaseURL)
			}
		})
	}
}

func TestRateLimitedWebFallbackHandlesMissingChecksumsAndRejectsForeignHost(t *testing.T) {
	t.Setenv(ReleaseRepoEnv, "")
	t.Setenv("GITHUB_TOKEN", "secret-token-123")
	t.Setenv("GH_TOKEN", "")

	var sawAuthOnAPI, sawAuthOnWeb bool
	fakeGitHubAll(t, func(r *http.Request) (int, string, http.Header) {
		if r.URL.Host == "api.github.com" {
			sawAuthOnAPI = r.Header.Get("Authorization") == "Bearer secret-token-123"
			return http.StatusForbidden, `{"message":"rate limited"}`, nil
		}
		if r.Header.Get("Authorization") != "" {
			sawAuthOnWeb = true
		}
		if r.URL.Path == "/"+DefaultReleaseRepo+"/releases/latest" {
			h := http.Header{}
			h.Set("Location", "https://github.com/"+DefaultReleaseRepo+"/releases/tag/v0.7.18")
			return http.StatusFound, "", h
		}
		return http.StatusNotFound, "", nil
	})

	res, err := CheckForUpdates(context.Background(), "0.7.17", "")
	if err != nil || !res.HasUpdate || res.Latest != "v0.7.18" || res.AssetURL != "" {
		t.Fatalf("missing checksums fallback: res=%+v err=%v", res, err)
	}
	if !sawAuthOnAPI {
		t.Fatalf("expected GITHUB_TOKEN Authorization header on api.github.com")
	}
	if sawAuthOnWeb {
		t.Fatalf("GITHUB_TOKEN must NEVER be sent to github.com web fallback")
	}

	// Foreign redirect host must be rejected and surface the original API error.
	fakeGitHubAll(t, func(r *http.Request) (int, string, http.Header) {
		if r.URL.Host == "api.github.com" {
			return http.StatusForbidden, `{"message":"rate limited"}`, nil
		}
		h := http.Header{}
		h.Set("Location", "https://evil.example/releases/tag/v9.9.9")
		return http.StatusFound, "", h
	})
	if _, err := CheckForUpdates(context.Background(), "0.7.17", ""); err == nil {
		t.Fatalf("expected error when web redirect leaves github.com")
	}
}
