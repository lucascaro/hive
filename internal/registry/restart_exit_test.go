// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

package registry

import (
	"context"
	"slices"
	"strings"
	"sync/atomic"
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

// silentRespawn makes every spawn (create and restart alike) a silent
// cat, so the only bytes on the screen are what the PTY echoes.
func silentRespawn(t *testing.T) {
	t.Helper()
	t.Cleanup(SetStartSessionForTest(func(o session.Options) (*session.Session, error) {
		o.Cmd = []string{"/bin/sh", "-c", "exec cat >/dev/null"}
		return session.Start(o)
	}))
}

func liveSess(r *Registry, id string) *session.Session {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.entries[id].sess
}

func agentSessionIDOf(r *Registry, id string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.entries[id].AgentSessionID
}

// An opening prompt the user has not placed yet survives a restart and
// is pasted into the respawned process, once, whichever of Restart's
// teardown and the old session's exit watcher unbinds the old process.
func TestRestartKeepsTheOpeningPromptForTheNewProcess(t *testing.T) {
	skipOnWindows(t)
	for _, order := range []string{"restart first", "watcher first"} {
		t.Run(order, func(t *testing.T) {
			r := freshRegistry(t)
			silentRespawn(t)
			e, old := liveSession(t, r, wire.CreateSpec{Name: "seeded"})
			queuePrompt(r, e.ID, "carry me over", "")

			if order == "restart first" {
				release := make(chan struct{})
				hook := func(s *session.Session) func() {
					if s == old {
						<-release
					}
					return func() {}
				}
				watchExitHookForTest.Store(&hook)
				t.Cleanup(func() { watchExitHookForTest.Store(nil) })
				defer close(release)
			} else {
				// The watcher unbinds the old process while Restart owns
				// the phase, so Restart's own teardown finds a vacant
				// slot and only respawns.
				r.mu.Lock()
				e.Phase = wire.PhaseRestarting
				r.mu.Unlock()
				_ = old.Close()
				waitFor(t, "the watcher to unbind the old process", func() bool { return liveSess(r, e.ID) == nil })
				if got := pendingPromptOf(r, e.ID); got != "carry me over" {
					t.Fatalf("pendingPrompt = %q after the watcher ran, want the offer standing", got)
				}
			}
			if err := r.Restart(e.ID); err != nil {
				t.Fatal(err)
			}
			if got := pendingPromptOf(r, e.ID); got != "carry me over" {
				t.Fatalf("pendingPrompt = %q after restart, want the offer standing", got)
			}
			fresh := liveSess(r, e.ID)
			if fresh == nil || fresh == old {
				t.Fatal("restart did not bind a new process")
			}
			for range 2 { // the second is a no-op: the offer was cleared
				if err := r.ResolvePrompt(e.ID, true); err != nil {
					t.Fatalf("ResolvePrompt: %v", err)
				}
			}
			waitFor(t, "the prompt to reach the new process", func() bool {
				return strings.Contains(ptyText(fresh), "carry me over")
			})
			time.Sleep(150 * time.Millisecond)
			if n := strings.Count(ptyText(fresh), "carry me over"); n != 1 {
				t.Errorf("new process got the prompt %d times, want once", n)
			}
			if strings.Contains(ptyText(old), "carry me over") {
				t.Error("the old process got the prompt")
			}
		})
	}
}

// A Codex-style agent (id captured after spawn) restarted before its id
// was captured captures one from the new process; one restarted after is
// left alone.
func TestRestartRecapturesAMissingAgentSessionID(t *testing.T) {
	skipOnWindows(t)
	var calls atomic.Int32
	captureSessionIDForTest = func(ctx context.Context, _ string, _ time.Time) (string, error) {
		if calls.Add(1) == 1 {
			<-ctx.Done() // the first process dies before its id lands
			return "", ctx.Err()
		}
		return "captured-from-respawn", nil
	}
	t.Cleanup(func() { captureSessionIDForTest = nil })
	r := freshRegistry(t)
	silentRespawn(t)
	e, err := r.Create(context.Background(), wire.CreateSpec{Name: "cx", Agent: "codex", Cols: 80, Rows: 24})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the first capture to start", func() bool { return calls.Load() == 1 })

	if err := r.Restart(e.ID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the respawn's id to be captured", func() bool {
		return agentSessionIDOf(r, e.ID) == "captured-from-respawn"
	})

	if err := r.Restart(e.ID); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if n := calls.Load(); n != 2 {
		t.Errorf("capture ran %d times, want 2: a session with an id must not capture again", n)
	}
	if got := agentSessionIDOf(r, e.ID); got != "captured-from-respawn" {
		t.Errorf("AgentSessionID = %q after the second restart, want it kept", got)
	}
}
