package desktop

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func writeFakeChromeManifest(t *testing.T, extDir string) {
	t.Helper()
	if err := os.MkdirAll(extDir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", extDir, err)
	}
	if err := os.WriteFile(filepath.Join(extDir, "manifest.json"), []byte(`{"manifest_version":3,"name":"Agent Desk"}`), 0o644); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
}

func TestChromeExtensionCandidatesOrderAndPlatformPaths(t *testing.T) {
	linuxCands := chromeExtensionCandidates("/work/repo", "/opt/agent-desk/agent-desk", "linux")
	wantFirst := filepath.Clean("/work/repo/extensions/chrome-bridge")
	if len(linuxCands) == 0 || linuxCands[0] != wantFirst {
		t.Fatalf("first candidate = %v, want %q", linuxCands, wantFirst)
	}
	wantLinuxShare := filepath.Clean("/usr/share/agent-desk/extensions/chrome-bridge")
	if !slices.Contains(linuxCands, wantLinuxShare) {
		t.Fatalf("linux candidates missing %q: %v", wantLinuxShare, linuxCands)
	}
	wantOpt := filepath.Clean("/opt/agent-desk/extensions/chrome-bridge")
	if !slices.Contains(linuxCands, wantOpt) {
		t.Fatalf("linux candidates missing %q: %v", wantOpt, linuxCands)
	}

	macCands := chromeExtensionCandidates("/tmp/empty", "/Applications/agent-desk.app/Contents/MacOS/agent-desk", "darwin")
	wantMacResources := filepath.Clean("/Applications/agent-desk.app/Contents/Resources/extensions/chrome-bridge")
	if !slices.Contains(macCands, wantMacResources) {
		t.Fatalf("darwin candidates missing %q: %v", wantMacResources, macCands)
	}
	if slices.Contains(macCands, wantLinuxShare) {
		t.Fatalf("darwin candidates should not include linux system share path: %v", macCands)
	}
}

func TestLocateChromeExtensionDirFromLayouts(t *testing.T) {
	t.Run("cwd repo layout", func(t *testing.T) {
		root := t.TempDir()
		extDir := filepath.Join(root, "extensions", "chrome-bridge")
		writeFakeChromeManifest(t, extDir)

		got, err := locateChromeExtensionDirFrom(root, filepath.Join(t.TempDir(), "bin", "agent-desk"), "darwin")
		if err != nil {
			t.Fatalf("locateChromeExtensionDirFrom: %v", err)
		}
		if got != filepath.Clean(extDir) {
			t.Fatalf("got %q, want %q", got, filepath.Clean(extDir))
		}
	})

	t.Run("macOS app bundle Contents/Resources", func(t *testing.T) {
		appRoot := filepath.Join(t.TempDir(), "agent-desk.app")
		exe := filepath.Join(appRoot, "Contents", "MacOS", "agent-desk")
		if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
			t.Fatal(err)
		}
		extDir := filepath.Join(appRoot, "Contents", "Resources", "extensions", "chrome-bridge")
		writeFakeChromeManifest(t, extDir)

		got, err := locateChromeExtensionDirFrom(t.TempDir(), exe, "darwin")
		if err != nil {
			t.Fatalf("locateChromeExtensionDirFrom macOS bundle: %v", err)
		}
		if got != filepath.Clean(extDir) {
			t.Fatalf("got %q, want %q", got, filepath.Clean(extDir))
		}
	})

	t.Run("Windows or Linux sibling next to executable", func(t *testing.T) {
		installDir := t.TempDir()
		exe := filepath.Join(installDir, "agent-desk.exe")
		extDir := filepath.Join(installDir, "extensions", "chrome-bridge")
		writeFakeChromeManifest(t, extDir)

		got, err := locateChromeExtensionDirFrom(t.TempDir(), exe, "windows")
		if err != nil {
			t.Fatalf("locateChromeExtensionDirFrom sibling: %v", err)
		}
		if got != filepath.Clean(extDir) {
			t.Fatalf("got %q, want %q", got, filepath.Clean(extDir))
		}
	})

	t.Run("symlinked executable resolves to opt install dir", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("symlinks require elevated privileges on Windows")
		}
		base := t.TempDir()
		optDir := filepath.Join(base, "opt", "agent-desk")
		binDir := filepath.Join(base, "usr", "bin")
		if err := os.MkdirAll(optDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(binDir, 0o755); err != nil {
			t.Fatal(err)
		}
		realExe := filepath.Join(optDir, "agent-desk")
		if err := os.WriteFile(realExe, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		linkExe := filepath.Join(binDir, "agent-desk")
		if err := os.Symlink(realExe, linkExe); err != nil {
			t.Fatal(err)
		}
		extDir := filepath.Join(optDir, "extensions", "chrome-bridge")
		writeFakeChromeManifest(t, extDir)

		got, err := locateChromeExtensionDirFrom(t.TempDir(), linkExe, "linux")
		if err != nil {
			t.Fatalf("locateChromeExtensionDirFrom symlink: %v", err)
		}
		wantResolved, err := filepath.EvalSymlinks(extDir)
		if err != nil {
			wantResolved = filepath.Clean(extDir)
		}
		gotResolved, err := filepath.EvalSymlinks(got)
		if err != nil {
			gotResolved = got
		}
		if gotResolved != wantResolved {
			t.Fatalf("got %q (resolved %q), want %q", got, gotResolved, wantResolved)
		}
	})

	t.Run("missing extension returns actionable error", func(t *testing.T) {
		wd := t.TempDir()
		// Create a directory named manifest.json to verify directories are ignored.
		badManifest := filepath.Join(wd, "extensions", "chrome-bridge", "manifest.json")
		if err := os.MkdirAll(badManifest, 0o755); err != nil {
			t.Fatal(err)
		}

		_, err := locateChromeExtensionDirFrom(wd, filepath.Join(t.TempDir(), "agent-desk"), "darwin")
		if err == nil {
			t.Fatal("expected error when chrome-bridge manifest.json is missing")
		}
		if !strings.Contains(err.Error(), "extensions/chrome-bridge") {
			t.Fatalf("error %q should mention extensions/chrome-bridge", err)
		}
	})
}
