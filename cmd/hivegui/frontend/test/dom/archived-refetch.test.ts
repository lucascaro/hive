// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

// @vitest-environment jsdom
//
// Spec 608: the daemon answers archived:list only to the window that
// asked, so every window keeps its sidebar Archived section current by
// asking again. This drives the REAL handlers wireDaemonEvents registers
// and pins which events ask: a session-list snapshot (boot, reconnect),
// a session leaving (archived, maybe from another window), a session
// arriving (unarchived, maybe from another window), and opening the
// section. A plain update does not.
import { describe, it, expect, vi, beforeAll, beforeEach } from 'vitest';

const handlers = new Map<string, (...a: unknown[]) => void>();
const flashStatus = vi.fn();

vi.mock('../../src/app/dom.js', async (orig) => ({
  ...(await orig<typeof import('../../src/app/dom.js')>()),
  flashStatus: (...a: unknown[]) => flashStatus(...a),
}));

vi.mock('../../src/bridge.js', () => {
  const fn = () => vi.fn(() => Promise.resolve());
  return {
    ConnectControl: fn(),
    OpenSession: fn(),
    CloseAttach: fn(),
    WriteStdin: fn(),
    ResizeSession: fn(),
    RequestScrollbackReplay: fn(),
    CreateSession: fn(),
    DuplicateSession: fn(),
    KillSession: fn(),
    KillSessionAndWorktree: fn(),
    SetSessionAttention: fn(),
    RestartSession: fn(),
    RestoreSession: fn(),
    ListClosedSessions: fn(),
    ArchiveSession: fn(),
    ListArchivedSessions: fn(),
    UnarchiveSession: fn(),
    DeleteArchivedSession: fn(),
    UpdateSession: fn(),
    ListAgents: fn(),
    ListCustomAgents: fn(),
    SaveCustomAgents: fn(),
    CreateProject: fn(),
    KillProject: fn(),
    UpdateProject: fn(),
    ListIdeas: fn(),
    AddIdea: fn(),
    UpdateIdea: fn(),
    RemoveIdea: fn(),
    ListPlugins: fn(),
    InstallPlugin: fn(),
    SetPluginEnabled: fn(),
    RemovePlugin: fn(),
    SendPluginMessage: fn(),
    ListWorktrees: fn(),
    RemoveWorktree: fn(),
    CreateWorktree: fn(),
    RenameWorktree: fn(),
    DeleteBranch: fn(),
    LaunchDir: fn(),
    StateDirID: fn(),
    PickDirectory: fn(),
    OpenNewWindow: fn(),
    CloseWindow: fn(),
    IsGitRepo: fn(),
    OpenURL: fn(),
    OpenTerminalAt: fn(),
    Notify: fn(),
    Confirm: fn(),
    RestartDaemon: fn(),
    ReloadGUI: fn(),
    RequestReloadAllGUIs: fn(),
    CheckForUpdate: fn(),
    UpdateStatus: fn(),
    StartUpdate: fn(),
    ApplyUpdateAndRestart: fn(),
    GetUpdateSettings: fn(),
    SaveUpdateSettings: fn(),
    SourceRepoStatusFor: fn(),
    SetClipboardText: fn(),
    LogFrontend: fn(),
    SetDebugTrace: fn(),
    MenuBarLoginItemStatus: fn(),
    SetMenuBarLoginItem: fn(),
    EventsOn: (name: string, handler: (...a: unknown[]) => void) => {
      handlers.set(name, handler);
    },
    WindowSetTitle: vi.fn(),
    ReadClipboard: fn(),
  };
});

type Store = typeof import('../../src/store/store.js');
let store: Store;
let bridge: typeof import('../../src/bridge.js');
let archive: typeof import('../../src/app/archive.js');

beforeAll(async () => {
  // dom.ts dereferences these at import time.
  document.body.innerHTML =
    '<div id="terms"></div><ul id="projects"></ul><div id="status"><span id="status-text"></span><span id="status-hint"></span></div>';
  const events = await import('../../src/app/events.js');
  store = await import('../../src/store/store.js');
  bridge = await import('../../src/bridge.js');
  archive = await import('../../src/app/archive.js');
  events.wireDaemonEvents({
    switchTo: () => {},
    renderAll: () => {},
    setFocusedTile: () => {},
    refocusActiveTerm: () => {},
    isDaemonRestarting: () => false,
    checkForUpdates: () => {},
    enforceViewFloor: () => {},
  } as unknown as Parameters<typeof events.wireDaemonEvents>[0]);
});

const listCalls = () =>
  (bridge.ListArchivedSessions as unknown as { mock: { calls: unknown[] } })
    .mock.calls.length;

beforeEach(() => {
  localStorage.clear();
  store.resetStore();
  vi.mocked(bridge.ListArchivedSessions).mockClear();
  flashStatus.mockClear();
});

const deliver = (name: string, payload: unknown) => {
  const h = handlers.get(name);
  if (!h) throw new Error(`no handler registered for ${name}`);
  h(JSON.stringify(payload));
};

const SESSION = { id: 's1', name: 'one', project_id: 'p1' };

describe('archived list refetch (spec 608)', () => {
  it('a session-list snapshot asks for the archived list', () => {
    deliver('session:list', { sessions: [SESSION] });
    expect(listCalls()).toBe(1);
  });

  it('a removed session asks for the archived list', () => {
    deliver('session:list', { sessions: [SESSION] });
    vi.mocked(bridge.ListArchivedSessions).mockClear();
    deliver('session:event', { kind: 'removed', session: SESSION });
    expect(listCalls()).toBe(1);
  });

  it('an added session asks for the archived list', () => {
    // An unarchive in another window reaches this one only as `added`:
    // session:restored and archived:list go to the asking window alone.
    deliver('session:event', { kind: 'added', session: SESSION });
    expect(listCalls()).toBe(1);
  });

  it('session:restored alone does not (the asker already got the list)', () => {
    deliver('session:restored', { session_id: 's1' });
    expect(listCalls()).toBe(0);
  });

  it('an updated session does not', () => {
    deliver('session:list', { sessions: [SESSION] });
    vi.mocked(bridge.ListArchivedSessions).mockClear();
    deliver('session:event', {
      kind: 'updated',
      session: { ...SESSION, name: 'renamed' },
    });
    expect(listCalls()).toBe(0);
  });

  it('opening the section asks; closing it does not', () => {
    archive.toggleShowArchived();
    expect(store.appStore.getState().showArchived).toBe(true);
    expect(listCalls()).toBe(1);
    archive.toggleShowArchived();
    expect(store.appStore.getState().showArchived).toBe(false);
    expect(listCalls()).toBe(1);
  });

  it('opening with nothing archived says so; closing says nothing', () => {
    archive.toggleShowArchived();
    expect(flashStatus).toHaveBeenCalledWith('No archived sessions');
    flashStatus.mockClear();
    archive.toggleShowArchived();
    expect(flashStatus).not.toHaveBeenCalled();
  });

  it('the open state survives a reload of the store', () => {
    archive.toggleShowArchived();
    expect(localStorage.getItem('hive.showArchived')).toBe('1');
    store.resetStore();
    expect(store.appStore.getState().showArchived).toBe(true);
    archive.toggleShowArchived();
    store.resetStore();
    expect(store.appStore.getState().showArchived).toBe(false);
  });
});
