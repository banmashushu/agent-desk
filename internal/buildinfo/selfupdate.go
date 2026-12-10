package buildinfo

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const updateDownloadTimeout = 10 * time.Minute

// ErrReadOnlyInstall is returned when the running installation directory is
// read-only for the current user (for example, a Linux .deb/.rpm package
// installed under /usr/bin or /opt/agent-desk), so in-app self-update cannot
// replace the binary in place.
var ErrReadOnlyInstall = errors.New("installation directory is read-only")

// executablePath is overridden in unit tests to simulate installations in
// arbitrary directories.
var executablePath = os.Executable

// DownloadAndApplyUpdate downloads res.AssetURL from GitHub Releases, verifies
// its SHA256 digest against res.ChecksumURL (failing closed if missing), and
// installs the update for the current platform:
//   - macOS: unpacks the .zip, verifies its code signature, and atomically replaces the running .app bundle
//   - Windows: launches the downloaded NSIS setup .exe installer
//   - Linux: unpacks the .tar.gz and atomically replaces the running executable
//
// It reports needsRelaunch=true when the caller should offer or invoke a
// restart to run the newly installed binary.
func DownloadAndApplyUpdate(ctx context.Context, res UpdateResult, onProgress func(done, total int64)) (needsRelaunch bool, err error) {
	if strings.TrimSpace(res.AssetURL) == "" {
		return false, fmt.Errorf("no downloadable release asset for %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	if strings.TrimSpace(res.ChecksumURL) == "" {
		return false, fmt.Errorf("refusing unverified update: release is missing SHA256SUMS.txt checksum URL")
	}
	if err := preflightUpdateWritable(runtime.GOOS, executablePath); err != nil {
		return false, err
	}
	dlCtx, cancel := context.WithTimeout(ctx, updateDownloadTimeout)
	defer cancel()

	tmpDir, err := os.MkdirTemp("", "agent-desk-update-*")
	if err != nil {
		return false, err
	}
	keepTmp := false
	defer func() {
		if !keepTmp {
			_ = os.RemoveAll(tmpDir)
		}
	}()

	name := filepath.Base(res.AssetName)
	if name == "" || name == "." || name == "/" {
		name = "update.bin"
	}
	assetPath := filepath.Join(tmpDir, name)
	gotHash, err := downloadFileWithSHA256(dlCtx, res.AssetURL, assetPath, onProgress)
	if err != nil {
		return false, err
	}
	if err := verifyChecksum(dlCtx, res.ChecksumURL, res.AssetName, gotHash); err != nil {
		return false, err
	}

	switch runtime.GOOS {
	case "darwin":
		if !strings.HasSuffix(strings.ToLower(name), ".zip") {
			return false, fmt.Errorf("unsupported macOS update asset %q", name)
		}
		if err := applyMacAppZip(dlCtx, assetPath, tmpDir); err != nil {
			return false, err
		}
		return true, nil
	case "windows":
		if strings.HasSuffix(strings.ToLower(name), ".exe") {
			keepTmp = true // installer stays on disk while running
			cmd := exec.Command(assetPath)
			if err := cmd.Start(); err != nil {
				keepTmp = false
				return false, fmt.Errorf("launch installer: %w", err)
			}
			return false, nil
		}
		return false, fmt.Errorf("open release page to install %q", name)
	case "linux":
		if !strings.HasSuffix(strings.ToLower(name), ".tar.gz") {
			return false, fmt.Errorf("unsupported Linux update asset %q", name)
		}
		if err := applyLinuxTarGz(assetPath); err != nil {
			return false, err
		}
		return true, nil
	default:
		return false, fmt.Errorf("in-app updates are not supported on %s", runtime.GOOS)
	}
}

func downloadFileWithSHA256(ctx context.Context, rawURL, dst string, onProgress func(done, total int64)) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "agent-desk/"+Current().Version)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download failed: HTTP %d", resp.StatusCode)
	}
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o700)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	total := resp.ContentLength
	buf := make([]byte, 64<<10)
	var written int64
	lastReport := time.Now()
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				_ = f.Close()
				return "", werr
			}
			_, _ = h.Write(buf[:n])
			written += int64(n)
			if onProgress != nil && (time.Since(lastReport) >= 120*time.Millisecond || rerr == io.EOF) {
				onProgress(written, total)
				lastReport = time.Now()
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			_ = f.Close()
			return "", rerr
		}
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	if onProgress != nil {
		onProgress(written, total)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func verifyChecksum(ctx context.Context, checksumURL, assetName, gotHex string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, checksumURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "agent-desk/"+Current().Version)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("fetch SHA256SUMS: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("fetch SHA256SUMS: HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	if err != nil {
		return err
	}
	want, ok := parseChecksumFor(string(body), assetName)
	if !ok {
		return fmt.Errorf("SHA256SUMS.txt does not list a valid checksum for %s", filepath.Base(assetName))
	}
	if !strings.EqualFold(want, gotHex) {
		gotPrefix := gotHex
		if len(gotPrefix) > 12 {
			gotPrefix = gotPrefix[:12]
		}
		wantPrefix := want
		if len(wantPrefix) > 12 {
			wantPrefix = wantPrefix[:12]
		}
		return fmt.Errorf("SHA256 mismatch for %s (got %s, want %s)", assetName, gotPrefix, wantPrefix)
	}
	return nil
}

func parseChecksumFor(sumsText, assetName string) (string, bool) {
	target := filepath.Base(assetName)
	for _, line := range strings.Split(sumsText, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		name := strings.TrimPrefix(fields[1], "*")
		if filepath.Base(name) == target && sha256HexRE.MatchString(fields[0]) {
			return fields[0], true
		}
	}
	return "", false
}

func findMacAppBundle(exePath string) (string, bool) {
	cur := filepath.Clean(exePath)
	for {
		if strings.HasSuffix(cur, ".app") {
			return cur, true
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", false
		}
		cur = parent
	}
}

func applyMacAppZip(ctx context.Context, zipPath, tmpDir string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	targetApp, ok := findMacAppBundle(exe)
	if !ok {
		return fmt.Errorf("cannot locate running .app bundle from %s", exe)
	}
	extractDir := filepath.Join(tmpDir, "unpacked")
	if err := os.MkdirAll(extractDir, 0o755); err != nil {
		return err
	}
	if out, err := exec.CommandContext(ctx, "ditto", "-x", "-k", zipPath, extractDir).CombinedOutput(); err != nil {
		return fmt.Errorf("extract update: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	newApp := filepath.Join(extractDir, filepath.Base(targetApp))
	if _, err := os.Stat(newApp); err != nil {
		matches, _ := filepath.Glob(filepath.Join(extractDir, "*.app"))
		if len(matches) == 0 {
			return fmt.Errorf("update archive does not contain an .app bundle")
		}
		newApp = matches[0]
	}
	if err := verifyMacAppSignature(ctx, newApp); err != nil {
		return err
	}
	// Clear quarantine attributes so Gatekeeper does not block relaunch.
	_ = exec.CommandContext(ctx, "xattr", "-cr", newApp).Run()

	// Stage beside targetApp so os.Rename stays on the same filesystem.
	parentDir := filepath.Dir(targetApp)
	stagedApp := filepath.Join(parentDir, "."+filepath.Base(targetApp)+".new")
	backupApp := filepath.Join(parentDir, "."+filepath.Base(targetApp)+".bak")
	_ = os.RemoveAll(stagedApp)
	_ = os.RemoveAll(backupApp)
	if out, err := exec.CommandContext(ctx, "ditto", newApp, stagedApp).CombinedOutput(); err != nil {
		return fmt.Errorf("stage update: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	if err := os.Rename(targetApp, backupApp); err != nil {
		_ = os.RemoveAll(stagedApp)
		return fmt.Errorf("backup current app: %w", err)
	}
	if err := os.Rename(stagedApp, targetApp); err != nil {
		_ = os.Rename(backupApp, targetApp)
		_ = os.RemoveAll(stagedApp)
		return fmt.Errorf("replace app bundle: %w", err)
	}
	_ = os.RemoveAll(backupApp)
	return nil
}

func verifyMacAppSignature(ctx context.Context, appPath string) error {
	out, err := exec.CommandContext(ctx, "codesign", "--verify", "--deep", "--strict", appPath).CombinedOutput()
	if err != nil {
		detail := strings.TrimSpace(string(out))
		if detail != "" {
			return fmt.Errorf("verify app code signature: %w (%s)", err, detail)
		}
		return fmt.Errorf("verify app code signature: %w", err)
	}
	return nil
}

func preflightUpdateWritable(goos string, getExe func() (string, error)) error {
	if getExe == nil {
		return nil
	}
	switch goos {
	case "linux":
		exe, err := getExe()
		if err != nil {
			return err
		}
		if real, err := filepath.EvalSymlinks(exe); err == nil {
			exe = real
		}
		return checkInstallWritable(filepath.Dir(exe), goos)
	case "darwin":
		exe, err := getExe()
		if err != nil {
			return err
		}
		if real, err := filepath.EvalSymlinks(exe); err == nil {
			exe = real
		}
		if targetApp, ok := findMacAppBundle(exe); ok {
			return checkInstallWritable(filepath.Dir(targetApp), goos)
		}
		return nil
	default:
		return nil
	}
}

func checkInstallWritable(targetDir, goos string) error {
	f, err := os.CreateTemp(targetDir, ".agent-desk-update-probe-*")
	if err != nil {
		if isReadOnlyInstallErr(err) {
			if goos == "linux" {
				return fmt.Errorf("%w (%s): Agent Desk appears to be installed in a system or package-managed directory; update via your package manager (.deb/.rpm) or download the latest release manually from GitHub Releases", ErrReadOnlyInstall, targetDir)
			}
			return fmt.Errorf("%w (%s): cannot write to the installation directory; download and install the latest release manually from GitHub Releases", ErrReadOnlyInstall, targetDir)
		}
		return fmt.Errorf("check update target directory %s: %w", targetDir, err)
	}
	probePath := f.Name()
	_ = f.Close()
	_ = os.Remove(probePath)
	return nil
}

func isReadOnlyInstallErr(err error) bool {
	if errors.Is(err, os.ErrPermission) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "permission denied") ||
		strings.Contains(msg, "read-only file system") ||
		strings.Contains(msg, "access is denied")
}

func applyLinuxTarGz(tarGzPath string) error {
	exe, err := executablePath()
	if err != nil {
		return err
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	return applyLinuxTarGzTo(tarGzPath, exe)
}

func applyLinuxTarGzTo(tarGzPath, exe string) error {
	if err := checkInstallWritable(filepath.Dir(exe), "linux"); err != nil {
		return err
	}
	f, err := os.Open(tarGzPath)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	targetName := filepath.Base(exe)
	staged := exe + ".new"
	defer os.Remove(staged)
	found := false
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if hdr.Typeflag == tar.TypeReg && (filepath.Base(hdr.Name) == targetName || filepath.Base(hdr.Name) == "agent-desk") {
			out, err := os.OpenFile(staged, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
			if err != nil {
				return err
			}
			if _, err := io.Copy(out, tr); err != nil {
				_ = out.Close()
				return err
			}
			if err := out.Close(); err != nil {
				return err
			}
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("agent-desk binary not found inside %s", filepath.Base(tarGzPath))
	}
	return os.Rename(staged, exe)
}
