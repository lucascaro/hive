// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

package main

import (
	"context"

	wruntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

// raiseWindow brings the window forward after a click on a notification.
// Wails restores it first if it is minimised, and takes the foreground.
func raiseWindow(ctx context.Context) { wruntime.WindowShow(ctx) }
