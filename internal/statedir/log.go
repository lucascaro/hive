// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

package statedir

import (
	"os"
	"path/filepath"
	"sync"
)

// logCap caps a log file before it is rotated. The GUI/daemon logs are
// diagnostic breadcrumbs, not an audit trail — an 8 MiB window is tens
// of thousands of lines, plenty to catch a freeze, while bounding disk
// use. (A prior unbounded log reached 54 MiB.) Var so tests can shrink it.
var logCap int64 = 8 << 20

// Log is an append-only file under the state dir that rotates when a
// write would take it past logCap — at open and while running, so a
// daemon that stays up for weeks stays bounded too. Rotation is a
// single-slot rename to name+".1" (replacing any previous one), so at
// most ~2x the cap is ever on disk.
//
// ponytail: single-slot size rotation, no compression or dated archives.
// Add generations only if one prior window ever proves too little.
type Log struct {
	mu   sync.Mutex
	path string
	f    *os.File
	n    int64
}

// OpenLog opens name under the state dir for appending. Best-effort:
// on error the caller gets nil and should fall back to stderr-only
// logging.
func OpenLog(name string) (*Log, error) {
	dir := Path()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	l := &Log{path: filepath.Join(dir, name)}
	if err := l.open(); err != nil {
		return nil, err
	}
	if l.n >= logCap {
		l.rotate() // oversized from a previous run
	}
	return l, nil
}

func (l *Log) open() error {
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	l.f, l.n = f, st.Size()
	return nil
}

// rotate moves the file aside and reopens a fresh one. A failed rename
// is ignored — worst case we keep appending to the oversized file,
// which beats losing logging. If the reopen fails the old handle stays
// in use.
func (l *Log) rotate() {
	old := l.f
	_ = os.Rename(l.path, l.path+".1")
	if err := l.open(); err != nil {
		l.f = old
		return
	}
	old.Close()
}

// Write implements io.Writer; it is safe for concurrent use.
func (l *Log) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.n > 0 && l.n+int64(len(p)) > logCap {
		l.rotate()
	}
	n, err := l.f.Write(p)
	l.n += int64(n)
	return n, err
}

// File is the file currently being written. It changes on rotation, so
// take it only for one-shot uses (e.g. debug.SetCrashOutput, which dups
// the descriptor and so keeps the generation it was given).
func (l *Log) File() *os.File {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.f
}
