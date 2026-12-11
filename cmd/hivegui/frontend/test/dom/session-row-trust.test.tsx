// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

// @vitest-environment jsdom
//
// Spec explicit-folder-trust: a worktree that lost its trust when
// explicit trust arrived is marked on its row until the user answers.
import { describe, it, expect, vi } from 'vitest';
import { render, fireEvent } from '@testing-library/react';
import {
  SessionRow,
  type SessionRowProps,
} from '../../src/components/SessionRow';
import type { SessionInfo } from '../../src/app/state';

const noop = () => {};

function mount(trustRevoked: boolean, onTrustRevoked = noop, onSelect = noop) {
  const p: SessionRowProps = {
    session: {
      id: 's1',
      name: 'api',
      alive: true,
      worktree_path: '/r/.worktrees/x',
      worktree_branch: 'x',
    } as SessionInfo,
    state: 'running',
    selected: false,
    inSelection: false,
    minimized: false,
    index: null,
    onSelect,
    onMinimize: noop,
    onRestore: noop,
    onRestart: noop,
    onKill: noop,
    onToggleBell: noop,
    onWorktrees: noop,
    onColor: noop,
    onDoubleClick: noop,
    nameRef: null,
    drag: {
      draggable: true,
      onDragStart: noop,
      onDragEnd: noop,
      onDragOver: noop,
      onDrop: noop,
    },
    ideaText: '',
    worktreeShared: 1,
    trustRevoked,
    onTrustRevoked,
    titleOnly: false,
  };
  return render(<SessionRow {...p} />, {
    container: document.body.appendChild(document.createElement('ul')),
  }).container;
}

describe('session row revoked-trust mark', () => {
  it('is absent for a worktree that kept its trust', () => {
    expect(
      mount(false).querySelector('.hv-session-row__trust-revoked'),
    ).toBeNull();
  });

  it('asks on click, without selecting the row', () => {
    const onTrust = vi.fn();
    const onSelect = vi.fn();
    const btn = mount(true, onTrust, onSelect).querySelector<HTMLElement>(
      '.hv-session-row__trust-revoked',
    );
    expect(btn?.getAttribute('aria-label')).toMatch(/no longer trusted/);
    fireEvent.click(btn as HTMLElement);
    expect(onTrust).toHaveBeenCalledTimes(1);
    expect(onSelect).not.toHaveBeenCalled();
  });
});
