// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

// Run end (spec 529, B3d as narrowed by the 2026-12 review): a run that is
// done, failed or cancelled archives the sessions its rows name and removes,
// without force, the worktrees no session was in; and a run that ended while
// the daemon connection was down cancels its recorded turns, pinned, once the
// connection is back. The real daemon is exercised by internal/workflowe2e.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { agentExecutor } from '../engine/agent.ts';
import type { NodeContext } from '../engine/engine.ts';
import { isConflict, prepare } from '../engine/worktrees.ts';
import { type IR, workflow } from '../sdk/dsl.ts';
import { s } from '../sdk/schema.ts';
import { type SimOptions, type SimSession, simulate } from './daemon-sim.ts';
import { FakeHive, harness, rowOf, runState, waitFor } from './harness.ts';

const out = s.object({ summary: s.string() });
const ok = { status: 'ok', summary: 'ok', data: { summary: 'ok' } };
const finish = (_: number, __: string, sess: SimSession): void => {
  sess.submit(ok);
  sess.end();
};

/** Two agents whose work a check runs on: the check gets a merge worktree of its own. */
const merged = (): IR =>
  workflow('w', s.object({}), (g) => {
    const a = g.agent('a', { agent: 'claude', prompt: 'a', output: out });
    const b = g.agent('b', { agent: 'claude', prompt: 'b', output: out });
    const c = g.check('c', { argv: ['true'], timeoutSec: 5 });
    g.edge(a, c);
    g.edge(b, c);
  });

type CheckPlay = (key: string) => 'ok' | 'fail' | Promise<'ok' | 'fail'>;

/** A check that makes its worktree as the real one does and records it, then ends as `play` says. */
const check =
  (play: CheckPlay) =>
  async (ctx: NodeContext): Promise<void> => {
    const { engine, run_id, key } = ctx;
    const wt = await prepare(engine, run_id, key);
    if (isConflict(wt)) return void engine.failNode(run_id, key, wt.message, { conflict: wt.conflict });
    if (!engine.beginNode(run_id, key, { worktree: wt.path, branch: wt.branch })) return;
    const res = await play(key);
    if (res === 'ok') engine.completeNode(run_id, key, { ok: true, exit_code: 0 });
    else engine.failNode(run_id, key, 'exit 1');
  };

function rig(ir: IR, o: Partial<SimOptions> & { check?: CheckPlay; archiveWaitMs?: number } = {}) {
  const hive = new FakeHive();
  const sim = simulate(hive, { onPrompt: finish, ...o });
  const h = harness({ agent: agentExecutor({ cancelGraceMs: 40, readyTimeoutMs: 400 }), check: check(o.check ?? (() => 'ok')) }, { hive, archiveWaitMs: o.archiveWaitMs ?? 2_000 });
  const id = h.engine.startRunFromIR({ project_id: 'p1', file: 'w.ts', ir, input: {} });
  return { hive, sim, h, id };
}

const archived = (r: ReturnType<typeof rig>): string[] => r.sim.of('ARCHIVE_SESSION').map((q) => q.session_id as string);
const removed = (r: ReturnType<typeof rig>): string[] => r.sim.of('REMOVE_WORKTREE').map((q) => q.path as string);
const pathOf = (r: ReturnType<typeof rig>, key: string): string => rowOf(r.h, r.id, key)?.worktree as string;

test('a done run archives every node session and removes the check\'s merge worktree, without force and keeping its branch', async () => {
  const r = rig(merged());
  try {
    await waitFor(() => runState(r.h, r.id) === 'done', 'the run');
    await waitFor(() => r.sim.of('REMOVE_WORKTREE').length === 1, 'the removal');
    assert.deepEqual(archived(r).sort(), ['s1', 's2']);
    assert.deepEqual(r.sim.of('REMOVE_WORKTREE')[0], { project_id: 'p1', path: pathOf(r, 'c'), force: false, delete_branch: false, workflow_run_id: r.id });
    assert.ok(!removed(r).includes(pathOf(r, 'a')) && !removed(r).includes(pathOf(r, 'b')), 'an agent worktree goes with its archived session');
    // Every session is archived before any worktree is removed.
    const order = r.hive.requests.map((q) => q.name);
    assert.ok(order.lastIndexOf('ARCHIVE_SESSION') < order.indexOf('REMOVE_WORKTREE'));
    assert.deepEqual(r.h.store.getRun(r.id)?.kept_worktrees, []);
  } finally {
    r.h.close();
  }
});

test('a worktree the daemon refuses as dirty is recorded as kept and never removed with force', async () => {
  const r = rig(merged(), { dirty: (p) => p.startsWith('/wt/c-') });
  try {
    await waitFor(() => (r.h.store.getRun(r.id)?.kept_worktrees.length ?? 0) > 0, 'the kept worktree');
    assert.deepEqual(r.h.store.getRun(r.id)?.kept_worktrees, [pathOf(r, 'c')]);
    assert.equal(r.sim.of('REMOVE_WORKTREE').length, 1, 'not retried');
    assert.ok(r.sim.of('REMOVE_WORKTREE').every((q) => q.force === false));
  } finally {
    r.h.close();
  }
});

test('a failed run keeps the failing node\'s worktree and still archives the sessions', async () => {
  const ir = workflow('w', s.object({}), (g) => {
    g.check('base', { argv: ['true'], timeoutSec: 5 });
    const a = g.agent('a', { agent: 'claude', prompt: 'a', output: out });
    const b = g.agent('b', { agent: 'claude', prompt: 'b', output: out });
    const c = g.check('c', { argv: ['false'], timeoutSec: 5 });
    g.edge(a, c);
    g.edge(b, c);
  });
  const r = rig(ir, { check: (key) => (key === 'c' ? 'fail' : 'ok') });
  try {
    await waitFor(() => runState(r.h, r.id) === 'failed', 'the run');
    await waitFor(() => r.sim.of('REMOVE_WORKTREE').length === 1, 'the removal');
    await new Promise((res) => setTimeout(res, 30));
    assert.deepEqual(archived(r).sort(), ['s1', 's2']);
    assert.deepEqual(removed(r), [pathOf(r, 'base')], 'only the done check\'s own worktree; the failing one is kept for the user');
  } finally {
    r.h.close();
  }
});

test('a conflicted merge is kept: the user resolves it there and retries', async () => {
  const r = rig(merged());
  const prep = r.hive.replies.PREPARE_WORKTREE;
  r.hive.replies.PREPARE_WORKTREE = (req) => {
    const reply = prep(req) as Record<string, unknown>;
    return (req.branch as string).endsWith('/c') ? { ...reply, conflict: { branch: 'hive/wf/x/b', files: ['f.txt'] } } : reply;
  };
  try {
    await waitFor(() => runState(r.h, r.id) === 'failed', 'the run');
    await waitFor(() => archived(r).length === 2, 'the archive');
    await new Promise((res) => setTimeout(res, 30));
    assert.ok(rowOf(r.h, r.id, 'c')?.conflict?.worktree);
    assert.deepEqual(removed(r), []);
  } finally {
    r.h.close();
  }
});

test('a cancelled run archives its session once the cancelled turn has stopped', async () => {
  const r = rig(
    workflow('w', s.object({}), (g) => void g.agent('a', { agent: 'claude', prompt: 'a', output: out })),
    { onPrompt: () => {} },
  );
  r.hive.replies.CANCEL_ACP = () => {
    setTimeout(() => r.sim.sessions[0].end('cancelled'), 10);
    return { was_busy: true };
  };
  try {
    await waitFor(() => r.sim.prompts.length === 1 && rowOf(r.h, r.id, 'a')?.prompt_id !== undefined, 'the turn');
    r.h.engine.cancelRun(r.id);
    await waitFor(() => archived(r).length === 1, 'the archive');
    const order = r.hive.requests.map((q) => q.name);
    assert.ok(order.indexOf('CANCEL_ACP') < order.indexOf('ARCHIVE_SESSION'), 'the stop finishes first');
    assert.equal(r.sim.sessions[0].stop_reason, 'cancelled', 'archived after the turn reported its end');
    assert.equal(r.sim.of('KILL_SESSION').length, 0);
    assert.deepEqual(removed(r), [], 'an agent worktree goes with its archived session');
  } finally {
    r.h.close();
  }
});

test('a session the daemon calls busy is archived again with backoff', async () => {
  const r = rig(workflow('w', s.object({}), (g) => void g.agent('a', { agent: 'claude', prompt: 'a', output: out })), { archiveBusy: 2 });
  try {
    await waitFor(() => r.sim.sessions[0]?.removed === true, 'the archive', 10_000);
    assert.equal(r.sim.of('ARCHIVE_SESSION').length, 3);
  } finally {
    r.h.close();
  }
});

test('a session still busy when the wait runs out is left where it is, and the run end goes on', async () => {
  const r = rig(merged(), { archiveBusy: 1_000, archiveWaitMs: 300 });
  try {
    await waitFor(() => r.sim.of('REMOVE_WORKTREE').length === 1, 'the removal', 10_000);
    assert.ok(r.sim.sessions.every((x) => !x.removed));
    assert.deepEqual(removed(r), [pathOf(r, 'c')]);
  } finally {
    r.h.close();
  }
});

test('a retry waits for the run-end removal: preflight holds it, and retryRun refuses while it is in progress', async () => {
  let release2: () => void = () => {};
  const held2 = new Promise<void>((res) => (release2 = res));
  const ir2 = workflow('w', s.object({}), (g) => {
    g.check('base', { argv: ['true'], timeoutSec: 5 });
    g.check('c', { argv: ['false'], timeoutSec: 5 });
  });
  const w = rig(ir2, { check: (key) => (key === 'c' ? new Promise((res) => setTimeout(() => res('fail'), 20)) : 'ok') });
  const remove2 = w.hive.replies.REMOVE_WORKTREE;
  w.hive.replies.REMOVE_WORKTREE = async (req) => {
    await held2;
    return remove2(req);
  };
  try {
    await waitFor(() => w.sim.of('REMOVE_WORKTREE').length === 1, 'the removal to start');
    assert.equal((() => {
      try {
        w.h.engine.retryRun(w.id);
      } catch (e) {
        return (e as { code?: string }).code;
      }
    })(), 'recovering');
    let through = false;
    const pre = w.h.topics.preflight('run.retry', { nonce: 'n', run_id: w.id }).then((v) => {
      through = true;
      return v;
    });
    await new Promise((res) => setTimeout(res, 30));
    assert.equal(through, false, 'preflight waits for the removal');
    release2();
    assert.equal(await pre, undefined);
    w.h.engine.retryRun(w.id);
    assert.equal(runState(w.h, w.id), 'running');
    await waitFor(() => w.sim.of('REMOVE_WORKTREE').length === 2, 'the second run end'); // c fails again: nothing is left in flight
  } finally {
    release2();
    w.h.close();
  }
});

test('a run retried before its cleanup reaches the worktrees archives the old sessions but removes nothing', async () => {
  let release: () => void = () => {};
  const held = new Promise<void>((res) => (release = res));
  const ir = workflow('w', s.object({}), (g) => {
    g.check('base', { argv: ['true'], timeoutSec: 5 });
    g.agent('a', { agent: 'claude', prompt: 'a', output: out });
  });
  const r = rig(ir, { onPrompt: () => {} });
  r.hive.replies.CANCEL_ACP = () => {
    setTimeout(() => r.sim.sessions[0]?.end('cancelled'), 5);
    return { was_busy: true };
  };
  const arch = r.hive.replies.ARCHIVE_SESSION;
  r.hive.replies.ARCHIVE_SESSION = async (req) => {
    await held;
    return arch(req);
  };
  try {
    await waitFor(() => rowOf(r.h, r.id, 'base')?.state === 'done' && rowOf(r.h, r.id, 'a')?.prompt_id !== undefined, 'the turn');
    r.h.engine.cancelRun(r.id);
    await waitFor(() => r.sim.of('ARCHIVE_SESSION').length === 1, 'the archive to start');
    r.h.engine.retryRun(r.id); // not refused: only the removal holds a retry back
    release();
    await waitFor(() => r.sim.sessions[0].removed, 'the old session archived');
    await new Promise((res) => setTimeout(res, 30));
    assert.deepEqual(removed(r), [], 'the retry re-prepares those worktrees');
  } finally {
    release();
    r.h.close();
  }
});

/** A run whose check fails while the connection is down, cancelling the agent whose turn is running: its stop is a stale launch's and says nothing. */
async function endedWhileDown(bootAfter: string, meanwhile: (r: ReturnType<typeof rig>) => void = () => {}) {
  let fail: () => void = () => {};
  const failed = new Promise<'fail'>((res) => (fail = () => res('fail')));
  const ir = workflow('w', s.object({}), (g) => {
    g.agent('a', { agent: 'claude', prompt: 'a', output: out });
    g.check('c', { argv: ['false'], timeoutSec: 5 });
  });
  const r = rig(ir, { onPrompt: () => {}, check: () => failed });
  await waitFor(() => rowOf(r.h, r.id, 'a')?.prompt_id !== undefined && rowOf(r.h, r.id, 'c')?.state === 'running', 'the turn and the check');
  r.h.engine.disconnect();
  fail();
  await waitFor(() => runState(r.h, r.id) === 'failed', 'the run to fail');
  await new Promise((res) => setTimeout(res, 30));
  const before = r.hive.requests.length;
  const hive2 = new FakeHive();
  hive2.welcome = { boot_id: bootAfter };
  meanwhile(r);
  r.sim.attach(hive2);
  await r.h.engine.reconnect(hive2);
  return { r, before, hive2 };
}

test('a run that ended while the connection was down cancels its recorded turn, pinned, on the new connection, then archives the session', async () => {
  const { r, before, hive2 } = await endedWhileDown('boot-1');
  try {
    assert.equal(r.hive.requests.length, before, 'nothing went to the lost connection');
    await waitFor(() => r.sim.sessions[0].removed, 'the archive');
    const cancels = r.sim.of('CANCEL_ACP');
    assert.deepEqual(cancels, [{ session_id: 's1', prompt_id: 10, epoch: 1 }], 'one cancel, pinned to the recorded turn');
    assert.deepEqual(r.sim.of('ARCHIVE_SESSION'), [{ session_id: 's1', expected_kind: 'acp', expected_kind_gen: 0 }]);
    const order = hive2.requests.map((q) => q.name);
    assert.ok(order.indexOf('CANCEL_ACP') < order.indexOf('ARCHIVE_SESSION'), 'cancelled, then archived');
  } finally {
    r.h.close();
  }
});

test('after a daemon restart no turn of the old boot can be running: no cancel, and the session is still archived', async () => {
  const { r } = await endedWhileDown('boot-9');
  try {
    await waitFor(() => r.sim.of('ARCHIVE_SESSION').length === 1, 'the archive');
    assert.deepEqual(r.sim.of('CANCEL_ACP'), []);
  } finally {
    r.h.close();
  }
});

test('a cleanup cut short by a lost connection resumes after the reconnect without repeating what it did', async () => {
  const ir = workflow('w', s.object({}), (g) => {
    g.agent('a', { agent: 'claude', prompt: 'a', output: out });
    g.check('one', { argv: ['true'], timeoutSec: 5 });
    g.check('two', { argv: ['true'], timeoutSec: 5 });
  });
  const r = rig(ir);
  let calls = 0;
  const remove = r.hive.replies.REMOVE_WORKTREE;
  r.hive.replies.REMOVE_WORKTREE = (req) => {
    if (++calls === 2) {
      r.h.engine.disconnect(); // the connection goes during the second removal
      throw Object.assign(new Error('hive: connection closed'), { hive: { code: 'connection_lost' } });
    }
    return remove(req);
  };
  try {
    await waitFor(() => r.h.engine.disconnected, 'the lost connection');
    const [first, second] = removed(r);
    const hive2 = new FakeHive();
    hive2.welcome = { boot_id: 'boot-1' };
    r.sim.attach(hive2);
    await r.h.engine.reconnect(hive2);
    await waitFor(() => r.sim.of('REMOVE_WORKTREE').length === 3, 'the resumed removal');
    await new Promise((res) => setTimeout(res, 30));
    assert.deepEqual(removed(r), [first, second, second], 'the removal that was cut short is sent again, the one before it is not');
    assert.deepEqual([...new Set([first, second])].sort(), [pathOf(r, 'one'), pathOf(r, 'two')].sort());
    assert.equal(r.sim.of('ARCHIVE_SESSION').length, 1, 'the archive is not repeated');
    assert.deepEqual(r.sim.of('CANCEL_ACP'), [], 'a done node\'s turn is over: nothing to cancel');
    assert.deepEqual(r.h.store.getRun(r.id)?.kept_worktrees, []);
  } finally {
    r.h.close();
  }
});

test('a failing node\'s own stop finishes before its session is archived', async () => {
  const r = rig(
    workflow('w', s.object({}), (g) => void g.agent('a', { agent: 'claude', prompt: 'a', output: out, timeoutSec: 1 })),
    { onPrompt: () => {} },
  );
  r.hive.replies.CANCEL_ACP = () => {
    setTimeout(() => r.sim.sessions[0].end('cancelled'), 20);
    return { was_busy: true };
  };
  const arch = r.hive.replies.ARCHIVE_SESSION;
  let endedFirst: boolean | undefined;
  r.hive.replies.ARCHIVE_SESSION = (req) => {
    endedFirst = r.sim.sessions[0].stop_reason === 'cancelled';
    return arch(req);
  };
  try {
    await waitFor(() => runState(r.h, r.id) === 'failed', 'the timeout', 5_000);
    await waitFor(() => endedFirst !== undefined, 'the archive');
    assert.equal(endedFirst, true, 'the timed-out turn was cancelled and had ended when the session was archived');
  } finally {
    r.h.close();
  }
});

// ------------------------------------------------- a session the user took over (F2)

/** The user takes the session over: the daemon lists it as a terminal session from then on. */
const takeOver = (sess: SimSession): void => {
  sess.cur = { ...sess.cur, kind: 'pty' };
};

test('a session the user has taken over is not archived; its siblings are', async () => {
  let finishB: () => void = () => {};
  const ir = workflow('w', s.object({}), (g) => {
    g.agent('a', { agent: 'claude', prompt: 'a', output: out });
    g.agent('b', { agent: 'claude', prompt: 'b', output: out });
  });
  const r = rig(ir, {
    onPrompt: (_, __, sess) => {
      if (sess.name.endsWith('· b')) finishB = () => finish(0, '', sess);
      else finish(0, '', sess);
    },
  });
  try {
    await waitFor(() => rowOf(r.h, r.id, 'a')?.state === 'done' && rowOf(r.h, r.id, 'b')?.prompt_id !== undefined, 'a done and b running');
    const a = r.sim.sessions.find((x) => x.id === rowOf(r.h, r.id, 'a')?.session_id) as SimSession;
    takeOver(a); // after its node finished, the user carries on in a's session
    finishB();
    await waitFor(() => runState(r.h, r.id) === 'done', 'the run');
    await waitFor(() => archived(r).length === 1, 'the archive');
    await new Promise((res) => setTimeout(res, 30));
    assert.deepEqual(archived(r), [rowOf(r.h, r.id, 'b')?.session_id]);
    assert.equal(a.removed, false, 'the taken-over session stays open');
    assert.deepEqual(removed(r), [], 'its worktree stays with it');
  } finally {
    r.h.close();
  }
});

test('a takeover between the LIST and the ARCHIVE is refused by the daemon guard', async () => {
  const r = rig(workflow('w', s.object({}), (g) => void g.agent('a', { agent: 'claude', prompt: 'a', output: out })));
  const arch = r.hive.replies.ARCHIVE_SESSION;
  const seen: unknown[] = [];
  r.hive.replies.ARCHIVE_SESSION = (req) => {
    seen.push(req.expected_kind);
    takeOver(r.sim.sessions[0]); // lands after the engine's LIST answered acp
    return arch(req);
  };
  try {
    await waitFor(() => seen.length > 0, 'the archive request');
    await waitFor(() => runState(r.h, r.id) === 'done', 'the run');
    await new Promise((res) => setTimeout(res, 30));
    assert.deepEqual(seen, ['acp'], 'the archive names the expected kind and is not retried');
    assert.equal(r.sim.sessions[0].removed, false, 'the taken-over session stays open');
  } finally {
    r.h.close();
  }
});

test('a takeover handed back before the archive is refused by the generation guard (ABA)', async () => {
  const r = rig(workflow('w', s.object({}), (g) => void g.agent('a', { agent: 'claude', prompt: 'a', output: out })));
  const arch = r.hive.replies.ARCHIVE_SESSION;
  let calls = 0;
  r.hive.replies.ARCHIVE_SESSION = (req) => {
    calls++;
    // taken over, worked in and handed back: acp again, but one switch later
    r.sim.sessions[0].cur = { ...r.sim.sessions[0].cur, kind: 'acp', kind_gen: 2 };
    return arch(req);
  };
  try {
    await waitFor(() => calls > 0, 'the archive request');
    await new Promise((res) => setTimeout(res, 100)); // a retry, if one were wrongly made, would land here
    assert.equal(r.sim.sessions[0].removed, false, 'the session the user worked in stays open');
    assert.equal(calls, 1, 'refused once, not retried');
  } finally {
    r.h.close();
  }
});

test('a takeover during the busy backoff wins: the session is not archived', async () => {
  const r = rig(workflow('w', s.object({}), (g) => void g.agent('a', { agent: 'claude', prompt: 'a', output: out })), { archiveBusy: 1 });
  const arch = r.hive.replies.ARCHIVE_SESSION;
  r.hive.replies.ARCHIVE_SESSION = (req) => {
    try {
      return arch(req);
    } catch (err) {
      takeOver(r.sim.sessions[0]); // the user takes it over while the daemon still calls it busy
      throw err;
    }
  };
  try {
    await waitFor(() => r.sim.of('ARCHIVE_SESSION').length === 1, 'the first archive');
    await new Promise((res) => setTimeout(res, 600)); // past the first backoff
    assert.equal(r.sim.of('ARCHIVE_SESSION').length, 1, 'not tried again');
    assert.equal(r.sim.sessions[0].removed, false);
  } finally {
    r.h.close();
  }
});

test('a run that ended while disconnected neither cancels nor archives a session the user took over meanwhile', async () => {
  const { r } = await endedWhileDown('boot-1', (w) => takeOver(w.sim.sessions[0]));
  try {
    await new Promise((res) => setTimeout(res, 100));
    assert.deepEqual(r.sim.of('CANCEL_ACP'), [], 'the user\'s turn is not ours to stop');
    assert.deepEqual(r.sim.of('ARCHIVE_SESSION'), []);
    assert.equal(r.sim.sessions[0].removed, false);
  } finally {
    r.h.close();
  }
});

// ------------------------------------------------- cleanups across a lost connection

test('a busy backoff that outlasts a disconnect and reconnect resumes on the new connection', async () => {
  const r = rig(workflow('w', s.object({}), (g) => void g.agent('a', { agent: 'claude', prompt: 'a', output: out })));
  const arch = r.hive.replies.ARCHIVE_SESSION;
  let first = true;
  r.hive.replies.ARCHIVE_SESSION = (req) => {
    if (!first) return arch(req);
    first = false;
    // The connection drops and comes back while the engine waits out the busy answer.
    setTimeout(() => {
      r.h.engine.disconnect();
      const hive2 = new FakeHive();
      r.sim.attach(hive2);
      void r.h.engine.reconnect(hive2);
    }, 20);
    throw Object.assign(new Error('registry: session is busy'), { hive: { code: 'archive_busy', message: 'busy' } });
  };
  try {
    await waitFor(() => r.sim.sessions[0]?.removed === true, 'the archive on the new connection', 5_000);
  } finally {
    r.h.close();
  }
});

test('two attempts of one run that both end during one outage are both cleaned up, and only the latest removes worktrees', async () => {
  // Attempt 1: c fails while d is still running (cancelled). Attempt 2: c passes and d fails. So the latest end removes c's
  // worktree and keeps d's, where attempt 1's rows would keep c's and remove d's.
  const failC: (() => void)[] = [];
  const failD: (() => void)[] = [];
  const ir = workflow('w', s.object({}), (g) => {
    g.agent('a', { agent: 'claude', prompt: 'a', output: out });
    g.check('c', { argv: ['false'], timeoutSec: 5 });
    g.check('d', { argv: ['false'], timeoutSec: 5 });
  });
  const r = rig(ir, {
    onPrompt: () => {},
    archiveWaitMs: 10_000,
    check: (key) => {
      if (key === 'c' && failC.length === 1) return 'ok';
      return new Promise<'fail'>((res) => (key === 'c' ? failC : failD).push(() => res('fail')));
    },
  });
  r.hive.replies.CANCEL_ACP = (req) => {
    const sess = r.sim.sessions.find((x) => x.id === req.session_id);
    setTimeout(() => sess?.end('cancelled'), 20);
    return { was_busy: true };
  };
  const arch = r.hive.replies.ARCHIVE_SESSION;
  let s1Busy = true;
  r.hive.replies.ARCHIVE_SESSION = (req) => {
    if (req.session_id === 's1' && s1Busy) throw Object.assign(new Error('busy'), { hive: { code: 'archive_busy', message: 'busy' } });
    return arch(req);
  };
  try {
    // Attempt 1 fails; its agent's session stays busy, so its cleanup sits in the backoff.
    await waitFor(() => rowOf(r.h, r.id, 'a')?.prompt_id !== undefined && failC.length === 1 && failD.length === 1, 'attempt 1 running');
    failC[0]();
    await waitFor(() => runState(r.h, r.id) === 'failed' && r.sim.of('ARCHIVE_SESSION').length >= 1, 'attempt 1 to end');
    r.h.engine.retryRun(r.id); // allowed: only the worktree removal holds a retry back
    await waitFor(() => rowOf(r.h, r.id, 'a')?.session_id !== 's1' && rowOf(r.h, r.id, 'a')?.prompt_id !== undefined && rowOf(r.h, r.id, 'c')?.state === 'done' && failD.length === 2, 'attempt 2 running');
    const s2 = rowOf(r.h, r.id, 'a')?.session_id as string;
    r.h.engine.disconnect();
    failD[1](); // attempt 2 ends while the connection is down
    await waitFor(() => runState(r.h, r.id) === 'failed', 'attempt 2 to end');
    await new Promise((res) => setTimeout(res, 600)); // attempt 1's backoff notices the lost connection and defers too
    const removedBefore = r.sim.of('REMOVE_WORKTREE').length;
    s1Busy = false;
    const hive2 = new FakeHive();
    r.sim.attach(hive2);
    await r.h.engine.reconnect(hive2);
    await waitFor(() => r.sim.sessions.every((x) => x.removed), "both attempts' sessions archived", 5_000);
    assert.ok(r.sim.of('CANCEL_ACP').some((q) => q.session_id === s2 && q.prompt_id !== undefined), "attempt 2's turn was cancelled, pinned");
    await waitFor(() => r.sim.of('REMOVE_WORKTREE').length > removedBefore, 'the removal');
    await new Promise((res) => setTimeout(res, 50));
    assert.deepEqual(
      r.sim.of('REMOVE_WORKTREE').slice(removedBefore).map((q) => q.path),
      [pathOf(r, 'c')],
      "once, by the latest end, with its rows: c passed, d's failing worktree is kept",
    );
  } finally {
    r.h.close();
  }
});
