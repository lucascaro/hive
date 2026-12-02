// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// EnsureSocketDir must not paper over a pre-existing loose directory:
// MkdirAll is a no-op there, so the verify is the only thing standing
// between the daemon and a squatted path.
func TestNewRefusesUnsafeSocketDir(t *testing.T) {
	skipOnWindows(t)
	tmp := shortTempDir(t)
	dir := filepath.Join(tmp, "open")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	d, err := New(Config{SocketPath: filepath.Join(dir, "s"), StateDir: filepath.Join(tmp, "state")})
	if err == nil {
		_ = d.Close()
		t.Fatal("New accepted a world-writable socket dir")
	}
	if !strings.Contains(err.Error(), "socket dir") {
		t.Fatalf("New error = %v, want it to name the socket dir", err)
	}
}

// The default macOS path must not live in the shared /tmp, and must
// leave room under the 104-byte AF_UNIX cap once ".events" is appended.
// The Linux default follows XDG_RUNTIME_DIR, which the login manager
// already owns 0700, and never falls back to a shared /tmp.
// os.TempDir returns $TMPDIR verbatim, slash and all, so the /tmp guard
// has to compare a cleaned path. Without that, TMPDIR="/tmp/" puts the
// socket straight back into the shared directory this change exists to
// leave.
