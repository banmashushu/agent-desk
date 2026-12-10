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

func TestSelectPlatformAssetExactArch(t *testing.T) {
	const sumsURL = "https://example.invalid/SHA256SUMS.txt"
	armOnlyMac := []ReleaseAsset{
		{Name: "agent-desk-0.9.0-darwin-arm64.zip", URL: "https://example.invalid/darwin-arm64.zip"},
		{Name: "agent-desk-0.9.0-darwin-arm64.dmg", URL: "https://example.invalid/darwin-arm64.dmg"},
		{Name: "agent-desk-setup-0.9.0-windows-amd64.exe", URL: "https://example.invalid/win-amd64.exe"},
		{Name: "agent-desk-0.9.0-windows-amd64.zip", URL: "https://example.invalid/win-amd64.zip"},
		{Name: "agent-desk-0.9.0-linux-amd64.tar.gz", URL: "https://example.invalid/linux-amd64.tar.gz"},
		{Name: "SHA256SUMS.txt", URL: sumsURL},
	}

	// darwin/amd64 must NOT fall back to darwin-arm64.zip.
	if got, cs := selectPlatformAsset(armOnlyMac, "darwin", "amd64"); got.URL != "" || cs != sumsURL {
		t.Fatalf("darwin/amd64 cross-arch matched %+v (checksum=%q), want empty asset", got, cs)
	}
	// darwin/arm64 matches exact arch.
	if got, cs := selectPlatformAsset(armOnlyMac, "darwin", "arm64"); got.Name != "agent-desk-0.9.0-darwin-arm64.zip" || cs != sumsURL {
		t.Fatalf("darwin/arm64 = %+v (checksum=%q)", got, cs)
	}
	// windows/arm64 must NOT match windows-amd64 setup .exe or .zip.
	if got, cs := selectPlatformAsset(armOnlyMac, "windows", "arm64"); got.URL != "" || cs != sumsURL {
		t.Fatalf("windows/arm64 cross-arch matched %+v (checksum=%q), want empty asset", got, cs)
	}
	// windows/amd64 prefers exact-arch setup .exe over .zip.
	if got, cs := selectPlatformAsset(armOnlyMac, "windows", "amd64"); got.Name != "agent-desk-setup-0.9.0-windows-amd64.exe" || cs != sumsURL {
		t.Fatalf("windows/amd64 = %+v (checksum=%q)", got, cs)
	}
	// windows/amd64 falls back to exact-arch .zip when no setup .exe exists.
	winZipOnly := []ReleaseAsset{
		{Name: "agent-desk-0.9.0-windows-amd64.zip", URL: "https://example.invalid/win-amd64.zip"},
		{Name: "SHA256SUMS.txt", URL: sumsURL},
	}
	if got, _ := selectPlatformAsset(winZipOnly, "windows", "amd64"); got.Name != "agent-desk-0.9.0-windows-amd64.zip" {
		t.Fatalf("windows/amd64 zip fallback = %+v", got)
	}
	// linux/arm64 must NOT match linux-amd64.tar.gz.
	if got, _ := selectPlatformAsset(armOnlyMac, "linux", "arm64"); got.URL != "" {
		t.Fatalf("linux/arm64 cross-arch matched %+v", got)
	}
	// linux/amd64 matches exact arch.
	if got, _ := selectPlatformAsset(armOnlyMac, "linux", "amd64"); got.Name != "agent-desk-0.9.0-linux-amd64.tar.gz" {
		t.Fatalf("linux/amd64 = %+v", got)
	}
	// darwin/amd64 matches when darwin-amd64.zip is present.
	dualMac := append([]ReleaseAsset{{Name: "agent-desk-0.9.0-darwin-amd64.zip", URL: "https://example.invalid/darwin-amd64.zip"}}, armOnlyMac...)
	if got, _ := selectPlatformAsset(dualMac, "darwin", "amd64"); got.Name != "agent-desk-0.9.0-darwin-amd64.zip" {
		t.Fatalf("darwin/amd64 with matching asset = %+v", got)
	}
}
