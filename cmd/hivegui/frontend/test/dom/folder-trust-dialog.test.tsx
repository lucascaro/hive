// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

// @vitest-environment jsdom
//
// Spec explicit-folder-trust, success criterion 3: the Codex/Pi
// confirmation follows the dialog policy (AGENTS.md). Raised by the
// user's own launch, Enter starts and Esc cancels, and both hints say
// so. Raised by a daemon refusal, after an async gap, Enter must not
// start anything, so only `[esc] Cancel` is shown.
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { act, render, cleanup } from '@testing-library/react';

vi.mock('../../src/bridge.js', () => ({
  CreateSession: vi.fn(() => Promise.resolve()),
  SetProjectFolderTrust: vi.fn(() => Promise.resolve()),
  SetSessionKind: vi.fn(() => Promise.resolve()),
  TrustWorktree: vi.fn(() => Promise.resolve()),
}));

const MARKUP = `
  <main id="terms"></main>
  <ul id="projects"></ul>
  <div id="status"><span id="status-text"></span><span id="status-hint"></span></div>
  <div id="choice-dialog" class="hv-dialog hidden" role="alertdialog"
    aria-modal="true" aria-labelledby="choice-dialog-title"></div>`;

let mod: typeof import('../../src/app/folder-trust.js');
let cd: typeof import('../../src/app/modals/choice-dialog.js');
let root: HTMLElement;

const hints = () =>
  [...root.querySelectorAll('.hv-dialog__hint')].map((h) => h.textContent);

beforeEach(async () => {
  document.body.innerHTML = MARKUP;
  root = document.getElementById('choice-dialog') as HTMLElement;
  const { ChoiceDialog } = await import(
    '../../src/components/modals/ChoiceDialog.js'
  );
  const store = await import('../../src/store/store.js');
  store.resetStore();
  mod = await import('../../src/app/folder-trust.js');
  cd = await import('../../src/app/modals/choice-dialog.js');
  render(<ChoiceDialog root={root} />, { container: root });
});

afterEach(() => {
  cd.dismissChoiceDialog();
  cleanup();
});

describe('untrusted-folder confirmation', () => {
  it('user-raised: [enter] Start anyway, [esc] Cancel, and Enter starts', async () => {
    let p: Promise<boolean> = Promise.resolve(false);
    act(() => {
      p = mod.confirmUntrustedStart('codex', 'Codex');
    });
    expect(hints()).toEqual(['[enter] Start anyway', '[esc] Cancel']);
    expect(root.textContent).toContain('without asking');
    act(() => {
      cd.confirmChoiceDialog();
    });
    expect(await p).toBe(true);
  });

  it('after a refusal: only [esc] Cancel, and Enter starts nothing', async () => {
    let p: Promise<boolean> = Promise.resolve(true);
    act(() => {
      p = mod.confirmUntrustedStart('pi', 'Pi', true);
    });
    expect(hints()).toEqual(['[esc] Cancel']);
    expect(root.textContent).toContain('older Pi');
    act(() => {
      cd.confirmChoiceDialog();
    });
    expect(await p).toBe(false);
  });

  it('a refusal retries exactly the create whose req_id it echoes', async () => {
    const bridge = await import('../../src/bridge.js');
    const create = vi.mocked(bridge.CreateSession);
    create.mockClear();
    const base = { kind: 'acp', allowUntrustedConfig: false } as Parameters<
      typeof bridge.CreateSession
    >[0];
    const a = mod.nextCreateReqId();
    mod.noteUnconfirmedCreate(
      a,
      { ...base, agent: 'codex', project: 'pa', reqId: a },
      'codex',
      'Codex',
    );
    const b = mod.nextCreateReqId();
    mod.noteUnconfirmedCreate(
      b,
      { ...base, agent: 'pi', project: 'pb', reqId: b },
      'pi',
      'Pi',
    );

    expect(mod.retryRefusedCreate(undefined)).toBe(false);
    expect(mod.retryRefusedCreate(b + 1000)).toBe(false);
    act(() => {
      expect(mod.retryRefusedCreate(a)).toBe(true);
    });
    await act(async () => cd.resolveChoiceDialog('start'));
    expect(create).toHaveBeenCalledTimes(1);
    expect(create.mock.calls[0][0]).toMatchObject({
      agent: 'codex',
      project: 'pa',
      allowUntrustedConfig: true,
    });
    // Answered once: the same refusal echoed again retries nothing.
    expect(mod.retryRefusedCreate(a)).toBe(false);
  });
});

describe('revoked worktree', () => {
  it('shows the commit it asks about and grants exactly that one', async () => {
    const bridge = await import('../../src/bridge.js');
    const trust = vi.mocked(bridge.TrustWorktree);
    trust.mockClear();
    const head = 'abcdef0123456789abcdef0123456789abcdef01';
    const store = await import('../../src/store/store.js');
    store.resetStore({
      projects: [
        {
          id: 'p1',
          name: 'proj',
          color: '#888',
          revoked_worktrees: ['/wt'],
          revoked_heads: { '/wt': head },
        },
      ],
    });
    let p: Promise<void> = Promise.resolve();
    act(() => {
      p = mod.answerRevokedWorktree('p1', '/wt');
    });
    expect(root.textContent).toContain('abcdef012345');
    expect(root.textContent).toContain('not the history before it');
    await act(async () => cd.resolveChoiceDialog('trust'));
    await p;
    expect(trust).toHaveBeenCalledWith('p1', '/wt', true, head);
  });
});
