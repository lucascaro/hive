// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

package statedir

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func shrinkCap(t *testing.T, n int64) string {
	t.Helper()
	old := logCap
	logCap = n
	t.Cleanup(func() { logCap = old })
	dir := t.TempDir()
	t.Setenv("HIVE_STATE_DIR", dir)
	return dir
}

func TestLogRotatesAtRuntimeWithoutReopen(t *testing.T) {
	dir := shrinkCap(t, 10)
	l, err := OpenLog("x.log")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })                      // Windows cannot remove an open file
	if _, err := l.Write([]byte("aaaaaaaa\n")); err != nil { // 9 bytes, under cap
		t.Fatal(err)
	}
	if _, err := l.Write([]byte("bbbbbbbb\n")); err != nil { // would pass cap: rotate first
		t.Fatal(err)
	}
	prev, err := os.ReadFile(filepath.Join(dir, "x.log.1"))
	if err != nil || string(prev) != "aaaaaaaa\n" {
		t.Fatalf(".1 = %q, %v; want first write", prev, err)
	}
	cur, _ := os.ReadFile(filepath.Join(dir, "x.log"))
	if string(cur) != "bbbbbbbb\n" {
		t.Fatalf("current = %q; want only second write", cur)
	}
}

func TestOpenLogRotatesOversizedFile(t *testing.T) {
	dir := shrinkCap(t, 10)
	if err := os.WriteFile(filepath.Join(dir, "y.log"), []byte(strings.Repeat("z", 20)), 0o600); err != nil {
		t.Fatal(err)
	}
	l, err := OpenLog("y.log")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	if st, _ := os.Stat(filepath.Join(dir, "y.log")); st.Size() != 0 {
		t.Errorf("fresh log size = %d, want 0", st.Size())
	}
	if _, err := os.Stat(filepath.Join(dir, "y.log.1")); err != nil {
		t.Errorf("no .1: %v", err)
	}
}

func TestOnRotateReceivesNewFile(t *testing.T) {
	dir := shrinkCap(t, 10)
	l, err := OpenLog("z.log")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	var got *os.File
	calls := 0
	l.OnRotate(func(f *os.File) {
		calls++
		_ = l.File() // must not deadlock: hook runs outside the lock
		got = f
	})
	_, _ = l.Write([]byte("aaaaaaaa\n"))
	if calls != 0 {
		t.Fatalf("hook fired without rotation")
	}
	_, _ = l.Write([]byte("bbbbbbbb\n"))
	if calls != 1 || got == nil || got != l.File() {
		t.Fatalf("calls=%d got=%v; want 1 call with the current file", calls, got)
	}
	if got.Name() != filepath.Join(dir, "z.log") {
		t.Errorf("hook file = %s", got.Name())
	}
}
