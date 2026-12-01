// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

package daemon

import (
	"testing"
	"time"

	"github.com/lucascaro/hive/internal/wire"
)

// A panic inside a control-frame handler must cost only that client its
// connection: the daemon keeps serving, and every PTY it hosts lives.
func TestControlFramePanicClosesOnlyThatConnection(t *testing.T) {
	skipOnWindows(t)
	d := startTestDaemon(t)
	hook := func(ft wire.FrameType) {
		if ft == wire.FrameListProjects {
			panic("injected handler panic")
		}
	}
	d.frameHook.Store(&hook)

	victim := dial(t, d)
	defer victim.Close()
	handshake(t, victim, wire.Hello{Mode: wire.ModeControl})
	if err := wire.WriteJSON(victim, wire.FrameListProjects, struct{}{}); err != nil {
		t.Fatalf("write: %v", err)
	}
	// Read until the daemon hangs up; any read error means it did. A
	// deadline expiry would mean the connection was left open.
	deadline := time.Now().Add(5 * time.Second)
	_ = victim.SetReadDeadline(deadline)
	for {
		if _, _, err := wire.ReadFrame(victim); err != nil {
			if time.Now().After(deadline.Add(-100 * time.Millisecond)) {
				t.Fatalf("victim connection was not closed: %v", err)
			}
			break
		}
	}

	// A second client is served normally.
	ok := dial(t, d)
	defer ok.Close()
	handshake(t, ok, wire.Hello{Mode: wire.ModeControl})
	if err := wire.WriteJSON(ok, wire.FrameListSessions, wire.ListSessionsReq{}); err != nil {
		t.Fatalf("write: %v", err)
	}
	readControlFrame(t, ok, wire.FrameSessions, 5*time.Second)
}
