// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

// Read-only derivations over the shared state object. No DOM, no
// bridge calls — pure lookups modules can share without cycles.

import type { SessionInfo } from './state.js';
import { readNeedsAttention } from './state.js';
import { appStore, setGridOrder } from '../store/store.js';
import type { ViewMode } from '../lib/view.js';
import { clusterSessions } from '../lib/worktree-groups.js';
import { filterHidden } from '../lib/minimized.js';
import { recentOrder } from '../lib/recent-order.js';

// Live read of the store. A function, not a destructured snapshot: this
// module runs inside event handlers and must never cache a slice across
// a store write.
const appData = () => appStore.getState();

// orderedSessions returns sessions in the order they are PAINTED: by project
// order, then by the sidebar's clustered order within each project.
//
// The clustering is not a sidebar detail that leaked in here — it is the
// other way round. This function's contract is "navigation always matches
// what the user sees", and once shared-worktree sessions paint as a block
// (lib/worktree-groups.ts), sorting by `.order` here stopped satisfying it:
// ⌘↑/⌘↓, ⌘1-9, the tray and the command palette all walked the daemon's flat
// r.order while the rows on screen sat in a different one. Clustering in one
// place is what keeps every consumer honest; see the header comment in
// lib/worktree-groups.ts on why two orders is the bug.
//
// In Recent sort (spec 609) the painted order is one list across projects,
// newest interaction first, so every consumer follows that instead.
export function orderedSessions(): SessionInfo[] {
  if (appData().sidebarSort === 'recent')
    return recentOrder(appData().sessions);
  const projOrder = new Map(appData().projects.map((p, i) => [p.id, i]));
  const byProject = new Map<string, SessionInfo[]>();
  const pids: string[] = [];
  for (const s of appData().sessions) {
    const pid = s.projectId ?? s.project_id ?? '';
    const bucket = byProject.get(pid);
    if (bucket) bucket.push(s);
    else {
      byProject.set(pid, [s]);
      pids.push(pid);
    }
  }
  pids.sort((a, b) => (projOrder.get(a) ?? 1e9) - (projOrder.get(b) ?? 1e9));
  const out: SessionInfo[] = [];
  for (const pid of pids)
    out.push(...clusterSessions(byProject.get(pid) ?? []));
  return out;
}

// numberedSessions is what ⌘1–9 and the sidebar's [n] hints count: the
// painted order minus minimized sessions and sessions of minimized
// projects, so a number always names a visible row.
export function numberedSessions(): SessionInfo[] {
  return filterHidden(
    orderedSessions(),
    appData().minimized,
    appData().minimizedProjects,
  );
}

// snapshotGridOrder freezes grid tile order while a grid is open in
// Recent sort (spec 609): an interaction re-sorts the sidebar live but
// must not move a tile. It records every session, not just the grid's
// scope, so one snapshot serves both grid scopes, a project grid that
// moves to another project, and a minimized session restored into it.
// Single view, or Project sort, clears it.
export function snapshotGridOrder(view: ViewMode = appData().view) {
  const want = view !== 'single' && appData().sidebarSort === 'recent';
  setGridOrder(want ? recentOrder(appData().sessions).map((s) => s.id) : null);
}

// ensureGridSnapshot covers the one way into a grid that skips setView:
// a window that boots straight into its saved grid view, before any
// session exists to snapshot. Called once sessions arrive; a no-op when
// a snapshot is already held, so a control reconnect keeps it.
export function ensureGridSnapshot() {
  if (appData().gridOrder === null && appData().sessions.length > 0)
    snapshotGridOrder();
}

// applyGridOrder orders a grid's tiles by that snapshot. Sessions it
// lacks (created since the grid opened) go at the end, oldest first:
// creation time never changes, so they hold their places too.
export function applyGridOrder<T extends { id: string; created?: string }>(
  list: T[],
): T[] {
  const snap = appData().gridOrder;
  if (!snap) return list;
  const at = new Map(snap.map((id, i) => [id, i]));
  const born = (s: T) => {
    const c = s.created ? Date.parse(s.created) : Number.NaN;
    return Number.isNaN(c) ? 0 : c;
  };
  return [...list].sort((a, b) => {
    const ka = at.get(a.id);
    const kb = at.get(b.id);
    if (ka !== undefined && kb !== undefined) return ka - kb;
    if (ka !== undefined) return -1;
    if (kb !== undefined) return 1;
    return born(a) - born(b) || (a.id < b.id ? -1 : a.id > b.id ? 1 : 0);
  });
}

// nextAttentionId returns the id of the next session with an unread
// bell, walking orderedSessions() cyclically from the active one, or
// null when nothing else is flagged. The active session is skipped
// explicitly — the full-circle walk ends back on it, and ⌘B must always
// move you somewhere new (a flag on the session you're already looking
// at is stale; setActive clears it on focus anyway).
export function nextAttentionId(): string | null {
  const ord = orderedSessions();
  const n = ord.length;
  if (n === 0) return null;
  const start = ord.findIndex((s) => s.id === appData().activeId); // -1 → start at 0
  for (let i = 1; i <= n; i++) {
    const s = ord[(start + i) % n];
    if (s.id !== appData().activeId && readNeedsAttention(s)) return s.id;
  }
  return null;
}

// activeCwd resolves the directory associated with the current
// view: a session's worktree (preferred), otherwise the owning
// project's cwd, otherwise the user's currently-selected project.
// Empty string means "let the Go side fall back to launchDir".
export function activeCwd(): string {
  const id = appData().activeId;
  const s = id ? appData().sessions.find((x) => x.id === id) : null;
  // Both spellings, like resolveSessionCwd below — a camelCase-only
  // session used to fall through to the project cwd here, so ⌘N landed
  // in the repo root instead of the worktree. Not delegating to
  // resolveSessionCwd: its project fallback skips activeProjectId().
  const wt = s?.worktree_path ?? s?.worktreePath;
  if (wt) return wt;
  const pid = (s?.projectId ?? s?.project_id) || activeProjectId();
  const p = pid ? appData().projects.find((x) => x.id === pid) : null;
  return p?.cwd ?? '';
}

export function activeProjectId(): string {
  // currentProjectId is the user's explicit "I'm here" — set by
  // ⌘[/], project-header click, switchTo (synced to session's
  // project), and project events. Empty projects work because they
  // can be the current project even with no active session.
  // The one destructured read in src/: three fields, all consumed in the
  // next four lines with no await and no store write between them, and
  // TS needs the local bindings to narrow `string | null` to `string` on
  // return. Everywhere else the rule in FRONTEND.md holds — call appData()
  // per read, never hold a snapshot across anything that can write.
  const { currentProjectId, view, gridProjectId } = appData();
  if (currentProjectId) {
    return currentProjectId;
  }
  if (view === 'grid-project' && gridProjectId) {
    return gridProjectId;
  }
  if (appData().activeId) {
    const s = appData().sessions.find((x) => x.id === appData().activeId);
    const pid = s?.projectId ?? s?.project_id;
    if (pid) return pid;
  }
  return appData().projects[0]?.id ?? '';
}

// resolveSessionCwd picks the directory a session is actually running
// in: its worktree path if any, otherwise the owning project's cwd.
// Used by ⌘K / ⇧⌘K to fork a session into the same directory.
//
// Wire payloads from the daemon use snake_case (see
// internal/wire/control.go), so prefer those and fall back to the
// camelCase variants for safety. Both spellings are read everywhere in
// this file; only the ordering varies, and it doesn't matter — no
// payload carries both (test/e2e/payload-shapes.spec.ts pins the two
// shapes separately).
export function resolveSessionCwd(
  sess: SessionInfo | null | undefined,
): string {
  if (!sess) return '';
  const wt = sess.worktree_path ?? sess.worktreePath;
  if (wt) return wt;
  const pid = sess.projectId ?? sess.project_id;
  const proj = appData().projects.find((p) => p.id === pid);
  return proj?.cwd ?? '';
}

// adHocGridSessions returns the tiles of the ⌘-click grid (spec 533): the
// selected sessions that are on screen, in painted order. Here rather than
// in grid-layout.ts because the kill path (events.ts) needs it too, and
// grid-layout.ts builds a ResizeObserver at import time.
export function adHocGridSessions(): SessionInfo[] {
  const picked = new Set(appData().gridSelection);
  return applyGridOrder(
    filterHidden(
      orderedSessions().filter((s) => picked.has(s.id)),
      appData().minimized,
      appData().minimizedProjects,
    ),
  );
}
