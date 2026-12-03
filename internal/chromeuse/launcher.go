package chromeuse

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"agent-desk/internal/config"
)

// VersionInfo is the subset of Chrome's /json/version response we use.
type VersionInfo struct {
	Browser              string `json:"Browser"`
	WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
}

// Probe checks whether a Chromium CDP endpoint is already listening on port.
func Probe(ctx context.Context, port int) (VersionInfo, error) {
	url := fmt.Sprintf("http://127.0.0.1:%d/json/version", port)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return VersionInfo{}, err
	}
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return VersionInfo{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return VersionInfo{}, fmt.Errorf("chromeuse: /json/version returned %s", resp.Status)
	}
	var info VersionInfo
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		return VersionInfo{}, err
	}
	if info.WebSocketDebuggerURL == "" {
		return VersionInfo{}, errors.New("chromeuse: /json/version missing webSocketDebuggerUrl")
	}
	return info, nil
}

// DefaultProfileDir returns the persistent Chrome profile directory used by
// Agent Desk so logins survive across background headless runs.
func DefaultProfileDir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return filepath.Join(os.TempDir(), "agent-desk-chrome-profile")
	}
	return filepath.Join(home, ".agent-desk", "chrome-profile")
}

// FindChromeBinary locates a local Chrome, Chromium, Brave, or Edge executable.
func FindChromeBinary() (string, error) {
	var candidates []string
	switch runtime.GOOS {
	case "darwin":
		candidates = []string{
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Google Chrome Canary.app/Contents/MacOS/Google Chrome Canary",
			"/Applications/Chromium.app/Contents/MacOS/Chromium",
			"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
			"/Applications/Brave Browser.app/Contents/MacOS/Brave Browser",
		}
	case "windows":
		pf := os.Getenv("ProgramFiles")
		pfx86 := os.Getenv("ProgramFiles(x86)")
		local := os.Getenv("LocalAppData")
		for _, base := range []string{pf, pfx86, local} {
			if base == "" {
				continue
			}
			candidates = append(candidates,
				filepath.Join(base, "Google", "Chrome", "Application", "chrome.exe"),
				filepath.Join(base, "Microsoft", "Edge", "Application", "msedge.exe"),
				filepath.Join(base, "BraveSoftware", "Brave-Browser", "Application", "brave.exe"),
			)
		}
	default:
		for _, name := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "microsoft-edge", "brave-browser"} {
			if p, err := exec.LookPath(name); err == nil {
				return p, nil
			}
		}
	}
	for _, p := range candidates {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p, nil
		}
	}
	return "", errors.New("chromeuse: no Chrome/Chromium/Edge binary found; start Chrome with --remote-debugging-port=9222")
}

func launchChrome(cfg config.BrowserUseSettings, profileDir string, visible bool) (*exec.Cmd, error) {
	bin, err := FindChromeBinary()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(profileDir, 0o700); err != nil {
		return nil, fmt.Errorf("chromeuse: create profile dir: %w", err)
	}
	port := cfg.EffectiveCDPPort()
	args := []string{
		"--remote-debugging-port=" + strconv.Itoa(port),
		"--remote-debugging-address=127.0.0.1",
		"--user-data-dir=" + profileDir,
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-backgrounding-occluded-windows",
		"--disable-renderer-backgrounding",
		"--disable-background-timer-throttling",
		"--window-size=1280,800",
	}
	if !visible && cfg.Headless {
		args = append(args, "--headless=new")
	}
	args = append(args, "about:blank")
	cmd := exec.Command(bin, args...)
	cmd.Stdout = nil
	cmd.Stderr = nil
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("chromeuse: start %s: %w", filepath.Base(bin), err)
	}
	return cmd, nil
}

func waitForCDP(ctx context.Context, port int, timeout time.Duration) (VersionInfo, error) {
	deadline := time.Now().Add(timeout)
	for {
		info, err := Probe(ctx, port)
		if err == nil {
			return info, nil
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return VersionInfo{}, fmt.Errorf("chromeuse: Chrome CDP did not become ready on 127.0.0.1:%d (%w)", port, err)
		}
		select {
		case <-ctx.Done():
			return VersionInfo{}, ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
}

func isLoopbackWS(wsURL string) bool {
	return strings.HasPrefix(wsURL, "ws://127.0.0.1:") || strings.HasPrefix(wsURL, "ws://localhost:") || strings.HasPrefix(wsURL, "ws://[::1]:")
}
