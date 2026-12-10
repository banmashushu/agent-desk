package desktop

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

func locateChromeExtensionDir() (string, error) {
	wd, _ := os.Getwd()
	exe, _ := os.Executable()
	return locateChromeExtensionDirFrom(wd, exe, runtime.GOOS)
}

func chromeExtensionCandidates(wd, exePath, goos string) []string {
	var cands []string
	seen := map[string]bool{}
	add := func(p string) {
		if p == "" {
			return
		}
		clean := filepath.Clean(p)
		if !seen[clean] {
			seen[clean] = true
			cands = append(cands, clean)
		}
	}

	// 1. Repo / CWD relative (development).
	if wd != "" {
		add(filepath.Join(wd, "extensions", "chrome-bridge"))
	}

	// 2 & 3. Executable-relative paths (macOS .app Resources, Windows/Linux
	// sibling directory, and ancestor directories for dev runs). Resolve
	// symlinks too so /usr/bin/agent-desk -> /opt/agent-desk/agent-desk works.
	var exePaths []string
	if exePath != "" {
		exePaths = append(exePaths, exePath)
		if resolved, err := filepath.EvalSymlinks(exePath); err == nil && resolved != "" && resolved != exePath {
			exePaths = append(exePaths, resolved)
		}
	}
	for _, ep := range exePaths {
		exeDir := filepath.Dir(ep)
		// macOS .app bundle: Contents/MacOS/<bin> -> Contents/Resources/extensions/chrome-bridge
		add(filepath.Join(exeDir, "..", "Resources", "extensions", "chrome-bridge"))
		// Windows / Linux tarball / Linux /opt/<app>: <bin-dir>/extensions/chrome-bridge
		add(filepath.Join(exeDir, "extensions", "chrome-bridge"))
		// Ancestors (e.g. build/darwin-arm64/... inside a git checkout).
		dir := filepath.Dir(exeDir)
		for i := 0; i < 6; i++ {
			add(filepath.Join(dir, "extensions", "chrome-bridge"))
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
			dir = parent
		}
	}

	// 4. Linux system package install locations (.deb / .rpm).
	if goos == "linux" {
		add("/usr/share/agent-desk/extensions/chrome-bridge")
		add("/opt/agent-desk/extensions/chrome-bridge")
	}

	return cands
}

func locateChromeExtensionDirFrom(wd, exePath, goos string) (string, error) {
	cands := chromeExtensionCandidates(wd, exePath, goos)
	for _, cand := range cands {
		if st, err := os.Stat(filepath.Join(cand, "manifest.json")); err == nil && !st.IsDir() {
			return cand, nil
		}
	}
	return "", fmt.Errorf("extensions/chrome-bridge folder not found (checked %d candidate locations); reinstall Agent Desk or load extensions/chrome-bridge from the repository", len(cands))
}

func openChromeExtensionDir() error {
	dir, err := locateChromeExtensionDir()
	if err != nil {
		return err
	}
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("open", dir).Start()
	case "windows":
		return exec.Command("explorer", dir).Start()
	default:
		return exec.Command("xdg-open", dir).Start()
	}
}
