// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

// Recent sidebar sort (spec 609): every project's sessions in one list,
// newest user interaction first. Pure: no store, no DOM.

import {
  clusterSessions,
  worktreeGroups,
  worktreeKey,
} from './worktree-groups.js';

export interface RecentSession {
  id: string;
  projectId?: string;
  project_id?: string;
  order?: number;
  worktreePath?: string;
  worktree_path?: string;
  last_interaction?: number;
  created?: string;
}

// interactionTime is when the user last touched s, in Unix ms: the
// daemon's stamp, else the session's creation time, else 0.
export function interactionTime(s: RecentSession): number {
  if (s.last_interaction) return s.last_interaction;
  const c = s.created ? Date.parse(s.created) : NaN;
  return Number.isNaN(c) ? 0 : c;
}

// recentOrder sorts sessions newest-interaction first. A shared-worktree
// group moves as one unit, placed by its newest member, and keeps its
// manual member order inside, so a group never reshuffles on its own.
// Ties break on the first id, so the order is deterministic.
export interface RecentUnit<T> {
  members: T[];
  time: number;
}

// recentUnits is recentOrder before flattening: the ranking units, newest
// first, each carrying the time it was ranked by. The sidebar files a unit
// under its day heading by that same time, even when some of its members
// are hidden, so the rows and the ⌘1–9 numbers can never disagree.
export function recentUnits<T extends RecentSession>(
  sessions: T[],
): RecentUnit<T>[] {
  const byProject = new Map<string, T[]>();
  for (const s of sessions) {
    const pid = s.projectId ?? s.project_id ?? '';
    const bucket = byProject.get(pid);
    if (bucket) bucket.push(s);
    else byProject.set(pid, [s]);
  }
  const units: RecentUnit<T>[] = [];
  for (const list of byProject.values()) {
    const grouped = worktreeGroups(list);
    const seen = new Map<string, RecentUnit<T>>();
    for (const s of clusterSessions(list)) {
      const key = worktreeKey(s);
      const unit = grouped.has(key) ? seen.get(key) : undefined;
      if (unit) {
        unit.members.push(s);
        unit.time = Math.max(unit.time, interactionTime(s));
        continue;
      }
      const fresh = { members: [s], time: interactionTime(s) };
      if (grouped.has(key)) seen.set(key, fresh);
      units.push(fresh);
    }
  }
  units.sort(
    (a, b) =>
      b.time - a.time ||
      (a.members[0].id < b.members[0].id
        ? -1
        : a.members[0].id > b.members[0].id
          ? 1
          : 0),
  );
  return units;
}

export function recentOrder<T extends RecentSession>(sessions: T[]): T[] {
  return recentUnits(sessions).flatMap((u) => u.members);
}

export type DayBucket = 'today' | 'yesterday' | 'week' | 'older';

export const DAY_BUCKET_LABELS: Record<DayBucket, string> = {
  today: 'Today',
  yesterday: 'Yesterday',
  week: 'Last 7 days',
  older: 'Older',
};

function localMidnight(ms: number): number {
  const d = new Date(ms);
  d.setHours(0, 0, 0, 0);
  return d.getTime();
}

// dayBucket says which heading a timestamp sits under, by LOCAL calendar
// day: 'week' is 2–7 days back. Midnights are compared and the gap is
// rounded, so a daylight-saving day (23 or 25 hours) still counts as one.
export function dayBucket(ts: number, now: number): DayBucket {
  const days = Math.round(
    (localMidnight(now) - localMidnight(ts)) / 86_400_000,
  );
  if (days <= 0) return 'today';
  if (days === 1) return 'yesterday';
  if (days <= 7) return 'week';
  return 'older';
}
