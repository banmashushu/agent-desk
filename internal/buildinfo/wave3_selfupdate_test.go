package buildinfo

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestCheckInstallWritable(t *testing.T) {
	writableDir := t.TempDir()
	if err := checkInstallWritable(writableDir, "linux"); err != nil {
		t.Fatalf("checkInstallWritable on writable dir failed: %v", err)
	}
	if err := checkInstallWritable(writableDir, "darwin"); err != nil {
		t.Fatalf("checkInstallWritable darwin on writable dir failed: %v", err)
	}

	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("chmod 0555 directory read-only check requires non-root Unix")
	}

	roDir := filepath.Join(t.TempDir(), "readonly-bin")
	if err := os.MkdirAll(roDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(roDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(roDir, 0o755) })

	err := checkInstallWritable(roDir, "linux")
	if !errors.Is(err, ErrReadOnlyInstall) {
		t.Fatalf("checkInstallWritable(roDir, linux) = %v, want ErrReadOnlyInstall", err)
	}
	lower := strings.ToLower(err.Error())
	if !strings.Contains(lower, "package manager") || !strings.Contains(lower, "github releases") {
		t.Fatalf("linux read-only error %q should advise package manager / GitHub Releases", err)
	}

	macErr := checkInstallWritable(roDir, "darwin")
	if !errors.Is(macErr, ErrReadOnlyInstall) {
		t.Fatalf("checkInstallWritable(roDir, darwin) = %v, want ErrReadOnlyInstall", macErr)
	}
}

func TestPreflightUpdateWritableBlocksBeforeDownload(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("chmod 0555 directory read-only check requires non-root Unix")
	}

	roRoot := filepath.Join(t.TempDir(), "system-root")
	if err := os.MkdirAll(roRoot, 0o755); err != nil {
		t.Fatal(err)
	}

	// Simulate Linux /usr/bin/agent-desk in read-only dir.
	linuxExe := filepath.Join(roRoot, "agent-desk")
	if err := os.WriteFile(linuxExe, []byte("old-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Simulate macOS /Applications/agent-desk.app/Contents/MacOS/agent-desk in read-only dir.
	macExe := filepath.Join(roRoot, "agent-desk.app", "Contents", "MacOS", "agent-desk")
	if err := os.MkdirAll(filepath.Dir(macExe), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(macExe, []byte("old-app"), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.Chmod(roRoot, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(roRoot, 0o755) })

	if err := preflightUpdateWritable("linux", func() (string, error) { return linuxExe, nil }); !errors.Is(err, ErrReadOnlyInstall) {
		t.Fatalf("preflightUpdateWritable(linux) = %v, want ErrReadOnlyInstall", err)
	}
	if err := preflightUpdateWritable("darwin", func() (string, error) { return macExe, nil }); !errors.Is(err, ErrReadOnlyInstall) {
		t.Fatalf("preflightUpdateWritable(darwin) = %v, want ErrReadOnlyInstall", err)
	}

	// End-to-end check: DownloadAndApplyUpdate fails before making any HTTP calls.
	origExe := executablePath
	t.Cleanup(func() { executablePath = origExe })
	if runtime.GOOS == "darwin" {
		executablePath = func() (string, error) { return macExe, nil }
	} else {
		executablePath = func() (string, error) { return linuxExe, nil }
	}

	calls := fakeGitHubAll(t, func(r *http.Request) (int, string, http.Header) {
		t.Errorf("unexpected HTTP request on read-only install: %s", r.URL)
		return http.StatusOK, "", nil
	})

	relaunch, err := DownloadAndApplyUpdate(context.Background(), UpdateResult{
		AssetName:   "agent-desk-0.9.0-linux-amd64.tar.gz",
		AssetURL:    "https://github.com/banmashushu/agent-desk/releases/download/v0.9.0/agent-desk-0.9.0-linux-amd64.tar.gz",
		ChecksumURL: "https://github.com/banmashushu/agent-desk/releases/download/v0.9.0/SHA256SUMS.txt",
	}, nil)
	if !errors.Is(err, ErrReadOnlyInstall) {
		t.Fatalf("DownloadAndApplyUpdate err = %v, want ErrReadOnlyInstall", err)
	}
	if relaunch {
		t.Fatal("relaunch = true on read-only error")
	}
	if len(*calls) != 0 {
		t.Fatalf("expected 0 HTTP requests before read-only failure, got %v", *calls)
	}
}

func TestApplyLinuxTarGzToReadOnlyAndWritable(t *testing.T) {
	tarPath := filepath.Join(t.TempDir(), "agent-desk-0.9.0-linux-amd64.tar.gz")
	f, err := os.Create(tarPath)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	payload := []byte("new-linux-binary")
	if err := tw.WriteHeader(&tar.Header{
		Name: "agent-desk/agent-desk",
		Mode: 0o755,
		Size: int64(len(payload)),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(payload); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	// Writable directory succeeds and replaces the binary atomically.
	writableExe := filepath.Join(t.TempDir(), "agent-desk")
	if err := os.WriteFile(writableExe, []byte("old-linux-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := applyLinuxTarGzTo(tarPath, writableExe); err != nil {
		t.Fatalf("applyLinuxTarGzTo writable: %v", err)
	}
	got, err := os.ReadFile(writableExe)
	if err != nil || string(got) != string(payload) {
		t.Fatalf("replaced binary = %q (err=%v), want %q", got, err, payload)
	}
	if _, err := os.Stat(writableExe + ".new"); !os.IsNotExist(err) {
		t.Fatalf("leftover staged file %s.new", writableExe)
	}

	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		return
	}
	roDir := filepath.Join(t.TempDir(), "usr-bin")
	if err := os.MkdirAll(roDir, 0o755); err != nil {
		t.Fatal(err)
	}
	roExe := filepath.Join(roDir, "agent-desk")
	if err := os.WriteFile(roExe, []byte("old-linux-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(roDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(roDir, 0o755) })

	if err := applyLinuxTarGzTo(tarPath, roExe); !errors.Is(err, ErrReadOnlyInstall) {
		t.Fatalf("applyLinuxTarGzTo read-only err = %v, want ErrReadOnlyInstall", err)
	}
}
