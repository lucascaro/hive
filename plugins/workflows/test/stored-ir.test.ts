// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

// The stored IR is checked again before every resume and retry (spec 529,
// criterion 2): the engine that wrote it may not be the engine reading it.

import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { test } from 'node:test';
import { alive, procStart } from '../engine/killtree.ts';
import type { Row } from '../engine/model.ts';
import { call, harness, rowOf, runState, waitFor } from './harness.ts';

const stuck = (): Promise<void> => new Promise(() => {});
// An IR with no nodes: shape accepts it, validate does not.
const badIR = JSON.stringify({ ir: 1, name: 'w', input: { type: 'object', properties: {}, required: [], additionalProperties: false }, nodes: [], edges: [] });
const live = (key: string, extra: Partial<Row>): Row => ({ key, node_id: key, state: 'running', attempt: 1, ready: true, progress: 0, turns: 0, ...extra });

test('a refused run kills its live check before clearing the pid, and cancels its agents\' turns', { skip: process.platform === 'win32' && 'POSIX process groups' }, async () => {
  // A check as the engine launches one: detached, so its group is its own pid.
  const child = spawn(process.execPath, ['-e', 'setInterval(()=>{},1000)'], { stdio: 'ignore', detached: true });
  const pid = child.pid as number;
  let exited = false;
  child.on('exit', () => {
    exited = true;
  });
  const h = harness({ agent: stuck, check: stuck }, { kill: { graceMs: 2_000 } });
  try {
    h.store.createRun(
      { run_id: 'r1', project_id: 'p', workflow: 'w', file: 'w.ts', source_hash: '', ir: badIR, input: '{}' },
      [live('c', { pid, pgid: pid, proc_start: procStart(pid) as string }), live('a', { session_id: 's1' }), live('w', { state: 'waiting', session_id: 's2' })],
      [{ key: null, node_id: null, attempt: 0, type: 'run.started', data: {} }],
    );
    await h.engine.recover();
    await waitFor(() => exited, 'the check to exit');
    assert.equal(alive(pid), false, 'the check is not orphaned');
    const c = rowOf(h, 'r1', 'c');
    assert.equal(c?.state, 'cancelled');
    assert.equal(c?.pid, undefined);
    assert.equal(h.store.getRun('r1')?.state, 'failed');
    assert.doesNotMatch(h.store.getRun('r1')?.error ?? '', /still running/);
    await waitFor(() => h.hive.requests.filter((r) => r.name === 'CANCEL_ACP').length === 2, 'the turns cancelled');
    assert.deepEqual(
      h.hive.requests.filter((r) => r.name === 'CANCEL_ACP').map((r) => r.payload.session_id),
      ['s1', 's2'],
    );
  } finally {
    child.kill('SIGKILL');
    h.close();
  }
});

test('a refused run names a check the OS would not let it stop, and never signals a stranger', { skip: process.platform === 'win32' && 'POSIX process groups' }, async () => {
  const child = spawn(process.execPath, ['-e', 'setInterval(()=>{},1000)'], { stdio: 'ignore', detached: true });
  const pid = child.pid as number;
  const sent: unknown[] = [];
  const eperm = (...a: unknown[]): never => {
    sent.push(a);
    throw Object.assign(new Error('operation not permitted'), { code: 'EPERM' });
  };
  const h = harness({ agent: stuck, check: stuck }, { kill: { kill: eperm, graceMs: 1 } });
  try {
    h.store.createRun(
      { run_id: 'kept', project_id: 'p', workflow: 'w', file: 'w.ts', source_hash: '', ir: badIR, input: '{}' },
      [live('c', { pid, pgid: pid, proc_start: procStart(pid) as string })],
      [{ key: null, node_id: null, attempt: 0, type: 'run.started', data: {} }],
    );
    h.store.createRun(
      { run_id: 'stranger', project_id: 'p', workflow: 'w', file: 'w.ts', source_hash: '', ir: badIR, input: '{}' },
      [live('c', { pid, pgid: pid, proc_start: 'Thu Jan  1 00:00:00 1970' })],
      [{ key: null, node_id: null, attempt: 0, type: 'run.started', data: {} }],
    );
    await h.engine.recover();
    assert.match(h.store.getRun('kept')?.error ?? '', new RegExp(`^process ${pid} is still running and could not be stopped .*no longer validates`));
    assert.equal(sent.length, 1, 'only the recorded process was signalled; the stranger row sent nothing');
    assert.doesNotMatch(h.store.getRun('stranger')?.error ?? '', /still running/);
    assert.equal(rowOf(h, 'kept', 'c')?.state, 'cancelled');
  } finally {
    child.kill('SIGKILL');
    h.close();
  }
});

test('a stored IR that no longer validates is refused at resume and at retry, not run', async () => {
  const h = harness({ agent: stuck, check: stuck });
  try {
    // An IR with no nodes: shape accepts it, validate does not.
    const ir = { ir: 1, name: 'w', input: { type: 'object', properties: {}, required: [], additionalProperties: false }, nodes: [], edges: [] };
    h.store.createRun({ run_id: 'r1', project_id: 'p', workflow: 'w', file: 'w.ts', source_hash: 'h', ir: JSON.stringify(ir), input: '{}' }, [], [
      { key: null, node_id: null, attempt: 0, type: 'run.started', data: {} },
    ]);
    await h.engine.recover();
    const run = h.store.getRun('r1');
    assert.equal(run?.state, 'failed');
    assert.match(run?.error ?? '', /the stored workflow no longer validates: .*has no nodes/);
    assert.equal(h.store.events('r1', 0, 10).at(-1)?.type, 'run.finished');

    const retry = call(h, 'run.retry', { run_id: 'r1' }) as { ok: boolean; error: { code: string } };
    assert.equal(retry.ok, false);
    assert.equal(retry.error.code, 'invalid_ir');
    assert.equal(runState(h, 'r1'), 'failed', 'a refused retry changes nothing');
  } finally {
    h.close();
  }
});
