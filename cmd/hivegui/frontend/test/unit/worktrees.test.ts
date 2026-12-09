// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

import { describe, it, expect } from 'vitest';
import {
  classifyWorktree,
  deleteBlockers,
  canDelete,
  canRename,
  needsConfirm,
  sessionNames,
  statusLabel,
  sortWorktrees,
  sortBranches,
  ageParts,
  lastActivity,
  branchStatusLabel,
  shortPath,
  deleteConfirmMessage,
  readSessionIds,
  readRepoRoot,
  readOrphanBranches,
  readWorktrees,
  readProjectIdOf,
  readIsMain,
  type WorktreeInfo,
} from '../../src/lib/worktrees.js';

// A pristine detached worktree — the baseline every case varies from.
function wt(overrides: Partial<WorktreeInfo> = {}): WorktreeInfo {
  return { path: '/repo/.worktrees/feature', branch: 'feature', ...overrides };
}

describe('classifyWorktree', () => {
  it('flags the main checkout', () => {
    expect(classifyWorktree(wt({ is_main: true }))).toBe('main');
  });

  it('flags a worktree with sessions as active', () => {
    expect(classifyWorktree(wt({ session_ids: ['s1'] }))).toBe('active');
  });

  it('treats uncommitted changes as holding work', () => {
    expect(classifyWorktree(wt({ uncommitted: true }))).toBe('holding');
  });

  it('treats unpushed commits as holding work', () => {
    expect(classifyWorktree(wt({ unpushed: 2 }))).toBe('holding');
  });

  // A squash merge leaves the branch ahead of the default ref while
  // its work is already upstream, so the row is disposable.
  it('treats a merged branch with unpushed commits as idle', () => {
    expect(classifyWorktree(wt({ unpushed: 2, merged: true }))).toBe('idle');
  });

  it('still holds when a merged branch has uncommitted changes', () => {
    expect(classifyWorktree(wt({ merged: true, uncommitted: true }))).toBe(
      'holding',
    );
  });

  // The conservative direction: an unanswerable base must never read
  // as disposable.
  it('treats an unknown comparison base as holding work', () => {
    expect(classifyWorktree(wt({ unknown: true }))).toBe('holding');
  });

  it('calls a clean detached worktree idle', () => {
    expect(classifyWorktree(wt())).toBe('idle');
  });

  it('prefers active over holding when both apply', () => {
    expect(
      classifyWorktree(wt({ session_ids: ['s1'], uncommitted: true })),
    ).toBe('active');
  });
});

describe('deleteBlockers', () => {
  it('returns nothing for a clean detached worktree', () => {
    expect(deleteBlockers(wt())).toEqual([]);
    expect(canDelete(wt())).toBe(true);
    expect(needsConfirm(wt())).toBe(false);
  });

  it('blocks the main checkout absolutely and says nothing else', () => {
    const blockers = deleteBlockers(wt({ is_main: true, uncommitted: true }));
    expect(blockers).toHaveLength(1);
    expect(blockers[0].absolute).toBe(true);
    expect(canDelete(wt({ is_main: true }))).toBe(false);
  });

  it('blocks a worktree with live sessions absolutely', () => {
    const blockers = deleteBlockers(wt({ session_ids: ['s1', 's2'] }));
    expect(blockers[0].absolute).toBe(true);
    expect(blockers[0].reason).toContain('2 sessions');
    expect(canDelete(wt({ session_ids: ['s1'] }))).toBe(false);
  });

  it('singularises the session count', () => {
    expect(deleteBlockers(wt({ session_ids: ['s1'] }))[0].reason).toContain(
      '1 session is running',
    );
  });

  // Order mirrors the daemon's refusal order in
  // registry.RemoveWorktree, so the message shown is the one the
  // daemon would actually send back.
  it('orders in-use before dirty before unpushed', () => {
    const blockers = deleteBlockers(
      wt({ session_ids: ['s1'], uncommitted: true, unpushed: 3 }),
    );
    expect(blockers.map((b) => b.absolute)).toEqual([true, false, false]);
    expect(blockers[1].reason).toContain('uncommitted');
    expect(blockers[2].reason).toContain('3 commits');
  });

  it('reports dirty and unpushed as overridable', () => {
    const w = wt({ uncommitted: true, unpushed: 1 });
    expect(deleteBlockers(w).every((b) => !b.absolute)).toBe(true);
    expect(canDelete(w)).toBe(true);
    expect(needsConfirm(w)).toBe(true);
  });

  it('drops the unpushed blocker once the branch is merged', () => {
    const w = wt({ unpushed: 3, merged: true });
    expect(deleteBlockers(w)).toHaveLength(0);
    expect(needsConfirm(w)).toBe(false);
  });

  it('explains an unknown base instead of implying it is clean', () => {
    const blockers = deleteBlockers(wt({ unknown: true }));
    expect(blockers).toHaveLength(1);
    expect(blockers[0].reason).toContain('could not be compared');
    expect(needsConfirm(wt({ unknown: true }))).toBe(true);
  });

  it('does not double-report unknown when a count is available', () => {
    const blockers = deleteBlockers(wt({ unpushed: 2, unknown: true }));
    expect(blockers).toHaveLength(1);
    expect(blockers[0].reason).toContain('2 commits');
  });
});

describe('canRename', () => {
  it('allows a detached-from-sessions branch worktree', () => {
    expect(canRename(wt())).toBe(true);
  });

  // Moving the directory out from under a running shell is the whole
  // reason this is refused.
  it('refuses while a session is inside', () => {
    expect(canRename(wt({ session_ids: ['s1'] }))).toBe(false);
  });

  it('refuses the main checkout', () => {
    expect(canRename(wt({ is_main: true }))).toBe(false);
  });

  it('refuses a detached HEAD (no branch to rename)', () => {
    expect(canRename(wt({ detached: true, branch: '' }))).toBe(false);
  });

  it('allows renaming a worktree that merely holds work', () => {
    expect(canRename(wt({ uncommitted: true, unpushed: 4 }))).toBe(true);
  });
});

describe('statusLabel', () => {
  it('says clean when there is nothing to report', () => {
    expect(statusLabel(wt())).toBe('clean');
  });

  it('joins every condition', () => {
    const label = statusLabel(
      wt({ session_ids: ['a', 'b'], uncommitted: true, unpushed: 1 }),
    );
    expect(label).toBe('2 sessions · uncommitted changes · 1 unpushed commit');
  });

  // The badge says "merged"; the label must not repeat the ahead
  // count, which is misleading once the work is upstream.
  it('drops the ahead count once merged', () => {
    expect(statusLabel(wt({ unpushed: 2, merged: true }))).toBe('clean');
  });

  it('names the main checkout', () => {
    expect(statusLabel(wt({ is_main: true }))).toContain('main checkout');
  });

  // The main checkout is never probed, so its unknown flag is noise.
  it('does not report a missing remote for the main checkout', () => {
    expect(statusLabel(wt({ is_main: true, unknown: true }))).not.toContain(
      'no remote',
    );
  });

  it('reports a missing remote for a detached worktree', () => {
    expect(statusLabel(wt({ unknown: true }))).toContain(
      'no remote to compare',
    );
  });
});

describe('sortWorktrees', () => {
  it('orders main, then active, then holding, then idle', () => {
    const list = [
      wt({ path: '/d', branch: 'idle' }),
      wt({ path: '/c', branch: 'holding', uncommitted: true }),
      wt({ path: '/b', branch: 'active', session_ids: ['s'] }),
      wt({ path: '/a', branch: 'main', is_main: true }),
    ];
    expect(sortWorktrees(list).map((w) => w.branch)).toEqual([
      'main',
      'active',
      'holding',
      'idle',
    ]);
  });

  it('breaks ties on branch and is stable across calls', () => {
    const list = [
      wt({ branch: 'b', path: '/2' }),
      wt({ branch: 'a', path: '/1' }),
    ];
    expect(sortWorktrees(list).map((w) => w.branch)).toEqual(['a', 'b']);
    expect(sortWorktrees(sortWorktrees(list)).map((w) => w.branch)).toEqual([
      'a',
      'b',
    ]);
  });

  it('puts the most recently touched first within a group', () => {
    const list = [
      wt({ path: '/a', branch: 'a', commit_time: '2026-01-01T00:00:00Z' }),
      wt({ path: '/z', branch: 'z', commit_time: '2026-06-01T00:00:00Z' }),
      // An edit newer than everything lifts an older commit.
      wt({
        path: '/m',
        branch: 'm',
        uncommitted: true,
        commit_time: '2025-01-01T00:00:00Z',
        edit_time: '2026-09-01T00:00:00Z',
      }),
      wt({
        path: '/h',
        branch: 'h',
        uncommitted: true,
        commit_time: '2026-03-01T00:00:00Z',
      }),
    ];
    // holding (m, h) before idle (z, a): the group still dominates.
    expect(sortWorktrees(list).map((w) => w.branch)).toEqual([
      'm',
      'h',
      'z',
      'a',
    ]);
  });

  it('sorts rows with no time last, then by branch', () => {
    const list = [
      wt({ path: '/b', branch: 'b' }),
      wt({ path: '/a', branch: 'a' }),
      wt({ path: '/z', branch: 'z', commitTime: '2026-01-01T00:00:00Z' }),
      wt({ path: '/y', branch: 'y', commit_time: 'garbage' }),
    ];
    expect(sortWorktrees(list).map((w) => w.branch)).toEqual([
      'z',
      'a',
      'b',
      'y',
    ]);
  });

  it('does not mutate its input', () => {
    const list = [wt({ branch: 'b' }), wt({ branch: 'a' })];
    sortWorktrees(list);
    expect(list.map((w) => w.branch)).toEqual(['b', 'a']);
  });
});

describe('sortBranches', () => {
  it('puts unmerged branches first', () => {
    const sorted = sortBranches([
      { name: 'done', merged: true },
      { name: 'wip' },
    ]);
    expect(sorted.map((b) => b.name)).toEqual(['wip', 'done']);
  });

  it('sorts alphabetically within a group', () => {
    const sorted = sortBranches([{ name: 'zeta' }, { name: 'alpha' }]);
    expect(sorted.map((b) => b.name)).toEqual(['alpha', 'zeta']);
  });
  it('puts the newest commit first within a group', () => {
    const sorted = sortBranches([
      { name: 'alpha', commit_time: '2026-01-01T00:00:00Z' },
      { name: 'done', merged: true, commit_time: '2026-12-01T00:00:00Z' },
      { name: 'zeta', commit_time: '2026-05-01T00:00:00Z' },
      { name: 'beta' },
    ]);
    expect(sorted.map((b) => b.name)).toEqual([
      'zeta',
      'alpha',
      'beta',
      'done',
    ]);
  });
});

describe('ageParts / lastActivity', () => {
  const C = '2026-01-01T00:00:00Z';
  const E = '2026-02-01T00:00:00Z';
  it('gives the commit for a clean row and both for a dirty one', () => {
    expect(ageParts(wt({ commit_time: C }))).toEqual([
      { verb: 'committed', iso: C },
    ]);
    expect(ageParts(wt({ commit_time: C, edit_time: E }))).toEqual([
      { verb: 'committed', iso: C },
      { verb: 'edited', iso: E },
    ]);
    expect(lastActivity(wt({ commit_time: C, edit_time: E }))).toBe(
      Date.parse(E),
    );
  });

  it('reads camelCase, and gives nothing for missing or bad times', () => {
    expect(ageParts(wt({ commitTime: C, editTime: E }))).toHaveLength(2);
    expect(ageParts(wt())).toEqual([]);
    expect(ageParts(wt({ commit_time: 'nope' }))).toEqual([]);
    expect(lastActivity(wt())).toBeNull();
  });

  it('never shows an edit age on a branch row', () => {
    expect(ageParts({ name: 'b', commit_time: C })).toEqual([
      { verb: 'committed', iso: C },
    ]);
  });
});

describe('branchStatusLabel', () => {
  it('falls back to "no worktree"', () => {
    expect(branchStatusLabel({ name: 'x' })).toBe('no worktree');
  });

  // Merged is the row's badge, so the label carries only the counts.
  it('reports ahead count and upstream', () => {
    expect(
      branchStatusLabel({
        name: 'x',
        merged: true,
        ahead: 2,
        upstream: 'origin/x',
      }),
    ).toBe('2 commits ahead · tracks origin/x');
  });
});

describe('shortPath', () => {
  it('returns the last segment', () => {
    expect(shortPath('/repo/.worktrees/feature-x')).toBe('feature-x');
  });

  it('tolerates a trailing slash', () => {
    expect(shortPath('/repo/.worktrees/feature-x/')).toBe('feature-x');
  });

  it('returns the input when there is no separator', () => {
    expect(shortPath('bare')).toBe('bare');
  });
});

describe('deleteConfirmMessage', () => {
  it('promises the branch is kept by default', () => {
    const msg = deleteConfirmMessage(wt(), false);
    expect(msg).toContain('/repo/.worktrees/feature');
    expect(msg).toContain('branch “feature” is kept');
  });

  it('says both go when the branch is opted in', () => {
    const msg = deleteConfirmMessage(wt(), true);
    expect(msg).toContain('branch “feature” will both be deleted');
    expect(msg).toContain('cannot be undone');
  });

  // The note must not argue against the blocker above it: keeping the
  // branch preserves commits, and nothing preserves uncommitted work.
  it('does not promise recoverability when uncommitted work will die', () => {
    const msg = deleteConfirmMessage(wt({ uncommitted: true }), false);
    expect(msg).toContain('uncommitted changes');
  });

  it('lists every blocker so nothing is lost silently', () => {
    const msg = deleteConfirmMessage(
      wt({ uncommitted: true, unpushed: 2 }),
      false,
    );
    expect(msg).toContain('uncommitted changes');
    expect(msg).toContain('2 commits that are not pushed');
  });

  it('handles a detached worktree with no branch', () => {
    const msg = deleteConfirmMessage(wt({ branch: '', detached: true }), true);
    expect(msg).toContain('The directory will be deleted');
  });
});

// The daemon speaks snake_case; older GUI paths carried camelCase.
// Both must read, or the browser silently renders an empty list.
describe('wire field readers', () => {
  it('reads snake_case', () => {
    expect(readIsMain({ path: '/p', is_main: true })).toBe(true);
    expect(readSessionIds({ path: '/p', session_ids: ['a'] })).toEqual(['a']);
    expect(readRepoRoot({ repo_root: '/r' })).toBe('/r');
    expect(readProjectIdOf({ project_id: 'p1' })).toBe('p1');
    expect(
      readOrphanBranches({ orphan_branches: [{ name: 'x' }] }),
    ).toHaveLength(1);
  });

  it('reads camelCase', () => {
    expect(readIsMain({ path: '/p', isMain: true })).toBe(true);
    expect(readSessionIds({ path: '/p', sessionIds: ['a'] })).toEqual(['a']);
    expect(readRepoRoot({ repoRoot: '/r' })).toBe('/r');
    expect(readProjectIdOf({ projectId: 'p1' })).toBe('p1');
    expect(
      readOrphanBranches({ orphanBranches: [{ name: 'x' }] }),
    ).toHaveLength(1);
  });

  it('defaults to empty rather than throwing', () => {
    expect(readSessionIds({ path: '/p' })).toEqual([]);
    expect(readWorktrees({})).toEqual([]);
    expect(readOrphanBranches({})).toEqual([]);
    expect(readRepoRoot({})).toBe('');
  });
});

describe('sessionNames', () => {
  const w = { path: '/wt/x', session_ids: ['s1', 's2'] };

  it('resolves occupant ids to names, in the daemon order', () => {
    expect(
      sessionNames(w, [
        { id: 's2', name: 'b' },
        { id: 's1', name: 'a' },
      ]),
    ).toEqual(['a', 'b']);
  });

  it('drops ids with no live session rather than showing a raw id', () => {
    expect(sessionNames(w, [{ id: 's2', name: 'b' }])).toEqual(['b']);
  });

  it('is empty for an unoccupied worktree', () => {
    expect(sessionNames({ path: '/wt/y' }, [{ id: 's1', name: 'a' }])).toEqual(
      [],
    );
  });
});
