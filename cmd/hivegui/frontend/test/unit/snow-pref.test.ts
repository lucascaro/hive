// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

import { describe, expect, it } from 'vitest';
import { isSnowing, readSnow } from '../../src/theme/snow-pref';

const store = (v: string | null) =>
  ({ getItem: () => v }) as unknown as Storage;

describe('readSnow', () => {
  it('follows the holidays when unset, unknown or unreadable', () => {
    expect(readSnow(store(null))).toBe('holidays');
    expect(readSnow(store('blizzard'))).toBe('holidays');
    const denied = {
      getItem: () => {
        throw new Error('denied');
      },
    } as unknown as Storage;
    expect(readSnow(denied)).toBe('holidays');
  });

  it('reads back each choice', () => {
    expect(readSnow(store('off'))).toBe('off');
    expect(readSnow(store('holidays'))).toBe('holidays');
    expect(readSnow(store('always'))).toBe('always');
  });
});

describe('isSnowing', () => {
  it('covers Dec 1 to Jan 6 for the holidays', () => {
    const on = (m: number, d: number) =>
      isSnowing('holidays', new Date(2026, m, d, 12));
    expect(on(10, 30)).toBe(false);
    expect(on(11, 1)).toBe(true);
    expect(on(11, 31)).toBe(true);
    expect(on(0, 6)).toBe(true);
    expect(on(0, 7)).toBe(false);
    expect(on(6, 1)).toBe(false);
  });

  it('ignores the date otherwise', () => {
    expect(isSnowing('always', new Date(2026, 6, 1))).toBe(true);
    expect(isSnowing('off', new Date(2026, 11, 25))).toBe(false);
  });
});
