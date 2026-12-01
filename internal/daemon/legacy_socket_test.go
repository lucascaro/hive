// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

package daemon

import (
	"path/filepath"
	"testing"
)

// HIVE_SOCKET pins the path explicitly, so there is nothing to migrate
// from and the probe must stay out of the way — an isolated dev daemon
// (scripts/dev-iso.sh) would otherwise refuse to start whenever the
// user's real Hive was up.
// A leftover socket file is not a running daemon. Spawning onto the old
// path because a stale file was there would be worse than the collision
// the probe exists to catch.
// The legacy path lives in the world-writable /tmp, and on a machine
// that never ran a pre-move Hive the directory is absent — so another
// account can create it and listen. Believing that would wedge every
// consumer of the answer: the daemon refuses to start beside a
// "running" daemon the user cannot see, hivebar pins to the squatted
// path on every reconnect, and the GUI's spawn hits the same refusal.
// An unverifiable directory must read as "no legacy daemon".
// An explicit socket path that is not the platform default belongs to a
// test or an isolated dev daemon; neither should refuse to start because
// the user's real, pre-move Hive is running.
func TestLegacyDaemonBlockingIgnoresNonDefaultSockets(t *testing.T) {
	skipOnWindows(t)
	if _, blocked := legacyDaemonBlocking(filepath.Join(t.TempDir(), "s")); blocked {
		t.Fatal("a non-default socket path was blocked by the legacy probe")
	}
}
