// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

// Loads the bundled workflow templates (bundled/*.json) and turns one into a
// runnable IR: roles become the user's chosen agents, and the check nodes'
// argv becomes the user's command (spec 529, P3). Everything the user sent is
// data placed into fixed fields; nothing is interpolated into a command line.

import { readdirSync, readFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { agentNodes, checkNodes, hasCheck, roles } from '../ir/catalog.ts';
import { shape } from '../ir/shape.ts';
import { validate } from '../ir/validate.ts';
import type { Bundled } from '../sdk/bundled.ts';
import type { IR } from '../sdk/dsl.ts';

export const BUNDLED_DIR = join(dirname(fileURLToPath(import.meta.url)), '../bundled');
/** A check command is a few words; the caps are for a request that is not. */
const MAX_ARGV = 64;
const MAX_ARG_BYTES = 4096;

/** Reads and validates every template. A malformed one is a packaging bug, so it throws. */
export function loadBundled(dir = BUNDLED_DIR): Bundled[] {
  return readdirSync(dir)
    .filter((f) => f.endsWith('.json'))
    .sort()
    .map((f) => {
      const b = JSON.parse(readFileSync(join(dir, f), 'utf8')) as Bundled;
      const bad = shape(b.ir);
      if (bad.length === 0) bad.push(...validate(b.ir));
      if (bad.length > 0) throw new Error(`bundled workflow ${f} is invalid: ${bad.join('; ')}`);
      if (`${b.id}.json` !== f) throw new Error(`bundled workflow ${f} has id ${b.id}`);
      return b;
    });
}

/** The runnable IR for `b`, or the reason the request cannot make one. */
export function resolve(b: Bundled, agents: unknown, check: unknown): { ir: IR } | { error: string } {
  const want = roles(b.ir);
  if (typeof agents !== 'object' || agents === null || Array.isArray(agents)) return { error: 'agents must be an object of role to agent id' };
  const given = agents as Record<string, unknown>;
  for (const k of Object.keys(given)) if (!want.some((r) => r.id === k)) return { error: `unknown role "${k}"; this workflow has ${want.map((r) => r.id).join(', ')}` };
  for (const r of want) if (typeof given[r.id] !== 'string' || given[r.id] === '') return { error: `choose an agent for the ${r.id} role` };

  let argv: string[] | undefined;
  if (hasCheck(b.ir)) {
    if (!Array.isArray(check) || check.length === 0 || check.length > MAX_ARGV || check.some((a) => typeof a !== 'string' || a === '' || a.includes('\0') || new TextEncoder().encode(a).length > MAX_ARG_BYTES)) {
      return { error: `check must be a command: 1 to ${MAX_ARGV} non-empty strings of at most ${MAX_ARG_BYTES} bytes each` };
    }
    argv = check as string[];
  } else if (check !== undefined) return { error: 'this workflow has no check step' };

  const ir = JSON.parse(JSON.stringify(b.ir)) as IR;
  for (const n of agentNodes(ir.nodes)) n.agent = given[n.agent] as string;
  if (argv) for (const n of checkNodes(ir.nodes)) n.argv = [...argv];
  return { ir };
}
