// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

package daemon

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/lucascaro/hive/internal/session"
	"github.com/lucascaro/hive/internal/wire"
)

func lastInteraction(d *Daemon, id string) int64 {
	for _, s := range d.reg.List() {
		if s.ID == id {
			return s.LastInteraction
		}
	}
	return 0
}

// Spec 609: the GUI's typing report stamps the session; an unknown id
// answers no_such_session.
func TestNoteInteractionFrame_ControlConnStamps(t *testing.T) {
	d := newFrameTestDaemon(t)
	id := d.reg.List()[0].ID
	ops, errs, _ := asyncOps("")
	d.handleControlFrame(context.Background(), ops, wire.FrameNoteInteraction, mustJSON(t, wire.NoteInteractionReq{SessionID: id}))
	select {
	case e := <-errs:
		t.Fatalf("unexpected error %+v", e)
	default:
	}
	if lastInteraction(d, id) == 0 {
		t.Fatal("NOTE_INTERACTION did not stamp")
	}
	d.handleControlFrame(context.Background(), ops, wire.FrameNoteInteraction, mustJSON(t, wire.NoteInteractionReq{SessionID: "nope"}))
	if e := <-errs; e.Code != "no_such_session" {
		t.Fatalf("unknown session code = %q", e.Code)
	}
}

// A plugin must not be able to move a session up the Recent list.
func TestNoteInteractionFrame_PluginRefused(t *testing.T) {
	d := newFrameTestDaemon(t)
	id := d.reg.List()[0].ID
	ops, errs, _ := asyncOps("plugin:acme")
	d.handleControlFrame(context.Background(), ops, wire.FrameNoteInteraction, mustJSON(t, wire.NoteInteractionReq{SessionID: id}))
	expectRefused(t, errs)
	if got := lastInteraction(d, id); got != 0 {
		t.Fatalf("a refused report stamped %d", got)
	}
}

// The user's ACP prompt is an interaction; a plugin's is not.
func TestPromptAcp_UserOriginStamps_PluginOriginDoesNot(t *testing.T) {
	useFakeACP(t)
	d := newFrameTestDaemon(t)
	pe := createACPVia(t, d, asPlugin("plugin:wf"), `{"kind":"acp","agent":"claude"}`)
	d.handleControlFrame(t.Context(), asPlugin("plugin:wf"), wire.FramePromptAcp, []byte(`{"session_id":"`+pe.ID+`","text":"hi"}`))
	if got := lastInteraction(d, pe.ID); got != 0 {
		t.Fatalf("a plugin prompt stamped %d", got)
	}
	ue := createACPVia(t, d, (&recordOps{}).ops(), `{"kind":"acp","agent":"claude"}`)
	rec := &recordOps{}
	d.handleControlFrame(t.Context(), rec.ops(), wire.FramePromptAcp, []byte(`{"session_id":"`+ue.ID+`","text":"hi"}`))
	if len(rec.errs) != 0 {
		t.Fatalf("prompt errors %+v", rec.errs)
	}
	if lastInteraction(d, ue.ID) == 0 {
		t.Fatal("the user's prompt did not stamp")
	}
}

// Spec 609 criterion 5: the dictation box and the message sheet send
// through SEND_TO_SESSION from the user's control connection, and that
// delivery moves the target up the Recent list.
func TestSendToSessionFrame_UserDeliveryStamps(t *testing.T) {
	d := newFrameTestDaemon(t)
	id := d.reg.List()[0].ID
	ops, errs, _ := asyncOps("")
	d.handleControlFrame(context.Background(), ops, wire.FrameSendToSession,
		mustJSON(t, wire.SendToSessionReq{SessionID: id, Text: "echo hi", Queue: true}))
	waitUntil(t, "the delivery to stamp the session", func() bool {
		select {
		case e := <-errs:
			t.Fatalf("unexpected error %+v", e)
		default:
		}
		return lastInteraction(d, id) != 0
	})
}

// Spec 609 criterion 6: the stamps, the whole input to the Recent order
// and its day headings, come back unchanged when hived restarts.
func TestInteractionStamps_SurviveDaemonRestart(t *testing.T) {
	skipOnWindows(t)
	tmp := shortTempDir(t)
	cfg := Config{
		SocketPath:       filepath.Join(tmp, "s"),
		StateDir:         filepath.Join(tmp, "state"),
		BootstrapSession: session.Options{Shell: "/bin/bash", Cols: 80, Rows: 24},
	}
	d, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	second, err := d.reg.Create(context.Background(), wire.CreateSpec{Name: "second", Shell: "/bin/bash", Cols: 80, Rows: 24})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	ops, _, _ := asyncOps("")
	for _, id := range []string{d.reg.List()[0].ID, second.ID} {
		d.handleControlFrame(context.Background(), ops, wire.FrameNoteInteraction, mustJSON(t, wire.NoteInteractionReq{SessionID: id}))
	}
	before := map[string]int64{}
	for _, s := range d.reg.List() {
		before[s.ID] = s.LastInteraction
	}
	if err := d.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	d2, err := New(cfg)
	if err != nil {
		t.Fatalf("restart: %v", err)
	}
	t.Cleanup(func() { _ = d2.Close() })
	after := map[string]int64{}
	for _, s := range d2.reg.List() {
		after[s.ID] = s.LastInteraction
	}
	for id, ts := range before {
		if ts == 0 || after[id] != ts {
			t.Fatalf("session %s: stamp %d before restart, %d after", id, ts, after[id])
		}
	}
}
