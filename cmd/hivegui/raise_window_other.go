// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

//go:build !windows

package main

import "context"

// raiseWindow has nothing to do here: macOS brings Hive forward before the
// click reaches Go (notify_darwin.m), and Linux delivers no clicks.
func raiseWindow(context.Context) {}
