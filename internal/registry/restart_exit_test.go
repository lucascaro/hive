// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

package registry

import (
	"slices"
	"testing"
	"time"

	"github.com/lucascaro/hive/internal/session"
	"github.com/lucascaro/hive/internal/wire"
)

// stepsSince returns the state steps after seq, failing on a lost history.
func stepsSince(t *testing.T, r *Registry, id string, seq uint64) (wire.SessionInfo, []string, uint64) {
	t.Helper()
	info, steps, now, lost, found := r.StateView(id, seq)
	if !found || lost {
		t.Fatalf("StateView(%s): found %v, lost %v", id, found, lost)
	}
	return info, steps, now
}

// wantExitThenRespawn asserts steps record the old process's exit exactly
// once, before the respawn's reset to idle.
func wantExitThenRespawn(t *testing.T, steps []string) {
	t.Helper()
	exits := 0
	for _, st := range steps {
		if st == wire.StateExited {
			exits++
		}
	}
	at := slices.Index(steps, wire.StateExited)
	if exits != 1 || at < 0 || !slices.Contains(steps[at+1:], wire.StateIdle) {
		t.Fatalf("restart steps = %v, want one exited followed by the respawn's idle", steps)
	}
}

// A restart records the old process's exit even when its teardown takes
// the lock before the old session's exit watcher, and the watcher, coming
// late, neither records the exit again nor touches the new session.
func TestRestartRecordsTheExitWhenItBeatsTheWatcher(t *testing.T) {
	skipOnWindows(t)
	r := freshRegistry(t)
	e, old := liveSession(t, r, wire.CreateSpec{Name: "restarted"})
	t.Cleanup(SetStartSessionForTest(func(o session.Options) (*session.Session, error) {
		o.Cmd = []string{"/bin/cat"}
		return session.Start(o)
	}))

	release, watcherDone := make(chan struct{}), make(chan struct{})
	hook := func(s *session.Session) func() {
		if s != old {
			return func() {}
		}
		<-release
		return func() { close(watcherDone) }
	}
	watchExitHookForTest.Store(&hook)
	t.Cleanup(func() { watchExitHookForTest.Store(nil) })

	_, _, seq := stepsSince(t, r, e.ID, StateSeqNone)
	if err := r.Restart(e.ID); err != nil {
		t.Fatal(err)
	}
	info, steps, seq := stepsSince(t, r, e.ID, seq)
	wantExitThenRespawn(t, steps)
	if !info.Alive || info.State == wire.StateExited {
		t.Fatalf("after restart: %+v, want alive and not exited", info)
	}

	close(release)
	select {
	case <-watcherDone:
	case <-time.After(5 * time.Second):
		t.Fatal("the old session's exit watcher never returned")
	}
	info, steps, _ = stepsSince(t, r, e.ID, seq)
	if len(steps) != 0 || !info.Alive || info.State == wire.StateExited {
		t.Fatalf("stale watcher changed the restarted session: steps %v, info %+v", steps, info)
	}
}

// An ACP restart records the old adapter's exit too: stopACP unbinds the
// adapter before watchACPExit can, so it is the one that must record it.
func TestRestartRecordsAnACPExit(t *testing.T) {
	useFakeACP(t)
	r := freshRegistry(t)
	e := createACP(t, r, wire.CreateSpec{Name: "a"})
	_, _, seq := stepsSince(t, r, e.ID, StateSeqNone)
	if err := r.Restart(e.ID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "alive", func() bool { return info(r, e.ID).Alive })
	_, steps, _ := stepsSince(t, r, e.ID, seq)
	wantExitThenRespawn(t, steps)
}
