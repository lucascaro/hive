// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

package session

import "strings"

// sessionEnv builds the environment a spawned session runs with, from
// base — the daemon's own environment.
//
// TERM is forced because a tile is an xterm.js terminal whatever the
// daemon itself was started under. NO_COLOR is dropped for the same
// reason: it reaches hived only by inheritance from whichever shell
// happened to launch the GUI, it says nothing about the tile, and while
// it is set every agent and shell Hive spawns renders monochrome.
//
// TERM_PROGRAM is Hive's own name for the same reason. Agents and shell
// startup files read it to decide what the terminal can do, so a value
// inherited from iTerm, VS Code or Apple Terminal made one session behave
// differently from another depending on what started the daemon (#523).
func sessionEnv(base []string) []string {
	env := make([]string, 0, len(base)+2)
	for _, kv := range base {
		switch name, _, _ := strings.Cut(kv, "="); name {
		case "NO_COLOR", "TERM_PROGRAM", "TERM_PROGRAM_VERSION":
			continue
		}
		env = append(env, kv)
	}
	return append(env, "TERM=xterm-256color", "TERM_PROGRAM=hive")
}
