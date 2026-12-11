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

// A handler that panics holding d.mu without releasing it must end in the
// fatal path, not in a daemon that answers nobody.
func TestControlFramePanicLeavingLockHeldIsFatal(t *testing.T) {
	skipOnWindows(t)
	old := lockProbeTimeout.Load()
	lockProbeTimeout.Store(300 * time.Millisecond)
	t.Cleanup(func() { lockProbeTimeout.Store(old) })

	d := startTestDaemon(t)
	wedged := make(chan string, 1)
	d.onWedged = func(msg string) {
		wedged <- msg
		d.mu.Unlock() // let the test daemon shut down
	}
	hook := func(ft wire.FrameType) {
		if ft == wire.FrameListProjects {
			d.mu.Lock()
			panic("injected panic holding d.mu")
		}
	}
	d.frameHook.Store(&hook)

	c := dial(t, d)
	defer c.Close()
	handshake(t, c, wire.Hello{Mode: wire.ModeControl})
	if err := wire.WriteJSON(c, wire.FrameListProjects, struct{}{}); err != nil {
		t.Fatalf("write: %v", err)
	}
	select {
	case <-wedged:
	case <-time.After(5 * time.Second):
		t.Fatal("a panic that left d.mu held was neither fatal nor recovered: daemon is wedged")
	}
}
