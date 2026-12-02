package view

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"agent-desk/locales"
	"github.com/egoist/mygo/ui"
)

// startupHTTP serves api.github.com from handle; nothing leaves the process.
func startupHTTP(t *testing.T, handle func(*http.Request) (int, string)) *[]string {
	t.Helper()
	var calls []string
	prev := http.DefaultClient
	http.DefaultClient = &http.Client{Transport: review03Transport(func(r *http.Request) (*http.Response, error) {
		calls = append(calls, r.URL.RequestURI())
		if r.URL.Host != "api.github.com" {
			t.Fatalf("unexpected host %s", r.URL.Host)
		}
		status, body := handle(r)
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	t.Cleanup(func() { http.DefaultClient = prev })
	return &calls
}

// startupRig parks the 3-second timer and background jobs so the test runs
// them when it chooses, as the window's timer and worker would.
type startupRig struct {
	*settingsRig
	timer func()
	jobs  []func()
	tt    *ui.Tester
}

func newStartupRig(t *testing.T, dir string) *startupRig {
	t.Helper()
	pinInstalledVersion(t, "0.3.0")
	t.Chdir(dir)
	r := &startupRig{settingsRig: newSettingsRig(t)}
	r.m.after = func(d time.Duration, f func()) {
		if d != 3*time.Second {
			t.Fatalf("startup check scheduled after %v", d)
		}
		r.timer = f
	}
	r.m.background = func(f func()) { r.jobs = append(r.jobs, f) }
	r.tt = ui.NewTester(r.m.Root, 1280, 2600)
	return r
}

func (r *startupRig) runJobs() {
	jobs := r.jobs
	r.jobs = nil
	for _, f := range jobs {
		f()
	}
	r.tt.Frame()
}

const releaseOK = `{"tag_name":"v0.4.0","html_url":"https://github.com/banmashushu/agent-desk/releases/tag/v0.4.0","body":"### Highlights\n- Startup check notes"}`

// Launched from another project, the quiet startup check asks Agent Desk's
// release repository, lights the sidebar pill, and Settings shows the notes.
func TestStartupCheckUsesAppReleaseAndShowsNotes(t *testing.T) {
	t.Setenv("AGENT_DESK_RELEASE_REPO", "")
	dir := review03Repo(t, "https://github.com/example/payroll.git", "v42.0.0")
	calls := startupHTTP(t, func(r *http.Request) (int, string) {
		if r.URL.Path == "/repos/banmashushu/agent-desk/releases/latest" {
			return 200, releaseOK
		}
		return 404, `{}`
	})
	r := newStartupRig(t, dir)
	r.m.ScheduleAutoUpdateCheck()
	r.m.ScheduleAutoUpdateCheck() // a second window does not schedule another
	if r.timer == nil {
		t.Fatal("no startup check scheduled")
	}
	r.timer()
	r.runJobs()
	if len(*calls) != 1 || !strings.Contains((*calls)[0], "/repos/banmashushu/agent-desk/") {
		t.Fatalf("calls=%v", *calls)
	}
	if !r.tt.HasText("↑ v0.4.0") {
		t.Fatalf("sidebar pill missing: %q", r.tt.Texts())
	}
	r.m.OpenSettings()
	r.tt.Frame()
	if !r.tt.HasText(locales.AboutUpdateAvailable("v0.4.0", "v0.3.0")) || !r.tt.HasText("Startup check notes") {
		t.Fatalf("settings lacks the update or its notes: %+v", r.m.updateCheck)
	}
}

// A stable build is not lit up at launch by a release candidate published
// without the prerelease mark, and the quiet check shows nothing.
func TestStartupCheckStableIgnoresUnmarkedRC(t *testing.T) {
	t.Setenv("AGENT_DESK_RELEASE_REPO", "")
	startupHTTP(t, func(r *http.Request) (int, string) {
		if strings.HasSuffix(r.URL.Path, "/releases/latest") {
			return 200, `{"tag_name":"v0.4.0-rc.1","html_url":"u","body":"RC notes","prerelease":false}`
		}
		return 200, `[{"name":"v0.4.0-rc.1"},{"name":"v0.3.0"}]`
	})
	r := newStartupRig(t, t.TempDir())
	r.m.ScheduleAutoUpdateCheck()
	r.timer()
	r.runJobs()
	r.m.OpenSettings()
	r.tt.Frame()
	if r.m.updateCheck.hasUpdate || r.tt.HasText("↑ v0.4.0-rc.1") || r.tt.HasText("RC notes") || r.tt.HasText(locales.AboutUpToDate("v0.3.0")) {
		t.Fatalf("quiet stable check showed something: %+v", r.m.updateCheck)
	}
}

// The user's click while the quiet launch check runs reuses it and shows its
// answer, here an error the quiet check alone would hide.
func TestManualClickDuringQuietStartupCheck(t *testing.T) {
	t.Setenv("AGENT_DESK_RELEASE_REPO", "")
	calls := startupHTTP(t, func(*http.Request) (int, string) { return 503, `{}` })
	r := newStartupRig(t, t.TempDir())
	r.m.ScheduleAutoUpdateCheck()
	r.timer()
	if len(r.jobs) != 1 || !r.m.updateCheck.checking || !r.m.updateCheck.quiet {
		t.Fatalf("quiet check not running: %+v jobs=%d", r.m.updateCheck, len(r.jobs))
	}
	r.m.OpenSettings()
	r.tt.Frame()
	if err := r.tt.Click(locales.AboutCheckingUpdates()); err != nil {
		t.Fatal(err)
	}
	r.tt.Frame()
	if r.m.updateCheck.quiet || r.m.updateCheck.seq != 1 {
		t.Fatalf("click did not take over the launch check: %+v", r.m.updateCheck)
	}
	r.runJobs() // the launch check and whatever Settings loads
	if len(*calls) != 1 || !r.tt.HasText(locales.AboutUpdateFailed("HTTP 503")) {
		t.Fatalf("calls=%v state=%+v", *calls, r.m.updateCheck)
	}
}

// Quiet failure at launch stays quiet; a check the user already ran is not
// repeated by the launch timer; a check replaced by a newer one does not
// overwrite it.
func TestStartupCheckQuietDedupAndStale(t *testing.T) {
	t.Setenv("AGENT_DESK_RELEASE_REPO", "")
	status := 503
	calls := startupHTTP(t, func(*http.Request) (int, string) {
		if status != 200 {
			return status, `{}`
		}
		return 200, releaseOK
	})
	r := newStartupRig(t, t.TempDir())
	r.m.ScheduleAutoUpdateCheck()
	r.timer()
	r.runJobs()
	r.m.OpenSettings()
	r.tt.Frame()
	if r.tt.HasText(locales.AboutUpdateFailed("HTTP 503")) {
		t.Fatal("quiet launch failure shown")
	}

	// The user checks; the launch timer firing again afterwards is a no-op.
	status = 200
	if err := r.tt.Click(locales.AboutCheckUpdates()); err != nil {
		t.Fatal(err)
	}
	r.tt.Frame()
	r.runJobs()
	before := len(*calls)
	r.timer()
	r.runJobs()
	if len(*calls) != before || !r.tt.HasText("Startup check notes") {
		t.Fatalf("calls %d -> %d, state=%+v", before, len(*calls), r.m.updateCheck)
	}

	// A second click while checking asks nothing more.
	status = 200
	r.m.startUpdateCheck("0.3.0")
	r.m.startUpdateCheck("0.3.0")
	if r.m.updateCheck.seq != 3 {
		t.Fatalf("second click started a check: seq=%d", r.m.updateCheck.seq)
	}
	r.runJobs()

	// Two checks in flight: the older finishing last is dropped.
	status = 503
	r.m.startUpdateCheckMode("0.3.0", false)
	older := r.jobs
	r.jobs = nil
	status = 200
	r.m.startUpdateCheckMode("0.3.0", false)
	r.runJobs()
	status = 503
	for _, f := range older {
		f()
	}
	r.tt.Frame()
	if !r.m.updateCheck.hasUpdate || r.m.updateCheck.err != "" {
		t.Fatalf("stale result overwrote the newer one: %+v", r.m.updateCheck)
	}
}
