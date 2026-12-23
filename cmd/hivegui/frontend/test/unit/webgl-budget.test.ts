// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

import { describe, it, expect, beforeEach } from 'vitest';
import {
  acquireWebglSlot,
  releaseWebglSlot,
  activeWebglSlots,
  _resetWebglBudget,
  recordWebglLoss,
} from '../../src/lib/webgl-budget.js';

describe('webgl context budget', () => {
  beforeEach(() => _resetWebglBudget());

  function tile(onScreen: boolean) {
    const t = {
      onScreen,
      dropped: 0,
      webglOnScreen: () => t.onScreen,
      dropWebgl: () => {
        t.dropped++;
      },
    };
    return t;
  }

  it('refuses past the budget while every holder is on screen', () => {
    const shown = [tile(true), tile(true)];
    for (const t of shown) expect(acquireWebglSlot(t, 2)).toBe(true);
    expect(acquireWebglSlot(tile(true), 2)).toBe(false); // DOM renderer
    expect(shown.map((t) => t.dropped)).toEqual([0, 0]);
    expect(activeWebglSlots()).toBe(2);
  });

  it('takes the slot of the tile hidden for longest', () => {
    const [a, b, c] = [tile(true), tile(false), tile(false)];
    for (const t of [a, b, c]) acquireWebglSlot(t, 3);
    acquireWebglSlot(b, 3); // shown again, so c is now the oldest
    expect(acquireWebglSlot(tile(true), 3)).toBe(true);
    expect([a.dropped, b.dropped, c.dropped]).toEqual([0, 0, 1]);
    expect(activeWebglSlots()).toBe(3);
  });

  it('leaves hidden tiles alone below the budget', () => {
    const hidden = tile(false);
    acquireWebglSlot(hidden, 2);
    acquireWebglSlot(tile(true), 2);
    expect(hidden.dropped).toBe(0);
  });

  it('counts a holder once, and a double release is safe', () => {
    const [a, b] = [tile(true), tile(true)];
    acquireWebglSlot(a, 2);
    acquireWebglSlot(a, 2);
    expect(activeWebglSlots()).toBe(1);
    acquireWebglSlot(b, 2);
    releaseWebglSlot(a);
    releaseWebglSlot(a);
    expect(activeWebglSlots()).toBe(1);
    expect(acquireWebglSlot(tile(true), 2)).toBe(true);
  });
});

describe('recordWebglLoss (context-loss storm guard)', () => {
  const MAX = 3;
  const WIN = 10000;

  it('does not storm at or below the threshold', () => {
    const s = { start: 0, count: 0 };
    expect(recordWebglLoss(s, 1000, MAX, WIN).stormed).toBe(false); // 1
    expect(recordWebglLoss(s, 1100, MAX, WIN).stormed).toBe(false); // 2
    expect(recordWebglLoss(s, 1200, MAX, WIN).stormed).toBe(false); // 3
  });

  it('storms once losses exceed the threshold within the window', () => {
    const s = { start: 0, count: 0 };
    for (let i = 0; i < MAX; i++) recordWebglLoss(s, 1000 + i, MAX, WIN);
    const r = recordWebglLoss(s, 1000 + MAX, MAX, WIN); // 4th
    expect(r.count).toBe(4);
    expect(r.stormed).toBe(true);
  });

  it('resets the counter after the window elapses (slow flapping is fine)', () => {
    const s = { start: 0, count: 0 };
    recordWebglLoss(s, 1000, MAX, WIN);
    recordWebglLoss(s, 2000, MAX, WIN);
    recordWebglLoss(s, 3000, MAX, WIN);
    // Next loss is past the window → counter restarts, no storm.
    const r = recordWebglLoss(s, 3000 + WIN + 1, MAX, WIN);
    expect(r.count).toBe(1);
    expect(r.stormed).toBe(false);
  });
});
