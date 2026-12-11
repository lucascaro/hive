// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

// @vitest-environment jsdom
//
// Covers the agent launcher's filter box
// (src/components/modals/Launcher.tsx, opened through the
// openLauncher/closeLauncher pair in src/app/modals/launcher.ts):
// the substring narrowing itself, and the four things around it that
// carry real risk —
//   * the digit shortcuts (1–9) must keep working while the box is
//     empty and must become plain characters once it isn't,
//   * Enter must launch the SELECTED FILTERED row, not the row that
//     happened to sit at that index before filtering,
//   * a query typed while ListAgents is still in flight must survive
//     the resolve (the launcher opens before the agent list arrives),
//   * every opening must start empty, including reopening over an
//     already-open launcher.
import { describe, it, expect, vi, beforeAll, beforeEach } from 'vitest';
import type { Mock } from 'vitest';
import { act, fireEvent, render } from '@testing-library/react';
import { appStore, resetStore } from '../../src/store/store.js';
// Type-only: erased, so the generated module is never resolved at runtime.
import type { main } from '../../wailsjs/go/models';
import type { ProjectInfo, SessionInfo } from '../../src/app/state';
import { ORCHESTRATOR_GRANT_HINT } from '../../src/lib/orchestrator.js';
import { isMac } from '../../src/lib/platform.js';
import { hiveStateView as state } from '../../src/store/store.js';

const AGENTS = [
  {
    id: 'shell',
    name: 'Shell',
    color: '#888',
    available: true,
    installCmd: [],
    // A shell cannot be handed an opening prompt (deliveryFor).
    takesPrompt: false,
  },
  {
    id: 'claude',
    name: 'Claude',
    color: '#d97757',
    available: true,
    installCmd: [],
    takesPrompt: true,
  },
  {
    id: 'codex',
    name: 'Codex CLI',
    color: '#4a9',
    available: true,
    installCmd: [],
    takesPrompt: true,
  },
].map((a) => ({
  acp: false,
  acpAvailable: false,
  acpExperimental: false,
  ...a,
})) as unknown as main.AgentInfo[];

// Held so a test can decide WHEN ListAgents resolves — the in-flight
// query case needs to type between the open and the resolve.
let resolveAgents: (a: main.AgentInfo[]) => void;
let agentsPromise: Promise<main.AgentInfo[]>;
function freshAgentsPromise() {
  agentsPromise = new Promise((res) => {
    resolveAgents = res;
  });
  return agentsPromise;
}

const listAgents = vi.fn((): Promise<main.AgentInfo[]> => freshAgentsPromise());
const isGitRepo = vi.fn(
  (_cwd: string): Promise<boolean> => Promise.resolve(true),
);
// One options struct, not twelve positionals — the shape the launcher
// actually calls. Asserting fields by NAME is the point of the
// refactor: the old `calls[0][8]` assertions could not tell a shifted
// argument from a wrong value.
const createSession = vi.fn(
  (_opts: main.CreateSessionOpts): Promise<string> => Promise.resolve('s1'),
);
// The launcher fills every field, so a lookup never has to guess
// between "unset" and "absent".
const sent = (i = 0) => createSession.mock.calls[i][0];
const duplicateSession = vi.fn(
  (_agent: string, _project: string, _cwd: string): Promise<string> =>
    Promise.resolve('s2'),
);
const restartSession = vi.fn(
  (_id: string): Promise<string> => Promise.resolve(''),
);

// Forwarded variadically off Parameters<>, not at a fixed arity: a mock
// that drops an argument the real binding gained still satisfies
// toHaveBeenCalledWith. Same reason settings.test.ts does it.
vi.mock('../../src/bridge.js', () => ({
  ListAgents: (...a: Parameters<typeof listAgents>) => listAgents(...a),
  IsGitRepo: (...a: Parameters<typeof isGitRepo>) => isGitRepo(...a),
  CreateSession: (...a: Parameters<typeof createSession>) =>
    createSession(...a),
  DuplicateSession: (...a: Parameters<typeof duplicateSession>) =>
    duplicateSession(...a),
  RestartSession: (...a: Parameters<typeof restartSession>) =>
    restartSession(...a),
}));

// #terms / #projects / #status are the app singletons app/dom.ts
// resolves with mustEl at import time — launcher.ts pulls dom.ts in for
// flashStatus, so they must exist before the dynamic import below even
// though this suite never touches them.
//
// #launcher is nested one level under <body>: RTL's cleanup() removes a
// render() container whose parentNode IS document.body, which would rip
// the element pageEl('launcher') resolved at import time out of the
// document and turn every later lookup into a silent null.
const MARKUP = `
  <main id="terms"></main>
  <ul id="projects"></ul>
  <div id="status"><span id="status-text"></span><span id="status-hint"></span></div>
  <div id="app"><div id="launcher" class="hidden" role="menu"></div></div>`;

type LauncherModule = typeof import('../../src/app/modals/launcher.js');
let openLauncher: LauncherModule['openLauncher'];
let closeLauncher: LauncherModule['closeLauncher'];
let initLauncher: LauncherModule['initLauncher'];
let refocusActiveTerm: Mock<() => void>;
let setFocusedTile: Mock<(id: string | null) => void>;
// Imported with the module below, for the same reason: the component
// pulls app/dom.ts in, which resolves #terms with mustEl at load.
let Launcher: typeof import('../../src/components/modals/Launcher.js')['Launcher'];

function launcher() {
  return document.getElementById('launcher') as HTMLElement;
}
function searchBox() {
  return launcher().querySelector('.launcher-search') as HTMLInputElement;
}
function rows() {
  return Array.from(
    launcher().querySelectorAll('.launcher-item'),
  ) as HTMLElement[];
}
function names() {
  return rows().map((r) => r.querySelector('.agent-name')?.textContent);
}
function selectedName() {
  return launcher().querySelector('.launcher-item[data-selected] .agent-name')
    ?.textContent;
}
// The launcher owns its keys via a plain listener on #launcher, so
// events must be dispatched from inside it (bubbling), exactly as a real
// keystroke into the focused filter box would. That listener is not a
// React one, so the state it sets needs act() around the dispatch.
// Returns false when the handler called preventDefault — i.e. when the
// launcher consumed the key rather than letting it reach the input.
function press(key: string, init: KeyboardEventInit = {}) {
  let delivered = true;
  act(() => {
    delivered = searchBox().dispatchEvent(
      new KeyboardEvent('keydown', {
        key,
        bubbles: true,
        cancelable: true,
        ...init,
      }),
    );
  });
  return delivered;
}
// Typing goes through fireEvent, not a hand-built input event: the box
// is a controlled input, and React's value tracker swallows a change
// made by assigning .value directly.
function type(text: string) {
  fireEvent.change(searchBox(), { target: { value: text } });
}
// Open and let ListAgents settle.
// A few turns of the microtask queue: the IsGitRepo probe chains off
// the ListAgents .then, so one await is not enough.
async function flushMicrotasks() {
  for (let i = 0; i < 5; i++) await Promise.resolve();
  await new Promise((r) => setTimeout(r, 0));
}

// Opening writes the store from outside a React event handler, and the
// agent list lands in a promise callback — both need act() for the
// island to have re-rendered by the time the assertions run.
async function openWith(fn: () => void) {
  await act(async () => {
    fn();
  });
}
async function settleAgents(list: main.AgentInfo[] = AGENTS) {
  await act(async () => {
    resolveAgents(list);
    await agentsPromise;
    await Promise.resolve();
  });
}

// opts mirrors openLauncher's own second argument, minus the project
// (which every opening here pins) — so a test can open the launcher the
// way the inbox's Start session does.
async function open(
  opts?: Parameters<typeof openLauncher>[1] & { projectId?: string },
) {
  const { projectId, ...rest } = opts ?? {};
  await openWith(() => openLauncher(projectId ?? 'p1', rest));
  await settleAgents();
}

let resolveChoiceDialog: typeof import('../../src/app/modals/choice-dialog.js')['resolveChoiceDialog'];

beforeAll(async () => {
  ({ resolveChoiceDialog } = await import(
    '../../src/app/modals/choice-dialog.js'
  ));
  document.body.innerHTML = MARKUP;
  // jsdom has no layout, so Element.scrollIntoView is undefined and
  // highlightLauncherSelection would throw on every render.
  Element.prototype.scrollIntoView = vi.fn();
  // Imported AFTER the markup exists: launcherEl is resolved at module
  // load via pageEl('launcher').
  ({ Launcher } = await import('../../src/components/modals/Launcher.js'));
  const mod = await import('../../src/app/modals/launcher.js');
  openLauncher = mod.openLauncher;
  closeLauncher = mod.closeLauncher;
  initLauncher = mod.initLauncher;
  refocusActiveTerm = vi.fn();
  setFocusedTile = vi.fn();
  initLauncher({ refocusActiveTerm, setFocusedTile });
});

beforeEach(() => {
  vi.clearAllMocks();
  localStorage.clear();
  listAgents.mockImplementation(() => freshAgentsPromise());
  resetStore();
  render(<Launcher root={launcher()} setFocusedTile={setFocusedTile} />, {
    container: launcher(),
  });
});

describe('launcher filter box', () => {
  it('filters rows by case-insensitive substring of the agent name', async () => {
    await open();
    expect(names()).toEqual(['Shell', 'Claude', 'Codex CLI']);
    type('CLA');
    expect(names()).toEqual(['Claude']);
    type('c');
    expect(names()).toEqual(['Claude', 'Codex CLI']);
  });

  it('resets selection to the first match when the query changes', async () => {
    await open();
    press('ArrowDown');
    press('ArrowDown');
    expect(selectedName()).toBe('Codex CLI');
    type('c');
    expect(selectedName()).toBe('Claude');
  });

  it('renders an empty-state row when nothing matches', async () => {
    await open();
    type('zzz');
    expect(rows()).toHaveLength(0);
    const empty = launcher().querySelector('.launcher-empty');
    expect(empty?.textContent).toBe('No agents match');
  });

  it('distinguishes an empty agent list from an empty filter result', async () => {
    await openWith(() => openLauncher('p1'));
    await settleAgents([]);
    expect(launcher().querySelector('.launcher-empty')?.textContent).toBe(
      'No agents found',
    );
  });

  it('keeps showing the loading row when the user types before agents arrive', async () => {
    await openWith(() => openLauncher('p1'));
    expect(launcher().querySelector('.launcher-loading')).not.toBeNull();
    // The keystroke re-renders the list. While the request is in flight
    // there are no agents to filter, and an empty result must not be
    // reported as "No agents match" — the list isn't in yet.
    type('cla');
    expect(launcher().querySelector('.launcher-loading')?.textContent).toBe(
      'Loading agents…',
    );
    expect(launcher().querySelector('.launcher-empty')).toBeNull();
    await settleAgents();
    expect(launcher().querySelector('.launcher-loading')).toBeNull();
    expect(names()).toEqual(['Claude']);
  });

  it('does not filter the previous opening list when reopened', async () => {
    await open();
    // Reopen without closing: until the new response lands there is no
    // list yet, so the stale one must not be what the query filters.
    await openWith(() => openLauncher('p1'));
    type('cla');
    expect(rows()).toHaveLength(0);
    expect(launcher().querySelector('.launcher-loading')).not.toBeNull();
  });

  it('honors a query typed while ListAgents is still in flight', async () => {
    await openWith(() => openLauncher('p1'));
    // Still loading — the filter box is already on screen and focused.
    expect(launcher().querySelector('.launcher-loading')).not.toBeNull();
    type('codex');
    await settleAgents();
    expect(names()).toEqual(['Codex CLI']);
  });

  it('starts each open with an empty query', async () => {
    await open();
    type('cla');
    expect(names()).toEqual(['Claude']);
    press('Escape');
    await open();
    expect(searchBox().value).toBe('');
    expect(names()).toEqual(['Shell', 'Claude', 'Codex CLI']);
    // And again without closing first — ⌘T over an open launcher.
    type('cla');
    await open();
    expect(searchBox().value).toBe('');
    expect(names()).toEqual(['Shell', 'Claude', 'Codex CLI']);
  });
});

// Settings → Agents writes hive.agentPrefs; the launcher reads it on every
// open. The rule itself is table-tested in test/unit/agent-order.test.ts —
// these pin that the launcher actually applies it, to the list AND to the
// filter box.
describe('launcher agent visibility and pinning', () => {
  const prefs = (p: { hidden?: string[]; pinned?: string[] }) =>
    localStorage.setItem(
      'hive.agentPrefs',
      JSON.stringify({ hidden: [], pinned: [], ...p }),
    );

  it('does not list hidden agents', async () => {
    prefs({ hidden: ['claude'] });
    await open();
    expect(names()).toEqual(['Shell', 'Codex CLI']);
  });

  it('puts pinned agents first in pinned order, the rest by usage', async () => {
    localStorage.setItem('hive.agentUsage', JSON.stringify({ shell: 1 }));
    prefs({ pinned: ['codex', 'claude'] });
    await open();
    expect(names()).toEqual(['Codex CLI', 'Claude', 'Shell']);
  });

  it('keeps the usage order for unpinned agents', async () => {
    localStorage.setItem(
      'hive.agentUsage',
      JSON.stringify({ codex: 3, claude: 7 }),
    );
    await open();
    expect(names()).toEqual(['Claude', 'Codex CLI', 'Shell']);
  });

  it('does not surface a hidden agent through the filter box', async () => {
    prefs({ hidden: ['codex'] });
    await open();
    type('co');
    expect(names()).toEqual([]);
  });

  it('says so when every agent is hidden', async () => {
    prefs({ hidden: ['shell', 'claude', 'codex'] });
    await open();
    expect(launcher().querySelector('.launcher-empty')?.textContent).toBe(
      'All agents are hidden — enable some in Settings → Agents',
    );
  });
});

describe('launcher keyboard', () => {
  it('activates a row by digit while the query is empty', async () => {
    await open();
    press('2');
    expect(createSession).toHaveBeenCalledTimes(1);
    expect(sent().agent).toBe('claude');
  });

  it('types the digit into the query once the query is non-empty', async () => {
    await open();
    type('c');
    // Not consumed: dispatchEvent returns true, so a real browser would
    // insert "2" into the box. jsdom won't do that for us, hence the
    // explicit assertion rather than checking the value.
    expect(press('2')).toBe(true);
    expect(createSession).not.toHaveBeenCalled();
    expect(names()).toEqual(['Claude', 'Codex CLI']);
  });

  it('treats a whitespace-only query as typing, not as an empty box', async () => {
    await open();
    // A lone space trims away for matching (the full list still shows)
    // but must still count as "the user is typing": hints off, digits
    // inert. Hint state and shortcut state read the same raw value.
    type(' ');
    expect(names()).toEqual(['Shell', 'Claude', 'Codex CLI']);
    expect(
      rows().map((r) => r.querySelector('.agent-num')?.textContent),
    ).toEqual(['', '', '']);
    expect(press('2')).toBe(true);
    expect(createSession).not.toHaveBeenCalled();
  });

  it('hides row numbers while the query is non-empty', async () => {
    // The digit hint renders through kbd() now, so the row number is a
    // <kbd> child rather than the span's own text.
    const nums = () =>
      rows().map((r) => r.querySelector('.agent-num')?.textContent);
    await open();
    expect(nums()).toEqual(['[1]', '[2]', '[3]']);
    type('c');
    expect(nums()).toEqual(['', '']);
    type('');
    expect(nums()).toEqual(['[1]', '[2]', '[3]']);
  });

  it('launches the selected filtered match, not the unfiltered index', async () => {
    await open();
    type('codex');
    press('Enter');
    expect(createSession).toHaveBeenCalledTimes(1);
    expect(sent().agent).toBe('codex');
  });

  it('wraps arrow-key selection within the filtered set only', async () => {
    await open();
    type('c');
    expect(selectedName()).toBe('Claude');
    press('ArrowUp');
    expect(selectedName()).toBe('Codex CLI');
    press('ArrowDown');
    expect(selectedName()).toBe('Claude');
  });

  it('reopens (and so clears the query) on a second cmd-T', async () => {
    await open();
    type('cla');
    expect(names()).toEqual(['Claude']);
    // keyboard.ts bails out entirely while the launcher is open, so
    // this binding only still works because the launcher repeats it.
    // cmdOrCtrl() rejects the cross-platform combo outright, so the
    // modifier has to match the platform the module resolved at load.
    press('t', isMac ? { metaKey: true } : { ctrlKey: true });
    await settleAgents();
    expect(searchBox().value).toBe('');
    expect(names()).toEqual(['Shell', 'Claude', 'Codex CLI']);
  });

  it('closes on Escape and hands the keyboard back', async () => {
    await open();
    searchBox().focus();
    const box = searchBox();
    // Cleared AFTER opening, so a bare toHaveBeenCalled() here cannot
    // pass on a refocus some earlier close already made.
    refocusActiveTerm.mockClear();
    press('Escape');
    expect(launcher().classList.contains('hidden')).toBe(true);
    expect(document.activeElement).not.toBe(box);
    expect(refocusActiveTerm).toHaveBeenCalledTimes(1);
  });
});

describe('launcher worktree row', () => {
  it('survives a query that matches no agent', async () => {
    await open();
    type('zzz');
    const wt = launcher().querySelector('.launcher-worktree');
    expect(wt).not.toBeNull();
    const box = wt?.querySelector('input[type=checkbox]') as HTMLInputElement;
    fireEvent.click(box);
    expect(box.checked).toBe(true);
  });

  it('sits between the filter box and the agent list', async () => {
    await open();
    const kids = Array.from(launcher().children).map((c) => c.className);
    expect(kids).toEqual([
      'launcher-search',
      'launcher-worktree',
      // The branch field trails the toggle it belongs to, hidden until
      // the toggle is on.
      'launcher-branch hidden',
      // Spec 389: its own row, after the worktree pair, before the list.
      'launcher-orchestrator',
      'launcher-list',
    ]);
  });
});

// The toggle is chosen per opening and never remembered: a plain
// opening (⌘T, the sidebar +, New Session) is always off, and only a
// caller that asks for one — ⇧⌘T, an idea's Start session — gets it on.
describe('launcher worktree default', () => {
  const wtBox = () =>
    launcher().querySelector(
      '.launcher-worktree input[type=checkbox]',
    ) as HTMLInputElement;

  it('opens with the toggle off, whatever the last opening chose', async () => {
    await open();
    fireEvent.click(wtBox());
    expect(wtBox().checked).toBe(true);
    act(() => closeLauncher());
    await open();
    expect(wtBox().checked).toBe(false);
  });

  it('never persists the toggle', async () => {
    await open();
    fireEvent.click(wtBox());
    expect(localStorage.getItem('hive.worktree')).toBeNull();
  });

  it('ignores a preference remembered by an older version', async () => {
    localStorage.setItem('hive.worktree', '1');
    await open();
    expect(wtBox().checked).toBe(false);
  });

  it('opens with the toggle on when the caller forces it', async () => {
    await open({ forceWorktree: true });
    expect(wtBox().checked).toBe(true);
  });
});

describe('launcher branch name', () => {
  const branchBox = () =>
    launcher().querySelector('.launcher-branch') as HTMLInputElement;
  const wtBox = () =>
    launcher().querySelector(
      '.launcher-worktree input[type=checkbox]',
    ) as HTMLInputElement;
  // Controlled inputs both: a click is what flips a checkbox, and
  // fireEvent.change is the only way past React's value tracker.
  const toggleWorktree = (on: boolean) => {
    if (wtBox().checked !== on) fireEvent.click(wtBox());
  };
  const typeBranch = (value: string) => {
    fireEvent.change(branchBox(), { target: { value } });
  };

  // The launcher preventDefaults mousedown on everything but its text
  // boxes, to keep the filter box focused. The branch box has to be
  // exempt or it is literally unclickable — which is how it shipped
  // first, because every test set .value directly.
  it('can be focused by clicking it', async () => {
    await open({ forceWorktree: true });
    const ev = new window.MouseEvent('mousedown', {
      bubbles: true,
      cancelable: true,
    });
    act(() => {
      branchBox().dispatchEvent(ev);
    });
    expect(
      ev.defaultPrevented,
      'mousedown was preventDefaulted, so the box can never take focus',
    ).toBe(false);
  });

  it('still blocks focus moving to the agent rows', async () => {
    await open({ forceWorktree: true });
    const rowEl = launcher().querySelector('.launcher-list > *') as HTMLElement;
    const ev = new window.MouseEvent('mousedown', {
      bubbles: true,
      cancelable: true,
    });
    act(() => {
      rowEl.dispatchEvent(ev);
    });
    expect(ev.defaultPrevented).toBe(true);
  });

  // Digits are row shortcuts while the filter box is empty. Inside the
  // branch box they are part of the name (`fix-2`) and were being
  // swallowed — the keystroke launched a session instead of typing.
  it('takes digits as text instead of launching a session', async () => {
    await open({ forceWorktree: true });
    branchBox().focus();
    const ev = new window.KeyboardEvent('keydown', {
      key: '2',
      bubbles: true,
      cancelable: true,
    });
    act(() => {
      branchBox().dispatchEvent(ev);
    });
    expect(ev.defaultPrevented, 'digit was consumed as a row shortcut').toBe(
      false,
    );
    expect(createSession).not.toHaveBeenCalled();
  });

  it('launches on Enter from inside the branch box', async () => {
    await open({ forceWorktree: true });
    branchBox().focus();
    typeBranch('typed-here');
    act(() => {
      branchBox().dispatchEvent(
        new window.KeyboardEvent('keydown', { key: 'Enter', bubbles: true }),
      );
    });
    expect(createSession).toHaveBeenCalled();
    expect(sent().branch).toBe('typed-here');
  });

  it('closes on Escape from inside the branch box', async () => {
    await open({ forceWorktree: true });
    branchBox().focus();
    act(() => {
      branchBox().dispatchEvent(
        new window.KeyboardEvent('keydown', { key: 'Escape', bubbles: true }),
      );
    });
    expect(launcher().classList.contains('hidden')).toBe(true);
  });

  it('is hidden until the worktree toggle is on', async () => {
    await open();
    expect(branchBox().classList.contains('hidden')).toBe(true);
    toggleWorktree(true);
    expect(branchBox().classList.contains('hidden')).toBe(false);
  });

  it('reaches CreateSession as the branch argument', async () => {
    await open({ forceWorktree: true });
    typeBranch('my-feature');
    press('Enter');
    // The whole request, field by field: this is the assertion the
    // options-struct refactor exists for.
    expect(createSession).toHaveBeenCalledWith({
      agent: expect.any(String),
      project: 'p1',
      name: '',
      color: '',
      cols: 0,
      rows: 0,
      useWorktree: true,
      insertAfter: expect.any(String),
      branch: 'my-feature',
      worktreePath: '',
      continueConversation: false,
      initialPrompt: '',
      ideaId: '',
      kind: '',
      orchestrator: false,
      allowUntrustedConfig: false,
      reqId: 0,
    });
  });

  const promptBox = () =>
    document.getElementById('launcher-prompt') as HTMLTextAreaElement;

  it('carries an opening prompt and its idea to the daemon', async () => {
    // Started from the inbox: the prompt is seeded from the note above
    // the agent list, and idea_id rides along so the DAEMON can link
    // the idea once the prompt has actually been delivered.
    await open({ initialPrompt: 'reproduce it: 1px off', ideaId: 'i7' });
    expect(promptBox().value).toBe('reproduce it: 1px off');
    press('Enter');
    expect(sent().initialPrompt).toBe('reproduce it: 1px off');
    expect(sent().ideaId).toBe('i7');
  });

  it('sends what the user sharpened it into, not the note it opened on', async () => {
    // The note was jotted mid-task; this is the last moment to make it
    // a brief before an agent acts on it.
    await open({ initialPrompt: 'seeded', ideaId: 'i7' });
    fireEvent.change(promptBox(), { target: { value: '  sharpened  ' } });
    press('Enter');
    // Trimmed, like the branch box.
    expect(sent().initialPrompt).toBe('sharpened');
  });

  it('starts a plain session when the prompt is emptied', async () => {
    await open({ initialPrompt: 'seeded', ideaId: 'i7' });
    fireEvent.change(promptBox(), { target: { value: '' } });
    press('Enter');
    expect(sent().initialPrompt).toBe('');
    // Still the idea's session: with no prompt there is no delivery to
    // wait for, so the daemon links it immediately.
    expect(sent().ideaId).toBe('i7');
  });

  it('takes ⇧Enter in the prompt as a newline, and Enter as launch', async () => {
    await open({ initialPrompt: 'line one', ideaId: 'i7' });
    const box = promptBox();
    box.focus();
    act(() => {
      box.dispatchEvent(
        new window.KeyboardEvent('keydown', {
          key: 'Enter',
          shiftKey: true,
          bubbles: true,
        }),
      );
    });
    expect(createSession).not.toHaveBeenCalled();
    act(() => {
      box.dispatchEvent(
        new window.KeyboardEvent('keydown', { key: 'Enter', bubbles: true }),
      );
    });
    expect(createSession).toHaveBeenCalled();
  });

  it('leaves the arrows to the caret inside the prompt box', async () => {
    // Four rows of editable text: ArrowUp/Down are how you move
    // through it. Moving the agent selection instead makes the box
    // unusable for anything but a one-liner.
    await open({ initialPrompt: 'seeded', ideaId: 'i7' });
    const box = promptBox();
    box.focus();
    for (const key of ['ArrowDown', 'ArrowUp']) {
      const ev = new window.KeyboardEvent('keydown', {
        key,
        bubbles: true,
        cancelable: true,
      });
      act(() => {
        box.dispatchEvent(ev);
      });
      expect(ev.defaultPrevented).toBe(false);
    }
    // Outside the box they still move the selection.
    const ev = new window.KeyboardEvent('keydown', {
      key: 'ArrowDown',
      bubbles: true,
      cancelable: true,
    });
    act(() => {
      launcher().dispatchEvent(ev);
    });
    expect(ev.defaultPrevented).toBe(true);
  });

  it('warns before launching an agent that cannot receive the prompt', async () => {
    // Shell is the FIRST row, so it is the most likely accidental
    // pick — and the daemon will not deliver a prompt to it. Saying so
    // before the launch is the difference between "the idea is still
    // in your inbox" and "retype what you wrote".
    await open({ initialPrompt: 'Bug report: 1px off', ideaId: 'i7' });
    const warn = () => document.getElementById('launcher-prompt-warn');
    expect(warn()?.textContent).toContain('cannot take an opening prompt');
    expect(warn()?.textContent).toContain('Shell');

    // Moving to an agent that can take it clears the warning. The live
    // region itself STAYS mounted and only its text goes: a
    // role="status" inserted at the same moment as its content is
    // routinely missed by screen readers, which would leave exactly
    // the user it is for with no signal.
    act(() => {
      launcher().dispatchEvent(
        new window.KeyboardEvent('keydown', {
          key: 'ArrowDown',
          bubbles: true,
        }),
      );
    });
    expect(warn()).not.toBeNull();
    expect(warn()?.textContent).toBe('');
  });

  it('does not warn when there is no prompt to lose', async () => {
    // Two different reasons the warning can be absent, and only the
    // second one is this test's subject — asserting it with no prompt
    // box on screen at all would pass even if the warning were broken.
    const warn = () => document.getElementById('launcher-prompt-warn');
    await open();
    expect(promptBox()).toBeNull();
    // No prompt box at all, so not even the empty live region.
    expect(warn()).toBeNull();

    // Prompt box present, on an agent that CAN take it: still silent.
    // Silent means EMPTY, not absent — the region is mounted with the
    // box so an announcement has somewhere to land.
    await open({ initialPrompt: 'seeded', ideaId: 'i7' });
    act(() => {
      launcher().dispatchEvent(
        new window.KeyboardEvent('keydown', {
          key: 'ArrowDown',
          bubbles: true,
        }),
      );
    });
    expect(promptBox()).not.toBeNull();
    expect(warn()?.textContent).toBe('');

    // And emptying the box silences it even on an agent that cannot.
    await open({ initialPrompt: 'seeded', ideaId: 'i7' });
    expect(warn()?.textContent).toContain('cannot take an opening prompt');
    fireEvent.change(promptBox(), { target: { value: '   ' } });
    expect(warn()?.textContent).toBe('');
  });

  const orchestratorBox = () =>
    launcher().querySelector(
      '.launcher-orchestrator input',
    ) as HTMLInputElement;
  const worktreeBox = () =>
    launcher().querySelector(
      '.launcher-worktree input[type=checkbox]',
    ) as HTMLInputElement;
  const tab = (shift = false) => {
    act(() => {
      (document.activeElement ?? launcher()).dispatchEvent(
        new window.KeyboardEvent('keydown', {
          key: 'Tab',
          shiftKey: shift,
          bubbles: true,
        }),
      );
    });
  };

  it('cycles Tab through the popup\u2019s own fields without closing it', async () => {
    // Handing Tab to the browser was the obvious fix for "the textarea
    // is unreachable" and it was wrong: nothing traps focus here and
    // focusout closes the popup, so one Tab past the last field
    // dismissed the launcher and discarded the brief.
    //
    // The worktree toggle is ON, so the branch field is in the cycle —
    // the full search → prompt → toggle → branch → search rotation,
    // asserted by element and not merely by "focus is still somewhere
    // inside".
    await open({ initialPrompt: 'seeded', ideaId: 'i7', forceWorktree: true });
    expect(document.activeElement).toBe(searchBox());

    tab();
    expect(document.activeElement).toBe(promptBox());
    tab();
    expect(document.activeElement).toBe(worktreeBox());
    tab();
    expect(document.activeElement).toBe(branchBox());
    tab();
    expect(document.activeElement).toBe(orchestratorBox());
    tab();
    expect(document.activeElement).toBe(searchBox());
    // Never out of the popup, so it never closes.
    expect(launcher().classList.contains('hidden')).toBe(false);

    // And backwards, all the way round.
    tab(true);
    expect(document.activeElement).toBe(orchestratorBox());
    tab(true);
    expect(document.activeElement).toBe(branchBox());
    tab(true);
    expect(document.activeElement).toBe(worktreeBox());
  });

  it('drops the branch field from the cycle when the worktree toggle is off', async () => {
    // The reason the visibility test has to be this app's `.hidden`
    // convention rather than offsetParent: jsdom has no layout, so an
    // offsetParent rule collapses the field list and makes the test
    // above assert nothing. With the toggle off the branch box carries
    // `.hidden`, so the cycle is search → prompt → toggle → grant → search.
    await open({ initialPrompt: 'seeded', ideaId: 'i7' });
    expect(branchBox().classList.contains('hidden')).toBe(true);

    tab();
    expect(document.activeElement).toBe(promptBox());
    tab();
    expect(document.activeElement).toBe(worktreeBox());
    tab();
    expect(document.activeElement).toBe(orchestratorBox());
    tab();
    expect(document.activeElement).toBe(searchBox());
  });

  it('shows the keys that act on the prompt box', async () => {
    // AGENTS.md › Key Discoverability — Enter launching from inside an
    // edit box is surprising without the hint.
    await open({ initialPrompt: 'seeded', ideaId: 'i7' });
    const label = document.querySelector('.launcher-prompt__hint');
    expect(label?.textContent).toContain('⇧enter');
    expect(label?.textContent).toContain('newline');
  });

  it('takes digits in the prompt as text, not as row shortcuts', async () => {
    await open({ initialPrompt: 'seeded', ideaId: 'i7' });
    const box = promptBox();
    box.focus();
    act(() => {
      box.dispatchEvent(
        new window.KeyboardEvent('keydown', { key: '2', bubbles: true }),
      );
    });
    expect(createSession).not.toHaveBeenCalled();
  });

  it('shows no prompt box for an ordinary opening', async () => {
    await open();
    expect(document.getElementById('launcher-prompt')).toBeNull();
  });

  it('keeps a locked project even when another one is active', async () => {
    // An idea belongs to a project. Without the lock, openLauncher's
    // `|| activeProjectId()` fallback would start it in whichever
    // project happened to be focused.
    await open({ projectId: 'p2', lockProject: true });
    press('Enter');
    expect(sent().project).toBe('p2');
  });

  it('trims whitespace and sends empty for a blank name', async () => {
    await open({ forceWorktree: true });
    typeBranch('   ');
    press('Enter');
    expect(sent().branch).toBe('');
  });

  // A branch typed for one session must not silently become the next
  // session's branch — that would collide or reuse the wrong worktree.
  it('does not leak into the next launcher opening', async () => {
    await open({ forceWorktree: true });
    typeBranch('first-only');
    act(() => closeLauncher());
    await open({ forceWorktree: true });
    expect(branchBox().value).toBe('');
    press('Enter');
    expect(sent().branch).toBe('');
  });

  it('is cleared when the worktree toggle goes off', async () => {
    await open({ forceWorktree: true });
    typeBranch('discard-me');
    toggleWorktree(false);
    press('Enter');
    expect(sent().useWorktree).toBe(false);
    expect(sent().branch).toBe('');
  });

  // The IsGitRepo probe only runs for a project with a cwd, so this
  // case has to seed one — the rest of the suite never needs project
  // state and deliberately leaves it empty.
  it('disappears along with the toggle on a non-git project', async () => {
    isGitRepo.mockResolvedValueOnce(false);
    state.projects = [{ id: 'p1', name: 'p', cwd: '/not-a-repo' }];
    try {
      await open({ forceWorktree: true });
      await act(async () => {
        await flushMicrotasks();
      });
      expect(branchBox().classList.contains('hidden')).toBe(true);
      expect(wtBox().checked).toBe(false);
    } finally {
      state.projects = [];
    }
  });
});

describe('launcher resume-in-worktree mode', () => {
  it('offers neither the worktree toggle nor a branch field', async () => {
    await openWith(() =>
      openLauncher('p1', { worktreePath: '/repo/.worktrees/resume' }),
    );
    await settleAgents();
    expect(launcher().querySelector('.launcher-worktree')).toBeNull();
    expect(launcher().querySelector('.launcher-branch')).toBeNull();
  });

  it('passes the worktree path and never asks for a new worktree', async () => {
    // Even asked for one, resume mode must still not create a worktree.
    await openWith(() =>
      openLauncher('p1', {
        worktreePath: '/repo/.worktrees/resume',
        forceWorktree: true,
      }),
    );
    await settleAgents();
    press('Enter');
    expect(sent().useWorktree).toBe(false);
    expect(sent().worktreePath).toBe('/repo/.worktrees/resume');
  });

  it('does not leak the path into the next regular opening', async () => {
    await openWith(() =>
      openLauncher('p1', { worktreePath: '/repo/.worktrees/resume' }),
    );
    await settleAgents();
    act(() => closeLauncher());
    await open();
    press('Enter');
    expect(sent().worktreePath).toBe('');
  });
});

describe('launcher stale-response handling', () => {
  it('ignores a ListAgents resolve from a superseded open', async () => {
    // Reopening while the first request is in flight. Both resolve; the
    // stale one must not touch the DOM the second open now owns. The
    // `hidden` guard alone can't catch this — the launcher is visible
    // again by the time the first response lands.
    await openWith(() => openLauncher('p1'));
    const resolveFirst = resolveAgents;
    const first = agentsPromise;
    await openWith(() => openLauncher('p1'));
    const resolveSecond = resolveAgents;
    const second = agentsPromise;

    await act(async () => {
      resolveFirst(AGENTS);
      await first;
      await Promise.resolve();
    });
    await act(async () => {
      resolveSecond(AGENTS);
      await second;
      await Promise.resolve();
    });

    expect(launcher().querySelectorAll('.launcher-worktree')).toHaveLength(1);
    expect(launcher().querySelectorAll('.launcher-branch')).toHaveLength(1);
    expect(Array.from(launcher().children).map((c) => c.className)).toEqual([
      'launcher-search',
      'launcher-worktree',
      'launcher-branch hidden',
      'launcher-orchestrator',
      'launcher-list',
    ]);
    expect(names()).toEqual(['Shell', 'Claude', 'Codex CLI']);
  });

  it('does not close a reopened launcher when a superseded request rejects', async () => {
    listAgents.mockImplementationOnce(() => Promise.reject(new Error('boom')));
    await openWith(() => openLauncher('p1'));
    await openWith(() => openLauncher('p1'));
    await act(async () => {
      resolveAgents(AGENTS);
      await agentsPromise;
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(launcher().classList.contains('hidden')).toBe(false);
    expect(names()).toEqual(['Shell', 'Claude', 'Codex CLI']);
  });
});

// Both close paths moved from initLauncher() into the island's effects
// in Phase 3, and they are load-bearing in opposite directions: keyboard.ts
// bails out for the whole window while #launcher is visible, so a launcher
// left open with focus elsewhere has nobody listening for Escape — while a
// close that fires on the very click that OPENED it makes the popup
// unopenable from the sidebar at all.
describe('launcher outside interaction', () => {
  it('closes on a click outside itself', async () => {
    await open();
    act(() => {
      document.body.dispatchEvent(new MouseEvent('click', { bubbles: true }));
    });
    expect(launcher().classList.contains('hidden')).toBe(true);
  });

  it('stays open for a click on the project actions that opened it', async () => {
    const actions = document.createElement('div');
    actions.className = 'hv-project-card__actions';
    document.getElementById('app')?.appendChild(actions);
    try {
      await open();
      act(() => {
        actions.dispatchEvent(new MouseEvent('click', { bubbles: true }));
      });
      expect(launcher().classList.contains('hidden')).toBe(false);
    } finally {
      actions.remove();
    }
  });

  it('stays open for a click on an opener that opts in with data-opens-launcher', async () => {
    const opener = document.createElement('button');
    opener.setAttribute('data-opens-launcher', '');
    document.getElementById('app')?.appendChild(opener);
    try {
      await open();
      act(() => {
        opener.dispatchEvent(new MouseEvent('click', { bubbles: true }));
      });
      expect(launcher().classList.contains('hidden')).toBe(false);
    } finally {
      opener.remove();
    }
  });

  it('closes when focus leaves it for something else', async () => {
    const outside = document.createElement('button');
    document.getElementById('app')?.appendChild(outside);
    try {
      await open();
      act(() => {
        searchBox().dispatchEvent(
          new FocusEvent('focusout', {
            bubbles: true,
            relatedTarget: outside,
          }),
        );
      });
      expect(launcher().classList.contains('hidden')).toBe(true);
    } finally {
      outside.remove();
    }
  });

  // relatedTarget null means focus went nowhere — that is closeLauncher's
  // own blur, so it must not recurse.
  it('ignores a focusout that goes nowhere', async () => {
    await open();
    act(() => {
      searchBox().dispatchEvent(
        new FocusEvent('focusout', { bubbles: true, relatedTarget: null }),
      );
    });
    expect(launcher().classList.contains('hidden')).toBe(false);
  });
});

describe('launcher teardown', () => {
  it('does not throw when closed before it was ever opened', () => {
    expect(() => closeLauncher()).not.toThrow();
  });

  it('does not throw when ListAgents rejects', async () => {
    listAgents.mockImplementationOnce(() => Promise.reject(new Error('boom')));
    await openWith(() => openLauncher('p1'));
    await act(async () => {
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(launcher().classList.contains('hidden')).toBe(true);
  });
});

// Spec 496: Terminal or ACP, offered when some agent can run as ACP.
describe('launcher session kind', () => {
  const ACP_AGENTS = [
    { ...AGENTS[0] },
    { ...AGENTS[1], acp: true, acpAvailable: true },
    {
      ...AGENTS[2],
      acp: true,
      acpAvailable: false,
      acpReason: 'Node.js (npx) was not found on your login PATH',
    },
    {
      ...AGENTS[1],
      id: 'gemini',
      name: 'Gemini',
      acp: true,
      acpAvailable: true,
      acpExperimental: true,
    },
  ] as main.AgentInfo[];
  async function openACP(opts?: Parameters<typeof open>[0]) {
    const { projectId, ...rest } = opts ?? {};
    await openWith(() => openLauncher(projectId ?? 'p1', rest));
    await settleAgents(ACP_AGENTS);
  }
  const radio = (k: string) =>
    launcher().querySelector(
      `.launcher-kind input[value="${k}"]`,
    ) as HTMLInputElement;
  const row = (name: string) =>
    rows().find((r) => r.querySelector('.agent-name')?.textContent === name);

  it('is not offered when no agent can run as ACP', async () => {
    await open();
    expect(launcher().querySelector('.launcher-kind')).toBeNull();
    press('2');
    expect(sent().kind).toBe('');
  });

  it('defaults to Terminal on every opening', async () => {
    await openACP();
    expect(radio('pty').checked).toBe(true);
    fireEvent.click(radio('acp'));
    expect(radio('acp').checked).toBe(true);
    act(() => closeLauncher());
    await openACP();
    expect(radio('pty').checked).toBe(true);
  });

  // Spec explicit-folder-trust: Codex's adapter runs a folder's config
  // whatever Hive says, so an untrusted project asks first.
  describe('untrusted folder', () => {
    const CODEX_ACP = [
      { ...AGENTS[0] },
      { ...AGENTS[1], acp: true, acpAvailable: true },
      { ...AGENTS[2], acp: true, acpAvailable: true },
    ] as main.AgentInfo[];
    async function openUntrusted(trusted: boolean) {
      appStore.setState({
        projects: [
          {
            id: 'p1',
            name: 'Repo',
            color: '',
            cwd: '/r',
            order: 0,
            folder_trusted: trusted,
          },
        ] as ProjectInfo[],
      });
      await openWith(() => openLauncher('p1'));
      await settleAgents(CODEX_ACP);
      fireEvent.click(radio('acp'));
    }
    const dialog = () => appStore.getState().choiceDialog?.spec;

    it('asks before Codex starts, Enter-default Start anyway, and sends the confirmation', async () => {
      await openUntrusted(false);
      fireEvent.click(row('Codex CLI') as HTMLElement);
      expect(createSession).not.toHaveBeenCalled();
      expect(dialog()?.defaultValue).toBe('start');
      expect(dialog()?.choices.map((c) => c.value)).toEqual([
        'cancel',
        'start',
      ]);
      await act(async () => resolveChoiceDialog('start'));
      expect(sent().allowUntrustedConfig).toBe(true);
      expect(sent().kind).toBe('acp');
    });

    it('starts nothing when cancelled', async () => {
      await openUntrusted(false);
      fireEvent.click(row('Codex CLI') as HTMLElement);
      await act(async () => resolveChoiceDialog('cancel'));
      expect(createSession).not.toHaveBeenCalled();
    });

    it('does not ask in a trusted project, or for Claude', async () => {
      await openUntrusted(true);
      fireEvent.click(row('Codex CLI') as HTMLElement);
      expect(dialog()).toBeUndefined();
      expect(sent().allowUntrustedConfig).toBe(false);

      createSession.mockClear();
      await openUntrusted(false);
      fireEvent.click(row('Claude') as HTMLElement);
      expect(dialog()).toBeUndefined();
      expect(sent().allowUntrustedConfig).toBe(false);
      // Claude in an untrusted folder: told once, by banner.
      expect(appStore.getState().banners['folder-trust'].visible).toBe(true);
    });
  });

  it('launches kind acp for an agent that can run it', async () => {
    await openACP();
    fireEvent.click(radio('acp'));
    fireEvent.click(row('Claude') as HTMLElement);
    expect(sent().kind).toBe('acp');
    expect(sent().agent).toBe('claude');
  });

  it('disables a row that cannot run as ACP, with the reason, and stays open', async () => {
    await openACP();
    expect(row('Codex CLI')?.getAttribute('data-available')).toBeNull();
    fireEvent.click(radio('acp'));
    const codex = row('Codex CLI') as HTMLElement;
    expect(codex.getAttribute('data-available')).toBe('false');
    expect(codex.querySelector('.install-tag')?.textContent).toContain('npx');
    expect(row('Shell')?.querySelector('.install-tag')?.textContent).toBe(
      'No ACP support',
    );
    fireEvent.click(codex);
    expect(createSession).not.toHaveBeenCalled();
    expect(launcher().classList.contains('hidden')).toBe(false);
  });

  it('labels an unprobed adapter experimental, only in ACP mode', async () => {
    await openACP();
    expect(row('Gemini')?.querySelector('.experimental-tag')).toBeNull();
    fireEvent.click(radio('acp'));
    expect(row('Gemini')?.querySelector('.experimental-tag')?.textContent).toBe(
      'experimental',
    );
  });

  it('is reached by Tab, at its checked radio, and Tab no longer moves the selection', async () => {
    await openACP();
    const sel = selectedName();
    const tabKey = (shift = false) =>
      act(() => {
        (document.activeElement ?? launcher()).dispatchEvent(
          new window.KeyboardEvent('keydown', {
            key: 'Tab',
            shiftKey: shift,
            bubbles: true,
          }),
        );
      });
    const wt = launcher().querySelector(
      '.launcher-worktree input',
    ) as HTMLInputElement;
    tabKey();
    expect(document.activeElement).toBe(wt);
    tabKey();
    expect(document.activeElement).toBe(
      launcher().querySelector('.launcher-orchestrator input'),
    );
    tabKey();
    expect(document.activeElement).toBe(radio('pty'));
    fireEvent.click(radio('acp'));
    tabKey();
    expect(document.activeElement).toBe(searchBox());
    tabKey(true);
    expect(document.activeElement).toBe(radio('acp'));
    expect(selectedName()).toBe(sel);
    expect(launcher().classList.contains('hidden')).toBe(false);
  });

  it('leaves the arrows to the radio group once Tab has reached it', async () => {
    await openACP();
    const sel = selectedName();
    radio('pty').focus();
    let delivered = true;
    act(() => {
      delivered = radio('pty').dispatchEvent(
        new window.KeyboardEvent('keydown', {
          key: 'ArrowDown',
          bubbles: true,
          cancelable: true,
        }),
      );
    });
    expect(delivered).toBe(true); // not consumed: the browser moves the radio
    expect(selectedName()).toBe(sel);
  });

  it('is not offered for an opening with a prompt', async () => {
    await openACP({ initialPrompt: 'do the thing' });
    expect(launcher().querySelector('.launcher-kind')).toBeNull();
  });
});

describe('launcher orchestrator grant (spec 389)', () => {
  const box = () =>
    launcher().querySelector(
      '.launcher-orchestrator input[type="checkbox"]',
    ) as HTMLInputElement;

  it('is off by default and sent as false', async () => {
    await open();
    expect(box().checked).toBe(false);
    press('Enter');
    expect(sent().orchestrator).toBe(false);
  });

  it('is sent as true once ticked', async () => {
    await open();
    fireEvent.click(box());
    press('Enter');
    expect(sent().orchestrator).toBe(true);
  });

  it('is not remembered across openings', async () => {
    await open();
    fireEvent.click(box());
    act(() => closeLauncher());
    await open();
    expect(box().checked).toBe(false);
  });

  it('is not offered when duplicating a session', async () => {
    await open({
      duplicateFrom: { id: 's1', name: 'api' } as SessionInfo,
      duplicateCwd: '/tmp',
    });
    expect(launcher().querySelector('.launcher-orchestrator')).toBeNull();
    expect(launcher().querySelector('#launcher-orchestrator-hint')).toBeNull();
  });

  // SECURITY.md › Trust model: the grant is not a boundary, and the
  // checkbox says so where it is ticked.
  it('says the grant only limits agents that use Hive messaging', async () => {
    await open();
    const hint = launcher().querySelector('#launcher-orchestrator-hint');
    expect(hint?.textContent).toBe(ORCHESTRATOR_GRANT_HINT);
    expect(box().getAttribute('aria-describedby')).toBe(
      'launcher-orchestrator-hint',
    );
    expect(
      document.getElementById(box().getAttribute('aria-labelledby') ?? '')
        ?.textContent,
    ).toBe('May direct other sessions');
  });
});
