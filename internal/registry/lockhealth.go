// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

package registry

import "time"

// LockHealthy reports whether r.mu can be taken within timeout. The
// daemon asks after recovering a panic on a client connection: a lock the
// panic left held (a plain Unlock the unwind skipped) never frees, so
// every later request would hang. It polls TryLock, and releases at once.
func (r *Registry) LockHealthy(timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if r.mu.TryLock() {
			r.mu.Unlock()
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(10 * time.Millisecond)
	}
}
