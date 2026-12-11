// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

// Spec 609: the Recent sidebar order and its day headings.

import { afterAll, beforeAll, describe, expect, it } from 'vitest';
import {
  dayBucket,
  interactionTime,
  recentOrder,
  type RecentSession,
} from '../../src/lib/recent-order.js';

const s = (
  id: string,
  pid: string,
  order: number,
  t?: number,
  extra: Partial<RecentSession> = {},
): RecentSession => ({
  id,
  project_id: pid,
  order,
  last_interaction: t,
  ...extra,
});
const ids = (xs: { id: string }[]) => xs.map((x) => x.id);

describe('recentOrder', () => {
  it('sorts newest first across projects', () => {
    expect(
      ids(
        recentOrder([
          s('a', 'p1', 0, 10),
          s('b', 'p2', 0, 30),
          s('c', 'p1', 1, 20),
        ]),
      ),
    ).toEqual(['b', 'c', 'a']);
  });

  it('falls back to the creation time', () => {
    const old = s('old', 'p', 0, undefined, {
      created: '2020-01-01T00:00:00Z',
    });
    const touched = s('t', 'p', 1, Date.parse('2021-01-01T00:00:00Z'));
    const fresh = s('fresh', 'p', 2, undefined, {
      created: '2022-01-01T00:00:00Z',
    });
    expect(ids(recentOrder([old, touched, fresh]))).toEqual([
      'fresh',
      't',
      'old',
    ]);
    expect(interactionTime(s('none', 'p', 0))).toBe(0);
  });

  it('keeps a worktree group adjacent, placed by its newest member, in manual order', () => {
    const wt = { worktree_path: '/w' };
    const out = recentOrder([
      s('g1', 'p', 0, 5, wt),
      s('x', 'p', 1, 20),
      s('g2', 'p', 2, 30, wt),
      s('y', 'p', 3, 10),
    ]);
    // The group's newest member (g2, 30) places it first; inside, g1
    // keeps its place ahead of g2 — the manual order.
    expect(ids(out)).toEqual(['g1', 'g2', 'x', 'y']);
  });

  it('does not merge same-path sessions of two projects', () => {
    const wt = { worktree_path: '/same' };
    const out = recentOrder([
      s('a1', 'A', 0, 10, wt),
      s('b1', 'B', 0, 20, wt),
      s('a2', 'A', 1, 5, wt),
    ]);
    expect(ids(out)).toEqual(['b1', 'a1', 'a2']);
  });

  it('breaks ties on id, deterministically', () => {
    expect(ids(recentOrder([s('b', 'p', 0, 7), s('a', 'q', 0, 7)]))).toEqual([
      'a',
      'b',
    ]);
  });
});

describe('dayBucket', () => {
  // Local time, pinned to a zone with daylight saving. Node re-reads TZ
  // when it changes, and every Date below is built inside a test.
  const tz = process.env.TZ;
  const at = (y: number, m: number, d: number, h = 12) =>
    new Date(y, m - 1, d, h).getTime();
  // Built after TZ is set: collection runs before beforeAll.
  let now = 0;
  beforeAll(() => {
    process.env.TZ = 'America/New_York';
    now = at(2026, 3, 10, 9);
  });
  afterAll(() => {
    if (tz === undefined) delete process.env.TZ;
    else process.env.TZ = tz;
  });

  it('buckets by local calendar day', () => {
    expect(dayBucket(at(2026, 3, 10, 0), now)).toBe('today');
    expect(dayBucket(at(2026, 3, 9, 23), now)).toBe('yesterday');
    expect(dayBucket(at(2026, 3, 8), now)).toBe('week');
    expect(dayBucket(at(2026, 3, 3), now)).toBe('week');
    expect(dayBucket(at(2026, 3, 2), now)).toBe('older');
    expect(dayBucket(now + 60_000, now)).toBe('today');
  });

  it('counts a daylight-saving day as one day', () => {
    // US DST began 2026-03-08: a 23-hour day sits inside this span.
    const after = at(2026, 3, 9, 0);
    expect(dayBucket(at(2026, 3, 8, 0), after)).toBe('yesterday');
    expect(dayBucket(at(2026, 3, 7, 0), after)).toBe('week');
    expect(dayBucket(at(2026, 3, 1, 0), after)).toBe('older');
  });
});
