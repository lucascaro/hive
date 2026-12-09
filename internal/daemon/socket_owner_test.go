// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

package daemon

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// An inode number is reusable, so a replacement daemon's fresh socket
// can be os.SameFile as the one this daemon bound — observed on Linux
// /tmp, where the dying daemon then unlinked the live daemon's socket
// and left it serving an inode nobody can dial.
//
// This fabricates that collision exactly: a Daemon whose sockInfo IS
// the stat of a live daemon's socket (what inode reuse produces) must
// still leave the file alone, because something is serving it.
func TestRemoveOwnSocketLeavesALiveSocketAlone(t *testing.T) {
	skipOnWindows(t)
	live := startTestDaemon(t)
	sock := live.SocketPath()
	info, err := os.Stat(sock)
	if err != nil {
		t.Fatalf("stat live socket: %v", err)
	}

	dying := &Daemon{sock: sock, sockInfo: info}
	dying.removeOwnSocket()

	if _, err := os.Stat(sock); err != nil {
		t.Fatalf("the live daemon's socket was unlinked: %v", err)
	}
	c := dial(t, live)
	_ = c.Close()
}

// The other half: with nothing serving the path, teardown still cleans
// up after itself.
func TestRemoveOwnSocketRemovesADeadSocket(t *testing.T) {
	skipOnWindows(t)
	tmp := shortTempDir(t)
	sock := tmp + "/s"
	if err := os.WriteFile(sock, nil, 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	info, err := os.Stat(sock)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}

	(&Daemon{sock: sock, sockInfo: info}).removeOwnSocket()

	if _, err := os.Stat(sock); !os.IsNotExist(err) {
		t.Fatalf("stat after removeOwnSocket = %v, want not-exist", err)
	}
}

// probeListener records, at the moment the control listener closes,
// whether the events socket file is already gone.
type probeListener struct {
	net.Listener
	evsock     string
	evsockGone bool
	once       sync.Once
}

func (p *probeListener) Close() error {
	p.once.Do(func() {
		_, err := os.Stat(p.evsock)
		p.evsockGone = errors.Is(err, os.ErrNotExist)
	})
	return p.Listener.Close()
}

// The events listener must be closed (and so unlinked: Go's
// UnixListener.Close removes its path) BEFORE the control listener.
// The control socket going quiet is what lets a replacement daemon
// bind, and an events-listener close landing after that unlinks the
// replacement's .events by path, so its children cannot report.
func TestEventsSocketUnlinkedBeforeControlSocketCloses(t *testing.T) {
	skipOnWindows(t)
	for _, viaRun := range []bool{true, false} {
		tmp := shortTempDir(t)
		d, err := New(Config{SocketPath: filepath.Join(tmp, "s"), StateDir: filepath.Join(tmp, "state")})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		probe := &probeListener{Listener: d.ln, evsock: d.evsock}
		d.ln = probe
		if viaRun {
			done := make(chan struct{})
			go func() { defer close(done); _ = d.Run(context.Background()) }()
			d.Shutdown()
			<-done
		}
		_ = d.Close()
		if !probe.evsockGone {
			t.Errorf("viaRun=%v: events socket still on disk when the control listener closed", viaRun)
		}
	}
}
