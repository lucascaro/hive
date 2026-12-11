// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

// Run end (spec 529, B3d as narrowed by the 2026-12 review). When a run is
// done, failed or cancelled, every session its rows name is archived (it
// leaves the sidebar and can be restored), and every worktree of the run that
// no session holds is removed without force: the daemon refuses a dirty one,
// which is recorded in `kept_worktrees`, and branches are always kept. The
// failing node's worktree and a conflicted merge are left for the user.
//
// A run that ended while the connection to the daemon was down (its stops were
// a stale launch's, so they said nothing) is cleaned up after the reconnect,
// and the turns its rows recorded are cancelled first, pinned to their
// `prompt_id` and `epoch` so a cancel can never stop later work. Cut by the
// review: the sweep for sessions of the run's principal that no row names.

import type { Engine } from './engine.ts';
import type { Row } from './model.ts';

/** One run's cleanup, kept whole across a lost connection so it resumes where it stopped. */
export interface RunEnd {
  run_id: string;
  project_id: string;
  /** The run's rows as they were when it ended: a retry replaces them, and this cleanup is for the ended run. */
  rows: Row[];
  /** The run's stops could not speak (the connection was down when it ended, or went during them): recorded turns are cancelled here. */
  stale: boolean;
  /** Session ids and worktree paths already settled, so a resumed cleanup does not repeat them. */
  done: Set<string>;
  /** Worktrees the daemon refused to remove. */
  kept: string[];
  /** Which end of the run this is (set when its cleanup first starts): worktrees are removed only for the latest. */
  gen?: number;
}

export function runEnd(run_id: string, project_id: string, rows: Row[]): RunEnd {
  return { run_id, project_id, rows, stale: false, done: new Set(), kept: [] };
}

const codeOf = (e: unknown): string | undefined => (e as { hive?: { code?: string } })?.hive?.code;
const msgOf = (e: unknown): string => (e instanceof Error ? e.message : String(e));
const sleep = (ms: number): Promise<void> =>
  new Promise((r) => {
    const t = setTimeout(r, ms);
    t.unref?.();
  });

/**
 * Archives the run's sessions (after cancelling, for a stale run, the turns
 * its rows recorded). A session the user has taken over (F2: the daemon lists
 * it as a terminal, `kind` pty) is the user's: it is neither cancelled nor
 * archived, and the daemon is asked again before every attempt, so a takeover
 * during the busy backoff wins too. Returns 'lost' when the connection went before it
 * finished: `job` then says what is left. `archiveWaitMs` bounds how long a
 * session the daemon calls busy (still closing after a cancel, say) is retried
 * before it is left where it is.
 */
export async function archiveSessions(engine: Engine, job: RunEnd, archiveWaitMs: number): Promise<'lost' | undefined> {
  const hive = engine.hive;
  const lost = lostFrom(engine);
  const boot = hive.welcome?.boot_id;
  const sessions = new Map<string, Row[]>();
  for (const r of job.rows) if (r.session_id) sessions.set(r.session_id, [...(sessions.get(r.session_id) ?? []), r]);

  for (const [sid, rows] of sessions) {
    if (job.done.has(sid)) continue;
    if (job.stale) {
      const taken = await takenOver(engine, sid);
      if (lost()) return 'lost';
      if (taken) {
        job.done.add(sid);
        continue;
      }
      // Only a turn this daemon boot started can still be running, and only the recorded one is ours to stop.
      for (const r of rows) {
        if (r.state === 'done' || !r.prompt_id || !r.epoch || !boot || r.boot_id !== boot) continue;
        try {
          await hive.request('CANCEL_ACP', { session_id: sid, prompt_id: r.prompt_id, epoch: r.epoch }, { timeoutMs: 30_000 });
        } catch {
          // Ended or gone already; the archive below stops the session either way.
        }
        if (lost()) return 'lost';
      }
    }
    if ((await archive(engine, sid, archiveWaitMs, lost)) === 'lost') return 'lost';
    job.done.add(sid);
  }
  return undefined;
}

/**
 * Removes, without force, every worktree of the run that no node session was
 * in (a base worktree, a merge, a check's own), except the failing node's and
 * a conflicted merge. An agent's worktree goes with its archived session, when
 * the user deletes it; one whose session is already gone was left to the
 * daemon, which removes a pristine worktree when its last session closes. A refusal (dirty, in use,
 * anything) is recorded in `job.kept` and never retried with force. Run only
 * after `archiveSessions`, and only while the run has not been retried: a
 * retry re-prepares these worktrees.
 */
export async function removeWorktrees(engine: Engine, job: RunEnd): Promise<'lost' | undefined> {
  const lost = lostFrom(engine);
  const held = new Set(job.rows.filter((r) => r.session_id).map((r) => r.worktree));
  const keep = new Set(job.rows.filter((r) => r.state === 'failed').flatMap((r) => [r.worktree, r.conflict?.worktree]));
  for (const path of new Set(job.rows.map((r) => r.worktree))) {
    if (!path || held.has(path) || keep.has(path) || job.done.has(path)) continue;
    try {
      await engine.hive.request('REMOVE_WORKTREE', { project_id: job.project_id, path, force: false, delete_branch: false, workflow_run_id: job.run_id }, { timeoutMs: 120_000 });
    } catch (err) {
      if (lost()) return 'lost';
      job.kept.push(path);
      console.error(`workflows: kept the worktree ${path} of run ${job.run_id}: ${msgOf(err)}`);
    }
    job.done.add(path);
  }
  return undefined;
}

function lostFrom(engine: Engine): () => boolean {
  const link = engine.link;
  return () => engine.link !== link || engine.disconnected;
}

/**
 * Whether the user has taken the session over: the daemon lists a session the user drives in its terminal with kind pty
 * (an engine session is always created acp). Asked of the daemon each time; without an answer, the latest the feed heard.
 */
async function takenOver(engine: Engine, sid: string): Promise<boolean> {
  const send = engine.hive.send?.bind(engine.hive);
  const listed = send ? await engine.feed.listSessions(send, engine.daemonWaitMs) : undefined;
  const info = listed ? listed.find((x) => x.id === sid) : engine.feed.session(sid);
  return info !== undefined && !info.removed && info.kind === 'pty';
}

/** Archives one session, retrying a busy one with backoff for at most `waitMs`. */
async function archive(engine: Engine, sid: string, waitMs: number, lost: () => boolean): Promise<'archived' | 'gone' | 'kept' | 'taken' | 'lost'> {
  const until = Date.now() + waitMs;
  for (let delay = 250; ; delay = Math.min(delay * 2, 2_000)) {
    const taken = await takenOver(engine, sid);
    if (lost()) return 'lost';
    if (taken) return 'taken';
    try {
      await engine.hive.request('ARCHIVE_SESSION', { session_id: sid, expected_kind: 'acp', expected_kind_gen: 0 }, { timeoutMs: 60_000 });
      return 'archived';
    } catch (err) {
      if (lost()) return 'lost';
      const code = codeOf(err);
      if (code === 'no_such_session') return 'gone';
      if (code === 'kind_mismatch') return 'taken';
      if (code !== 'archive_busy' || Date.now() + delay > until) {
        console.error(`workflows: could not archive the session ${sid}: ${msgOf(err)}`);
        return 'kept';
      }
    }
    await sleep(delay);
  }
}
