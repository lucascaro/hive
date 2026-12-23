// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

package daemon

import (
	"errors"
	"io"
	"net"
	"syscall"
)

// isDisconnect reports whether a read ended because the connection did:
// the client hung up, or the daemon closed it. That is how every window,
// tab and hook connection ends, so it is not worth a log line. A frame cut
// off halfway (io.ErrUnexpectedEOF) or a malformed one still is.
func isDisconnect(err error) bool {
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return false
	}
	return errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) ||
		errors.Is(err, syscall.ECONNRESET) || isPlatformDisconnect(err)
}
