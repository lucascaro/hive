// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

// @vitest-environment jsdom
//
// Spec 609: in Recent sort, every navigation consumer walks the Recent
// order; ⌘1–9 counts only visible rows (both sorts); an open grid keeps
// the tile order it opened with.
import { beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import type { SessionInfo } from '../../src/app/state.js';
import * as store from '../../src/store/store.js';

// Every bridge export as a resolved no-op mock.
vi.mock('../../src/bridge.js', async (orig) => {
  const real = (await orig()) as Record<string, unknown>;
  return Object.fromEntries(
    Object.keys(real).map((k) => [k, vi.fn(() => Promise.resolve())]),
  );
});

let sel: typeof import('../../src/app/selectors.js');
let actions: typeof import('../../src/app/actions.js');
let view: typeof import('../../src/app/view.js');
let grid: typeof import('../../src/app/grid-layout.js');
let bridge: typeof import('../../src/bridge.js');

beforeAll(async () => {
  document.body.innerHTML = `
    <div id="app">
      <ul id="projects"></ul>
      <div id="minimized-projects" class="hidden"></div>
      <div id="status"><span id="status-text"></span><span id="status-hint"></span></div><div id="terms"></div>
      <div id="minimized-tray"></div><div id="empty-state"></div>
    </div>`;
  globalThis.ResizeObserver = class {
    observe() {}
    unobserve() {}
    disconnect() {}
  } as unknown as typeof ResizeObserver;
  bridge = await import('../../src/bridge.js');
  sel = await import('../../src/app/selectors.js');
  view = await import('../../src/app/view.js');
  grid = await import('../../src/app/grid-layout.js');
  actions = await import('../../src/app/actions.js');
  const { createScrollTrace } = await import('../../src/lib/scroll-debug.js');
  // No xterm in jsdom: a stub tile is all switchTo's layout pass touches.
  const stub = new Proxy(
    { host: document.createElement('div') } as Record<string, unknown>,
    {
      get: (t, k: string) => (k in t ? t[k] : () => {}),
    },
  );
  view.initView({
    ensureTerm: () => stub as never,
    setActive: (id: string | null) => store.setActiveId(id),
    focusActiveTerm: () => {},
    scrollTrace: createScrollTrace({ enabled: false }),
  } as never);
});

const sess = (
  id: string,
  pid: string,
  order: number,
  t: number,
  extra: Partial<SessionInfo> = {},
): SessionInfo => ({
  id,
  name: id,
  project_id: pid,
  order,
  alive: true,
  last_interaction: t,
  ...extra,
});
// Project order: a1 a2 b1. Recent order: b1 a2 a1.
const seedSessions = (sort: store.SidebarSort) =>
  store.resetStore({
    projectSetsHydrated: true,
    projects: [
      { id: 'pa', name: 'A', color: '#111', order: 0 },
      { id: 'pb', name: 'B', color: '#222', order: 1 },
    ] as never,
    sessions: [
      sess('a1', 'pa', 0, 100),
      sess('a2', 'pa', 1, 200),
      sess('b1', 'pb', 0, 300),
    ],
    sidebarSort: sort,
  });
const ids = (xs: { id: string }[]) => xs.map((x) => x.id);
const active = () => store.appStore.getState().activeId;
const bump = (id: string, t: number) => {
  const s = store.appStore.getState().sessions.find((x) => x.id === id);
  if (s) store.updateSession({ ...s, last_interaction: t });
};

beforeEach(() => localStorage.clear());

describe('navigation in Recent sort', () => {
  it('orders every consumer by recency', () => {
    seedSessions('recent');
    expect(ids(sel.orderedSessions())).toEqual(['b1', 'a2', 'a1']);
    seedSessions('project');
    expect(ids(sel.orderedSessions())).toEqual(['a1', 'a2', 'b1']);
  });

  it('⌘1 is the top Recent row, and ⌘n skips minimized sessions', () => {
    seedSessions('recent');
    actions.switchToNthSession(1);
    expect(active()).toBe('b1');
    store.appStore.setState({ minimized: new Set(['a2']) });
    actions.switchToNthSession(2);
    expect(active()).toBe('a1');
  });

  it('⌘n skips minimized sessions in Project sort too (operator decision)', () => {
    seedSessions('project');
    store.appStore.setState({ minimized: new Set(['a1']) });
    expect(ids(sel.numberedSessions())).toEqual(['a2', 'b1']);
    actions.switchToNthSession(1);
    expect(active()).toBe('a2');
  });

  it('next/previous walks the Recent order', () => {
    seedSessions('recent');
    view.switchTo('b1');
    actions.moveActiveSession(1, false);
    expect(active()).toBe('a2');
    actions.moveActiveSession(1, false);
    expect(active()).toBe('a1');
  });

  it('⌘B finds the next flagged session in Recent order', () => {
    seedSessions('recent');
    store.appStore.setState({
      sessions: store.appStore
        .getState()
        .sessions.map((s) =>
          s.id === 'a1' || s.id === 'a2' ? { ...s, needs_attention: true } : s,
        ),
    });
    view.switchTo('b1');
    expect(sel.nextAttentionId()).toBe('a2');
  });

  it('turns reordering off', () => {
    seedSessions('recent');
    view.switchTo('a2');
    vi.mocked(bridge.UpdateSession).mockClear();
    actions.moveActiveSession(1, true);
    expect(bridge.UpdateSession).not.toHaveBeenCalled();
    expect(ids(sel.orderedSessions())).toEqual(['b1', 'a2', 'a1']);
  });

  it('switching sessions sends no interaction and leaves the order alone', () => {
    seedSessions('recent');
    vi.mocked(bridge.NoteInteraction).mockClear();
    view.switchTo('a1');
    actions.switchToNthSession(2);
    actions.moveActiveSession(1, false);
    expect(bridge.NoteInteraction).not.toHaveBeenCalled();
    expect(ids(sel.orderedSessions())).toEqual(['b1', 'a2', 'a1']);
  });
});

describe('grid order snapshot', () => {
  it('opens in Recent order and holds it while open', () => {
    seedSessions('recent');
    view.switchTo('b1');
    view.setView('grid-all');
    expect(ids(grid.gridScopeFor('grid-all'))).toEqual(['b1', 'a2', 'a1']);
    bump('a1', 9_999);
    // The sidebar moved; the grid did not.
    expect(ids(sel.orderedSessions())[0]).toBe('a1');
    expect(ids(grid.gridScopeFor('grid-all'))).toEqual(['b1', 'a2', 'a1']);
    // A new session joins at the end.
    store.addSession(sess('c1', 'pb', 1, 99_999));
    expect(ids(grid.gridScopeFor('grid-all'))).toEqual([
      'b1',
      'a2',
      'a1',
      'c1',
    ]);
    // Closing and reopening re-snapshots.
    view.setView('single');
    expect(store.appStore.getState().gridOrder).toBeNull();
    view.setView('grid-all');
    expect(ids(grid.gridScopeFor('grid-all'))).toEqual([
      'c1',
      'a1',
      'b1',
      'a2',
    ]);
  });

  it('orders a project grid by Recent too', () => {
    seedSessions('recent');
    view.switchTo('a1');
    view.setView('grid-project');
    expect(ids(grid.gridScopeFor('grid-project', 'pa'))).toEqual(['a2', 'a1']);
    view.setView('single');
  });

  it('re-snapshots when a project grid moves to another project', () => {
    seedSessions('recent');
    store.addSession(sess('b2', 'pb', 1, 50));
    view.switchTo('a1');
    view.setView('grid-project');
    // Selecting a session of project B retargets the grid to B.
    view.switchTo('b2');
    expect(store.appStore.getState().gridProjectId).toBe('pb');
    expect(ids(grid.gridScopeFor('grid-project', 'pb'))).toEqual(['b1', 'b2']);
    bump('b2', 9_999);
    // The sidebar moved; B's tiles hold the order the grid showed them in.
    expect(ids(sel.orderedSessions())[0]).toBe('b2');
    expect(ids(grid.gridScopeFor('grid-project', 'pb'))).toEqual(['b1', 'b2']);
    view.setView('single');
  });

  it('snapshots a grid the window booted into, once sessions arrive', () => {
    // A saved grid view is restored without setView.
    store.resetStore({
      projectSetsHydrated: true,
      sidebarSort: 'recent',
      view: 'grid-all',
      sessions: [],
    } as never);
    sel.ensureGridSnapshot();
    expect(store.appStore.getState().gridOrder).toBeNull();
    store.setSessions([sess('a1', 'pa', 0, 100), sess('b1', 'pb', 0, 300)]);
    sel.ensureGridSnapshot();
    expect(ids(grid.gridScopeFor('grid-all'))).toEqual(['b1', 'a1']);
    bump('a1', 9_999);
    expect(ids(grid.gridScopeFor('grid-all'))).toEqual(['b1', 'a1']);
    // A reconnect's list keeps the snapshot it already has.
    sel.ensureGridSnapshot();
    expect(ids(grid.gridScopeFor('grid-all'))).toEqual(['b1', 'a1']);
  });

  it('holds the places of sessions created after the grid opened', () => {
    seedSessions('recent');
    view.switchTo('b1');
    view.setView('grid-all');
    store.addSession(
      sess('n1', 'pa', 2, 100, { created: '2026-01-01T00:00:01Z' }),
    );
    store.addSession(
      sess('n2', 'pa', 3, 50, { created: '2026-01-01T00:00:02Z' }),
    );
    const before = ids(grid.gridScopeFor('grid-all'));
    expect(before.slice(-2)).toEqual(['n1', 'n2']);
    bump('n2', 99_999);
    expect(ids(grid.gridScopeFor('grid-all'))).toEqual(before);
    view.setView('single');
  });

  it('takes no snapshot in Project sort', () => {
    seedSessions('project');
    view.switchTo('a1');
    view.setView('grid-all');
    expect(store.appStore.getState().gridOrder).toBeNull();
    view.setView('single');
  });
});
