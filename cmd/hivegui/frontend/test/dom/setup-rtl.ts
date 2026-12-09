// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

import { afterEach } from 'vitest';
import { cleanup } from '@testing-library/react';
import '@testing-library/jest-dom/vitest';
import { cancelInlineRename } from '../../src/app/inline-rename.js';

// The first locale-aware date format in a process loads ICU's locale and
// time-zone data. On the Windows runner that one call measured 608ms
// (vs 0.0ms for the second, ~7ms on macOS) and spikes past the 5s test
// timeout under load — billed to whichever test formats a date first
// (worktrees.test.tsx's age tooltip). Pay it here, outside any test's
// timeout; it is per-process, so later files in a worker pay nothing.
new Date(0).toLocaleString();

// RTL registers its own afterEach(cleanup) ONLY when a global `afterEach`
// exists — and vitest.config.js sets `globals: false`, so it never does.
// Without this, every render() leaves a mounted root behind: React trees
// accumulate across a file's tests and, worse, module-level singletons
// keep pointing into them.
afterEach(() => {
  // app/inline-rename.ts holds the open editor in a module-level `active`.
  // A test that leaves a rename open leaks it into the next one, where the
  // next beginInlineRename mounts over a node the previous test detached —
  // so a regression in the second-and-later open would still go green.
  // Cancelled BEFORE cleanup, so the editor unmounts against a live tree.
  cancelInlineRename();
  cleanup();
});
