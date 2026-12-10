// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

// What the engine's `workflows.list` answers, built from the plugin's own
// bundled workflows with its own role and check derivation, so the GUI's
// fixtures cannot drift from the engine's reply shape (spec 529, P3).
// Node-side only: the mock bridge (browser) never imports this file.

import {
  hasCheck,
  roles,
} from '../../../../../../plugins/workflows/ir/catalog.ts';
import { bundled } from '../../../../../../plugins/workflows/sdk/bundled.ts';
import type { BundledWorkflow } from '../../../src/lib/workflow-types.js';

export const bundledList = (): BundledWorkflow[] =>
  bundled.map((b) => ({
    id: b.id,
    title: b.title,
    description: b.description,
    roles: roles(b.ir),
    has_check: hasCheck(b.ir),
    input_schema: b.ir.input,
    ir: b.ir,
  })) as BundledWorkflow[];

/** The ListAgents rows the pickers read: two usable ACP agents, one that cannot run, one experimental. */
export const pickableAgents = () => [
  {
    id: 'claude',
    name: 'Claude',
    acp: true,
    acpAvailable: true,
    acpExperimental: false,
  },
  {
    id: 'codex',
    name: 'Codex',
    acp: true,
    acpAvailable: true,
    acpExperimental: false,
  },
  {
    id: 'pi',
    name: 'Pi',
    acp: true,
    acpAvailable: false,
    acpReason: 'npx was not found',
    acpExperimental: false,
  },
  {
    id: 'gemini',
    name: 'Gemini',
    acp: true,
    acpAvailable: true,
    acpExperimental: true,
  },
  {
    id: 'shell',
    name: 'Shell',
    acp: false,
    acpAvailable: false,
    acpExperimental: false,
  },
];
