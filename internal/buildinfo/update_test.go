package buildinfo

import "testing"

func TestCompareVersionsPrecedence(t *testing.T) {
	ordered := []string{"v0.3.0", "v0.4.0-alpha", "v0.4.0-alpha.1", "v0.4.0-alpha.beta", "v0.4.0-beta.2", "v0.4.0-beta.11", "v0.4.0-rc.1", "v0.4.0", "0.4.1", "v1.0.0"}
	for i := range ordered {
		for j := range ordered {
			want := 0
			if i < j {
				want = -1
			} else if i > j {
				want = 1
			}
			if got := CompareVersions(ordered[i], ordered[j]); got != want {
				t.Errorf("CompareVersions(%s, %s) = %d, want %d", ordered[i], ordered[j], got, want)
			}
		}
	}
	if CompareVersions("version-notes", "v0.0.1") != -1 || CompareVersions("v0.4.0+build.7", "v0.4.0") != 0 {
		t.Error("non-versions sort first; build metadata is ignored")
	}
}

func TestHighestVersionSkipsNonVersionsAndPrereleases(t *testing.T) {
	tags := []string{"version-notes", "v0.4.0-rc.1", "v0.4.0", "v0.10.0-beta", "vnext", "v0.3.9", "0.9.0", ""}
	if got := highestVersion(tags, false); got != "v0.4.0" {
		t.Errorf("stable: %q", got)
	}
	if got := highestVersion(tags, true); got != "v0.10.0-beta" {
		t.Errorf("with prereleases: %q", got)
	}
	if got := highestVersion([]string{"version-notes"}, true); got != "" {
		t.Errorf("no versions: %q", got)
	}
}

func TestParseGitHubRepoOnlyGitHubDotCom(t *testing.T) {
	ok := map[string]string{
		"https://github.com/acme/agent-desk.git":     "acme/agent-desk",
		"https://github.com/acme/agent-desk/":        "acme/agent-desk",
		"git@github.com:acme/agent-desk.git":         "acme/agent-desk",
		"ssh://git@github.com/acme/agent-desk.git":   "acme/agent-desk",
		"git@gh-personal:banmashushu/agent-desk.git": "banmashushu/agent-desk",
	}
	for in, want := range ok {
		if got, parsed := ParseGitHubRepo(in); !parsed || got != want {
			t.Errorf("ParseGitHubRepo(%q) = %q, %v", in, got, parsed)
		}
	}
	for _, in := range []string{
		"git@github.corp.example:finance/payroll.git",
		"https://github.corp.example/finance/payroll.git",
		"git@mygithub.internal:finance/payroll.git",
		"https://github.com/acme/agent-desk/tree/main",
		"https://github.com/../etc",
		"/local/path",
	} {
		if got, parsed := ParseGitHubRepo(in); parsed {
			t.Errorf("ParseGitHubRepo(%q) = %q; enterprise or odd remotes are not github.com", in, got)
		}
	}
}

func TestReleaseRepoFromEnv(t *testing.T) {
	t.Setenv(ReleaseRepoEnv, "")
	if got, err := ReleaseRepo(); err != nil || got != DefaultReleaseRepo {
		t.Fatalf("default: %q %v", got, err)
	}
	t.Setenv(ReleaseRepoEnv, "fork/agent-desk")
	if got, err := ReleaseRepo(); err != nil || got != "fork/agent-desk" {
		t.Fatalf("explicit: %q %v", got, err)
	}
	t.Setenv(ReleaseRepoEnv, "https://github.com/fork/agent-desk.git")
	if got, err := ReleaseRepo(); err != nil || got != "fork/agent-desk" {
		t.Fatalf("explicit URL: %q %v", got, err)
	}
	for _, bad := range []string{"fork", "fork/agent desk", "a/b/c", "../x", "git@github.corp.example:f/p.git"} {
		t.Setenv(ReleaseRepoEnv, bad)
		if got, err := ReleaseRepo(); err == nil {
			t.Errorf("%q accepted as %q", bad, got)
		}
	}
}

func TestNewResultNeverOffersOlder(t *testing.T) {
	if r := newResult("v0.3.0", "v0.2.0", "u"); r.HasUpdate || r.Latest != "v0.3.0" || r.ReleaseURL != "" {
		t.Errorf("older: %+v", r)
	}
	if r := newResult("v0.4.0-rc.1", "v0.4.0", "u"); !r.HasUpdate || r.Latest != "v0.4.0" {
		t.Errorf("rc to stable: %+v", r)
	}
}
