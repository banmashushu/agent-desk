//go:build !windows

package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net"
	"os"
	"path/filepath"
	"strings"
)

const maxUnixSockPath = 96

func resolveUnixSockPath(dir string) string {
	sockPath := filepath.Join(dir, SocketFileName)
	if len(sockPath) <= maxUnixSockPath {
		return sockPath
	}
	// macOS sockaddr_un.sun_path is limited to 104 bytes; fall back to a short
	// deterministic path under /tmp when the data directory path is deep.
	sum := sha256.Sum256([]byte(filepath.Clean(dir)))
	return filepath.Join("/tmp", "agent-desk-"+hex.EncodeToString(sum[:8])+".sock")
}

func listenIPC(dir string) (net.Listener, string, string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, "", "", err
	}
	sockPath := resolveUnixSockPath(dir)
	_ = os.Remove(sockPath)
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		return nil, "", "", err
	}
	_ = os.Chmod(sockPath, 0o600)
	_ = os.WriteFile(filepath.Join(dir, AddrFileName), []byte(sockPath), 0o600)
	return ln, "unix", sockPath, nil
}

func dialIPC(ctx context.Context, dir string) (net.Conn, error) {
	sockPath := resolveUnixSockPath(dir)
	if raw, err := os.ReadFile(filepath.Join(dir, AddrFileName)); err == nil {
		if p := strings.TrimSpace(string(raw)); p != "" {
			sockPath = p
		}
	}
	var d net.Dialer
	return d.DialContext(ctx, "unix", sockPath)
}

func cleanupIPC(dir string) {
	if raw, err := os.ReadFile(filepath.Join(dir, AddrFileName)); err == nil {
		if p := strings.TrimSpace(string(raw)); p != "" {
			_ = os.Remove(p)
		}
	}
	_ = os.Remove(filepath.Join(dir, SocketFileName))
	_ = os.Remove(filepath.Join(dir, AddrFileName))
}
