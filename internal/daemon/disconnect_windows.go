// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

package daemon

import (
	"errors"
	"syscall"
)

// Winsock has its own codes, and syscall.ECONNRESET does not match them.
const wsaeConnAborted = syscall.Errno(10053)

func isPlatformDisconnect(err error) bool {
	return errors.Is(err, syscall.WSAECONNRESET) || errors.Is(err, wsaeConnAborted)
}
