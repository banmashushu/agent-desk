package desktop

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

func locateChromeExtensionDir() (string, error) {
	var roots []string
	if wd, err := os.Getwd(); err == nil && wd != "" {
		roots = append(roots, wd)
	}
	if exe, err := os.Executable(); err == nil && exe != "" {
		dir := filepath.Dir(exe)
		for i := 0; i < 6; i++ {
			roots = append(roots, dir)
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
			dir = parent
		}
	}
	for _, r := range roots {
		cand := filepath.Join(r, "extensions", "chrome-bridge")
		if st, err := os.Stat(filepath.Join(cand, "manifest.json")); err == nil && !st.IsDir() {
			return cand, nil
		}
	}
	return "", errors.New("extensions/chrome-bridge folder not found")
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
