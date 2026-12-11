// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

// The bundled workflows and the topics that offer and start them (spec 529, P3).

import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { test } from 'node:test';
import { BUNDLED_DIR, loadBundled } from '../engine/bundled.ts';
import { encodedSize, MAX_MESSAGE_BYTES } from '../engine/size.ts';
import { Topics } from '../engine/topics.ts';
import { agentNodes } from '../ir/catalog.ts';
import { bundled } from '../sdk/bundled.ts';
import { type Harness, harness } from './harness.ts';

const never = (): Promise<void> => new Promise(() => {});
const parked = { agent: never, check: never };
const agent = (id: string) => ({ id, name: id, modes: [{ id: 'plan', label: 'Plan' }, { id: 'edit', label: 'Edit' }], default_mode: 'plan', ceiling: 'plan', available: true });
const AGENTS = { planner: 'claude', implementer: 'codex', reviewer: 'claude' };

function rig(platform = 'linux'): { h: Harness; topics: Topics } {
  const h = harness(parked);
  h.hive.replies.LIST_ACP_AGENTS = () => ({ agents: [agent('claude'), agent('codex')] });
  // An explicit platform, so the ordinary tests do not depend on the host OS.
  return { h, topics: new Topics({ engine: h.engine, platform }) };
}
const reply = (t: Topics, topic: string, data: Record<string, unknown>) => (t.handle(topic, { nonce: 'n1', ...data }) as { data: Record<string, unknown> }).data;
const code = (d: Record<string, unknown>) => (d.error as { code: string } | undefined)?.code;
const start = (extra: Record<string, unknown> = {}) => ({ project_id: 'p1', workflow: 'plan-implement-verify', input: { spec: 'x' }, agents: AGENTS, check: ['go', 'test', './...'], ...extra });

test('the committed bundled/*.json is what sdk/bundled.ts builds (regenerate with tools/emit.ts --bundled)', () => {
  assert.deepEqual(loadBundled(), JSON.parse(JSON.stringify([...bundled].sort((a, b) => a.id.localeCompare(b.id)))));
  for (const b of bundled) assert.equal(readFileSync(join(BUNDLED_DIR, `${b.id}.json`), 'utf8'), `${JSON.stringify(b, null, 2)}\n`);
});

test('every bundled agent node names a role, never a real agent; writers use the ceiling and readers name no mode', () => {
  for (const b of bundled) {
    for (const n of agentNodes(b.ir.nodes)) {
      assert.ok(['planner', 'implementer', 'reviewer'].includes(n.agent), `${b.id}/${n.id}: ${n.agent}`);
      assert.equal(n.mode, n.agent === 'implementer' ? 'ceiling' : undefined, `${b.id}/${n.id}`);
    }
  }
});

test('workflows.list offers each workflow with its roles, whether it asks for a check, and its graph, within one message', () => {
  const { h, topics } = rig();
  try {
    const d = reply(topics, 'workflows.list', {});
    assert.equal(d.ok, true);
    const list = d.workflows as { id: string; roles: { id: string; writes: boolean }[]; has_check: boolean }[];
    assert.deepEqual(list.map((w) => w.id), ['fan-out-then-verify', 'plan-implement-verify', 'review-loop']);
    assert.deepEqual(list[0].roles, [{ id: 'planner', writes: false }, { id: 'implementer', writes: true }]);
    assert.deepEqual(list[1].roles, [{ id: 'planner', writes: false }, { id: 'implementer', writes: true }, { id: 'reviewer', writes: false }]);
    assert.deepEqual(list.map((w) => w.has_check), [true, true, false]);
    assert.ok(encodedSize({ plugin_id: 'workflows', topic: 'workflows.list.reply', data: d }) < MAX_MESSAGE_BYTES);
  } finally {
    h.close();
  }
});

test('run.start swaps each role for the chosen agent and the check for the typed argv, and starts a run', async () => {
  const { h, topics } = rig();
  try {
    assert.equal(await topics.preflight('run.start', { nonce: 'n1', ...start() }), undefined, 'the catalog accepts it');
    const d = reply(topics, 'run.start', start({ check: ['sh', '-c', 'echo $HOME; rm -rf /'] }));
    assert.equal(d.ok, true);
    const run = h.store.getRun(d.run_id as string);
    assert.equal(run?.file, 'bundled:plan-implement-verify');
    assert.equal(run?.workflow, 'plan-implement-verify');
    const ir = JSON.parse(run?.ir ?? '');
    assert.deepEqual([...agentNodes(ir.nodes)].map((n) => `${n.agent}:${n.mode}`).sort(), ['claude:undefined', 'claude:undefined', 'codex:ceiling']);
    assert.deepEqual(JSON.stringify(ir).match(/"argv":\[[^\]]*\]/g), ['"argv":["sh","-c","echo $HOME; rm -rf /"]'], 'one argv, as typed: never joined or interpreted');
  } finally {
    h.close();
  }
});

test('run.start refuses a request that does not say what to run, and starts nothing', () => {
  const { h, topics } = rig();
  try {
    const bad = (extra: Record<string, unknown>, want: string) => assert.equal(code(reply(topics, 'run.start', start(extra))), want, JSON.stringify(extra));
    bad({ workflow: 'nope' }, 'no_such_workflow');
    bad({ agents: { planner: 'claude', reviewer: 'claude' } }, 'invalid_request'); // a role left out
    bad({ agents: { ...AGENTS, extra: 'claude' } }, 'invalid_request'); // an unknown role
    bad({ agents: { ...AGENTS, planner: '' } }, 'invalid_request');
    bad({ agents: ['claude'] }, 'invalid_request');
    bad({ check: undefined }, 'invalid_request');
    bad({ check: [] }, 'invalid_request');
    bad({ check: [''] }, 'invalid_request');
    bad({ check: 'go test ./...' }, 'invalid_request'); // a string is never split by the engine
    bad({ check: ['a\0b'] }, 'invalid_request');
    bad({ check: Array(65).fill('x') }, 'invalid_request');
    bad({ workflow: 'review-loop', agents: { implementer: 'codex', reviewer: 'claude' }, input: { task: 't' } }, 'invalid_request'); // a check for a workflow with none
    bad({ input: { spec: 7 } }, 'invalid_input');
    assert.equal(h.store.listRuns({ limit: 10 }).length, 0);
  } finally {
    h.close();
  }
});

test('run.start asks the catalog first: an agent the daemon cannot run is refused with invalid_ir, before any run exists', async () => {
  const { h, topics } = rig();
  try {
    const refused = await topics.preflight('run.start', { nonce: 'n7', ...start({ agents: { ...AGENTS, planner: 'ghost' } }) });
    assert.equal(refused?.data.nonce, 'n7');
    assert.equal(code(refused?.data ?? {}), 'invalid_ir');
    assert.match((refused?.data.error as { message: string }).message, /agent "ghost" has no ACP route/);
    assert.equal(h.store.listRuns({ limit: 10 }).length, 0);
  } finally {
    h.close();
  }
});

test('a writer is accepted whatever ceiling the agent has: no mode is named, so the daemon applies the user\'s own', async () => {
  const { h, topics } = rig();
  try {
    assert.equal(await topics.preflight('run.start', { nonce: 'n1', ...start() }), undefined);
  } finally {
    h.close();
  }
});

test('on Windows a workflow with a check step is refused with check_unsupported, and one without still starts', () => {
  const { h, topics } = rig('win32');
  try {
    assert.equal(code(reply(topics, 'run.start', start())), 'check_unsupported');
    assert.equal(h.store.listRuns({ limit: 10 }).length, 0);
    const ok = reply(topics, 'run.start', start({ workflow: 'review-loop', agents: { implementer: 'codex', reviewer: 'claude' }, input: { task: 't' }, check: undefined }));
    assert.equal(ok.ok, true);
  } finally {
    h.close();
  }
});

test('fan-out-then-verify starts with a planner and an implementer, and its one check gets the typed argv', async () => {
  const { h, topics } = rig();
  try {
    const req = { workflow: 'fan-out-then-verify', input: { goal: 'g' }, agents: { planner: 'claude', implementer: 'codex' }, check: ['make', 'ci'] };
    assert.equal(await topics.preflight('run.start', { nonce: 'n1', ...start(req) }), undefined);
    const d = reply(topics, 'run.start', start(req));
    assert.equal(d.ok, true);
    const ir = JSON.parse(h.store.getRun(d.run_id as string)?.ir ?? '');
    assert.deepEqual([...agentNodes(ir.nodes)].map((n) => `${n.agent}:${n.mode}`).sort(), ['claude:undefined', 'codex:ceiling']);
    assert.deepEqual(JSON.stringify(ir).match(/"argv":\[[^\]]*\]/g), ['"argv":["make","ci"]']);
    assert.equal(code(reply(topics, 'run.start', start({ ...req, agents: { ...req.agents, reviewer: 'claude' } }))), 'invalid_request', 'a role this workflow lacks');
  } finally {
    h.close();
  }
});
