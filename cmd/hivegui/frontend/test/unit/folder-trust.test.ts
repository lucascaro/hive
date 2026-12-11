// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

import { describe, it, expect } from 'vitest';
import {
  markTrustNoticeSeen,
  needsUntrustedConfirm,
  projectTrusted,
  revokedWorktrees,
  trustNoticeSeen,
} from '../../src/lib/folder-trust.js';

describe('folder trust (spec explicit-folder-trust)', () => {
  it('reads either spelling and treats absent as untrusted', () => {
    expect(projectTrusted({ folder_trusted: true })).toBe(true);
    expect(projectTrusted({ folderTrusted: true })).toBe(true);
    expect(projectTrusted({})).toBe(false);
    expect(projectTrusted(undefined)).toBe(false);
    expect(revokedWorktrees({ revoked_worktrees: ['/a'] })).toEqual(['/a']);
    expect(revokedWorktrees({ revokedWorktrees: ['/b'] })).toEqual(['/b']);
    expect(revokedWorktrees(null)).toEqual([]);
  });

  it('asks only for Codex and Pi over ACP in an untrusted project', () => {
    const untrusted = { folder_trusted: false };
    expect(needsUntrustedConfirm('codex', 'acp', untrusted)).toBe(true);
    expect(needsUntrustedConfirm('pi', 'acp', untrusted)).toBe(true);
    expect(needsUntrustedConfirm('claude', 'acp', untrusted)).toBe(false);
    expect(needsUntrustedConfirm('codex', '', untrusted)).toBe(false);
    expect(
      needsUntrustedConfirm('codex', 'acp', { folder_trusted: true }),
    ).toBe(false);
  });

  it('remembers the notice per project and survives garbage', () => {
    const once = markTrustNoticeSeen(null, 'p1');
    expect(trustNoticeSeen(once, 'p1')).toBe(true);
    expect(trustNoticeSeen(once, 'p2')).toBe(false);
    expect(markTrustNoticeSeen(once, 'p1')).toBe(once);
    expect(trustNoticeSeen('{not json', 'p1')).toBe(false);
    expect(trustNoticeSeen('{"a":1}', 'p1')).toBe(false);
  });
});
