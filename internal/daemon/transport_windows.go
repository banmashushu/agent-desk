//go:build windows

package daemon

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
)

func listenIPC(dir string) (net.Listener, string, string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, "", "", err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, "", "", err
	}
	addr := ln.Addr().String()
	addrPath := filepath.Join(dir, AddrFileName)
	if err := os.WriteFile(addrPath, []byte(addr), 0o600); err != nil {
		_ = ln.Close()
		return nil, "", "", err
	}
	return ln, "tcp", addr, nil
}

func dialIPC(ctx context.Context, dir string) (net.Conn, error) {
	raw, err := os.ReadFile(filepath.Join(dir, AddrFileName))
	if err != nil {
		return nil, err
	}
	addr := strings.TrimSpace(string(raw))
	var d net.Dialer
	return d.DialContext(ctx, "tcp", addr)
}

func cleanupIPC(dir string) {
	_ = os.Remove(filepath.Join(dir, AddrFileName))
}
