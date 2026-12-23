// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

// Process-wide WebGL context budget (#magenta-blocks).
//
// Every SessionTerm wants its own xterm WebGL renderer, but browsers /
// WebView2 cap simultaneous WebGL contexts (~16 in Chromium). A grid of
// many tiles blows past that cap on startup: contexts get force-lost,
// the glyph texture-atlas unbinds, and the shader samples uninitialized
// texture memory — the tiles fill with solid magenta blocks.
//
// We cap ourselves well under the browser limit. N tiles get GPU
// rendering, those on screen first; the rest fall back to xterm's DOM renderer (visually
// identical, just slower) instead of thrashing the GL context pool.

// ponytail: fixed budget below the Chromium/WebView2 simultaneous-context
// cap (~16). Lower it if magenta still appears on low-end GPUs.
export const WEBGL_CONTEXT_BUDGET = 8;

export interface WebglHolder {
  // Whether the user can see this tile's terminal right now.
  webglOnScreen(): boolean;
  // Free the GL context. The slot is already gone when this is called.
  dropWebgl(): void;
}

// Slot holders, least recently shown first.
const holders = new Set<WebglHolder>();

// Try to reserve a GL context slot. Returns true if the caller may build
// a WebglAddon, false if the budget is exhausted (caller uses DOM renderer).
//
// At the budget, the slot of the tile hidden for longest is taken over.
// Below it hidden tiles keep theirs, so switching between a few sessions
// never rebuilds a renderer. A visible tile never loses its slot.
export function acquireWebglSlot(
  holder: WebglHolder,
  budget = WEBGL_CONTEXT_BUDGET,
): boolean {
  if (holders.delete(holder)) {
    holders.add(holder); // most recently shown
    return true;
  }
  if (holders.size >= budget) {
    for (const h of holders) {
      if (h.webglOnScreen()) continue;
      holders.delete(h);
      h.dropWebgl();
      break;
    }
  }
  if (holders.size >= budget) return false;
  holders.add(holder);
  return true;
}

// Release a slot. Safe to call without holding one.
export function releaseWebglSlot(holder: WebglHolder): void {
  holders.delete(holder);
}

export function activeWebglSlots(): number {
  return holders.size;
}

// Test-only: reset the module-level counter between cases.
export function _resetWebglBudget(): void {
  holders.clear();
}

// Sliding-window loss counter for the context-loss storm guard. A WebGL
// context that dies immediately after every reattach loops forever and
// freezes the GUI; this decides when a tile should stop reattaching.
//
// `s` is the tile's mutable state ({ start, count }); `now` is a
// monotonic ms clock. Returns { count, stormed } — stormed=true means
// the tile has lost its context more than `max` times within `windowMs`
// and should give up on WebGL.
// Mutable per-tile state; both fields start absent on a fresh tile.
export interface WebglLossState {
  start?: number;
  count?: number;
}

export function recordWebglLoss(
  s: WebglLossState,
  now: number,
  max: number,
  windowMs: number,
): { count: number; stormed: boolean } {
  if (now - (s.start || 0) > windowMs) {
    s.start = now;
    s.count = 0;
  }
  s.count = (s.count || 0) + 1;
  return { count: s.count, stormed: s.count > max };
}
