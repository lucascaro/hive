// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

package daemon

import (
	"context"
	"encoding/json"
	"net"
	"testing"
	"time"

	"github.com/lucascaro/hive/internal/wire"
)

// #451: the daemon half of the parked-worktree decision — the frame
// dispatch, and the control-client count the registry consults before
// it parks at all.

// A well-formed RESOLVE_WORKTREE_CHOICE for a session that is not
// parked must be silently accepted. Two GUI windows race to answer the
// same dialog, and the loser must not see an error.
func TestResolveWorktreeChoiceUnknownSessionIsSilent(t *testing.T) {
	d := newFrameTestDaemon(t)
	rec := &recordOps{}

	payload, err := json.Marshal(wire.ResolveWorktreeChoiceReq{
		SessionID: "no-such-session",
		Choice:    wire.WorktreeChoiceProceed,
	})
	if err != nil {
		t.Fatal(err)
	}
	if done := d.handleControlFrame(context.Background(), rec.ops(),
		wire.FrameResolveWorktreeChoice, payload); done {
		t.Fatal("handler must not close the connection")
	}
	// The work runs off the read loop, so let it finish before asserting.
	d.ops.Wait()

	if len(rec.errs) != 0 {
		t.Errorf("resolving an unknown session must be silent; got %+v", rec.errs)
	}
}

// A malformed payload is answered with an error and keeps the
// connection open, like every other decoded frame.
func TestResolveWorktreeChoiceBadPayload(t *testing.T) {
	d := newFrameTestDaemon(t)
	rec := &recordOps{}

	if done := d.handleControlFrame(context.Background(), rec.ops(),
		wire.FrameResolveWorktreeChoice, []byte(`["not","an","object"]`)); done {
		t.Fatal("a bad payload must not close the connection")
	}
	if len(rec.errs) == 0 {
		t.Fatal("a bad payload must be answered with an error")
	}
}

// An unknown choice value reaches the registry, which rejects it
// without touching the session, and the daemon reports that.
func TestResolveWorktreeChoiceUnknownChoiceReportsError(t *testing.T) {
	d := newFrameTestDaemon(t)
	rec := &recordOps{}

	payload, err := json.Marshal(wire.ResolveWorktreeChoiceReq{
		SessionID: "no-such-session",
		Choice:    "banana",
	})
	if err != nil {
		t.Fatal(err)
	}
	if done := d.handleControlFrame(context.Background(), rec.ops(),
		wire.FrameResolveWorktreeChoice, payload); done {
		t.Fatal("handler must not close the connection")
	}
	d.ops.Wait()

	if len(rec.errs) != 1 || rec.errs[0].Code != "resolve_worktree_choice_failed" {
		t.Errorf("an unknown choice must be reported; got %+v", rec.errs)
	}
}

// The control-client count is what decides park-vs-hard-fail when
// worktree setup fails: with nothing attached that could show a dialog,
// the registry must refuse rather than choose for the user. Driven
// through the real serve() dispatch — poking the field would only
// assert this test's own arithmetic.
func TestControlClientCountTracksRealConnections(t *testing.T) {
	d := newFrameTestDaemon(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	count := func() int {
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.controlClients
	}
	// serve() registers the conn in d.clients, so the map must exist.
	d.mu.Lock()
	if d.clients == nil {
		d.clients = make(map[net.Conn]struct{})
	}
	d.mu.Unlock()

	if got := count(); got != 0 {
		t.Fatalf("a fresh daemon has no control clients; got %d", got)
	}

	server, client := net.Pipe()
	go d.serve(ctx, server)
	if err := wire.WriteJSON(client, wire.FrameHello, wire.Hello{
		Mode: wire.ModeControl, Version: wire.PROTOCOL_VERSION,
	}); err != nil {
		t.Fatalf("write HELLO: %v", err)
	}
	// Drain whatever the daemon writes back (WELCOME, snapshots) so the
	// unbuffered pipe cannot park the server goroutine before it counts.
	go func() {
		buf := make([]byte, 4096)
		for {
			if _, err := client.Read(buf); err != nil {
				return
			}
		}
	}()

	waitFor(t, 2*time.Second, func() bool { return count() == 1 })
	if count() != 1 {
		t.Fatalf("a connected ModeControl client must be counted; got %d", count())
	}

	_ = client.Close()
	waitFor(t, 2*time.Second, func() bool { return count() == 0 })
	if count() != 0 {
		t.Fatalf("the count must return to zero on disconnect; got %d", count())
	}
}

// A ModeSession connection is an agent's own events socket. It cannot
// render a dialog, so counting it would let the registry park a
// question nothing can answer.
func TestSessionModeIsNotCountedAsAControlClient(t *testing.T) {
	skipOnWindows(t)
	f := newTokenFixture(t)
	c := helloOn(t, f.d.EventSocketPath(), wire.ModeSession, f.worker.ID, sessionToken(f.d, f.worker.ID))
	defer c.Close()

	// The assertion is "it was accepted and still not counted". A client is
	// counted before its WELCOME is sent, so the count is final once that
	// arrives. The token matters: without it the HELLO is refused, and a
	// refused connection is never counted whatever its mode.
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	var w wire.Welcome
	if ft, err := wire.ReadJSON(c, &w); err != nil || ft != wire.FrameWelcome {
		t.Fatalf("handshake: %s %v, want WELCOME", ft, err)
	}
	f.d.mu.Lock()
	got := f.d.controlClients
	f.d.mu.Unlock()
	if got != 0 {
		t.Errorf("ModeSession must not count as a client that can answer a dialog; got %d", got)
	}
}
