// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

package daemon

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"testing/iotest"
	"time"

	"github.com/lucascaro/hive/internal/wire"
)

// readError returns what ReadFrame reports on the server end of a real
// unix socket after end has acted on it.
func readError(t *testing.T, end func(client, server net.Conn)) error {
	t.Helper()
	// Not t.TempDir(): a socket path has to fit in about 100 characters.
	base := "/tmp"
	if runtime.GOOS == "windows" {
		base = ""
	}
	dir, err := os.MkdirTemp(base, "hd")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	ln, err := net.Listen("unix", filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	client, err := net.Dial("unix", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	server, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	end(client, server)
	_ = server.SetReadDeadline(time.Now().Add(3 * time.Second))
	_, _, err = wire.ReadFrame(server)
	if err == nil {
		t.Fatal("ReadFrame succeeded on an ended connection")
	}
	return err
}

func TestOrdinaryDisconnectsAreNotErrors(t *testing.T) {
	for name, end := range map[string]func(client, server net.Conn){
		"client hung up": func(c, _ net.Conn) { _ = c.Close() },
		"client hung up with unread data": func(c, s net.Conn) {
			// Closing with bytes still queued resets the connection.
			if _, err := s.Write(make([]byte, 1024)); err != nil {
				t.Error(err)
			}
			time.Sleep(20 * time.Millisecond)
			_ = c.Close()
			time.Sleep(20 * time.Millisecond)
		},
		"daemon closed it": func(_, s net.Conn) { _ = s.Close() },
	} {
		t.Run(name, func(t *testing.T) {
			if err := readError(t, end); !isDisconnect(err) {
				t.Errorf("%v (%T) would be logged as an error", err, errors.Unwrap(err))
			}
		})
	}
}

func TestRealReadFailuresAreStillLogged(t *testing.T) {
	cut := readError(t, func(c, _ net.Conn) {
		if _, err := c.Write([]byte{1, 2}); err != nil {
			t.Error(err)
		}
		_ = c.Close()
	})
	// Only the frame header arrives.
	noPayload := readError(t, func(c, _ net.Conn) {
		if _, err := c.Write([]byte{1, 0, 0, 0, 9}); err != nil {
			t.Error(err)
		}
		_ = c.Close()
	})
	_, _, reset := wire.ReadFrame(io.MultiReader(
		strings.NewReader("\x01\x00"), iotest.ErrReader(syscall.ECONNRESET)))
	for _, err := range []error{cut, noPayload, reset, io.ErrUnexpectedEOF, fmt.Errorf("frame too large")} {
		if isDisconnect(err) {
			t.Errorf("%v would be hidden", err)
		}
	}
}
