// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

package statedir

import (
	"net"
	"os"
	"path/filepath"
	"testing"
)

func TestLegacySocketPathIsEmptyWhenHiveSocketIsSet(t *testing.T) {
	skipOnWindows(t)
	t.Setenv("HIVE_SOCKET", filepath.Join(t.TempDir(), "s"))
	if got := LegacySocketPath(); got != "" {
		t.Fatalf("LegacySocketPath() = %q with HIVE_SOCKET set, want empty", got)
	}
}

func TestLegacyDaemonAliveIgnoresAStaleSocketFile(t *testing.T) {
	skipOnWindows(t)
	// shortTempDir, not t.TempDir: AF_UNIX paths are capped at 104
	// bytes on macOS and the per-test temp path blows straight past it.
	dir := shortTempDir(t)
	stale := filepath.Join(dir, "hived.sock")
	if err := os.WriteFile(stale, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// legacyAlive is what LegacyDaemonAlive does once it has a path;
	// the path itself is uid-derived and not overridable.
	if alive := legacyAlive(stale); alive {
		t.Fatal("a stale socket file was read as a live daemon")
	}

	ln, err := net.Listen("unix", filepath.Join(dir, "live.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if alive := legacyAlive(filepath.Join(dir, "live.sock")); !alive {
		t.Fatal("a listening socket was not read as a live daemon")
	}
}

func TestLegacyDaemonIsIgnoredWhenItsDirIsNotOurs(t *testing.T) {
	skipOnWindows(t)
	dir := shortTempDir(t)
	sock := filepath.Join(dir, "hived.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	// Same live socket, only the directory changes.
	if !legacyAlive(sock) {
		t.Fatal("a live socket in a 0700 dir was not read as a legacy daemon")
	}
	for _, mode := range []os.FileMode{0o755, 0o777, 0o707} {
		if err := os.Chmod(dir, mode); err != nil {
			t.Fatal(err)
		}
		if legacyAlive(sock) {
			t.Errorf("dir mode %o: a socket in a group/world-reachable dir was read as a legacy daemon", mode)
		}
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
}
