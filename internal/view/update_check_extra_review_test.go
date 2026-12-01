package view

import (
	"io"
	"net/http"
	"os"
	"strings"
	"testing"

	"agent-desk/internal/buildinfo"
	"agent-desk/locales"
	"github.com/egoist/mygo/ui"
)

func TestReview03ChangelogEscapeKeepsSettings(t *testing.T) {
	previous := buildinfo.Changelog()
	t.Cleanup(func() { buildinfo.SetChangelog(previous) })
	buildinfo.SetChangelog("# Changelog\n\n## v0.3.0")
	r := newSettingsRig(t)
	r.m.OpenSettings()
	tt := ui.NewTester(r.m.Root, 1280, 2600)
	if err := tt.Click(locales.AboutChangelog()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !r.m.changelogOpen {
		t.Fatal("changelog did not open")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	t.Logf("after Escape: settings=%t changelog=%t", r.m.settingsOpen, r.m.changelogOpen)
	if !r.m.settingsOpen || r.m.changelogOpen {
		t.Fatal("expected one Escape to dismiss just the open changelog")
	}
}

func TestReview03ReleaseLinkLocalized(t *testing.T) {
	t.Setenv("AGENT_DESK_RELEASE_REPO", official03)
	want := "https://github.com/" + official03 + "/releases/tag/v0.4.0"
	review03HTTP(t, map[string][2]string{official03: {"v0.4.0", want}}, 200)
	r, tt := review03Check(t, t.TempDir())
	opened := ""
	r.m.openExternal = func(url string) error { opened = url; return nil }
	label := "Open release"
	if os.Getenv("MYGO_LOCALE") == "zh-Hans" {
		label = "打开发布页"
	}
	if !tt.HasText(label) {
		t.Fatalf("missing label %q", label)
	}
	if err := tt.Click(label); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	t.Logf("clicked %q; external URL %s", label, opened)
	if opened != want {
		t.Fatalf("opened %q; want %q", opened, want)
	}
}

func TestReview03PrereleaseCanUpgradeToStable(t *testing.T) {
	t.Setenv("AGENT_DESK_RELEASE_REPO", official03)
	cur := buildinfo.Current().Version
	t.Cleanup(func() { buildinfo.SetAppVersion(cur) })
	buildinfo.SetAppVersion("0.4.0-rc.1")
	review03HTTP(t, map[string][2]string{official03: {"v0.4.0", "https://github.com/" + official03 + "/releases/tag/v0.4.0"}}, 200)
	r, tt := review03Check(t, t.TempDir())
	if !r.m.updateCheck.hasUpdate {
		t.Fatalf("running rc.1; stable v0.4.0 published; green status=%t model=%+v", tt.HasText(locales.AboutUpToDate("v0.4.0")), r.m.updateCheck)
	}
}

func TestReview03InstalledAppDetectsTagOnlyRelease(t *testing.T) {
	t.Setenv("AGENT_DESK_RELEASE_REPO", official03)
	var calls []string
	original := http.DefaultClient
	http.DefaultClient = &http.Client{Transport: review03Transport(func(req *http.Request) (*http.Response, error) {
		calls = append(calls, req.URL.EscapedPath())
		status, body := 404, "{}"
		if strings.HasSuffix(req.URL.Path, "/tags") {
			status, body = 200, `[{"name":"v0.4.0"}]`
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	t.Cleanup(func() { http.DefaultClient = original })
	r, tt := review03Check(t, t.TempDir())
	if !r.m.updateCheck.hasUpdate {
		t.Fatalf("tag v0.4.0 is published without a Releases record; requests=%v HTTP 404 error visible=%t model=%+v", calls, tt.HasText(locales.AboutUpdateFailed("HTTP 404")), r.m.updateCheck)
	}
}
