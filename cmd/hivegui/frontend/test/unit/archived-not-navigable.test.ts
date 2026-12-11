// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

// Spec 608 criterion 7: archived sessions are not running, so next/prev,
// ⌘1–9 and ⌘B never land on one. They live in their own store slice;
// this pins that the walkers read only the live sessions.
import { beforeEach, describe, expect, it } from 'vitest';
import { nextAttentionId, orderedSessions } from '../../src/app/selectors.js';
import type { ArchivedSessionInfo, SessionInfo } from '../../src/app/state.js';
import { resetStore } from '../../src/store/store.js';

const live = [
  { id: 'live1', name: 'one', project_id: 'p1', attention: true },
  { id: 'live2', name: 'two', project_id: 'p1' },
] as unknown as SessionInfo[];

const archived = [
  {
    session_id: 'gone',
    name: 'gone',
    color: '',
    agent: 'claude',
    project_id: 'p1',
    project_name: 'hive',
    worktree_branch: '',
    archived_at: '2026-12-01T00:00:00Z',
  },
] as ArchivedSessionInfo[];

beforeEach(() => {
  resetStore({
    projects: [{ id: 'p1', name: 'hive' }] as never,
    sessions: live,
    archived,
    activeId: 'live2',
  });
});

describe('archived sessions are not navigable', () => {
  it('orderedSessions lists only live sessions', () => {
    const ids = orderedSessions().map((s) => s.id);
    expect(ids).toContain('live1');
    expect(ids).not.toContain('gone');
  });

  it('the attention walk never picks an archived session', () => {
    expect(nextAttentionId()).not.toBe('gone');
  });
});
