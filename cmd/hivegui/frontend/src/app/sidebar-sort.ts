// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

import { appStore, setSidebarSort } from '../store/store.js';
import { flashStatus } from './dom.js';
import { snapshotGridOrder } from './selectors.js';

/** Spec 609: switch the sidebar between Project and Recent sort. An open
 * grid re-snapshots its tile order for the new mode, so it neither jumps
 * on every interaction nor keeps a stale Recent order in Project sort. */
export function toggleSidebarSort(): void {
  const next =
    appStore.getState().sidebarSort === 'recent' ? 'project' : 'recent';
  setSidebarSort(next);
  snapshotGridOrder();
  flashStatus(next === 'recent' ? 'Sidebar: Recent' : 'Sidebar: by project');
}
