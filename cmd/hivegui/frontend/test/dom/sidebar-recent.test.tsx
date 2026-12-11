// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

// @vitest-environment jsdom
//
// Spec 609: the sidebar's Recent sort — one list across projects, newest
// interaction first, under day headings, with no drag and no project cards.
import { beforeAll, beforeEach, describe, expect, it } from 'vitest';
import {
  card,
  loadSidebar,
  mountSidebar,
  row,
  seed,
  update,
} from './sidebar-harness.js';
import {
  appStore,
  resetStore,
  SIDEBAR_SORT_STORAGE_KEY,
  setSidebarSort,
  updateSession,
} from '../../src/store/store.js';
import type { SessionInfo } from '../../src/app/state.js';

let Sidebar: Awaited<ReturnType<typeof loadSidebar>>;
beforeAll(async () => {
  Sidebar = await loadSidebar();
});
beforeEach(() => localStorage.clear());

const DAY = 86_400_000;
const now = Date.now();
const projects = [
  { id: 'p1', name: 'Alpha', color: '#ff0000' },
  { id: 'p2', name: 'Beta', color: '#00ff00' },
];
const sess = (
  id: string,
  pid: string,
  order: number,
  t: number,
): SessionInfo => ({
  id,
  name: id,
  project_id: pid,
  order,
  alive: true,
  last_interaction: t,
});
const sessions = [
  sess('a1', 'p1', 0, now - 3 * DAY),
  sess('a2', 'p1', 1, now - 1000),
  sess('b1', 'p2', 0, now - 30 * DAY),
  sess('b2', 'p2', 1, now - 2000),
];
const rowIds = () =>
  [...document.querySelectorAll<HTMLElement>('.hv-session-row')].map(
    (el) => el.dataset.sid,
  );
const headings = () =>
  [...document.querySelectorAll('.recent-list__heading')].map(
    (el) => el.textContent,
  );

describe('Recent sidebar sort', () => {
  it('defaults to Project sort, rendered as before', () => {
    seed({ projects, sessions });
    mountSidebar(Sidebar);
    expect(appStore.getState().sidebarSort).toBe('project');
    expect(card('p1')).not.toBeNull();
    expect(document.querySelector('.recent-list')).toBeNull();
    expect(rowIds()).toEqual(['a1', 'a2', 'b1', 'b2']);
  });

  it('lists every project newest first under day headings, hiding empty ones', () => {
    seed({ projects, sessions, sidebarSort: 'recent' });
    mountSidebar(Sidebar);
    expect(rowIds()).toEqual(['a2', 'b2', 'a1', 'b1']);
    expect(headings()).toEqual(['Today', 'Last 7 days', 'Older']);
    // No project cards, so no project minimize control.
    expect(card('p1')).toBeNull();
    expect(document.querySelector('.hv-project-card')).toBeNull();
  });

  it('names the project on each row and offers no drag', () => {
    seed({ projects, sessions, sidebarSort: 'recent' });
    mountSidebar(Sidebar);
    expect(
      row('a2').querySelector('.hv-session-row__project')?.textContent,
    ).toBe('Alpha');
    expect(
      row('b2').querySelector('.hv-session-row__project')?.textContent,
    ).toBe('Beta');
    for (const id of ['a1', 'a2', 'b1', 'b2']) {
      expect(row(id).getAttribute('draggable')).toBeNull();
      expect(row(id).hasAttribute('data-drag-row')).toBe(false);
    }
  });

  it('leaves minimized sessions and minimized projects out', () => {
    seed({
      projects,
      sessions,
      sidebarSort: 'recent',
      minimized: new Set(['a2']),
      minimizedProjects: new Set(['p2']),
    });
    mountSidebar(Sidebar);
    expect(rowIds()).toEqual(['a1']);
  });

  it('moves a session to the top live when it is interacted with', () => {
    seed({ projects, sessions, sidebarSort: 'recent' });
    mountSidebar(Sidebar);
    update(() =>
      updateSession({ ...sessions[2], last_interaction: Date.now() }),
    );
    expect(rowIds()[0]).toBe('b1');
    expect(
      row('b1').closest('.recent-list__section')?.getAttribute('data-bucket'),
    ).toBe('today');
  });

  it('numbers the visible rows in Recent order', () => {
    seed({ projects, sessions, sidebarSort: 'recent' });
    mountSidebar(Sidebar);
    const hint = (id: string) =>
      row(id).textContent?.match(/\[(\d)\]/)?.[1] ?? null;
    expect(['a2', 'b2', 'a1', 'b1'].map(hint)).toEqual(['1', '2', '3', '4']);
  });

  it('switching back restores the manual order and project state', () => {
    seed({
      projects,
      sessions,
      sidebarSort: 'recent',
      collapsed: new Set(['p2']),
    });
    mountSidebar(Sidebar);
    update(() => setSidebarSort('project'));
    expect(card('p1')).not.toBeNull();
    expect(card('p2')?.hasAttribute('data-collapsed')).toBe(true);
  });

  it('persists the mode across a reload', () => {
    setSidebarSort('recent');
    expect(localStorage.getItem(SIDEBAR_SORT_STORAGE_KEY)).toBe('recent');
    resetStore();
    expect(appStore.getState().sidebarSort).toBe('recent');
    setSidebarSort('project');
    resetStore();
    expect(appStore.getState().sidebarSort).toBe('project');
  });
});
