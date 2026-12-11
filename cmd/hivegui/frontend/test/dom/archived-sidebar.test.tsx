// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

// @vitest-environment jsdom
//
// Spec 608: the sidebar's Archived section (components/ArchivedSection.tsx).
//
//   • closed by default — the header shows the count, no rows (crit. 1)
//   • open lists every archived session, newest first, with name, agent,
//     project and archive age (crit. 2, 3)
//   • Restore asks the daemon to unarchive that session, and the row
//     leaves when the next archived:list no longer has it (crit. 4)
//   • a fresh archived:list with a newer entry puts it on top (crit. 5)
//   • nothing archived renders nothing at all
//   • the header carries the toggle's key, and Restore is a real button
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { act, fireEvent, render } from '@testing-library/react';
import {
  appStore,
  resetStore,
  setArchived,
  setShowArchived,
} from '../../src/store/store.js';
import type { ArchivedSessionInfo } from '../../src/app/state.js';

const UnarchiveSession = vi.fn((_id: string) => Promise.resolve());
const ListArchivedSessions = vi.fn(() => Promise.resolve());

vi.mock('../../src/bridge.js', () => ({
  ListArchivedSessions: () => ListArchivedSessions(),
  UnarchiveSession: (id: string) => UnarchiveSession(id),
  ArchiveSession: vi.fn(() => Promise.resolve()),
  DeleteArchivedSession: vi.fn(() => Promise.resolve()),
}));
vi.mock('../../src/app/dom.js', () => ({
  flashStatus: vi.fn(),
  setStatus: vi.fn(),
  reportFailure: () => () => {},
}));

const { ArchivedSection } = await import(
  '../../src/components/ArchivedSection.js'
);

const day = 24 * 3600 * 1000;
const ago = (ms: number) =>
  new Date(Date.now() - ms).toISOString().replace(/\.\d{3}Z$/, 'Z');

function info(
  id: string,
  archivedAgo: number,
  extra: Partial<ArchivedSessionInfo> = {},
): ArchivedSessionInfo {
  return {
    session_id: id,
    name: `name-${id}`,
    color: '#336699',
    agent: 'claude',
    project_id: 'p1',
    project_name: 'hive',
    worktree_branch: '',
    archived_at: ago(archivedAgo),
    ...extra,
  } as ArchivedSessionInfo;
}

let root: HTMLElement;
beforeEach(() => {
  localStorage.clear();
  resetStore();
  UnarchiveSession.mockClear();
  ListArchivedSessions.mockClear();
  document.body.innerHTML =
    '<section id="archived-sessions-sidebar" aria-label="Archived sessions"></section>';
  root = document.getElementById('archived-sessions-sidebar') as HTMLElement;
  render(<ArchivedSection />, { container: root });
});

const rows = () => [
  ...root.querySelectorAll<HTMLElement>('.archived-sidebar__row'),
];
const header = () =>
  root.querySelector<HTMLButtonElement>('.archived-sidebar__header');

describe('sidebar Archived section (spec 608)', () => {
  it('renders nothing while nothing is archived', () => {
    expect(root.childElementCount).toBe(0);
  });

  it('is closed by default: a count, no rows', () => {
    act(() => setArchived([info('a', day), info('b', 2 * day)]));
    expect(appStore.getState().showArchived).toBe(false);
    expect(header()?.textContent).toContain('Archived (2)');
    expect(header()?.getAttribute('aria-expanded')).toBe('false');
    expect(rows()).toHaveLength(0);
    // The toggle's key, derived from the keymap, at the point of use.
    expect(
      root.querySelector('.archived-sidebar__key')?.textContent ?? '',
    ).toMatch(/A$/);
  });

  it('open lists every archived session newest first with its details', () => {
    act(() => {
      // Deliberately out of order: the component sorts, not the daemon.
      setArchived([
        info('old', 30 * day),
        info('new', 60 * 1000, { agent: 'codex', project_name: 'site' }),
        info('mid', 3 * day),
      ]);
      setShowArchived(true);
    });
    expect(header()?.getAttribute('aria-expanded')).toBe('true');
    expect(rows().map((r) => r.dataset.id)).toEqual(['new', 'mid', 'old']);
    const first = rows()[0];
    expect(first.querySelector('.archived-sidebar__name')?.textContent).toBe(
      'name-new',
    );
    expect(first.querySelector('.archived-sidebar__agent')?.textContent).toBe(
      'co',
    );
    expect(first.querySelector('.archived-sidebar__project')?.textContent).toBe(
      'site',
    );
    expect(first.textContent).toMatch(/archived \S/);
  });

  it('clicking the header toggles the section', () => {
    act(() => setArchived([info('a', day)]));
    act(() => {
      fireEvent.click(header() as HTMLButtonElement);
    });
    expect(appStore.getState().showArchived).toBe(true);
    expect(rows()).toHaveLength(1);
    expect(ListArchivedSessions).toHaveBeenCalledTimes(1);
  });

  it('Restore unarchives that session; the row leaves with the next list', () => {
    act(() => {
      setArchived([info('a', day), info('b', 2 * day)]);
      setShowArchived(true);
    });
    const restore = rows()[1].querySelector<HTMLButtonElement>(
      '.archived-sidebar__restore',
    );
    expect(restore?.tagName).toBe('BUTTON');
    act(() => {
      fireEvent.click(restore as HTMLButtonElement);
    });
    expect(UnarchiveSession).toHaveBeenCalledWith('b');
    act(() => setArchived([info('a', day)]));
    expect(rows().map((r) => r.dataset.id)).toEqual(['a']);
  });

  it('a newly archived session lands on top without a remount', () => {
    act(() => {
      setArchived([info('a', day)]);
      setShowArchived(true);
    });
    const before = header();
    act(() => setArchived([info('fresh', 1000), info('a', day)]));
    expect(header()).toBe(before);
    expect(rows()[0].dataset.id).toBe('fresh');
    expect(header()?.textContent).toContain('Archived (2)');
  });
});
