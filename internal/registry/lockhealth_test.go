// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

package registry

import (
	"testing"
	"time"
)

func TestLockHealthy(t *testing.T) {
	r := &Registry{}
	if !r.LockHealthy(50 * time.Millisecond) {
		t.Fatal("free lock reported unhealthy")
	}
	r.mu.Lock()
	if r.LockHealthy(50 * time.Millisecond) {
		t.Fatal("held lock reported healthy")
	}
	go func() { time.Sleep(30 * time.Millisecond); r.mu.Unlock() }()
	if !r.LockHealthy(2 * time.Second) {
		t.Fatal("lock released during the poll reported unhealthy")
	}
}
