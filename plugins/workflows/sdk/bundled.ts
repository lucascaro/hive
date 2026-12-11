// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

// The workflows Hive ships (spec 529, P3), built from the generic constructs
// in library.ts and committed as bundled/<id>.json (tools/emit.ts --bundled;
// bundled.test.ts fails when they drift). A bundled IR is a template: each
// agent node's `agent` is a ROLE name, which `run.start` replaces with the
// agent the user picked for that role, and each check node's argv is the
// command the user typed. A node that writes says so with mode "ceiling"
// (the user's own maximum for the agent they picked); a node that only
// reads names no mode, so it gets the adapter's least permissive one.

import { CEILING_MODE } from '../ir/catalog.ts';
import { type IR, p, workflow } from './dsl.ts';
import { fanOutThenVerify, planImplementVerify, reviewLoop } from './library.ts';
import { s } from './schema.ts';

export interface Bundled {
  id: string;
  title: string;
  description: string;
  ir: IR;
}

/** A check node's argv in a template; `run.start` replaces it. */
const CHECK_PLACEHOLDER = ['<check command>'];

const reviewer = {
  agent: 'reviewer',
  prompt: 'Review the change on this branch. Approve only if it is correct and tested.',
  output: s.object({ verdict: s.enum('approve', 'revise'), feedback: s.string() }),
};

export const bundled: Bundled[] = [
  {
    id: 'plan-implement-verify',
    title: 'Plan, implement, verify',
    description: 'A planner writes a plan and you approve it. An implementer builds it while a reviewer checks each round, then your check command runs on the result.',
    ir: workflow('plan-implement-verify', s.object({ spec: s.string() }), (g, input) => {
      g.use(
        'feature',
        planImplementVerify({
          planner: {
            agent: 'planner',
            prompt: p`Write an implementation plan for: ${input.spec}`,
            output: s.object({ summary: s.string(), steps: s.array(s.string()) }),
          },
          implementer: { agent: 'implementer', mode: CEILING_MODE, prompt: 'Implement the approved plan on this branch.', output: s.object({ summary: s.string() }) },
          reviewer,
          check: { argv: CHECK_PLACEHOLDER },
          maxIters: 3,
        }),
      );
    }),
  },
  {
    id: 'review-loop',
    title: 'Implement and review',
    description: 'An implementer works on your task and a reviewer checks it, round after round, until the reviewer approves or three rounds have run.',
    ir: workflow('review-loop', s.object({ task: s.string() }), (g, input) => {
      g.use('fix', reviewLoop({ agent: 'implementer', mode: CEILING_MODE, prompt: p`Implement this task: ${input.task}`, output: s.object({ summary: s.string() }) }, reviewer, { maxIters: 3 }));
    }),
  },
  {
    id: 'fan-out-then-verify',
    title: 'Split, fan out, verify',
    description: 'A planner splits your goal into independent tasks, implementers work on them in parallel (up to four at a time), then your check command runs on the combined result.',
    ir: workflow('fan-out-then-verify', s.object({ goal: s.string() }), (g, input) => {
      const split = g.agent('split', {
        agent: 'planner',
        prompt: p`Split this goal into independent tasks: ${input.goal}`,
        output: s.object({ tasks: s.array(s.string()) }),
      });
      const work = g.use(
        'work',
        fanOutThenVerify(
          split.out.tasks,
          (b, task) => b.agent('do', { agent: 'implementer', mode: CEILING_MODE, prompt: p`Do this task and nothing else: ${task}`, output: s.object({ summary: s.string() }) }),
          { argv: CHECK_PLACEHOLDER },
          { concurrency: 4 },
        ),
      );
      g.edge(split, work);
    }),
  },
];
