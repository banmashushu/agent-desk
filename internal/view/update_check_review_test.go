package view

import (
	"encoding/json"
	"io"
	"net/http"
	"os/exec"
	"strings"
	"testing"

	"agent-desk/internal/buildinfo"
	"agent-desk/locales"
	"github.com/egoist/mygo/ui"
)

type review03Transport func(*http.Request) (*http.Response, error)

func (r review03Transport) RoundTrip(req *http.Request) (*http.Response, error) { return r(req) }

const official03 = "banmashushu/agent-desk"

func review03HTTP(t *testing.T, responses map[string][2]string, status int) *[]string {
	t.Helper()
	var urls []string
	original := http.DefaultClient
	http.DefaultClient = &http.Client{Transport: review03Transport(func(req *http.Request) (*http.Response, error) {
		urls = append(urls, req.URL.String())
		slug := strings.TrimSuffix(strings.TrimPrefix(req.URL.Path, "/repos/"), "/releases/latest")
		release, ok := responses[slug]
		if req.URL.Host != "api.github.com" || !ok {
			t.Fatalf("unexpected intercepted HTTP request: %v", req.URL)
		}
		body, err := json.Marshal(map[string]string{"tag_name": release[0], "html_url": release[1]})
		if err != nil {
			t.Fatal(err)
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(string(body)))}, nil
	})}
	t.Cleanup(func() { http.DefaultClient = original })
	return &urls
}

func review03Git(t *testing.T, dir string, args ...string) {
	t.Helper()
	base := []string{"-c", "core.hooksPath=/dev/null", "-c", "user.name=Review", "-c", "user.email=review@example.invalid", "-C", dir}
	if out, err := exec.Command("git", append(base, args...)...).CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
}

// pinInstalledVersion makes the app report version v for the test, so the
// fixtures' "installed v0.3.0, v0.4.0 published" stays true whatever
// version the checkout itself is at.
func pinInstalledVersion(t *testing.T, v string) {
	t.Helper()
	prev := buildinfo.Current().Version
	t.Cleanup(func() { buildinfo.SetAppVersion(prev) })
	buildinfo.SetAppVersion(v)
}

// review03Check clicks "Check for updates" in Settings, from dir, with
// v0.3.0 installed.
func review03Check(t *testing.T, dir string) (*settingsRig, *ui.Tester) {
	t.Helper()
	return review03CheckAs(t, dir, "0.3.0")
}

func review03CheckAs(t *testing.T, dir, installed string) (*settingsRig, *ui.Tester) {
	t.Helper()
	pinInstalledVersion(t, installed)
	t.Chdir(dir)
	r := newSettingsRig(t)
	r.m.OpenSettings()
	tt := ui.NewTester(r.m.Root, 1280, 2600)
	if err := tt.Click(locales.AboutCheckUpdates()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	return r, tt
}

func review03Repo(t *testing.T, origin string, tags ...string) string {
	t.Helper()
	dir := t.TempDir()
	review03Git(t, dir, "init", "--quiet")
	review03Git(t, dir, "commit", "--quiet", "--allow-empty", "--no-gpg-sign", "-m", "fixture")
	review03Git(t, dir, "remote", "add", "origin", origin)
	for _, tag := range tags {
		review03Git(t, dir, "tag", tag)
	}
	return dir
}

func TestReview03InstalledAppFindsItsRelease(t *testing.T) {
	t.Setenv("AGENT_DESK_RELEASE_REPO", "")
	wantURL := "https://github.com/" + official03 + "/releases/tag/v0.4.0"
	requests := review03HTTP(t, map[string][2]string{official03: {"v0.4.0", wantURL}}, 200)
	r, tt := review03Check(t, t.TempDir())
	t.Logf("HTTP calls=%v UI current=%t update=%t model=%+v", *requests, tt.HasText(locales.AboutUpToDate("v0.3.0")), tt.HasText(locales.AboutUpdateAvailable("v0.4.0", "v0.3.0")), r.m.updateCheck)
	if !r.m.updateCheck.hasUpdate || len(*requests) != 1 {
		t.Fatal("installed app missed v0.4.0")
	}
}

func TestReview03LaunchFromAnotherProjectChecksAgentDesk(t *testing.T) {
	t.Setenv("AGENT_DESK_RELEASE_REPO", "")
	dir := review03Repo(t, "https://github.com/example/payroll.git")
	requests := review03HTTP(t, map[string][2]string{
		official03:        {"v0.3.0", "https://github.com/" + official03 + "/releases/tag/v0.3.0"},
		"example/payroll": {"v9.1.0", "https://github.com/example/payroll/releases/tag/v9.1.0"},
	}, 200)
	r, tt := review03Check(t, dir)
	opened := ""
	r.m.openExternal = func(url string) error { opened = url; return nil }
	for _, label := range []string{"Open release", "打开发布页"} {
		if tt.HasText(label) {
			if err := tt.Click(label); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			break
		}
	}
	t.Logf("HTTP calls=%v UI offers payroll v9.1.0=%t Open release target=%q", *requests, tt.HasText(locales.AboutUpdateAvailable("v9.1.0", "v0.3.0")), opened)
	if r.m.updateCheck.hasUpdate || !tt.HasText(locales.AboutUpToDate("v0.3.0")) {
		t.Fatalf("other project's release presented as Agent Desk: %+v", r.m.updateCheck)
	}
}

func TestReview03ExplicitRepoErrorDoesNotUseDifferentProjectTags(t *testing.T) {
	t.Setenv("AGENT_DESK_RELEASE_REPO", official03)
	dir := review03Repo(t, "https://github.com/example/payroll.git", "v42.0.0")
	requests := review03HTTP(t, map[string][2]string{official03: {}}, 503)
	r, tt := review03Check(t, dir)
	t.Logf("HTTP calls=%v, status 503, UI labels v42.0.0 as update=%t, model=%+v", *requests, tt.HasText(locales.AboutUpdateAvailable("v42.0.0", "v0.3.0")), r.m.updateCheck)
	if r.m.updateCheck.err == "" || r.m.updateCheck.hasUpdate {
		t.Fatal("release service failure was hidden by unrelated local tags")
	}
}

func TestReview03EnterpriseRemoteKeepsProjectCoordinatesLocal(t *testing.T) {
	t.Setenv("AGENT_DESK_RELEASE_REPO", "")
	dir := review03Repo(t, "git@github.corp.example:finance/payroll.git")
	requests := review03HTTP(t, map[string][2]string{
		official03:        {"v0.3.0", "https://github.com/" + official03 + "/releases/tag/v0.3.0"},
		"finance/payroll": {"v10.0.0", "https://github.com/finance/payroll/releases/tag/v10.0.0"},
	}, 200)
	r, _ := review03Check(t, dir)
	t.Logf("HTTP calls=%v model=%+v", *requests, r.m.updateCheck)
	for _, req := range *requests {
		if strings.Contains(req, "/finance/payroll/") {
			t.Fatal("private-host repository name sent to api.github.com")
		}
	}
}

func TestReview03LatestTagDoesNotDisplayAnOlderInstalledVersion(t *testing.T) {
	t.Setenv("AGENT_DESK_RELEASE_REPO", official03)
	review03HTTP(t, map[string][2]string{official03: {"v0.2.0", "https://github.com/" + official03 + "/releases/tag/v0.2.0"}}, 200)
	r, tt := review03Check(t, t.TempDir())
	if tt.HasText(locales.AboutUpToDate("v0.2.0")) {
		t.Fatalf("Settings version is v0.3.0; status is %q, model=%+v", locales.AboutUpToDate("v0.2.0"), r.m.updateCheck)
	}
}

func TestReview03StablePackagedBuildUsesStableLocalTag(t *testing.T) {
	t.Setenv("AGENT_DESK_RELEASE_REPO", official03)
	dir := review03Repo(t, "https://github.com/"+official03+".git", "v0.4.0", "v0.4.0-rc.1")
	review03HTTP(t, map[string][2]string{official03: {}}, 404)
	r, _ := review03Check(t, dir)
	if !r.m.updateCheck.hasUpdate || r.m.updateCheck.latest != "v0.4.0" {
		t.Fatalf("stable v0.4.0 exists; About selected %+v", r.m.updateCheck)
	}
}

func TestReview03TagSearchSkipsNonnumericPrefixMatches(t *testing.T) {
	t.Setenv("AGENT_DESK_RELEASE_REPO", official03)
	dir := review03Repo(t, "https://github.com/"+official03+".git", "v0.4.0", "version-notes")
	review03HTTP(t, map[string][2]string{official03: {}}, 404)
	r, tt := review03Check(t, dir)
	if !r.m.updateCheck.hasUpdate || r.m.updateCheck.latest != "v0.4.0" {
		t.Fatalf("stable v0.4.0 exists; status=%q visible=%t model=%+v", locales.AboutUpToDate("version-notes"), tt.HasText(locales.AboutUpToDate("version-notes")), r.m.updateCheck)
	}
}
