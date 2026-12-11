// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

// Package plugins holds the plugins that ship inside Hive. Only the
// directories embedded below are bundled; the rest of this tree
// (examples, the SDK) is installed by hand or vendored.
package plugins

import "embed"

// Builtin is every bundled plugin, one top-level directory per id.
// hived materializes it into its state dir on every start
// (internal/plugin.Config.Builtin).
// The workflows plugin is listed file by file so its tests, dev tools and
// type shims (about half the tree) are not shipped: the runtime is
// main.mjs, its manifest, the SDK copy, engine/, ir/, sdk/ and bundled/.
// It arrives disabled; the user turns it on.
//
//go:embed all:plan-review
//go:embed workflows/hive-plugin.json workflows/hive-plugin.mjs workflows/main.mjs workflows/package.json workflows/README.md
//go:embed workflows/engine workflows/ir workflows/sdk workflows/bundled
var Builtin embed.FS
