package buildinfo

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestLabelAndDiagnostics(t *testing.T) {
	info := Info{
		Version:     "0.2.0",
		Commit:      "066527d1234567890",
		ShortCommit: "066527d",
		BuildTime:   "2026-12-01T11:22:08Z",
		GoVersion:   "go1.27.4",
		OS:          "darwin",
		Arch:        "arm64",
	}
	if got := info.Label(); got != "v0.2.0 · 066527d" {
		t.Fatalf("Label() = %q", got)
	}
	info.Dirty = true
	if got := info.Label(); got != "v0.2.0 · 066527d*" {
		t.Fatalf("dirty Label() = %q", got)
	}
	if got := info.ShortBuildTime(); got != "2026-12-01 11:22 UTC" {
		t.Fatalf("ShortBuildTime() = %q", got)
	}
	diag := info.Diagnostics("/usr/local/bin/claude", "", "/usr/local/bin/agy", "/usr/bin/git")
	for _, want := range []string{"Agent Desk v0.2.0 · 066527d*", "066527d1234567890", "Codex: (PATH)"} {
		if !strings.Contains(diag, want) {
			t.Errorf("Diagnostics missing %q:\n%s", want, diag)
		}
	}
}

func TestCompareVersionsParseRepoAndChangelog(t *testing.T) {
	if CompareVersions("v0.2.0", "v0.3.0") != -1 {
		t.Fatal("0.2.0 should be < 0.3.0")
	}
	if CompareVersions("0.3.0", "v0.3.0") != 0 {
		t.Fatal("0.3.0 should equal v0.3.0")
	}
	if CompareVersions("v1.0.0", "0.9.9") != 1 {
		t.Fatal("1.0.0 should be > 0.9.9")
	}
	if slug, ok := ParseGitHubRepo("https://github.com/acme/agent-desk.git"); !ok || slug != "acme/agent-desk" {
		t.Fatalf("HTTPS parse = (%q, %v)", slug, ok)
	}
	if slug, ok := ParseGitHubRepo("git@github.com:acme/agent-desk.git"); !ok || slug != "acme/agent-desk" {
		t.Fatalf("SSH parse = (%q, %v)", slug, ok)
	}
	if slug, ok := ParseGitHubRepo("git@gh-personal:banmashushu/agent-desk.git"); !ok || slug != "banmashushu/agent-desk" {
		t.Fatalf("custom SSH alias parse = (%q, %v)", slug, ok)
	}
	if DefaultReleaseRepo != "banmashushu/agent-desk" {
		t.Fatalf("DefaultReleaseRepo = %q", DefaultReleaseRepo)
	}
	SetChangelog("# Changelog\n\n## v0.3.0")
	if got := Changelog(); !strings.Contains(got, "v0.3.0") {
		t.Fatalf("Changelog() = %q", got)
	}
}

func TestSelectPlatformAssetAndChecksums(t *testing.T) {
	assets := []ReleaseAsset{
		{Name: "agent-desk-0.4.0-darwin-arm64.dmg", URL: "https://ex/mac.dmg"},
		{Name: "agent-desk-0.4.0-darwin-arm64.zip", URL: "https://ex/mac.zip"},
		{Name: "agent-desk-setup-0.4.0-windows-amd64.exe", URL: "https://ex/win.exe"},
		{Name: "agent-desk-0.4.0-linux-amd64.tar.gz", URL: "https://ex/linux.tar.gz"},
		{Name: "SHA256SUMS.txt", URL: "https://ex/SHA256SUMS.txt"},
	}
	if a, sum := selectPlatformAsset(assets, "darwin", "arm64"); a.Name != "agent-desk-0.4.0-darwin-arm64.zip" || sum != "https://ex/SHA256SUMS.txt" {
		t.Fatalf("darwin pick = %+v sum=%q", a, sum)
	}
	if a, _ := selectPlatformAsset(assets, "windows", "amd64"); a.Name != "agent-desk-setup-0.4.0-windows-amd64.exe" {
		t.Fatalf("windows pick = %+v", a)
	}
	if a, _ := selectPlatformAsset(assets, "linux", "amd64"); a.Name != "agent-desk-0.4.0-linux-amd64.tar.gz" {
		t.Fatalf("linux pick = %+v", a)
	}
	hash := strings.Repeat("a", 64)
	got, ok := parseChecksumFor(hash+"  agent-desk-0.4.0-darwin-arm64.zip\n", "agent-desk-0.4.0-darwin-arm64.zip")
	if !ok || got != hash {
		t.Fatalf("parseChecksumFor = (%q, %v)", got, ok)
	}
	if bundle, ok := findMacAppBundle("/Applications/agent-desk.app/Contents/MacOS/agent-desk"); !ok || filepath.ToSlash(bundle) != "/Applications/agent-desk.app" {
		t.Fatalf("findMacAppBundle = (%q, %v)", bundle, ok)
	}
}
