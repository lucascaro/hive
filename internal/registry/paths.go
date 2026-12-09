// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

package registry

import "path/filepath"

// SessionsDir is the directory that holds per-session subdirectories
// and the index file.
func SessionsDir(stateDir string) string {
	return filepath.Join(stateDir, "sessions")
}

// ProjectsDir is the directory that holds per-project subdirectories
// and the projects index file.
func ProjectsDir(stateDir string) string {
	return filepath.Join(stateDir, "projects")
}

// IdeasDir is the directory that holds one file per idea.
//
// Flat ideas/<id>.json, not a directory per record like sessions and
// projects: an idea carries no user-visible order, so there is no
// index file to be the order authority and nothing else to put beside
// the record.
func IdeasDir(stateDir string) string {
	return filepath.Join(stateDir, "ideas")
}
