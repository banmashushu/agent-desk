package chromeuse

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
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

// DefaultDevToolsActivePortPaths returns the standard Chromium user-data
// DevToolsActivePort file locations populated when the user enables native
// remote debugging (chrome://inspect/#remote-debugging) in their main browser.
func DefaultDevToolsActivePortPaths() []string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil
	}
	switch runtime.GOOS {
	case "darwin":
		base := filepath.Join(home, "Library", "Application Support")
		return []string{
			filepath.Join(base, "Google", "Chrome", "DevToolsActivePort"),
			filepath.Join(base, "Google", "Chrome Canary", "DevToolsActivePort"),
			filepath.Join(base, "Chromium", "DevToolsActivePort"),
			filepath.Join(base, "Microsoft Edge", "DevToolsActivePort"),
			filepath.Join(base, "BraveSoftware", "Brave-Browser", "DevToolsActivePort"),
		}
	case "windows":
		local := os.Getenv("LocalAppData")
		if local == "" {
			return nil
		}
		return []string{
			filepath.Join(local, "Google", "Chrome", "User Data", "DevToolsActivePort"),
			filepath.Join(local, "Microsoft", "Edge", "User Data", "DevToolsActivePort"),
			filepath.Join(local, "BraveSoftware", "Brave-Browser", "User Data", "DevToolsActivePort"),
		}
	default:
		cfgDir := filepath.Join(home, ".config")
		return []string{
			filepath.Join(cfgDir, "google-chrome", "DevToolsActivePort"),
			filepath.Join(cfgDir, "chromium", "DevToolsActivePort"),
			filepath.Join(cfgDir, "microsoft-edge", "DevToolsActivePort"),
			filepath.Join(cfgDir, "BraveSoftware", "Brave-Browser", "DevToolsActivePort"),
		}
	}
}

// ParseDevToolsActivePort reads a Chrome DevToolsActivePort file and returns
// its loopback WebSocket debugger endpoint (without verifying TCP liveness).
func ParseDevToolsActivePort(path string) (port int, wsURL string, err error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, "", err
	}
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	if len(lines) < 2 {
		return 0, "", errors.New("chromeuse: DevToolsActivePort missing lines")
	}
	p, err := strconv.Atoi(strings.TrimSpace(lines[0]))
	if err != nil || p < 1024 || p > 65535 {
		return 0, "", fmt.Errorf("chromeuse: invalid DevToolsActivePort port %q", lines[0])
	}
	wsPath := strings.TrimSpace(lines[1])
	if !strings.HasPrefix(wsPath, "/devtools/browser/") {
		return 0, "", fmt.Errorf("chromeuse: unexpected DevToolsActivePort ws path %q", wsPath)
	}
	return p, fmt.Sprintf("ws://127.0.0.1:%d%s", p, wsPath), nil
}

// ProbeDevToolsActivePort checks the candidate DevToolsActivePort files and
// returns the first live loopback Chrome browser endpoint.
func ProbeDevToolsActivePort(ctx context.Context, paths []string) (VersionInfo, error) {
	for _, p := range paths {
		port, wsURL, err := ParseDevToolsActivePort(p)
		if err != nil {
			continue
		}
		// Verify the port is actually accepting connections (ignore stale files left by crashed Chrome).
		dialer := net.Dialer{Timeout: 250 * time.Millisecond}
		conn, derr := dialer.DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		if derr != nil {
			continue
		}
		_ = conn.Close()
		// Try /json/version for a friendly browser label if exposed, but don't require it
		// because Chrome 144+ native remote debugging serves WS directly.
		label := fmt.Sprintf("Chrome Native Remote Debugging (127.0.0.1:%d)", port)
		if info, perr := Probe(ctx, port); perr == nil && info.Browser != "" {
			label = info.Browser + " (DevToolsActivePort)"
		}
		return VersionInfo{
			Browser:              label,
			WebSocketDebuggerURL: wsURL,
		}, nil
	}
	return VersionInfo{}, errors.New("chromeuse: no live DevToolsActivePort found")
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

const remoteDebuggingURL = "chrome://inspect/#remote-debugging"

// OpenRemoteDebuggingPage opens Chrome's built-in remote debugging settings
// page (chrome://inspect/#remote-debugging) directly in the user's main browser.
// On macOS, Chrome ignores external CLI chrome:// URLs, so we open a real tab
// via AppleScript; if macOS Automation permission is declined, we copy the URL
// to the clipboard and activate Chrome so the user can Cmd+L -> Cmd+V -> Enter.
func OpenRemoteDebuggingPage() (copiedFallback bool, err error) {
	bin, err := FindChromeBinary()
	if err != nil {
		return false, err
	}
	if runtime.GOOS == "darwin" {
		appName := macChromeAppName(bin)
		script := fmt.Sprintf(`tell application %q
	activate
	if (count of windows) = 0 then
		make new window
	end if
	tell front window
		repeat with i from 1 to (count of tabs)
			if URL of tab i starts with "chrome://inspect" then
				set active tab index to i
				set URL of tab i to %q
				return "reused"
			end if
		end repeat
		make new tab with properties {URL:%q}
	end tell
end tell`, appName, remoteDebuggingURL, remoteDebuggingURL)
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := exec.CommandContext(ctx, "osascript", "-e", script).Run(); err == nil {
			return false, nil
		}
		// Fallback when Apple Events permission is denied: copy URL + bring Chrome forward.
		copyToClipboard(remoteDebuggingURL)
		_ = exec.Command("open", "-a", appName).Start()
		return true, nil
	}
	cmd := exec.Command(bin, remoteDebuggingURL)
	cmd.Stdout = nil
	cmd.Stderr = nil
	if err := cmd.Start(); err != nil {
		copyToClipboard(remoteDebuggingURL)
		return true, nil
	}
	return false, nil
}

func macChromeAppName(bin string) string {
	if idx := strings.Index(bin, ".app/"); idx > 0 {
		return strings.TrimSuffix(filepath.Base(bin[:idx+4]), ".app")
	}
	return "Google Chrome"
}

func copyToClipboard(text string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("pbcopy")
	case "windows":
		cmd = exec.Command("clip")
	default:
		if p, err := exec.LookPath("wl-copy"); err == nil {
			cmd = exec.Command(p)
		} else if p, err := exec.LookPath("xclip"); err == nil {
			cmd = exec.Command(p, "-selection", "clipboard")
		}
	}
	if cmd == nil {
		return
	}
	cmd.Stdin = strings.NewReader(text)
	_ = cmd.Run()
}

func isLoopbackWS(wsURL string) bool {
	u, err := url.Parse(strings.TrimSpace(wsURL))
	if err != nil || u.Scheme != "ws" || u.User != nil || u.Host == "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "127.0.0.1" || host == "localhost" || host == "::1"
}
