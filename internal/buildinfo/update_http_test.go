package buildinfo

import (
	"context"
	"fmt"
	"io"
	"net/http"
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

func TestTagFallbackPagesAndStaysInRepo(t *testing.T) {
	t.Setenv(ReleaseRepoEnv, "")
	calls := fakeGitHub(t, func(r *http.Request) (int, string, http.Header) {
		if strings.HasSuffix(r.URL.Path, "/releases/latest") {
			return 404, `{}`, nil
		}
		h := http.Header{}
		switch r.URL.Query().Get("page") {
		case "":
			h.Set("Link", `<https://api.github.com/repos/`+DefaultReleaseRepo+`/tags?per_page=100&page=2>; rel="next"`)
			return 200, `[{"name":"v0.9.0-rc.1"},{"name":"notes"}]`, h
		case "2":
			// A next link out of the repository's tag list is not followed.
			h.Set("Link", `<https://api.github.com/repos/other/project/tags?page=3>; rel="next"`)
			return 200, `[{"name":"v0.4.0"}]`, h
		}
		return 200, `[{"name":"v99.0.0"}]`, nil
	})
	res, err := CheckForUpdates(context.Background(), "0.3.0", "")
	if err != nil || !res.HasUpdate || res.Latest != "v0.4.0" {
		t.Fatalf("res=%+v err=%v calls=%v", res, err, *calls)
	}
	if len(*calls) != 3 {
		t.Fatalf("calls=%v", *calls)
	}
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
