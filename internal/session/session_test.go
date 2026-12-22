// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

package session

import (
	"bytes"
	"errors"
	"log"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func skipOnWindows(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("session E2E tests require POSIX shell")
	}
}

type bufSinkMu struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *bufSinkMu) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *bufSinkMu) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// drainUntil polls fn until it returns true or the deadline expires.
func drainUntil(fn func() bool, d time.Duration) bool {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if fn() {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return fn()
}

func TestSessionEchoAndPersistsState(t *testing.T) {
	skipOnWindows(t)
	sess, err := Start(Options{Shell: "/bin/bash", Cols: 80, Rows: 24})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer sess.Close()

	sink := &bufSinkMu{}
	unsub, err := sess.SubscribeWithAtomicReplay(sink, func([]byte) error { return nil })
	if err != nil {
		t.Fatalf("SubscribeWithAtomicReplay: %v", err)
	}
	defer unsub()

	// Send a command, expect to see its output in the sink.
	if _, err := sess.Write([]byte("echo HIVE_PROBE_$((1+1))\n")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if !drainUntil(func() bool { return strings.Contains(sink.String(), "HIVE_PROBE_2") }, 2*time.Second) {
		t.Fatalf("expected HIVE_PROBE_2 in output, got %q", sink.String())
	}

	// Set state, then re-subscribe with a fresh sink: the scrollback
	// snapshot should include the prior output.
	if _, err := sess.Write([]byte("export HIVE_FOO=marker_42\n")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	// Give it a moment to round-trip.
	time.Sleep(200 * time.Millisecond)

	sink2 := &bufSinkMu{}
	var replay []byte
	unsub2, err := sess.SubscribeWithAtomicReplay(sink2, func(r []byte) error {
		replay = r
		return nil
	})
	if err != nil {
		t.Fatalf("SubscribeWithAtomicReplay: %v", err)
	}
	defer unsub2()

	if !bytes.Contains(replay, []byte("HIVE_PROBE_2")) {
		t.Errorf("scrollback replay missing prior output; got %q", replay)
	}

	// Live stream should also work after re-subscribe.
	if _, err := sess.Write([]byte("echo done_$HIVE_FOO\n")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if !drainUntil(func() bool { return strings.Contains(sink2.String(), "done_marker_42") }, 2*time.Second) {
		t.Fatalf("expected done_marker_42 after re-subscribe; got %q", sink2.String())
	}
}

func TestCmdExeEscape(t *testing.T) {
	cases := []struct {
		name string
		in   []string
		want string
	}{
		{"single plain word", []string{"claude"}, `"claude"`},
		{"flag with value", []string{"claude", "--model", "opus"}, `"claude" "--model" "opus"`},
		{"arg with space", []string{"claude", "--name", "claude opus"}, `"claude" "--name" "claude opus"`},
		{"empty string preserved", []string{"foo", ""}, `"foo" ""`},
		// cmd.exe leaves `& | < > ^` alone inside double quotes, so the
		// helper merely wraps them. `%` is intentionally excluded — cmd
		// expands `%VAR%` even inside quotes, so quoting alone does not
		// neutralize it. See the doc comment on cmdExeEscape.
		{"cmd metacharacters inside quotes", []string{"echo", "a&b|c^d>e<f"}, `"echo" "a&b|c^d>e<f"`},
		// Pin actual behavior for `%`: the helper does not escape it.
		// The quoted output is verbatim; cmd.exe will perform variable
		// expansion at spawn time. Callers must not pass `%` expecting
		// it to survive.
		{"percent passes through verbatim (not escaped)", []string{"echo", "100%done"}, `"echo" "100%done"`},
		{"embedded double quote", []string{"echo", `she said "hi"`}, `"echo" "she said \"hi\""`},
		// CR and LF are dropped for every caller. cmd.exe re-parses a
		// batch argument line, so a raw newline ends the command and the
		// tail becomes the next one — CVE-2024-27980's shape. There is
		// no escape for a newline inside a quoted argument, so dropping
		// is the only safe answer.
		{"newline dropped, not escaped", []string{"echo", "one\ntwo"}, `"echo" "onetwo"`},
		{"carriage return dropped too", []string{"echo", "one\r\ntwo"}, `"echo" "onetwo"`},
		{"trailing backslashes get doubled before closing quote", []string{"x", `c:\path\`}, `"x" "c:\path\\"`},
		{"backslash before quote", []string{"x", `a\"b`}, `"x" "a\\\"b"`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := cmdExeEscape(c.in)
			if got != c.want {
				t.Fatalf("cmdExeEscape(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

func TestStartSpawnsCmdOnWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows-only spawn path")
	}
	// The spawner already wraps Cmd in `cmd.exe /S /C "..."`; using
	// cmd.exe's built-in `echo` directly verifies that wrapping without
	// the double-cmd-wrap that would confuse cmd.exe's quote parser.
	sess, err := Start(Options{Cmd: []string{"echo", "hivetest"}, Cols: 80, Rows: 24})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer sess.Close()
	sink := &bufSinkMu{}
	unsub, err := sess.SubscribeWithAtomicReplay(sink, func([]byte) error { return nil })
	if err != nil {
		t.Fatalf("SubscribeWithAtomicReplay: %v", err)
	}
	defer unsub()
	if !drainUntil(func() bool { return strings.Contains(sink.String(), "hivetest") }, 5*time.Second) {
		t.Fatalf("expected hivetest in output, got %q", sink.String())
	}
}

func TestStartSpawnsCmdOnUnix(t *testing.T) {
	skipOnWindows(t)
	sess, err := Start(Options{Shell: "/bin/bash", Cmd: []string{"echo", "hivetest"}, Cols: 80, Rows: 24})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer sess.Close()
	sink := &bufSinkMu{}
	unsub, err := sess.SubscribeWithAtomicReplay(sink, func([]byte) error { return nil })
	if err != nil {
		t.Fatalf("SubscribeWithAtomicReplay: %v", err)
	}
	defer unsub()
	if !drainUntil(func() bool { return strings.Contains(sink.String(), "hivetest") }, 5*time.Second) {
		t.Fatalf("expected hivetest in output, got %q", sink.String())
	}
}

func TestSessionResize(t *testing.T) {
	skipOnWindows(t)
	sess, err := Start(Options{Shell: "/bin/bash", Cols: 80, Rows: 24})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer sess.Close()

	sink := &bufSinkMu{}
	unsub, err := sess.SubscribeWithAtomicReplay(sink, func([]byte) error { return nil })
	if err != nil {
		t.Fatalf("SubscribeWithAtomicReplay: %v", err)
	}
	defer unsub()

	if err := sess.Resize(132, 50); err != nil {
		t.Fatalf("Resize: %v", err)
	}
	// Wait briefly for SIGWINCH to be delivered before asking stty.
	time.Sleep(100 * time.Millisecond)
	if _, err := sess.Write([]byte("stty size\n")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if !drainUntil(func() bool { return strings.Contains(sink.String(), "50 132") }, 2*time.Second) {
		t.Fatalf("expected 50 132 from stty; got %q", sink.String())
	}
}

// TestSessionDoneClosesWhenChildExits pins the exit contract the whole
// daemon is built on: when the process running on the PTY exits, Done()
// closes on its own, with nobody calling Close() first. Everything
// downstream keys off it — the registry's watchSessionExit blocks on
// Done() to flip the tile to exited, cancel the AgentSessionID capture
// and release the entry.
//
// It is deliberately not skipped on Windows: the ConPTY output pipe
// stays open after the child exits (conhost holds it until
// ClosePseudoConsole), so a session that only ever noticed the exit via
// a PTY read error never noticed it at all there.
//
// The output assertion is part of the contract, not a bonus: whatever
// tears the PTY down on exit must not do it so eagerly that the child's
// last bytes are dropped before readLoop can mirror them.
func TestSessionDoneClosesWhenChildExits(t *testing.T) {
	opts := Options{Cmd: []string{"echo", "hive_exit_probe"}, Cols: 80, Rows: 24}
	if runtime.GOOS != "windows" {
		opts.Shell = "/bin/bash"
	}
	sess, err := Start(opts)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	// Close() is exactly what masks this bug, so it may only run as
	// cleanup — after the assertion below has had its say.
	t.Cleanup(func() { _ = sess.Close() })

	sink := &bufSinkMu{}
	unsub, err := sess.SubscribeWithAtomicReplay(sink, func(replay []byte) error {
		_, err := sink.Write(replay)
		return err
	})
	if err != nil {
		t.Fatalf("SubscribeWithAtomicReplay: %v", err)
	}
	defer unsub()

	select {
	case <-sess.Done():
	case <-time.After(10 * time.Second):
		t.Fatalf("Done() never closed after the child exited (session leaked: readLoop, its OS thread and the PTY stay parked for the life of the daemon)")
	}
	if !strings.Contains(sink.String(), "hive_exit_probe") {
		t.Fatalf("child output lost during exit teardown; got %q", sink.String())
	}
}

// A child exiting is the ordinary end of a session, so it must not log
// a "pty read" error. On Linux the reaper's PTY close surfaces in
// readLoop as EIO (the master's "slave side hung up"), not EOF or
// os.ErrClosed, and used to cost one error line per session exit. On
// macOS the read ends with EOF, so this only bites on the Linux leg.
func TestChildExitLogsNoPtyReadError(t *testing.T) {
	opts := Options{Cmd: []string{"true"}, Cols: 80, Rows: 24}
	if runtime.GOOS != "windows" {
		opts.Shell = "/bin/bash"
	}
	logs := &bufSinkMu{}
	prev := log.Writer()
	log.SetOutput(logs)
	t.Cleanup(func() { log.SetOutput(prev) })

	sess, err := Start(opts)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = sess.Close() })
	select {
	case <-sess.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("Done() never closed after the child exited")
	}
	if got := logs.String(); strings.Contains(got, "pty read") {
		t.Fatalf("child exit logged a pty read error:\n%s", got)
	}
}

// The spawn line must say what was started without repeating the config
// JSON Hive generates or the prompt the user wrote.
func TestSpawnLogOmitsLongArgsAndPrompt(t *testing.T) {
	opts := Options{Cols: 80, Rows: 24, Cmd: []string{
		"echo", "--session-id", "abc-123", "--settings", strings.Repeat("s", 2000), "--", "my private idea",
	}}
	if runtime.GOOS != "windows" {
		opts.Shell = "/bin/bash"
	}
	logs := &bufSinkMu{}
	prev := log.Writer()
	log.SetOutput(logs)
	t.Cleanup(func() { log.SetOutput(prev) })

	sess, err := Start(opts)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = sess.Close() })

	got := logs.String()
	want := `"echo" "--session-id" "abc-123" "--settings" <2000 bytes> "--" <15 bytes> (cwd=`
	if !strings.Contains(got, want) {
		t.Errorf("spawn line = %q, want it to contain %q", got, want)
	}
	if strings.Contains(got, "private idea") {
		t.Errorf("the opening prompt was logged: %q", got)
	}
}

// A sink registered after fanoutClose would never be closed: nothing
// fans out again. The window is real, because readLoop closes done only
// after fanoutClose returns, so the guard must key on fanoutClose itself.
// Calling fanoutClose directly (with done still open) pins that: a
// done-based guard lets this subscription through.
func TestSubscribeAfterFanoutCloseFails(t *testing.T) {
	skipOnWindows(t)
	sess, err := Start(Options{Shell: "/bin/sh", Cols: 80, Rows: 24})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer sess.Close()

	sess.fanoutClose()
	select {
	case <-sess.Done():
		t.Fatal("precondition: done must still be open to exercise the gap")
	default:
	}

	called := false
	unsub, err := sess.SubscribeWithAtomicReplay(&bufSinkMu{}, func([]byte) error {
		called = true
		return nil
	})
	if !errors.Is(err, ErrSessionClosed) {
		t.Fatalf("err = %v, want ErrSessionClosed", err)
	}
	if unsub != nil || called {
		t.Fatalf("unsub=%v writeFn called=%v; want neither", unsub != nil, called)
	}
	sess.mu.Lock()
	n := len(sess.sinks)
	sess.mu.Unlock()
	if n != 0 {
		t.Fatalf("sinks = %d, want 0", n)
	}
}
