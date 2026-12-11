// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

package registry

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lucascaro/hive/internal/acp/acptest"
	"github.com/lucascaro/hive/internal/agentstate"
	"github.com/lucascaro/hive/internal/wire"
)

func stampOf(r *Registry, id string) int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	if e, ok := r.entries[id]; ok {
		return e.lastInteraction
	}
	return 0
}

func savedStamp(t *testing.T, r *Registry, id string) int64 {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(SessionsDir(r.stateDir), id, "session.json"))
	if err != nil {
		t.Fatal(err)
	}
	var m MetaFile
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m.LastInteraction
}

func noEvent(t *testing.T, ch Listener) {
	t.Helper()
	select {
	case ev := <-ch:
		t.Fatalf("unexpected event %s for %s", ev.Kind, ev.Session.ID)
	default:
	}
}

func TestNoteInteraction_StampsPersistsAndBroadcasts(t *testing.T) {
	skipOnWindows(t)
	now := int64(1_000_000)
	pinClock(t, &now)
	r := freshRegistry(t)
	a := mustCreate(t, r, wire.CreateSpec{Name: "a"})
	ch, unsub := r.Subscribe()
	defer unsub()
	drain(ch)

	if err := r.NoteInteraction(a.ID); err != nil {
		t.Fatal(err)
	}
	ev := nextEvent(t, ch)
	if ev.Kind != wire.SessionEventInteraction || ev.Session.ID != a.ID || ev.Session.LastInteraction != now {
		t.Fatalf("event = %s/%s/%d, want interaction/%s/%d", ev.Kind, ev.Session.ID, ev.Session.LastInteraction, a.ID, now)
	}
	if got := savedStamp(t, r, a.ID); got != now {
		t.Fatalf("session.json last_interaction = %d, want %d", got, now)
	}
}

func TestNoteInteraction_CoalescesWhileTopWithinWindow(t *testing.T) {
	skipOnWindows(t)
	now := int64(2_000_000)
	pinClock(t, &now)
	r := freshRegistry(t)
	a := mustCreate(t, r, wire.CreateSpec{Name: "a"})
	ch, unsub := r.Subscribe()
	defer unsub()
	drain(ch)
	_ = r.NoteInteraction(a.ID)
	nextEvent(t, ch)
	now += 500
	_ = r.NoteInteraction(a.ID)
	noEvent(t, ch)
	if got := stampOf(r, a.ID); got != now-500 {
		t.Fatalf("stamp moved inside the window: %d", got)
	}
	now += 600 // past the window
	_ = r.NoteInteraction(a.ID)
	if ev := nextEvent(t, ch); ev.Session.LastInteraction != now {
		t.Fatalf("stamp after window = %d, want %d", ev.Session.LastInteraction, now)
	}
}

func TestNoteInteraction_AlternatingAndStrictlyIncreasing(t *testing.T) {
	skipOnWindows(t)
	now := int64(3_000_000)
	pinClock(t, &now)
	r := freshRegistry(t)
	a := mustCreate(t, r, wire.CreateSpec{Name: "a"})
	b := mustCreate(t, r, wire.CreateSpec{Name: "b"})
	// Same millisecond throughout: A, B, A must still each move to the top.
	for _, id := range []string{a.ID, b.ID, a.ID} {
		_ = r.NoteInteraction(id)
	}
	sa, sb := stampOf(r, a.ID), stampOf(r, b.ID)
	if sa <= sb || sb <= now {
		t.Fatalf("stamps a=%d b=%d, want a > b > %d", sa, sb, now)
	}
}

func TestNoteInteraction_PersistRateLimitedAndFlushedOnClose(t *testing.T) {
	skipOnWindows(t)
	now := int64(4_000_000)
	pinClock(t, &now)
	t.Setenv("SHELL", "/bin/sh")
	r, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := mustCreate(t, r, wire.CreateSpec{Name: "a"})
	b := mustCreate(t, r, wire.CreateSpec{Name: "b"})
	_ = r.NoteInteraction(a.ID) // written
	first := now
	now += 100
	_ = r.NoteInteraction(b.ID)
	now += 100
	_ = r.NoteInteraction(a.ID) // a moves to the top, but its write waits
	if got := stampOf(r, a.ID); got != now {
		t.Fatalf("in-memory stamp = %d, want %d", got, now)
	}
	if got := savedStamp(t, r, a.ID); got != first {
		t.Fatalf("session.json = %d inside the write window, want still %d", got, first)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if got := savedStamp(t, r, a.ID); got != now {
		t.Fatalf("Close did not flush the pending stamp: %d, want %d", got, now)
	}
}

func TestNoteInteraction_TimerFlushesPendingStamp(t *testing.T) {
	skipOnWindows(t)
	prev := interactRepeatWindow
	interactRepeatWindow = 50 * time.Millisecond
	t.Cleanup(func() { interactRepeatWindow = prev })
	r := freshRegistry(t)
	a := mustCreate(t, r, wire.CreateSpec{Name: "a"})
	b := mustCreate(t, r, wire.CreateSpec{Name: "b"})
	_ = r.NoteInteraction(a.ID)
	_ = r.NoteInteraction(b.ID)
	_ = r.NoteInteraction(a.ID)
	want := stampOf(r, a.ID)
	waitFor(t, "timer flush", func() bool { return savedStamp(t, r, a.ID) == want })
}

func TestNoteInteraction_SurvivesRegistryReload(t *testing.T) {
	skipOnWindows(t)
	now := int64(5_000_000)
	pinClock(t, &now)
	t.Setenv("SHELL", "/bin/sh")
	dir := t.TempDir()
	r, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	a := mustCreate(t, r, wire.CreateSpec{Name: "a"})
	b := mustCreate(t, r, wire.CreateSpec{Name: "b"})
	_ = r.NoteInteraction(a.ID)
	saved := stampOf(r, a.ID)
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	r2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r2.Close() })
	if got := stampOf(r2, a.ID); got != saved {
		t.Fatalf("reloaded stamp = %d, want %d", got, saved)
	}
	// A clock that went backwards must still sort new input above old.
	now -= 10_000
	_ = r2.NoteInteraction(b.ID)
	if stampOf(r2, b.ID) <= saved {
		t.Fatalf("post-restart stamp %d not above persisted %d", stampOf(r2, b.ID), saved)
	}
}

func TestNoteInteraction_UnknownID(t *testing.T) {
	r := freshRegistry(t)
	if err := r.NoteInteraction("nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func TestFocusDoesNotStamp(t *testing.T) {
	skipOnWindows(t)
	r := freshRegistry(t)
	a := mustCreate(t, r, wire.CreateSpec{Name: "a"})
	if err := r.SetFocused(a.ID); err != nil {
		t.Fatal(err)
	}
	if got := stampOf(r, a.ID); got != 0 {
		t.Fatalf("focus stamped %d", got)
	}
}

func TestSendToSession_TypedDeliveryStamps(t *testing.T) {
	skipOnWindows(t)
	r := freshRegistry(t)
	manualClock(t, r)
	e, sess := liveSession(t, r, wire.CreateSpec{Name: "t"})
	if _, err := r.SendToSession(e.ID, "hello", false, wire.OriginUser); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "typed", func() bool { return strings.Contains(ptyText(sess), "hello") })
	if stampOf(r, e.ID) == 0 {
		t.Fatal("a typed delivery did not stamp")
	}
}

func TestSendToSession_FailedDeliveryDoesNotStamp(t *testing.T) {
	skipOnWindows(t)
	r := freshRegistry(t)
	manualClock(t, r)
	e, sess := liveSession(t, r, wire.CreateSpec{Name: "t"})
	goWorking(t, r, e, sess, time.Now())
	if _, err := r.SendToSession(e.ID, "busy", false, wire.OriginUser); !errors.Is(err, ErrSessionBusy) {
		t.Fatalf("err = %v, want busy", err)
	}
	if got := stampOf(r, e.ID); got != 0 {
		t.Fatalf("a refused send stamped %d", got)
	}
}

func TestSendToSession_QueuedStampsOnDrainNotEnqueue(t *testing.T) {
	skipOnWindows(t)
	r := freshRegistry(t)
	manualClock(t, r)
	e, sess := liveSession(t, r, wire.CreateSpec{Name: "q"})
	now := time.Now()
	goWorking(t, r, e, sess, now)
	if kind, err := r.SendToSession(e.ID, "later", true, wire.OriginUser); err != nil || kind != wire.DeliveryQueued {
		t.Fatalf("send = %q %v, want queued", kind, err)
	}
	if got := stampOf(r, e.ID); got != 0 {
		t.Fatalf("enqueue stamped %d", got)
	}
	sample(r, e, now.Add(agentstate.QuietAfter)) // idle: arms the drain
	waitFor(t, "drained", func() bool { return strings.Contains(ptyText(sess), "later") })
	waitFor(t, "stamp on drain", func() bool { return stampOf(r, e.ID) != 0 })
}

func TestDrainOne_FailedWriteDoesNotStamp(t *testing.T) {
	skipOnWindows(t)
	r := freshRegistry(t)
	manualClock(t, r)
	e, sess := liveSession(t, r, wire.CreateSpec{Name: "q"})
	r.mu.Lock()
	e.pendingInputs = []string{"x"}
	e.pendingBytes = 1
	r.mu.Unlock()
	_ = sess.Close() // the write fails
	r.drainOne(e.ID)
	if got := stampOf(r, e.ID); got != 0 {
		t.Fatalf("a failed drain write stamped %d", got)
	}
}

func TestSendFromSession_StampsTarget(t *testing.T) {
	skipOnWindows(t)
	r := freshRegistry(t)
	manualClock(t, r)
	from := grantedSender(t, r, "boss")
	target, sess := liveSession(t, r, wire.CreateSpec{Name: "worker"})
	setAgent(r, target, "aider")
	goIdle(t, r, target, sess, time.Now())
	if _, _, err := r.SendFromSession(from.ID, target.ID, "note"); err != nil {
		t.Fatal(err)
	}
	if stampOf(r, target.ID) == 0 {
		t.Fatal("an agent-to-agent message did not stamp its target")
	}
	if got := stampOf(r, from.ID); got != 0 {
		t.Fatalf("the sender was stamped %d", got)
	}
}

func TestSendToSession_AcpPrincipalOriginStamps(t *testing.T) {
	dir := useFakeACP(t, acptest.FlagBlock)
	r := freshRegistry(t)
	e := createACP(t, r, wire.CreateSpec{Name: "a"})
	if _, err := r.SendToSession(e.ID, "do it", false, "plugin:x"); err != nil {
		t.Fatal(err)
	}
	if stampOf(r, e.ID) == 0 {
		t.Fatal("an ACP delivery from a principal did not stamp")
	}
	acptest.Release(dir)
	waitFor(t, "turn end", idleAfterTurn(r, e.ID))
}

func TestAnswerPermission_Stamps(t *testing.T) {
	useFakeACP(t, acptest.FlagPermission)
	r := freshRegistry(t)
	e := createACP(t, r, wire.CreateSpec{Name: "a"})
	// PromptACP directly: the composer's stamp lives in the daemon handler.
	if err := r.PromptACP(e.ID, "hello", wire.OriginUser); err != nil {
		t.Fatal(err)
	}
	var perm *wire.AcpPermission
	waitFor(t, "permission", func() bool {
		msg, _ := r.AcpTranscript(e.ID)
		perm = msg.Permission
		return perm != nil
	})
	if got := stampOf(r, e.ID); got != 0 {
		t.Fatalf("PromptACP itself stamped %d", got)
	}
	done := make(chan error, 1)
	go func() { done <- r.AnswerPermission(e.ID, perm.RequestID, "allow") }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("AnswerPermission deadlocked")
	}
	if stampOf(r, e.ID) == 0 {
		t.Fatal("a permission answer did not stamp")
	}
}

func TestResolvePlanReview_StampsOnlyOnUserAnswer(t *testing.T) {
	skipNonPosix(t)
	r := freshRegistry(t)
	e := createShell(t, r)
	id, _, err := r.ParkPlanReview(e.ID, wire.PlanReviewSourcePi, "# plan")
	if err != nil {
		t.Fatal(err)
	}
	if r.ResolvePlanReview(wire.ResolvePlanReviewReq{SessionID: e.ID, ReviewID: "other", Decision: wire.PlanReviewApprove}) {
		t.Fatal("stale id applied")
	}
	if got := stampOf(r, e.ID); got != 0 {
		t.Fatalf("a stale answer stamped %d", got)
	}
	done := make(chan bool, 1)
	go func() {
		done <- r.ResolvePlanReview(wire.ResolvePlanReviewReq{SessionID: e.ID, ReviewID: id, Decision: wire.PlanReviewApprove})
	}()
	select {
	case ok := <-done:
		if !ok {
			t.Fatal("matching answer not applied")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ResolvePlanReview deadlocked")
	}
	if stampOf(r, e.ID) == 0 {
		t.Fatal("the user's plan-review answer did not stamp")
	}
}

func TestPlanReviewCancel_DoesNotStamp(t *testing.T) {
	skipNonPosix(t)
	r := freshRegistry(t)
	e := createShell(t, r)
	_, ch, err := r.ParkPlanReview(e.ID, wire.PlanReviewSourceClaude, "# one")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.ParkPlanReview(e.ID, wire.PlanReviewSourceClaude, "# two"); err != nil {
		t.Fatal(err)
	}
	decisionOf(t, ch) // the first is cancelled by the replacement
	if got := stampOf(r, e.ID); got != 0 {
		t.Fatalf("a cancelled review stamped %d", got)
	}
}

// The write window runs from when a stamp was written, not from the
// stamp's own time: a flush at 1000 of a stamp taken at 200 must hold
// the next write until 2000, or two writes land 200ms apart.
func TestNoteInteraction_WriteWindowFromActualSave(t *testing.T) {
	skipOnWindows(t)
	now := int64(5_000_000)
	pinClock(t, &now)
	t.Setenv("SHELL", "/bin/sh")
	r, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	a := mustCreate(t, r, wire.CreateSpec{Name: "a"})
	b := mustCreate(t, r, wire.CreateSpec{Name: "b"})
	start := now
	_ = r.NoteInteraction(a.ID) // written at start
	now = start + 100
	_ = r.NoteInteraction(b.ID)
	now = start + 200
	_ = r.NoteInteraction(a.ID) // pending
	flushed := now
	// The timer's flush, at start+1000.
	now = start + 1000
	r.mu.Lock()
	e := r.entries[a.ID]
	e.interactTimer.Stop()
	e.interactTimer = nil
	r.saveInteractionLocked(e)
	r.mu.Unlock()
	now = start + 1100
	_ = r.NoteInteraction(b.ID)
	now = start + 1200
	_ = r.NoteInteraction(a.ID)
	if got := savedStamp(t, r, a.ID); got != flushed {
		t.Fatalf("session.json = %d, written again 200ms after the last write; want still %d", got, flushed)
	}
}
