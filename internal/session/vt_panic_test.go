// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

package session

import (
	"strings"
	"testing"
)

// An emulator panic must reset the mirror to a blank screen of the same
// size, leave v.mu released, and let the VT carry on.
func TestVTPanicResetsEmulatorAndKeepsGoing(t *testing.T) {
	for _, op := range []string{"Write", "Resize", "RenderSnapshot"} {
		t.Run(op, func(t *testing.T) {
			v := NewVT(30, 7)
			_, _ = v.Write([]byte("before"))
			armed := true
			v.testPanic = func(got string) {
				if armed && got == op {
					armed = false
					panic("injected " + op)
				}
			}
			switch op {
			case "Write":
				if _, err := v.Write([]byte("x")); err != nil {
					t.Fatalf("Write returned %v", err)
				}
			case "Resize":
				_ = v.Resize(40, 9)
			case "RenderSnapshot":
				_ = v.RenderSnapshot()
			}
			if armed {
				t.Fatalf("hook for %s never fired", op)
			}
			if !v.mu.TryLock() {
				t.Fatal("v.mu still held after recovered panic")
			}
			v.mu.Unlock()
			if got := v.ScreenText(); got != "" {
				t.Errorf("emulator not blank after reset: %q", got)
			}
			if _, err := v.Write([]byte("after")); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(v.ScreenText(), "after") {
				t.Errorf("VT dead after recovery: %q", v.ScreenText())
			}
			if v.panics != 1 {
				t.Errorf("panics = %d, want 1", v.panics)
			}
		})
	}
}

// The fanout to clients is independent of the emulator: a VT panic inside
// deliver must neither lose the chunk for attached clients nor leave
// Session.mu held.
func TestDeliverSurvivesVTPanic(t *testing.T) {
	sink := &bufSinkMu{}
	s := &Session{ID: "t", vt: NewVT(80, 24), sinks: map[Sink]struct{}{sink: {}}}
	s.vt.testPanic = func(string) { panic("injected") }
	s.deliver([]byte("hello"))
	s.vt.testPanic = nil
	if got := sink.String(); got != "hello" {
		t.Errorf("sink got %q, want the chunk despite the VT panic", got)
	}
	if !s.mu.TryLock() {
		t.Fatal("Session.mu still held after a recovered VT panic")
	}
	s.mu.Unlock()
	s.deliver([]byte(" again"))
	if got := sink.String(); got != "hello again" {
		t.Errorf("sink got %q after recovery", got)
	}
	if !strings.Contains(s.vt.ScreenText(), "again") {
		t.Errorf("VT not usable after recovery: %q", s.vt.ScreenText())
	}
}

// FuzzVTWrite feeds arbitrary bytes through Write, Resize and the render
// paths. The wrapper recovers emulator panics, so the target fails on any
// recovered panic: a real vt10x bug then surfaces as a corpus entry
// instead of a silent reset.
func FuzzVTWrite(f *testing.F) {
	seeds := []string{
		"hello\r\n\x1b[1mworld\x1b[m",
		"\x1b[?1049h\x1b[2J\x1b[H\x1b[38;2;1;2;3mx\x1b[0m\x1b[?1049l",
		"\x1b]0;title\x07\x1b]8;;http://x\x1b\\link\x1b]8;;\x1b\\",
		"\x1b[999;999H\x1b[999A\x1b[999B\x1b[999C\x1b[999D\x1b[3J",
		"\x1b[1;5r\n\n\n\n\n\n\n\x1b[S\x1b[T\x1b[L\x1b[M\x1b[P\x1b[@\x1b[X",
		"日本語\x1b[2K\xff\xfe\x1b[?2004h\x1b[?1000h\x1bP+q\x1b\\",
	}
	for _, s := range seeds {
		f.Add([]byte(s), uint8(20), uint8(5))
	}
	f.Fuzz(func(t *testing.T, data []byte, c, r uint8) {
		v := NewVT(int(c%200)+1, int(r%80)+1)
		half := len(data) / 2
		_, _ = v.Write(data[:half])
		_ = v.Resize(int(r%200)+1, int(c%80)+1)
		_, _ = v.Write(data[half:])
		v.RenderSnapshot()
		v.ScreenSnapshot()
		if v.panics != 0 {
			t.Fatalf("vt10x panicked (%d) on input %q", v.panics, data)
		}
	})
}
