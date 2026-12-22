// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

// What a right-click in the terminal does, or null to leave it alone.
//
// A program that turned mouse reporting on (vim, htop) gets the click
// itself, so acting on it too would paste into the program. Shift is
// xterm's own way past mouse reporting, for selecting as well.
export function rightClickAction(o: {
  isWindows: boolean;
  hasSelection: boolean;
  mouseTrackingMode?: string;
  shiftKey: boolean;
}): 'copy' | 'paste' | null {
  if (!o.isWindows) return null;
  const reporting = (o.mouseTrackingMode ?? 'none') !== 'none';
  if (reporting && !o.shiftKey) return null;
  return o.hasSelection ? 'copy' : 'paste';
}
