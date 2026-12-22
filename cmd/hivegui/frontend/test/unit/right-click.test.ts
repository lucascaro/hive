// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

import { describe, expect, it } from 'vitest';
import { rightClickAction } from '../../src/lib/right-click.js';

const base = { isWindows: true, hasSelection: false, shiftKey: false };

describe('rightClickAction', () => {
  it('copies a selection, pastes without one', () => {
    expect(rightClickAction({ ...base, hasSelection: true })).toBe('copy');
    expect(rightClickAction(base)).toBe('paste');
  });

  it('does nothing off Windows', () => {
    expect(rightClickAction({ ...base, isWindows: false })).toBeNull();
  });

  it('yields to mouse reporting unless Shift is held', () => {
    const on = { ...base, mouseTrackingMode: 'vt200' };
    expect(rightClickAction(on)).toBeNull();
    expect(rightClickAction({ ...on, shiftKey: true })).toBe('paste');
    expect(rightClickAction({ ...base, mouseTrackingMode: 'none' })).toBe(
      'paste',
    );
  });
});
