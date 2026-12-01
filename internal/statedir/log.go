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
	hook func(*os.File)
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
		if l.f == nil {
			return nil, os.ErrInvalid
		}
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

// rotate closes the file, moves it aside and reopens a fresh one. The
// close comes first because Windows cannot rename an open file. A failed
// rename is ignored — worst case we keep appending to the oversized
// file, which beats losing logging. If the reopen fails, f is nil and
// writes are dropped until the next rotation attempt succeeds.
func (l *Log) rotate() {
	if l.f != nil {
		l.f.Close()
		l.f = nil
	}
	_ = os.Rename(l.path, l.path+".1")
	_ = l.open()
}

// OnRotate registers fn to be called with the new file after each
// runtime rotation (not the rotation inside OpenLog). fn runs with no
// Log lock held, so it may call File or Write. Use it to re-point
// anything holding the old descriptor, e.g. debug.SetCrashOutput.
func (l *Log) OnRotate(fn func(*os.File)) {
	l.mu.Lock()
	l.hook = fn
	l.mu.Unlock()
}

// Write implements io.Writer; it is safe for concurrent use. A log that
// could not be reopened swallows the write rather than failing callers
// (log.Printf has nowhere to report it).
func (l *Log) Write(p []byte) (int, error) {
	n, hook, nf, err := l.write(p)
	if hook != nil && nf != nil {
		hook(nf)
	}
	return n, err
}

func (l *Log) write(p []byte) (n int, hook func(*os.File), nf *os.File, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil {
		if l.open() != nil {
			return len(p), nil, nil, nil
		}
	}
	if l.n > 0 && l.n+int64(len(p)) > logCap {
		l.rotate()
		if l.f == nil {
			return len(p), nil, nil, nil
		}
		hook, nf = l.hook, l.f
	}
	n, err = l.f.Write(p)
	l.n += int64(n)
	return n, hook, nf, err
}

// Close closes the file; later writes reopen it.
func (l *Log) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil {
		return nil
	}
	err := l.f.Close()
	l.f = nil
	return err
}

// File is the file currently being written. It changes on rotation, so
// take it only for one-shot uses (e.g. debug.SetCrashOutput, which dups
// the descriptor and so keeps the generation it was given).
func (l *Log) File() *os.File {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.f
}
