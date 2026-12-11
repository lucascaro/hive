// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

// In-browser fake of the Wails bridge. Replaces the generated
// wailsjs/go/main/App + wailsjs/runtime/runtime modules so the
// frontend boots in plain Vite dev (and Playwright) without the
// native Wails runtime. Drives the UI through a tiny scripted
// daemon-state machine that Playwright can poke via window.__hive.

import { hiveStateView as appState } from '../../src/store/store.js';
import type { ProjectInfo, SessionInfo } from '../../src/app/state.js';
// Type-only, so it is erased before Vite ever sees it — the whole point of
// this module is to stand in for wailsjs at runtime. Using the generated
// shapes (invariant 3) is what makes the mock drift-detectable.
import type { main } from '../../wailsjs/go/models';
import {
  type MockEvent,
  type MockWorkflowsSpec,
  WorkflowsEngine,
} from './workflows-engine.js';

type AgentInfo = main.AgentInfo;
type CustomAgent = main.CustomAgent;

// The wire shapes the daemon really sends carry a `created` stamp that no
// app module reads, so it is not on SessionInfo/ProjectInfo. Intersect
// rather than widen the source interfaces — the mock is the one that has
// to match the app, not the other way round.
// Exported for hive-global.d.ts, which types window.__hive.state off them.
// `continued` is mock-only: it records whether the session asked the
// agent to resume its previous conversation, which the real daemon
// expresses as an argv choice the browser cannot see.
export type MockSession = SessionInfo & {
  created: string;
  continued?: boolean;
  // Which idea an offered opening prompt belongs to, so RESOLVE_PROMPT
  // can link it on paste. Daemon-side this is Entry.ideaID, which is
  // in-memory and never on the wire.
  pending_idea?: string;
};
export type MockProject = ProjectInfo & { created: string };

type Handler = (...args: unknown[]) => void;

const listeners = new Map<string, Handler[]>(); // event name -> [handler, ...]

function emit(name: string, ...args: unknown[]) {
  const arr = listeners.get(name) || [];
  for (const fn of arr) {
    try {
      fn(...args);
    } catch (_e) {
      /* swallow per Wails */
    }
  }
}

// --- runtime ---

export function EventsOn(name: string, handler: Handler) {
  const arr = listeners.get(name);
  if (arr) arr.push(handler);
  else listeners.set(name, [handler]);
  // Re-look-up rather than closing over `arr` — EventsOff replaces the
  // array, and the JS original unsubscribed against whatever is current.
  return () => {
    const cur = listeners.get(name) || [];
    const i = cur.indexOf(handler);
    if (i >= 0) cur.splice(i, 1);
  };
}

export function EventsOff(name: string) {
  listeners.delete(name);
}
export function WindowSetTitle(t: string) {
  document.title = t;
}

// Clipboard bindings. main.ts imports ReadClipboard and
// SetClipboardText (App), both aliased here. The mock keeps an in-memory
// clipboard so copy/paste paths don't throw at module load.
let clipboard = '';
export async function ReadClipboard() {
  maybeFail('ReadClipboard');
  return { text: clipboard, image: false };
}
export async function SetClipboardText(text: unknown) {
  maybeFail('SetClipboardText');
  clipboard = String(text ?? '');
}

// --- failure injection ---
//
// window.__hive.failNext(method, message) arms a one-shot rejection for
// the named binding, so E2E can assert that a failed daemon call
// surfaces user-visible feedback instead of being silently swallowed.
const failures = new Map<string, string>(); // method name -> error message
function maybeFail(method: string) {
  const msg = failures.get(method);
  if (msg !== undefined) {
    failures.delete(method);
    throw new Error(msg);
  }
}

// window.__hive.phaseHold(ms) stretches the session lifecycle phases
// the daemon walks (create: starting -> worktree -> ready; kill:
// closing -> removed) so E2E can observe the loading panel and the
// closing state. Zero (the default) still goes through the same
// phases, one task apart, so every spec exercises the real ordering.
let phaseHoldMs = 0;
function afterPhaseHold(fn: () => void) {
  setTimeout(fn, phaseHoldMs);
}

// window.__hive.delayNext(method, ms) arms a one-shot delay for the
// named binding, so E2E can observe in-flight UI (loading rows,
// spinners) that a microtask-fast mock would otherwise skip past.
const delays = new Map<string, number>(); // method name -> ms
async function maybeDelay(method: string) {
  const ms = delays.get(method);
  if (ms !== undefined) {
    delays.delete(method);
    await new Promise((resolve) => setTimeout(resolve, ms));
  }
}

// --- App bindings ---

// MockWorktree mirrors wire.WorktreeInfo (snake_case on the wire).
export type MockWorktree = {
  path: string;
  branch?: string;
  detached?: boolean;
  is_main?: boolean;
  uncommitted?: boolean;
  unpushed?: number;
  unknown?: boolean;
  merged?: boolean;
  upstream?: string;
  session_ids?: string[];
  commit_time?: string;
  edit_time?: string;
};
export type MockBranch = {
  name: string;
  upstream?: string;
  ahead?: number;
  merged?: boolean;
  commit_time?: string;
};

/** One captured idea, mirroring wire.IdeaInfo (snake_case). */
export type MockIdea = {
  id: string;
  project_id: string;
  kind: string;
  text: string;
  status: string;
  created: string;
  updated: string;
  source_session_id?: string;
  session_id?: string;
};

/** One closed session the mock can still reopen. */
export type MockClosed = {
  session: MockSession;
  closedAt: string;
  degraded: Record<string, boolean>;
};

/** One archived session the mock keeps — the stand-in for
 * <stateDir>/archived/. */
export type MockArchived = {
  session: MockSession;
  archivedAt: string;
  projectName: string;
  degraded: Record<string, boolean>;
};

const state: {
  projects: MockProject[];
  sessions: MockSession[];
  worktrees: MockWorktree[];
  orphanBranches: MockBranch[];
  // Branch names the GUI asked to delete on the remote.
  deletedRemotes: string[];
  // Tombstones left by closes, oldest last — the mock's stand-in for
  // <stateDir>/closed/. `degraded` is what the daemon would report on
  // SESSION_RESTORED for this particular close.
  closed: MockClosed[];
  archived: MockArchived[];
  ideas: MockIdea[];
} = {
  projects: [
    {
      id: 'p1',
      name: 'default',
      color: '#888',
      cwd: '',
      order: 0,
      created: new Date().toISOString(),
    },
  ],
  sessions: [
    {
      id: 's1',
      name: 'main',
      color: '#abc',
      order: 0,
      created: new Date().toISOString(),
      alive: true,
      agent: '',
      project_id: 'p1',
      worktree_path: '',
      worktree_branch: '',
      last_error: '',
    },
  ],
  // Seeded empty: specs that need worktrees push them via
  // window.__hive.seedWorktrees so each spec owns its own fixture.
  worktrees: [],
  orphanBranches: [],
  deletedRemotes: [],
  closed: [],
  archived: [],
  // Seeded empty, like worktrees: a spec that needs ideas files them
  // through the UI or seeds them with window.__hive.seedIdeas.
  ideas: [],
};

function broadcast() {
  emit('project:list', JSON.stringify({ projects: state.projects }));
  emit('session:list', JSON.stringify({ sessions: state.sessions }));
  emit('dictation:settings', JSON.stringify(dictation));
}

// The daemon's copy of the dictation HUD settings (specs 553, 573):
// ⌃⌥Space and Handy auto-start off until SetGlobalHotkey or
// SetHandyAutoStart changes them, broadcast like DICTATION.
let dictation = {
  hotkey: { key_code: 49, modifiers: 0x1800, enabled: true },
  handy_auto_start: false,
};

// Wails control bindings — frontend imports these from
// ../wailsjs/go/main/App.
// ?slowConnect=<ms> stalls the handshake, standing in for a daemon
// that is slow to come up on a cold machine — the only way to see the
// boot overlay in a browser, since the mock otherwise connects in the
// same tick as the first paint.
function slowConnectMs(): number {
  if (typeof window === 'undefined') return 0;
  const raw = new URLSearchParams(window.location.search).get('slowConnect');
  const ms = raw ? Number(raw) : 0;
  return Number.isFinite(ms) && ms > 0 ? ms : 0;
}

// ?failConnect=<n> rejects the first n handshakes, standing in for a
// daemon that will not start at all — the boot path is supposed to
// give up after a bounded number of tries and offer a Retry.
let failsLeft = (() => {
  if (typeof window === 'undefined') return 0;
  const raw = new URLSearchParams(window.location.search).get('failConnect');
  const n = raw ? Number(raw) : 0;
  return Number.isFinite(n) && n > 0 ? n : 0;
})();

export async function ConnectControl() {
  if (failsLeft > 0) {
    failsLeft -= 1;
    throw new Error('hived did not come up');
  }
  const wait = slowConnectMs();
  if (wait) await new Promise((r) => setTimeout(r, wait));
  setTimeout(broadcast, 0);
  return '';
}
export async function OpenSession(id: string) {
  // The real daemon replays the session's scrollback on every attach
  // and brackets it with these events. The GUI uses replay_done as the
  // cue to drop the loading panel, so a mock that never replays would
  // leave every tile spinning until the fallback timer.
  queueMicrotask(() => {
    emit('pty:event', id, JSON.stringify({ kind: 'scrollback_replay_begin' }));
    emit('pty:event', id, JSON.stringify({ kind: 'scrollback_replay_done' }));
  });
  return id;
}
export async function CloseAttach(_id: string) {
  return '';
}
// Populated by WriteStdin so E2E can assert input routing.
const stdinLog: { id: string; b64: string; text: string }[] = [];
export async function WriteStdin(id: string, b64: string) {
  let text = '';
  try {
    // atob() returns a Latin-1 "binary string" — feed each char's
    // code unit into a Uint8Array, then decode as UTF-8 so non-ASCII
    // input round-trips correctly in E2E assertions. This module only
    // ever loads in a browser (Vite substitution), so atob/TextDecoder
    // are always there; the old Buffer fallback was dead.
    const bin = atob(b64);
    const bytes = new Uint8Array(bin.length);
    for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);
    text = new TextDecoder('utf-8').decode(bytes);
  } catch {
    /* ignore decode errors — test hook only */
  }
  stdinLog.push({ id, b64, text });
  return '';
}
export async function ResizeSession(_id: string, _cols: number, _rows: number) {
  return '';
}
// Populated by RequestScrollbackReplay so E2E can detect spurious replays
// after layout reflows.
const replayLog: { id: string; t: number }[] = [];
export async function RequestScrollbackReplay(id: string) {
  replayLog.push({ id, t: Date.now() });
  return '';
}
let nextSessionSeq = 0;
let nextProjectSeq = 0;
// state.sessions IS the order, mirroring the daemon's single global
// r.order list; renumber rewrites each session's .order to its index,
// the same invariant registry.reindexLocked keeps.
function renumber() {
  state.sessions.forEach((s, i) => {
    s.order = i;
  });
}
function renumberProjects() {
  state.projects.forEach((p, i) => {
    p.order = i;
  });
}
// emitUpdatedExcept mirrors the daemon's post-reorder fan-out: every
// session whose .order shifted is broadcast so clients don't keep stale
// values.
function emitUpdatedExcept(skipId: string) {
  for (const other of state.sessions) {
    if (other.id === skipId) continue;
    emit('session:event', JSON.stringify({ kind: 'updated', session: other }));
  }
}
// One options struct, matching the real Wails binding
// (main.CreateSessionOpts). Every field optional here: the mock is
// called from this file's own helpers too, and spelling out thirteen
// fields at each of them would bury what each one is actually testing.
export interface MockCreateSessionOpts {
  agent: string;
  project: string;
  name: string;
  color: string;
  cols: number;
  rows: number;
  useWorktree: boolean;
  insertAfter: string;
  branch: string;
  worktreePath: string;
  continueConversation: boolean;
  initialPrompt: string;
  ideaId: string;
  kind: string;
  orchestrator: boolean;
  allowUntrustedConfig: boolean;
  reqId: number;
}
export async function CreateSession(o: Partial<MockCreateSessionOpts> = {}) {
  maybeFail('CreateSession');
  bridgeCalls.push({ method: 'CreateSession', args: [o] });
  const agentID = o.agent ?? '';
  const projectID = o.project ?? '';
  const name = o.name ?? '';
  const color = o.color ?? '';
  const insertAfter = o.insertAfter;
  const branch = o.branch;
  const worktreePath = o.worktreePath;
  const continueConversation = o.continueConversation;
  const _useWorktree = o.useWorktree;
  // Monotonic, NOT derived from the current length: after a kill the
  // length rewinds and a length-based id collides with a session that
  // is still alive, which silently drops the new row from the sidebar.
  nextSessionSeq += 1;
  const id = `mock-${nextSessionSeq}`;
  const pid = projectID || 'p1';
  const s: MockSession = {
    id,
    name: name || `s${state.sessions.length + 1}`,
    color: color || '#0af',
    order: state.sessions.length,
    created: new Date().toISOString(),
    alive: false,
    phase: 'starting',
    agent: agentID || '',
    project_id: pid,
    worktree_path: '',
    worktree_branch: '',
    last_error: '',
  };
  if (o.orchestrator) s.orchestrator = true;
  if (o.kind === 'acp') {
    s.kind = 'acp';
    // Daemon-fed and exact on the acp tier (wire.StateSourceACP).
    s.state_source = 'acp';
    acpById.set(id, { epoch: 1, items: [], nextId: 0, permission: null });
  }
  // Splice after the anchor only when it exists AND shares the new
  // session's project — exactly registry.insertEntry's guard.
  const anchorIdx = insertAfter
    ? state.sessions.findIndex(
        (x) => x.id === insertAfter && x.project_id === pid,
      )
    : -1;
  const pos = anchorIdx >= 0 ? anchorIdx + 1 : state.sessions.length;
  state.sessions.splice(pos, 0, s);
  renumber();
  if (pos !== state.sessions.length - 1) emitUpdatedExcept(id);
  // The daemon announces the entry before the worktree and PTY exist
  // (wire.PhaseStarting) and only later reports it ready. Mirror that
  // ordering: the GUI gates its attach on it.
  emit('session:event', JSON.stringify({ kind: 'added', session: s }));
  // Killed mid-create: gone, or inside KillSession's closing hold. The
  // daemon never takes a closing entry back to ready (Kill deletes it
  // right after announcing closing, and the create tail discards a
  // deleted entry), so a create step landing in the hold stands down.
  // Without this, a kill between the two steps had `closing` repainted
  // as ready — timing-dependent, so only a slow runner tripped on it.
  const killed = () => !state.sessions.includes(s) || s.phase === 'closing';
  afterPhaseHold(() => {
    if (killed()) return;
    if (worktreePath) {
      // Resuming an existing worktree: the daemon ADOPTS it rather
      // than creating one, and the entry must carry the path — an
      // unclaimed worktree is what the startup reclaim deletes.
      const existing = state.worktrees.find((w) => w.path === worktreePath);
      s.worktree_path = worktreePath;
      s.worktree_branch = existing?.branch || '';
      // Sessions sharing a worktree share a colour — the daemon assigns
      // the adopted sibling's colour rather than picking a fresh one
      // (internal/registry/create.go), and that colour is what links the
      // rows in the sidebar. A mock that kept picking its own would make
      // the link untestable here.
      const sibling = state.sessions.find(
        (x) => x.id !== id && x.worktree_path === worktreePath,
      );
      if (sibling?.color) s.color = sibling.color;
      s.continued = !!continueConversation;
      if (existing)
        existing.session_ids = [...(existing.session_ids ?? []), id];
      emit('session:event', JSON.stringify({ kind: 'updated', session: s }));
    } else if (_useWorktree) {
      s.phase = 'worktree';
      s.worktree_branch = branch || s.name;
      s.worktree_path = `/mock/.worktrees/${s.worktree_branch}`;
      state.worktrees.push({
        path: s.worktree_path,
        branch: s.worktree_branch,
        session_ids: [id],
      });
      emit('session:event', JSON.stringify({ kind: 'updated', session: s }));
    }
    afterPhaseHold(() => {
      if (killed()) return;
      s.phase = '';
      s.alive = true;
      emit('session:event', JSON.stringify({ kind: 'updated', session: s }));
      deliverInitialPrompt(id, agentID, o.initialPrompt ?? '', o.ideaId ?? '');
    });
  });
  return id;
}

// The daemon's half of "start a session from an idea", modelled at the
// one point it is observable from the GUI: the prompt appears in the
// session's output, and only THEN does the idea flip to `started`. The
// GUI never does this itself — CREATE_SESSION is fire-and-forget and
// nothing correlates the SESSION_EVENT(added) with the request.
// Agents the daemon will hand an opening prompt to at all. Mirrors
// registry.deliveryFor: the shell agent is a command interpreter, not a
// prompt box, and a custom agent is an unknown program — both get
// nothing, and their idea is NOT claimed. Modelled here because a mock
// that delivers unconditionally lets a test assert the opposite of the
// shipped rule and stay green, which is exactly what happened.
const AGENTS_TAKING_PROMPTS = new Set([
  'claude',
  'pi',
  'codex',
  'gemini',
  'copilot',
  'aider',
]);
// The two that take it as an argv positional, so it is delivered at
// spawn and never offered.
const ARGV_PROMPT_AGENTS = new Set(['claude', 'pi']);

function deliverInitialPrompt(
  sessionID: string,
  agentID: string,
  prompt: string,
  ideaID: string,
) {
  if (!prompt) return;
  if (!AGENTS_TAKING_PROMPTS.has(agentID)) {
    // Undeliverable: nothing offered, and the idea stays in the inbox
    // so it can be started again against an agent that can take one.
    return;
  }
  // Claude and Pi take the prompt as argv, so it is already delivered
  // and the idea is linked at create. Everything else has it OFFERED:
  // the daemon surfaces it on SessionInfo and waits for the user to
  // paste or dismiss it (RESOLVE_PROMPT).
  if (!ARGV_PROMPT_AGENTS.has(agentID)) {
    const s = state.sessions.find((x) => x.id === sessionID);
    if (s) {
      s.pending_prompt = prompt;
      s.pending_idea = ideaID;
      emit('session:event', JSON.stringify({ kind: 'updated', session: s }));
    }
    return;
  }
  emit('pty:data', sessionID, btoa(unescape(encodeURIComponent(prompt))));
  const idea = state.ideas.find((i) => i.id === ideaID);
  if (!idea) return;
  idea.status = 'started';
  idea.session_id = sessionID;
  idea.updated = new Date().toISOString();
  emit('idea:event', JSON.stringify({ kind: 'updated', idea }));
}
// Positional: DuplicateSession(agentID, projectID, cwd, insertAfter).
export async function DuplicateSession(
  agentID: string,
  projectID: string,
  _cwd: string,
  insertAfter?: string,
) {
  maybeFail('DuplicateSession');
  return CreateSession({
    agent: agentID,
    project: projectID,
    name: 'dup',
    insertAfter,
  });
}
export async function KillSessionAndWorktree(id: string) {
  maybeFail('KillSessionAndWorktree');
  const s = state.sessions.find((x) => x.id === id);
  const path = s?.worktree_path;
  await KillSession(id, true, true);
  if (path) {
    const i = state.worktrees.findIndex((w) => w.path === path);
    if (i >= 0) state.worktrees.splice(i, 1);
  }
  return '';
}
export async function KillSession(
  id: string,
  force?: boolean,
  removeWorktree = false,
) {
  maybeFail('KillSession');
  const i = state.sessions.findIndex((s) => s.id === id);
  if (i < 0) return '';
  const doomed = state.sessions[i];
  // The daemon refuses an UN-forced kill of a session whose worktree has
  // uncommitted work and answers with worktree_dirty (carrying the
  // session id). That refusal is what raises the three-way close
  // question in app/events.ts — modelling it here is the only way a spec
  // can drive that flow from a real click instead of a hand-emitted
  // control:error.
  const wt = state.worktrees.find((w) => w.path === doomed.worktree_path);
  if (!force && wt?.uncommitted) {
    emit(
      'control:error',
      JSON.stringify({
        code: 'worktree_dirty',
        message: 'uncommitted changes',
        session_id: id,
      }),
    );
    return '';
  }
  // Teardown is announced (wire.PhaseClosing) before the session is
  // gone: on a real worktree the git cleanup in between takes seconds.
  doomed.phase = 'closing';
  emit('session:event', JSON.stringify({ kind: 'updated', session: doomed }));
  afterPhaseHold(() => {
    const j = state.sessions.findIndex((s) => s.id === id);
    if (j < 0) return;
    const [removed] = state.sessions.splice(j, 1);
    // Every close leaves a tombstone, exactly as the daemon writes one
    // before the teardown.
    state.closed.push({
      session: { ...removed, phase: 'ready' },
      closedAt: new Date().toISOString(),
      degraded: removeWorktree ? { worktree_lost: true } : {},
    });
    // A kill shifts every later session down a slot, so the daemon
    // recompacts .order and broadcasts the survivors (registry.Kill).
    // Leaving holes here would model a bug the daemon no longer has —
    // and it hid this one: stale .order made the next reorder, which
    // sends an absolute index, land in the wrong slot.
    renumber();
    emit(
      'session:event',
      JSON.stringify({ kind: 'removed', session: removed }),
    );
    emitUpdatedExcept(removed.id);
  });
  return '';
}
// Undo close. The mock keeps its own tombstone list so a spec can
// drive the full close → banner → reopen loop; the real daemon keeps
// these on disk under the state dir.
export async function RestoreSession(id: string) {
  maybeFail('RestoreSession');
  const i = id
    ? state.closed.findIndex((t: MockClosed) => t.session.id === id)
    : state.closed.length - 1;
  if (i < 0) {
    emit(
      'control:error',
      JSON.stringify({
        code: id ? 'no_such_closed_session' : 'no_closed_sessions',
        message: 'nothing to reopen',
      }),
    );
    return '';
  }
  const [tomb] = state.closed.splice(i, 1);
  // Appended, like the registry: every sibling's order shifted when
  // this one was removed, so the remembered slot no longer means what
  // it meant.
  state.sessions.push(tomb.session);
  renumber();
  emit(
    'session:event',
    JSON.stringify({ kind: 'added', session: tomb.session }),
  );
  emit(
    'session:restored',
    JSON.stringify({ session_id: tomb.session.id, ...tomb.degraded }),
  );
  emit('closed:list', JSON.stringify({ closed: closedList() }));
  return '';
}
export async function ListClosedSessions() {
  maybeFail('ListClosedSessions');
  emit('closed:list', JSON.stringify({ closed: closedList() }));
  return '';
}
function closedList() {
  return state.closed
    .slice()
    .reverse()
    .map((t: MockClosed) => ({
      session_id: t.session.id,
      name: t.session.name,
      closed_at: t.closedAt,
    }));
}
// Archive (spec 518). Never prompts and never touches the worktree —
// the mock keeps the session's worktree_path on the archived record so
// unarchive can hand it back, exactly as the daemon's record does.
export async function ArchiveSession(id: string) {
  maybeFail('ArchiveSession');
  const j = state.sessions.findIndex((s) => s.id === id);
  if (j < 0) {
    emit(
      'control:error',
      JSON.stringify({ code: 'no_such_session', message: 'gone' }),
    );
    return '';
  }
  const [removed] = state.sessions.splice(j, 1);
  state.archived.unshift({
    session: { ...removed, phase: 'ready' },
    archivedAt: new Date().toISOString(),
    projectName:
      state.projects.find((p) => p.id === removed.project_id)?.name ?? '',
    degraded: {},
  });
  renumber();
  emit('session:event', JSON.stringify({ kind: 'removed', session: removed }));
  emitUpdatedExcept(removed.id);
  emit('archived:list', JSON.stringify({ archived: archivedList() }));
  return '';
}
export async function ListArchivedSessions() {
  maybeFail('ListArchivedSessions');
  emit('archived:list', JSON.stringify({ archived: archivedList() }));
  return '';
}
export async function UnarchiveSession(id: string) {
  maybeFail('UnarchiveSession');
  const i = state.archived.findIndex((a) => a.session.id === id);
  if (i < 0) {
    emit(
      'control:error',
      JSON.stringify({
        code: 'no_such_archived_session',
        message: 'not archived',
      }),
    );
    emit('archived:list', JSON.stringify({ archived: archivedList() }));
    return '';
  }
  const [rec] = state.archived.splice(i, 1);
  state.sessions.push(rec.session);
  renumber();
  emit(
    'session:event',
    JSON.stringify({ kind: 'added', session: rec.session }),
  );
  emit(
    'session:restored',
    JSON.stringify({ session_id: rec.session.id, ...rec.degraded }),
  );
  emit('archived:list', JSON.stringify({ archived: archivedList() }));
  return '';
}
export async function DeleteArchivedSession(
  id: string,
  removeWorktree: boolean,
  force: boolean,
) {
  maybeFail('DeleteArchivedSession');
  const i = state.archived.findIndex((a) => a.session.id === id);
  if (i < 0) {
    emit('archived:list', JSON.stringify({ archived: archivedList() }));
    return '';
  }
  const rec = state.archived[i];
  if (removeWorktree && !force) {
    const wt = state.worktrees.find(
      (w) => w.path === rec.session.worktree_path,
    );
    if (wt?.uncommitted) {
      emit(
        'control:error',
        JSON.stringify({
          code: 'archived_worktree_dirty',
          message: 'uncommitted changes',
          session_id: id,
        }),
      );
      return '';
    }
  }
  state.archived.splice(i, 1);
  if (removeWorktree) {
    const w = state.worktrees.findIndex(
      (x) => x.path === rec.session.worktree_path,
    );
    if (w >= 0) state.worktrees.splice(w, 1);
  }
  emit('archived:list', JSON.stringify({ archived: archivedList() }));
  return '';
}
function archivedList() {
  return state.archived.map((a) => ({
    session_id: a.session.id,
    name: a.session.name,
    agent: a.session.agent,
    project_id: a.session.project_id,
    project_name: a.projectName,
    worktree_branch: a.session.worktree_branch,
    archived_at: a.archivedAt,
  }));
}
// Calls whose only effect is outside the webview (an OS window, a
// terminal) or that the spec-481 sweep must see reached Go. Read with
// __hive.bridgeCalls(method?).
const bridgeCalls: { method: string; args: unknown[] }[] = [];

// Takeover / hand-back (spec 496): flips the kind the way the daemon's
// restart announces it.
export async function SetSessionKind(
  id: string,
  kind: string,
  allowUntrusted = false,
) {
  maybeFail('SetSessionKind');
  bridgeCalls.push({
    method: 'SetSessionKind',
    args: [id, kind, allowUntrusted],
  });
  const s = state.sessions.find((x) => x.id === id);
  if (!s) return '';
  if (kind === 'acp') s.kind = 'acp';
  else delete s.kind;
  s.alive = true;
  emit('session:event', JSON.stringify({ kind: 'updated', session: s }));
  return '';
}

// Respawn in place, as the registry does: same entry, alive again.
// The GUI clears the dead-session card on that alive false→true edge.
export async function RestartSession(id: string) {
  maybeFail('RestartSession');
  bridgeCalls.push({ method: 'RestartSession', args: [id] });
  const s = state.sessions.find((x) => x.id === id);
  if (s && s.alive === false) {
    // The daemon's order: restarting, alive while still restarting,
    // then ready — never ready while the old process is gone.
    const send = () =>
      emit('session:event', JSON.stringify({ kind: 'updated', session: s }));
    s.phase = 'restarting';
    send();
    s.alive = true;
    s.last_error = '';
    send();
    s.phase = '';
    send();
  }
  return '';
}
// Positional args matching the real Wails binding (and the e2e-real
// bridge): UpdateSession(id, name, color, order). Empty string / -1
// mean "no change". The old object-shaped signature silently no-op'd
// every rename driven through the UI.
export async function UpdateSession(
  id: string,
  name: string,
  color: string,
  order: number,
) {
  maybeFail('UpdateSession');
  const s = state.sessions.find((x) => x.id === id);
  if (!s) return '';
  if (name) s.name = name;
  if (color) s.color = color;
  if (order >= 0) {
    // Delete-then-clamp-then-insert, the same shape as
    // registry.moveInOrder — which is what makes the target index the
    // frontend sends meaningful.
    const cur = state.sessions.indexOf(s);
    state.sessions.splice(cur, 1);
    const at = Math.min(Math.max(order, 0), state.sessions.length);
    state.sessions.splice(at, 0, s);
    renumber();
    emitUpdatedExcept(id);
  }
  emit('session:event', JSON.stringify({ kind: 'updated', session: s }));
  return '';
}
// Custom agents start empty; the settings modal writes into this
// module-level array so a save → reopen round-trip works in E2E.
let customAgents: CustomAgent[] = [];
// One real-shaped agent so launcher E2E can exercise the full
// open → select → create flow (matches internal/agent's wire shape).
export async function ListAgents(): Promise<AgentInfo[]> {
  await maybeDelay('ListAgents');
  maybeFail('ListAgents');
  // Mirrors Go's agent.All(): built-ins first, then custom agents.
  // The merge lives there, which is why the launcher needs no
  // custom-agent code of its own.
  return [
    {
      id: 'shell',
      name: 'Shell',
      color: '#888',
      available: true,
      installCmd: [],
      // A shell is a command interpreter, not a prompt box — the
      // daemon refuses to hand it an opening prompt at all
      // (registry.deliveryFor).
      takesPrompt: false,
      acp: false,
      acpAvailable: false,
      acpExperimental: false,
    },
    // Second built-in so the launcher's filter box has something to
    // narrow. Order matters: several specs assert the FIRST
    // .launcher-item is "Shell", and a fresh browser context has an
    // empty hive.agentUsage, so the usage sort is a no-op here.
    {
      id: 'claude',
      name: 'Claude',
      color: '#d97757',
      available: true,
      installCmd: [],
      takesPrompt: true,
      // ACP-capable (spec 496), so the launcher's ACP toggle and the
      // transcript view have an agent to run.
      acp: true,
      acpAvailable: true,
      acpExperimental: false,
    },
    // A typed-path agent: it can take an opening prompt, but by having
    // it typed in rather than as argv — so Hive OFFERS it and the user
    // pastes it. Without one here the paste/dismiss bar has no e2e
    // coverage at all.
    {
      id: 'codex',
      name: 'Codex',
      color: '#10b981',
      available: true,
      installCmd: [],
      takesPrompt: true,
      // ACP-capable but not runnable here, so the launcher's disabled
      // row and its reason have coverage.
      acp: true,
      acpAvailable: false,
      acpReason: 'Node.js (npx) was not found on your login PATH',
      acpExperimental: false,
    },
    ...customAgents.map((a) => ({
      id: a.id,
      name: a.name,
      color: a.color,
      available: true,
      installCmd: [],
      // Custom agents are unknown programs; validateCustom builds
      // their Def without either prompt flag, so this is false by
      // construction Go-side too.
      takesPrompt: false,
      // No ACP spec for a custom agent (agent.Def.ACP).
      acp: false,
      acpAvailable: false,
      acpExperimental: false,
    })),
    // Plain objects: Wails generates AgentInfo as a class (it has a nested
    // model field, acpModes), and the bridge only ever reads the data.
  ] as unknown as AgentInfo[];
}
export async function ListCustomAgents() {
  await maybeDelay('ListCustomAgents');
  maybeFail('ListCustomAgents');
  return customAgents;
}
export async function SaveCustomAgents(list: CustomAgent[] | null) {
  await maybeDelay('SaveCustomAgents');
  maybeFail('SaveCustomAgents');
  // Mirror Go's id assignment so the mock round-trips like the real
  // binding: ids are slugged once and never recomputed on rename.
  customAgents = (list || []).map((a) => ({
    ...a,
    id:
      a.id ||
      String(a.name || '')
        .trim()
        .toLowerCase()
        .replace(/[^\p{L}\p{N}]+/gu, '-')
        .replace(/^-|-$/g, ''),
  }));
}
// Project mutations are positional too, matching the real bindings
// (cmd/hivegui/app.go): CreateProject(name, color, cwd),
// KillProject(id, killSessions, deleteIdeas), UpdateProject(id, name, color, cwd,
// order). The old object-shaped/no-op forms silently no-op'd every
// project create/save/delete driven through the UI — the same defect
// UpdateSession had.
export async function CreateProject(
  name: string,
  color: string,
  cwd: string,
  runWorktreeHooks = false,
  folderTrusted = false,
) {
  maybeFail('CreateProject');
  // Monotonic for the same reason as nextSessionSeq — a length-derived
  // id collides with a live project after a delete, and the `added`
  // handler drops the duplicate instead of adding it.
  nextProjectSeq += 1;
  const id = `p-${nextProjectSeq}`;
  const p: MockProject = {
    id,
    name: name || 'new',
    color: color || '#0af',
    cwd: cwd || '',
    run_worktree_hooks: runWorktreeHooks,
    folder_trusted: folderTrusted,
    order: state.projects.length,
    created: new Date().toISOString(),
  };
  state.projects.push(p);
  emit('project:event', JSON.stringify({ kind: 'added', project: p }));
  return id;
}
export async function KillProject(
  id: string,
  killSessions: boolean,
  deleteIdeas: boolean,
) {
  maybeFail('KillProject');
  const i = state.projects.findIndex((p) => p.id === id);
  if (i < 0) return '';
  // The daemon refuses while the project still holds open ideas and
  // takes deleteIdeas as the after-confirmation override
  // (registry/projects.go KillProject). The GUI's confirm branch is in
  // app/events.ts.
  const open = state.ideas.filter(
    (x) => x.project_id === id && x.status !== 'done',
  );
  if (open.length > 0 && !deleteIdeas) {
    emit(
      'control:error',
      JSON.stringify({
        code: 'project_has_ideas',
        message: `${open.length} open`,
        project_id: id,
      }),
    );
    return '';
  }
  for (let j = state.ideas.length - 1; j >= 0; j--) {
    if (state.ideas[j].project_id !== id) continue;
    const [gone] = state.ideas.splice(j, 1);
    emit('idea:event', JSON.stringify({ kind: 'removed', idea: gone }));
  }
  // The daemon reassigns the orphaned sessions to the first surviving
  // project rather than leaving them pointing at a deleted one
  // (registry/projects.go KillProject).
  const survivor = state.projects.find((p) => p.id !== id);
  for (let j = state.sessions.length - 1; j >= 0; j--) {
    if (state.sessions[j].project_id !== id) continue;
    if (killSessions) {
      const [rs] = state.sessions.splice(j, 1);
      emit('session:event', JSON.stringify({ kind: 'removed', session: rs }));
    } else if (survivor) {
      state.sessions[j].project_id = survivor.id;
    }
  }
  const [removed] = state.projects.splice(i, 1);
  // Same compaction the daemon does in KillProject, for both lists —
  // and the same fan-out, so the GUI doesn't keep stale .order values
  // and misplace the next project reorder.
  renumber();
  renumberProjects();
  emit('project:event', JSON.stringify({ kind: 'removed', project: removed }));
  for (const p of state.projects) {
    emit('project:event', JSON.stringify({ kind: 'updated', project: p }));
  }
  for (const s of state.sessions) {
    emit('session:event', JSON.stringify({ kind: 'updated', session: s }));
  }
  return '';
}
// Empty string / -1 mean "no change", mirroring UpdateSession (order is
// accepted but not modelled, same as UpdateSession's _order).
export async function UpdateProject(
  id: string,
  name: string,
  color: string,
  cwd: string,
  _order: number,
) {
  maybeFail('UpdateProject');
  const p = state.projects.find((x) => x.id === id);
  if (!p) return '';
  if (name) p.name = name;
  if (color) p.color = color;
  if (cwd) p.cwd = cwd;
  emit('project:event', JSON.stringify({ kind: 'updated', project: p }));
  return '';
}

export async function SetProjectFolderTrust(id: string, on: boolean) {
  maybeFail('SetProjectFolderTrust');
  bridgeCalls.push({ method: 'SetProjectFolderTrust', args: [id, on] });
  const p = state.projects.find((x) => x.id === id);
  if (!p) return '';
  p.folder_trusted = on;
  emit('project:event', JSON.stringify({ kind: 'updated', project: p }));
  return '';
}

export async function TrustWorktree(
  id: string,
  path: string,
  trust: boolean,
  head: string,
) {
  maybeFail('TrustWorktree');
  bridgeCalls.push({ method: 'TrustWorktree', args: [id, path, trust, head] });
  const p = state.projects.find((x) => x.id === id);
  if (!p) return '';
  p.revoked_worktrees = (p.revoked_worktrees ?? []).filter((x) => x !== path);
  emit('project:event', JSON.stringify({ kind: 'updated', project: p }));
  return '';
}

export async function SetProjectWorktreeHooks(id: string, on: boolean) {
  maybeFail('SetProjectWorktreeHooks');
  const p = state.projects.find((x) => x.id === id);
  if (!p) return '';
  p.run_worktree_hooks = on;
  emit('project:event', JSON.stringify({ kind: 'updated', project: p }));
  return '';
}

// --- ideas ---
//
// The daemon owns these (internal/registry/ideas.go); the mock keeps
// just enough to drive the GUI: a list request answered with IDEAS,
// and three mutations each answered with the IDEA_EVENT fan-out the
// real daemon sends to every control connection.
let nextIdeaSeq = 0;
export async function ListIdeas(projectID: string) {
  maybeFail('ListIdeas');
  const ideas = projectID
    ? state.ideas.filter((i) => i.project_id === projectID)
    : state.ideas;
  emit('idea:list', JSON.stringify({ ideas }));
  return '';
}
export async function AddIdea(
  sessionID: string,
  projectID: string,
  kind: string,
  text: string,
) {
  maybeFail('AddIdea');
  // The daemon resolves an empty project from the filing session's live
  // registry entry, and falls back to the default project.
  const fromSession = state.sessions.find((s) => s.id === sessionID);
  const pid =
    projectID || fromSession?.project_id || state.projects[0]?.id || '';
  nextIdeaSeq += 1;
  const now = new Date().toISOString();
  const idea: MockIdea = {
    id: `i-${nextIdeaSeq}`,
    project_id: pid,
    kind: kind || 'idea',
    text,
    status: 'open',
    created: now,
    updated: now,
    source_session_id: sessionID || undefined,
  };
  state.ideas.push(idea);
  emit('idea:event', JSON.stringify({ kind: 'added', idea }));
  return '';
}
export async function UpdateIdea(
  id: string,
  text: string,
  status: string,
  sessionID: string,
  kind?: string,
  projectID?: string,
) {
  maybeFail('UpdateIdea');
  const idea = state.ideas.find((i) => i.id === id);
  if (!idea) return '';
  if (text) idea.text = text;
  if (status) idea.status = status;
  if (sessionID) idea.session_id = sessionID;
  if (kind) idea.kind = kind;
  if (projectID) idea.project_id = projectID;
  idea.updated = new Date().toISOString();
  emit('idea:event', JSON.stringify({ kind: 'updated', idea }));
  return '';
}
// The user placing (or discarding) a pending opening prompt. Paste
// writes it to the fake PTY and links the idea; dismiss clears it and
// leaves the note in the inbox. Either way the offer is gone.
export async function ResolvePrompt(sessionID: string, paste: boolean) {
  maybeFail('ResolvePrompt');
  const s = state.sessions.find((x) => x.id === sessionID);
  if (!s?.pending_prompt) return '';
  // Both captured BEFORE clearing — the idea lookup below needs the id.
  const prompt = s.pending_prompt;
  const ideaID = s.pending_idea;
  s.pending_prompt = '';
  s.pending_idea = '';
  emit('session:event', JSON.stringify({ kind: 'updated', session: s }));
  if (!paste) return '';
  emit('pty:data', sessionID, btoa(unescape(encodeURIComponent(prompt))));
  const idea = state.ideas.find((i) => i.id === ideaID);
  if (idea) {
    idea.status = 'started';
    idea.session_id = sessionID;
    idea.updated = new Date().toISOString();
    emit('idea:event', JSON.stringify({ kind: 'updated', idea }));
  }
  return '';
}

// Plan review (#457). The mock holds each session's pending review and
// records every answer, so a spec can assert exactly what the agent
// would have been sent.
const planReviews = new Map<
  string,
  { review_id: string; source: string; plan: string }
>();
const planReviewAnswers: Record<string, unknown>[] = [];
let externalPlanReviewers: { kind: string; id: string; active: boolean }[] = [];
let planReviewSeq = 0;

// The daemon parks a review only while a window runs the plan-review
// plugin's UI, and withdraws every pending one when none does.
function reviewUIRunning(): boolean {
  return !!clientUI?.includes('plan-review');
}
function withdrawAllPlanReviews() {
  for (const id of [...planReviews.keys()]) {
    planReviews.delete(id);
    setPendingPlanReview(id, false);
  }
}

function setPendingPlanReview(id: string, pending: boolean) {
  const s = state.sessions.find((x) => x.id === id);
  if (!s) return;
  const r = planReviews.get(id);
  if (pending && r) {
    s.pending_plan_review = {
      review_id: r.review_id,
      source: r.source,
      created_at: new Date().toISOString(),
    };
  } else {
    delete s.pending_plan_review;
  }
  emit('session:event', JSON.stringify({ kind: 'updated', session: s }));
}

export async function GetPlanReview(sessionID: string, reviewID: string) {
  maybeFail('GetPlanReview');
  const r = planReviews.get(sessionID);
  if (!r || r.review_id !== reviewID) {
    emit(
      'control:error',
      JSON.stringify({ code: 'plan_review_stale', session_id: sessionID }),
    );
    return;
  }
  emit('planreview:plan', JSON.stringify({ session_id: sessionID, ...r }));
}

export async function ResolvePlanReview(ans: {
  session_id: string;
  review_id: string;
  decision: string;
  comments?: { quote: string; text: string }[];
  feedback?: string;
}) {
  maybeFail('ResolvePlanReview');
  const r = planReviews.get(ans.session_id);
  if (!r || r.review_id !== ans.review_id) return;
  planReviewAnswers.push({ ...ans });
  planReviews.delete(ans.session_id);
  setPendingPlanReview(ans.session_id, false);
}

export async function GetExternalPlanReviewers() {
  return externalPlanReviewers.map((r) => ({ ...r }));
}

// Answering a session parked on a worktree-setup failure. The mock
// models the outcomes rather than the git: cancel removes the session,
// anything else clears the question and lets it start.
export async function ResolveWorktreeChoice(
  sessionID: string,
  choice: string,
  _parkID = '',
) {
  maybeFail('ResolveWorktreeChoice');
  const i = state.sessions.findIndex((x) => x.id === sessionID);
  if (i < 0) return '';
  const s = state.sessions[i];
  if (!s.pending_worktree_choice) return '';
  if (choice === 'cancel') {
    state.sessions.splice(i, 1);
    emit('session:event', JSON.stringify({ kind: 'removed', session: s }));
    return '';
  }
  delete s.pending_worktree_choice;
  s.phase = '';
  s.alive = true;
  emit('session:event', JSON.stringify({ kind: 'updated', session: s }));
  return '';
}

export async function RemoveIdea(id: string) {
  maybeFail('RemoveIdea');
  const i = state.ideas.findIndex((x) => x.id === id);
  if (i < 0) return '';
  const [gone] = state.ideas.splice(i, 1);
  emit('idea:event', JSON.stringify({ kind: 'removed', idea: gone }));
  return '';
}

export async function LaunchDir() {
  return '';
}
// ?failStateDirID=1 makes StateDirID reject AND LogFrontend throw. That
// pairing is the real-world case, not a contrived one: StateDirID fails
// when the Wails bridge is unavailable, which is exactly when
// LogFrontend fails too. Boot must still connect — persistence going off
// must not take the app down (#340).
function stateDirIDFails(): boolean {
  if (typeof window === 'undefined') return false;
  return (
    new URLSearchParams(window.location.search).get('failStateDirID') === '1'
  );
}
// Must be non-empty: an empty namespace means "daemon unidentified",
// which disables persistence of the collapse/minimize sets entirely
// (store.ts › hydratePersistedProjectSets).
export const MOCK_STATE_DIR_ID = 'mock1234';
export async function StateDirID() {
  if (stateDirIDFails()) throw new Error('no bridge');
  return MOCK_STATE_DIR_ID;
}
export async function PickDirectory() {
  return '';
}
export async function OpenNewWindow() {
  maybeFail('OpenNewWindow');
  bridgeCalls.push({ method: 'OpenNewWindow', args: [] });
  return '';
}
export async function CloseWindow() {
  maybeFail('CloseWindow');
  bridgeCalls.push({ method: 'CloseWindow', args: [] });
  return '';
}
export async function IsGitRepo(_dir: string) {
  return false;
}
// URLs the GUI asked the OS to open. A spec asserts that a file link
// never lands here (and an http link never lands in openFileCalls).
const openedUrls: string[] = [];
export async function OpenURL(url: string) {
  maybeFail('OpenURL');
  openedUrls.push(url);
  return '';
}
// Files the mock pretends exist, as paths relative to the base dir or
// absolute. A spec sets them with __hive.setMockFiles(); anything else
// resolves empty and so gets no underline, which is the real rule.
let mockFiles: string[] = [];
export function __setMockFiles(files: string[]) {
  mockFiles = files;
}
export const openFileCalls: {
  baseDir: string;
  path: string;
  line: number;
  col: number;
  editor: boolean;
}[] = [];
export async function ResolveFilePaths(baseDir: string, candidates: string[]) {
  maybeFail('ResolveFilePaths');
  return candidates.map((c) =>
    mockFiles.includes(c) ? `${baseDir}/${c}`.replace(/\/+/g, '/') : '',
  );
}
export async function OpenFile(
  baseDir: string,
  path: string,
  line: number,
  col: number,
  editor: boolean,
) {
  maybeFail('OpenFile');
  openFileCalls.push({ baseDir, path, line, col, editor });
  return '';
}
const editorSettings = { kind: '', command: '', app: '' };
export async function GetEditorSettings() {
  maybeFail('GetEditorSettings');
  return { ...editorSettings };
}
export async function SaveEditorSettings(s: {
  kind: string;
  command: string;
  app: string;
}) {
  maybeFail('SaveEditorSettings');
  if (s.kind === 'command' && !s.command.includes('{file}')) {
    throw new Error('the command must contain {file}');
  }
  Object.assign(editorSettings, s);
  return '';
}
// The user's keymap.json (spec 477). A spec seeds it before the page
// loads with page.addInitScript(() => { window.__hive_keymapSeed = … }),
// so the app boots with it the way it would from disk.
export async function GetKeymap() {
  maybeFail('GetKeymap');
  return (
    (globalThis as { __hive_keymapSeed?: unknown }).__hive_keymapSeed ?? {}
  );
}
// Saving writes the seed, so a later GetKeymap (a reload, another
// window's focus re-read) reads back what was saved, as from disk.
export async function SaveKeymap(k: Record<string, unknown>) {
  maybeFail('SaveKeymap');
  const saved = JSON.parse(JSON.stringify({ ...k, version: 1 }));
  (globalThis as { __hive_keymapSeed?: unknown }).__hive_keymapSeed = saved;
  bridgeCalls.push({ method: 'SaveKeymap', args: [saved] });
}
// Export records what it was given; the e2e asserts on it. A test sets
// __hive_exportCancel to model the user cancelling the dialog.
export async function ExportKeymap(k: Record<string, unknown>) {
  maybeFail('ExportKeymap');
  const g = globalThis as { __hive_exportCancel?: boolean };
  if (g.__hive_exportCancel) return false;
  bridgeCalls.push({
    method: 'ExportKeymap',
    args: [JSON.parse(JSON.stringify(k))],
  });
  return true;
}
// The file the user "picks": a test seeds its text; "" is a cancel.
export async function PickKeymapFile() {
  maybeFail('PickKeymapFile');
  return (globalThis as { __hive_importText?: string }).__hive_importText ?? '';
}
export async function SuspendMenuAccelerators(on: boolean) {
  maybeFail('SuspendMenuAccelerators');
  bridgeCalls.push({ method: 'SuspendMenuAccelerators', args: [on] });
}
export async function SetMenuAccelerators(accel: Record<string, string>) {
  maybeFail('SetMenuAccelerators');
  bridgeCalls.push({ method: 'SetMenuAccelerators', args: [{ ...accel }] });
}
export async function OpenTerminalAt(dir: string) {
  maybeFail('OpenTerminalAt');
  bridgeCalls.push({ method: 'OpenTerminalAt', args: [dir] });
  return '';
}
// What the page asked the OS to announce, for the specs that check it.
export const notifyCalls: Array<{
  title: string;
  subtitle: string;
  body: string;
  tag: string;
}> = [];
export async function Notify(
  title: string,
  subtitle?: string,
  body?: string,
  tag?: string,
) {
  notifyCalls.push({
    title,
    subtitle: subtitle ?? '',
    body: body ?? '',
    tag: tag ?? '',
  });
  return '';
}
// Deliberately NOT async when armed: a missing Wails binding fails as a
// synchronous TypeError at the call site, and that is what the sync
// try/catch around every LogFrontend call is there to absorb. An async
// rejection would sail past those guards as an unhandled rejection and
// prove nothing.
export function LogFrontend(_msg: string): Promise<string> {
  if (stateDirIDFails()) throw new Error('no bridge');
  return Promise.resolve('');
}
export async function SetDebugTrace(_on: boolean) {
  return '';
}
export async function Confirm(_title: string, _body: string) {
  return true;
}
export async function RestartDaemon() {
  return '';
}

// --- reload / menu bar ---
//
// The daemon relays reload_gui to every window and the Go side acts on
// it (App.handleClientCommand), so there is nothing for the browser to
// model here beyond the call itself. Mocked so the module's export
// surface still matches the generated bindings — a missing name is not
// a silent no-op, it is a module-load error that stops the app booting.

export async function ReloadGUI() {
  maybeFail('ReloadGUI');
  return '';
}
export async function RequestReloadAllGUIs() {
  maybeFail('RequestReloadAllGUIs');
  return '';
}

// The attention flag lives on the daemon. Model the clear, so a spec
// that focuses a session sees needs_attention drop the way the real
// daemon would broadcast it, rather than the flag surviving only in
// the store.
// --- activity (spec 416) ---
//
// The daemon's per-session ring + plan, as the GET_ACTIVITY answer would
// carry it. Seeded by specs through __hive.setActivity; the deltas that
// follow are hand-emitted through __hive.emitActivity, exactly the frame
// the daemon broadcasts.
type MockActivity = { events?: unknown[]; plan?: unknown[]; stale_at?: string };
const activityById = new Map<string, MockActivity>();
const activityRequests: string[] = [];

export async function GetActivity(id: string) {
  maybeFail('GetActivity');
  activityRequests.push(id);
  const a = activityById.get(id) ?? {};
  // The daemon answers on the control stream, not as the call's return.
  setTimeout(() => {
    emit(
      'activity:event',
      JSON.stringify({
        session_id: id,
        full: true,
        events: a.events ?? [],
        plan: a.plan ?? [],
        stale_at: a.stale_at,
      }),
    );
  }, 0);
  return '';
}

// --- pinned responses (spec 566) ---
//
// A session's pins, newest first, as the daemon stores them. Seeded by
// specs through __hive.setPins, which also sets the session's pin_count
// and broadcasts the session update, the way the daemon does.
type MockPin = { id: string; title: string; created_at: number; body: string };
const pinsById = new Map<string, MockPin[]>();
const pinRequests: string[] = [];
const pinHeader = ({ body, ...h }: MockPin) => ({
  ...h,
  body_len: body.length,
});

function setPinCount(id: string) {
  const s = state.sessions.find((x) => x.id === id);
  if (!s) return;
  s.pin_count = pinsById.get(id)?.length ?? 0;
  emit('session:event', JSON.stringify({ kind: 'updated', session: s }));
}

export async function GetPins(id: string) {
  maybeFail('GetPins');
  pinRequests.push(id);
  const pins = (pinsById.get(id) ?? []).map(pinHeader);
  // Pages of 200, like the daemon; done on the last.
  setTimeout(() => {
    for (let i = 0; i === 0 || i < pins.length; i += 200) {
      const page = pins.slice(i, i + 200);
      emit(
        'pins:page',
        JSON.stringify({
          session_id: id,
          pins: page,
          done: i + 200 >= pins.length,
        }),
      );
    }
  }, 0);
}

export async function GetPinBody(id: string, pinId: string) {
  maybeFail('GetPinBody');
  const p = pinsById.get(id)?.find((x) => x.id === pinId);
  if (!p) return;
  setTimeout(
    () =>
      emit(
        'pins:body',
        JSON.stringify({ session_id: id, id: pinId, body: p.body }),
      ),
    0,
  );
}

export async function Unpin(id: string, pinId: string) {
  maybeFail('Unpin');
  const pins = pinsById.get(id) ?? [];
  if (!pins.some((p) => p.id === pinId)) return;
  pinsById.set(
    id,
    pins.filter((p) => p.id !== pinId),
  );
  emit(
    'pins:changed',
    JSON.stringify({ session_id: id, removed_ids: [pinId] }),
  );
  setPinCount(id);
}

export async function UnpinAll(id: string) {
  maybeFail('UnpinAll');
  pinsById.set(id, []);
  emit('pins:changed', JSON.stringify({ session_id: id, cleared: true }));
  setPinCount(id);
}

// --- ACP sessions (spec 496) ---
//
// A scripted agent: every prompt asks permission for one tool call,
// and the answer lets it run the tool and echo the prompt back in two
// streamed chunks, the second an `append` delta — the same message
// shapes the daemon sends (internal/wire/acp.go).
type MockAcpItem = {
  id: number;
  kind: string;
  text?: string;
  origin?: string;
  tool_call_id?: string;
  title?: string;
  tool_kind?: string;
  status?: string;
  append?: boolean;
};
type MockAcpPermission = {
  request_id: string;
  tool_call_id?: string;
  title?: string;
  options: { option_id: string; name: string; kind: string }[];
};
type MockAcp = {
  epoch: number;
  items: MockAcpItem[];
  nextId: number;
  permission: MockAcpPermission | null;
  pendingText?: string;
};
const acpById = new Map<string, MockAcp>();

function emitAcp(id: string, items: MockAcpItem[], reset = false) {
  const a = acpById.get(id);
  if (!a) return;
  emit(
    'acp:transcript',
    JSON.stringify({
      session_id: id,
      epoch: a.epoch,
      reset: reset || undefined,
      items,
      permission: a.permission ?? undefined,
    }),
  );
}

function setAcpState(id: string, st: string) {
  const s = state.sessions.find((x) => x.id === id);
  if (!s) return;
  s.state = st;
  emit('session:event', JSON.stringify({ kind: 'updated', session: s }));
}

function addAcpItem(a: MockAcp, it: Omit<MockAcpItem, 'id'>): MockAcpItem {
  a.nextId += 1;
  const item = { ...it, id: a.nextId };
  a.items.push(item);
  return item;
}

export async function GetAcpTranscript(id: string) {
  maybeFail('GetAcpTranscript');
  const a = acpById.get(id);
  // The daemon answers on the control stream, not as the call's return.
  setTimeout(() => {
    if (a) emitAcp(id, a.items, true);
  }, 0);
  return '';
}

export async function PromptAcp(id: string, text: string) {
  maybeFail('PromptAcp');
  const a = acpById.get(id);
  if (!a) return '';
  const user = addAcpItem(a, { kind: 'user', text, origin: 'user' });
  const tool = addAcpItem(a, {
    kind: 'tool',
    tool_call_id: `t${a.nextId}`,
    title: 'Read file',
    tool_kind: 'read',
    status: 'pending',
  });
  a.permission = {
    request_id: `${a.epoch}-${a.nextId}`,
    tool_call_id: tool.tool_call_id,
    title: 'Read file',
    options: [
      { option_id: 'allow', name: 'Allow', kind: 'allow_once' },
      { option_id: 'reject', name: 'Deny', kind: 'reject_once' },
    ],
  };
  a.pendingText = text;
  setAcpState(id, 'waiting_permission');
  emitAcp(id, [user, tool]);
  return '';
}

export async function AnswerPermission(
  id: string,
  requestId: string,
  optionId: string,
) {
  maybeFail('AnswerPermission');
  bridgeCalls.push({
    method: 'AnswerPermission',
    args: [id, requestId, optionId],
  });
  const a = acpById.get(id);
  if (!a?.permission || a.permission.request_id !== requestId) return '';
  const toolId = a.permission.tool_call_id;
  a.permission = null;
  const tool = a.items.find((x) => x.tool_call_id === toolId);
  if (tool) tool.status = optionId === 'allow' ? 'completed' : 'failed';
  const reply = `echo: ${a.pendingText ?? ''} [${optionId}]`;
  const half = Math.floor(reply.length / 2);
  const agent = addAcpItem(a, { kind: 'agent', text: reply.slice(0, half) });
  setAcpState(id, 'working');
  emitAcp(id, tool ? [tool, { ...agent }] : [{ ...agent }]);
  agent.text = reply;
  emitAcp(id, [
    { id: agent.id, kind: 'agent', text: reply.slice(half), append: true },
  ]);
  setAcpState(id, 'waiting_input');
  return '';
}

// Transcript search (spec 431). The mock owns a per-session transcript
// so a spec can set one up and drive the find box end to end; sessions
// without one answer "unsupported_agent", which is exactly what the
// daemon says for a plain shell.
type MockLine = {
  line: number;
  role?: string;
  text: string;
  msg?: number;
  kind?: string;
  tool?: string;
};
type MockTranscript = { lines: MockLine[] };
// Stands in for wire.MaxTranscriptLineText (2000 bytes; ASCII here).
const MOCK_LINE_CAP = 2000;
const transcriptById = new Map<string, MockTranscript>();

export async function SearchTranscript(
  id: string,
  query: string,
  maxMatches: number,
  reqID = 0,
) {
  maybeFail('SearchTranscript');
  const tr = transcriptById.get(id);
  setTimeout(() => {
    if (!tr) {
      emit(
        'transcript:matches',
        JSON.stringify({
          session_id: id,
          req_id: reqID,
          query,
          available: false,
          reason: 'unsupported_agent',
        }),
      );
      return;
    }
    const needle = query.toLowerCase();
    const matches: Record<string, unknown>[] = [];
    let truncated = false;
    // Newest first, like the daemon (internal/transcript.Search): the
    // match nearest the bottom comes first, later columns before earlier
    // ones, and a cap keeps the newest.
    if (needle) {
      for (let li = tr.lines.length - 1; li >= 0; li--) {
        const ln = tr.lines[li];
        const hay = ln.text.toLowerCase();
        const cols: number[] = [];
        let from = 0;
        for (;;) {
          const at = hay.indexOf(needle, from);
          if (at < 0) break;
          cols.push(at);
          from = at + needle.length;
        }
        for (let ci = cols.length - 1; ci >= 0; ci--) {
          if (matches.length >= maxMatches) {
            truncated = true;
            break;
          }
          matches.push({
            line: ln.line,
            col: cols[ci],
            len: query.length,
            role: ln.role,
            preview: ln.text,
          });
        }
      }
    }
    emit(
      'transcript:matches',
      JSON.stringify({
        session_id: id,
        req_id: reqID,
        query,
        available: true,
        total: matches.length,
        truncated,
        total_lines: tr.lines.length,
        matches,
      }),
    );
  }, 0);
  return '';
}

export async function GetTranscriptLines(
  id: string,
  reqID: number,
  center: number,
  count: number,
  focusLine = -1,
  focusCol = -1,
) {
  maybeFail('GetTranscriptLines');
  const tr = transcriptById.get(id);
  setTimeout(() => {
    if (!tr) {
      emit(
        'transcript:lines',
        JSON.stringify({
          session_id: id,
          req_id: reqID,
          available: false,
          reason: 'unsupported_agent',
        }),
      );
      return;
    }
    // Same centre-and-clamp the daemon applies, so a spec asserting on
    // `start` is asserting the real contract.
    const n = Math.min(count, tr.lines.length);
    let start = center - Math.floor(n / 2);
    if (start < 0) start = 0;
    if (start > tr.lines.length - n) start = tr.lines.length - n;
    emit(
      'transcript:lines',
      JSON.stringify({
        session_id: id,
        req_id: reqID,
        start,
        total_lines: tr.lines.length,
        available: true,
        // Long lines are sliced like the daemon does
        // (transcript.SliceAround): the focused line around the match,
        // every other one from its head, with the slice's offset.
        lines: tr.lines.slice(start, start + n).map((l) => {
          if (l.text.length <= MOCK_LINE_CAP) return l;
          if (l.line === focusLine && focusCol >= (MOCK_LINE_CAP * 2) / 3) {
            const from = Math.max(
              0,
              Math.min(
                focusCol - Math.floor(MOCK_LINE_CAP / 3),
                l.text.length - MOCK_LINE_CAP,
              ),
            );
            return {
              ...l,
              text: l.text.slice(from, from + MOCK_LINE_CAP),
              offset: from,
              truncated: true,
            };
          }
          return {
            ...l,
            text: l.text.slice(0, MOCK_LINE_CAP),
            truncated: true,
          };
        }),
      }),
    );
  }, 0);
  return '';
}

export async function SetSessionAttention(id: string, want: boolean) {
  maybeFail('SetSessionAttention');
  const s = state.sessions.find((x) => x.id === id);
  if (s && !!s.needs_attention !== want) {
    s.needs_attention = want;
    emit('session:event', JSON.stringify({ kind: 'attention', session: s }));
  }
  return '';
}

// SEND_TO_SESSION (spec 338). The mock plays the daemon's rules: a working
// session refuses unless the note asks to queue; an idle one takes it.
// Every attempt is logged for the specs to assert on.
const sentMessages: { id: string; text: string; queue: boolean }[] = [];
export async function SendToSession(id: string, text: string, queue: boolean) {
  maybeFail('SendToSession');
  sentMessages.push({ id, text, queue });
  const s = state.sessions.find((x) => x.id === id);
  if (!s) {
    emit(
      'control:error',
      JSON.stringify({ code: 'no_such_session', session_id: id }),
    );
    return '';
  }
  const busy = (s as { state?: string }).state === 'working';
  if (busy && !queue) {
    emit(
      'control:error',
      JSON.stringify({ code: 'session_busy', session_id: id }),
    );
    return '';
  }
  emit(
    'session:sent',
    JSON.stringify({ session_id: id, delivery: busy ? 'queued' : 'typed' }),
  );
  return '';
}

// Specs 553, 573. Recorded for the specs; a change is echoed back as the
// daemon's DICTATION broadcast, which carries every setting.
export async function ReportFocusedSession(id: string) {
  bridgeCalls.push({ method: 'ReportFocusedSession', args: [id] });
  return '';
}
export async function SetGlobalHotkey(
  keyCode: number,
  modifiers: number,
  enabled: boolean,
) {
  bridgeCalls.push({
    method: 'SetGlobalHotkey',
    args: [keyCode, modifiers, enabled],
  });
  const next = enabled
    ? { key_code: keyCode, modifiers, enabled }
    : { key_code: 0, modifiers: 0, enabled: false };
  if (JSON.stringify(next) !== JSON.stringify(dictation.hotkey)) {
    dictation = { ...dictation, hotkey: next };
    emit('dictation:settings', JSON.stringify(dictation));
  }
  return '';
}
export async function SetHandyAutoStart(on: boolean) {
  maybeFail('SetHandyAutoStart');
  bridgeCalls.push({ method: 'SetHandyAutoStart', args: [on] });
  if (dictation.handy_auto_start !== on) {
    dictation = { ...dictation, handy_auto_start: on };
    emit('dictation:settings', JSON.stringify(dictation));
  }
  return '';
}
// Whether Handy is installed is a file check on the Mac. ?handy=1 says
// it is; the default is the common case, not installed.
export async function HandyInstalled() {
  return new URLSearchParams(window.location.search).get('handy') === '1';
}

export async function SetSessionNotifyWhenIdle(id: string, want: boolean) {
  maybeFail('SetSessionNotifyWhenIdle');
  const s = state.sessions.find((x) => x.id === id);
  if (s && !!s.notify_when_idle !== want) {
    s.notify_when_idle = want;
    emit('session:event', JSON.stringify({ kind: 'updated', session: s }));
  }
  return '';
}

export async function SetSessionOrchestrator(id: string, want: boolean) {
  maybeFail('SetSessionOrchestrator');
  const s = state.sessions.find((x) => x.id === id);
  if (s && !!s.orchestrator !== want) {
    s.orchestrator = want;
    emit('session:event', JSON.stringify({ kind: 'updated', session: s }));
  }
  return '';
}

// Login-item registration is a real macOS service call with no browser
// equivalent. "not-registered" is the honest default: it is what an
// install that has never been toggled reports.
export async function MenuBarLoginItemStatus() {
  return 'not-registered';
}
export async function SetMenuBarLoginItem(_enable: boolean) {
  maybeFail('SetMenuBarLoginItem');
  return '';
}
export async function CheckForUpdate() {
  return null;
}
export async function UpdateStatus() {
  return null;
}
export async function StartUpdate() {
  return '';
}
// What UpdateBuildLog answers; set by specs through __hive.setBuildLog.
let buildLog = '';
export async function UpdateBuildLog() {
  return buildLog;
}
export async function ApplyUpdateAndRestart() {
  return '';
}
// agent-settings.json. Stateful rather than a fixed reply so a test can
// save a value and see the modal read it back on reopen.
const agentSettings = {
  claude_task_tools: true,
  pi_todo_tool: true,
  pin_tool: true,
  plan_review: false,
  plan_reviewer: 'external',
  laya_enabled: false,
  laya_url: '',
  laya_model: '',
};
export async function GetAgentSettings() {
  return { ...agentSettings };
}
export async function SaveAgentSettings(s: {
  claude_task_tools: boolean;
  pi_todo_tool: boolean;
  pin_tool?: boolean;
  plan_review?: boolean;
  plan_reviewer?: string;
  laya_enabled?: boolean;
  laya_url?: string;
  laya_model?: string;
}) {
  agentSettings.claude_task_tools = s.claude_task_tools;
  agentSettings.pi_todo_tool = s.pi_todo_tool;
  agentSettings.pin_tool = s.pin_tool ?? true;
  agentSettings.plan_review = !!s.plan_review;
  agentSettings.plan_reviewer = s.plan_reviewer ?? 'external';
  agentSettings.laya_enabled = !!s.laya_enabled;
  agentSettings.laya_url = s.laya_url ?? '';
  agentSettings.laya_model = s.laya_model ?? '';
}
// Healthy unless the URL says otherwise, so a test can drive both
// outcomes of Settings' "Test connection".
export async function TestLayaConnection(endpoint: string, _model: string) {
  return endpoint.includes('down') ? 'connection refused' : '';
}

export async function GetUpdateSettings() {
  return { channel: 'release', source_repo: '' };
}
export async function SaveUpdateSettings() {
  return '';
}
export async function SourceRepoStatusFor() {
  return { path: '', detected: false, error: '' };
}

// --- worktrees ---
//
// A small stand-in for the daemon's inventory. Every mutation replies
// with a fresh worktree:list event, exactly as the daemon replies with
// a WORKTREES frame — so the modal's refresh path is what the tests
// exercise, not a shortcut.

function worktreesPayload(projectID: string) {
  return {
    project_id: projectID,
    repo_root: '/mock',
    worktrees: [
      { path: '/mock', branch: 'main', is_main: true },
      ...state.worktrees,
    ],
    orphan_branches: state.orphanBranches,
  };
}

function emitWorktrees(projectID: string) {
  emit('worktree:list', JSON.stringify(worktreesPayload(projectID)));
}

export async function ListWorktrees(projectID: string) {
  maybeFail('ListWorktrees');
  await maybeDelay('ListWorktrees');
  emitWorktrees(projectID);
  return '';
}

export async function RemoveWorktree(
  projectID: string,
  path: string,
  force: boolean,
  deleteBranch: boolean,
  deleteRemote = false,
) {
  maybeFail('RemoveWorktree');
  const i = state.worktrees.findIndex((w) => w.path === path);
  if (i < 0) return '';
  const w = state.worktrees[i];
  // Mirror the daemon's refusal order so the GUI's confirm-and-retry
  // path is exercised against the same codes it sees in production.
  if ((w.session_ids ?? []).length > 0) {
    emit(
      'control:error',
      JSON.stringify({
        code: 'worktree_in_use',
        message: 'sessions are running',
      }),
    );
    return '';
  }
  if (!force && w.uncommitted) {
    emit(
      'control:error',
      JSON.stringify({
        code: 'worktree_dirty',
        message: 'uncommitted changes',
      }),
    );
    return '';
  }
  if (!force && ((w.unpushed ?? 0) > 0 || w.unknown)) {
    emit(
      'control:error',
      JSON.stringify({
        code: 'worktree_unpushed',
        message: 'unpushed commits',
      }),
    );
    return '';
  }
  state.worktrees.splice(i, 1);
  if (w.branch && !deleteBranch) {
    state.orphanBranches.push({ name: w.branch });
  }
  // Recorded rather than simulated: what the specs care about is that
  // the GUI asked for the remote deletion, not that a push happened.
  if (deleteRemote && w.branch) state.deletedRemotes.push(w.branch);
  emitWorktrees(projectID);
  return '';
}

export async function CreateWorktree(projectID: string, branch: string) {
  maybeFail('CreateWorktree');
  const i = state.orphanBranches.findIndex((b) => b.name === branch);
  if (i >= 0) state.orphanBranches.splice(i, 1);
  state.worktrees.push({ path: `/mock/.worktrees/${branch}`, branch });
  emitWorktrees(projectID);
  return '';
}

export async function DeleteBranch(
  projectID: string,
  branch: string,
  force: boolean,
  deleteRemote = false,
) {
  maybeFail('DeleteBranch');
  const i = state.orphanBranches.findIndex((b) => b.name === branch);
  if (i < 0) return '';
  if (!force && !state.orphanBranches[i].merged) {
    emit(
      'control:error',
      JSON.stringify({ code: 'branch_unmerged', message: 'unmerged commits' }),
    );
    return '';
  }
  state.orphanBranches.splice(i, 1);
  if (deleteRemote) state.deletedRemotes.push(branch);
  emitWorktrees(projectID);
  return '';
}

export async function RenameWorktree(
  projectID: string,
  path: string,
  newBranch: string,
) {
  maybeFail('RenameWorktree');
  const w = state.worktrees.find((x) => x.path === path);
  if (!w) return '';
  if ((w.session_ids ?? []).length > 0) {
    emit(
      'control:error',
      JSON.stringify({
        code: 'worktree_in_use',
        message: 'sessions are running',
      }),
    );
    return '';
  }
  w.branch = newBranch;
  w.path = `/mock/.worktrees/${newBranch}`;
  emitWorktrees(projectID);
  return '';
}

// Naming a worktree group. Unlike RenameWorktree there is no
// occupancy refusal — a label renames nothing — and the reply is a
// project event, so every window repaints rather than only this one.
export async function SetWorktreeLabel(
  projectID: string,
  path: string,
  label: string,
) {
  maybeFail('SetWorktreeLabel');
  const p = state.projects.find((x) => x.id === projectID);
  if (!p) return '';
  const labels = { ...(p.worktree_labels ?? {}) };
  const next = label.trim();
  if (next === '') {
    delete labels[path];
  } else {
    labels[path] = next;
  }
  p.worktree_labels = labels;
  emit('project:event', JSON.stringify({ kind: 'updated', project: p }));
  return '';
}

// --- plugins ---
//
// The daemon owns these (internal/plugin); the mock answers each op with
// the event the real one sends: PLUGINS for a list, PLUGIN_EVENT for
// every change, and an install's nonce echoed on its "added" event — or
// on a plugin_install_failed error when the source names "fail".
type MockPlugin = {
  id: string;
  name: string;
  version: string;
  api_version: string;
  source: string;
  command: string[];
  enabled: boolean;
  status: string;
  status_detail?: string;
  restarts: number;
  ui?: { entry: string; style?: string };
  config?: Record<string, unknown>;
  builtin?: boolean;
};
// hived materializes the bundled plan-review plugin on every start,
// installed and disabled (spec 471), so every window sees it.
const mockPlugins: MockPlugin[] = [
  {
    id: 'plan-review',
    name: 'Plan review',
    version: '1.0.0',
    api_version: '0.2',
    source: 'builtin',
    command: [],
    enabled: false,
    status: 'stopped',
    restarts: 0,
    ui: { entry: 'ui.mjs', style: 'ui.css' },
    builtin: true,
  },
  // hived embeds the workflow engine the same way: installed, disabled
  // (spec 528 / exec plan 529). The scripted engine behind it is
  // workflows-engine.ts, seeded per test with window.__hive.seedWorkflows.
  {
    id: 'workflows',
    name: 'Workflows',
    version: '1.0.0',
    api_version: '0.2',
    source: 'builtin',
    command: [],
    enabled: false,
    status: 'stopped',
    restarts: 0,
    builtin: true,
  },
];
// The dev server serves UI plugin files at /plugins/<id>/ in mock mode
// (vite.config.js), on the page's own origin like the app does.
export async function PluginAssetBase() {
  return '';
}
// The plugin UIs this window announced (SET_CLIENT_UI). A plan review
// raised through window.__hive.requestPlanReview parks only while it
// names plan-review, as it does against the real daemon.
let clientUI: string[] | null = null;
export async function SetClientUI(ids: string[]) {
  maybeFail('SetClientUI');
  clientUI = [...(ids ?? [])];
  if (!clientUI.includes('plan-review')) withdrawAllPlanReviews();
  return '';
}
export async function SetPluginConfig(
  id: string,
  config: Record<string, unknown>,
) {
  maybeFail('SetPluginConfig');
  const p = mockPlugins.find((x) => x.id === id);
  if (!p || !p.ui) return '';
  p.config = JSON.parse(JSON.stringify(config));
  emit('plugin:event', JSON.stringify({ kind: 'updated', plugin: p }));
  return '';
}
export async function ListPlugins() {
  maybeFail('ListPlugins');
  emit('plugin:list', JSON.stringify({ plugins: mockPlugins }));
  return '';
}
export async function InstallPlugin(source: string, nonce: string) {
  maybeFail('InstallPlugin');
  const id =
    source
      .split('/')
      .filter(Boolean)
      .pop()
      ?.replace(/[^a-z0-9-]/gi, '')
      .toLowerCase() || 'plugin';
  if (/fail/.test(source) || mockPlugins.some((p) => p.id === id)) {
    emit(
      'control:error',
      JSON.stringify({
        code: 'plugin_install_failed',
        message: /fail/.test(source)
          ? 'no hive-plugin.json'
          : `${id} is already installed; remove it first`,
        nonce,
      }),
    );
    return '';
  }
  // A plugin the dev server can serve (a fixture or one of the repo's
  // plugins/) installs from its real manifest, as the daemon would.
  let man: {
    name?: string;
    version?: string;
    api_version?: string;
    main?: { command: string[] };
    ui?: { entry: string; style?: string };
  } | null = null;
  try {
    const r = await fetch(`/plugins/${id}/hive-plugin.json`);
    if (r.ok) man = await r.json();
  } catch {
    /* not servable: a synthetic headless plugin, as before */
  }
  const plugin: MockPlugin = {
    id,
    name: man?.name ?? id[0].toUpperCase() + id.slice(1),
    version: man?.version ?? '0.1.0',
    api_version: man?.api_version ?? '0.2',
    source,
    command: man ? (man.main?.command ?? []) : ['node', 'main.mjs'],
    enabled: false,
    status: 'stopped',
    restarts: 0,
    ...(man?.ui ? { ui: man.ui } : {}),
  };
  mockPlugins.push(plugin);
  emit('plugin:event', JSON.stringify({ kind: 'added', plugin, nonce }));
  return '';
}
export async function SetPluginEnabled(id: string, enabled: boolean) {
  maybeFail('SetPluginEnabled');
  const p = mockPlugins.find((x) => x.id === id);
  if (!p) return '';
  p.enabled = enabled;
  p.status = enabled ? 'running' : 'stopped';
  // A plugin named "crashy" fails on its first start, as a crash loop
  // would; enabling it again (Restart) recovers, as the daemon does.
  if (enabled && /crashy/.test(id) && p.restarts === 0) {
    p.status = 'failed';
    p.restarts = 6;
    p.status_detail = 'stopped after 6 exits within 1m0s';
  } else if (enabled) {
    p.restarts = 0;
    p.status_detail = '';
  }
  emit('plugin:event', JSON.stringify({ kind: 'updated', plugin: p }));
  return '';
}
// Spec 528: records what the page sent, for the specs that check it.
export const sentPluginMessages: Array<{
  plugin_id: string;
  topic: string;
  data: string;
}> = [];
const workflowsEngine = new WorkflowsEngine((topic, data) =>
  emit(
    'plugin:message',
    JSON.stringify({ plugin_id: 'workflows', topic, data }),
  ),
);
export async function SendPluginMessage(
  pluginId: string,
  topic: string,
  dataJSON: string,
) {
  maybeFail('SendPluginMessage');
  sentPluginMessages.push({ plugin_id: pluginId, topic, data: dataJSON });
  if (pluginId === 'workflows') {
    const p = mockPlugins.find((x) => x.id === 'workflows');
    if (!p || !p.enabled || p.status !== 'running') {
      // The daemon's refusal: a nonce-less control:error.
      emit(
        'control:error',
        JSON.stringify({
          code: 'plugin_not_running',
          message: 'plugin is not running',
        }),
      );
      return '';
    }
    workflowsEngine.handle(topic, JSON.parse(dataJSON || '{}'));
  }
  return '';
}
export async function RemovePlugin(id: string) {
  maybeFail('RemovePlugin');
  const i = mockPlugins.findIndex((x) => x.id === id);
  if (i < 0) return '';
  if (mockPlugins[i].builtin) {
    throw new Error('plugin: ships with Hive; disable it instead');
  }
  const [gone] = mockPlugins.splice(i, 1);
  emit('plugin:event', JSON.stringify({ kind: 'removed', plugin: gone }));
  return '';
}

// Test hook: lets Playwright inject events / inspect state.
if (typeof window !== 'undefined') {
  window.__hive = {
    state,
    emit,
    sentMessages: () => sentMessages.map((m) => ({ ...m })),
    // projectId defaults to the seed project; pass it to build an
    // r.order that interleaves projects, which is where display position
    // and .order diverge. agent defaults to none (a plain shell row).
    addSession(
      name: string,
      insertAfter?: string,
      projectId?: string,
      agent?: string,
    ) {
      return CreateSession({
        project: projectId || 'p1',
        name,
        insertAfter,
        agent,
      });
    },
    // A second project card, for specs that need one further down the
    // sidebar than the seed project (launcher-viewport.spec.ts).
    addProject(name: string) {
      return CreateProject(name, '', '');
    },
    createSessionWithWorktree(name: string, branch?: string) {
      return CreateSession({
        project: 'p1',
        name,
        useWorktree: true,
        branch,
      });
    },
    // The "resume this worktree" path: a second session in a worktree
    // another session already occupies, which is what makes the two
    // share one.
    createSessionInWorktree(name: string, worktreePath: string) {
      return CreateSession({ project: 'p1', name, worktreePath });
    },
    // Names a worktree group, the way the sidebar's rename editor does.
    setWorktreeLabel(projectID: string, worktreePath: string, label: string) {
      return SetWorktreeLabel(projectID, worktreePath, label);
    },
    // Ideas the daemon already knew about when this window connected —
    // the boot LIST_IDEAS is what delivers them, so seed before it.
    // Plan review (#457): an agent asks for a review; the GUI must raise
    // it. Returns the review id. withdrawPlanReview is the agent giving
    // up (the user answered in the terminal).
    // Null when no review UI is running: the agent falls back to its
    // own terminal prompt (no_client).
    requestPlanReview(id: string, plan: string, source = 'claude') {
      if (!reviewUIRunning()) return null;
      const review_id = `r${++planReviewSeq}`;
      planReviews.set(id, { review_id, source, plan });
      setPendingPlanReview(id, true);
      return review_id;
    },
    withdrawPlanReview(id: string) {
      planReviews.delete(id);
      setPendingPlanReview(id, false);
    },
    planReviewAnswers() {
      return planReviewAnswers.map((a) => ({ ...a }));
    },
    setExternalPlanReviewers(
      rs: { kind: string; id: string; active: boolean }[],
    ) {
      externalPlanReviewers = rs;
    },
    agentSettings() {
      return { ...agentSettings };
    },
    setBuildLog(text: string) {
      buildLog = text;
    },
    // Spec 530: seeds the scripted workflow engine and returns nothing; the
    // plugin still starts disabled, like the real one.
    seedWorkflows(spec: MockWorkflowsSpec) {
      workflowsEngine.seed(spec);
    },
    pushRunEvents(runId: string, events: Partial<MockEvent>[]) {
      return workflowsEngine.push(runId, events);
    },
    workflowsEngine,
    notifyCalls: () => notifyCalls.map((c) => ({ ...c })),
    seedIdeas(ideas: MockIdea[]) {
      state.ideas.length = 0;
      state.ideas.push(...ideas);
    },
    seedWorktrees(worktrees: MockWorktree[], branches: MockBranch[] = []) {
      state.worktrees.length = 0;
      state.worktrees.push(...worktrees);
      state.orphanBranches.length = 0;
      state.orphanBranches.push(...branches);
    },
    killSession(id: string, force?: boolean) {
      return KillSession(id, force);
    },
    // A bell. The PTY byte itself no longer decides anything in the
    // GUI — needs_attention is derived server-side, and this window's
    // only source for it is the daemon's own broadcast. So the mock
    // models only that half: the daemon's bell scanner seeing the byte
    // and raising the flag.
    ringBell(id: string) {
      const s = state.sessions.find((x) => x.id === id);
      if (!s || s.needs_attention) return;
      s.needs_attention = true;
      s.state = 'waiting_input';
      emit('session:event', JSON.stringify({ kind: 'attention', session: s }));
      emit('session:event', JSON.stringify({ kind: 'state', session: s }));
    },
    // The daemon broadcasts SESSION_EVENT(state) whenever a session
    // starts or stops working, or an agent reports what it is blocked
    // on. Modelled here rather than left to specs to hand-emit, so the
    // payload shape stays in one place and matches Entry.Info().
    setSessionState(id: string, next: string, source = '') {
      const s = state.sessions.find((x) => x.id === id);
      if (!s) return;
      s.state = next;
      s.state_source = source;
      emit('session:event', JSON.stringify({ kind: 'state', session: s }));
    },
    // The compact plan summary the sidebar renders from. MockSession
    // intersects the real SessionInfo, so these fields need no separate
    // mock-side declaration — they arrived with the wire type.
    setSessionPlan(id: string, done: number, total: number, tool = '') {
      const s = state.sessions.find((x) => x.id === id);
      if (!s) return;
      s.plan_done = done;
      s.plan_total = total;
      s.current_tool = tool;
      emit('session:event', JSON.stringify({ kind: 'state', session: s }));
    },
    setSessionSubagents(id: string, running: number) {
      const s = state.sessions.find((x) => x.id === id);
      if (!s) return;
      s.subagents_running = running;
      emit('session:event', JSON.stringify({ kind: 'state', session: s }));
    },
    setActivity(id: string, activity: MockActivity) {
      activityById.set(id, activity);
    },
    /** Gives a session a transcript so ⌘F can search it. */
    // Plain strings are one message per line; objects pass through the
    // message structure (msg/kind/tool) the daemon projects.
    setTranscript(
      id: string,
      lines: (string | Omit<MockLine, 'line'>)[],
      role = 'assistant',
    ) {
      transcriptById.set(id, {
        lines: lines.map((l, i) =>
          typeof l === 'string'
            ? { line: i, role, text: l, msg: i, kind: role }
            : { ...l, line: i },
        ),
      });
    },
    emitActivity(msg: Record<string, unknown>) {
      emit('activity:event', JSON.stringify(msg));
    },
    activityRequests,
    /** Seeds a session's pins (newest first) and its pin_count. */
    setPins(
      id: string,
      pins: { title: string; body: string; ageMs?: number }[],
    ) {
      const now = Date.now();
      pinsById.set(
        id,
        pins.map((p, i) => ({
          // Ids sort in creation order, newest first in the list.
          id: (1e15 + pins.length - i).toString(16).padStart(24, '0'),
          title: p.title,
          body: p.body,
          created_at: now - (p.ageMs ?? i * 60_000),
        })),
      );
      setPinCount(id);
    },
    /** An agent pins one more response, as the daemon broadcasts it. */
    addPin(id: string, title: string, body: string) {
      const list = pinsById.get(id) ?? [];
      const top = list[0] ? Number.parseInt(list[0].id, 16) : 1e15;
      const pin = {
        id: (top + 1).toString(16).padStart(24, '0'),
        title,
        body,
        created_at: Date.now(),
      };
      pinsById.set(id, [pin, ...list]);
      emit(
        'pins:changed',
        JSON.stringify({ session_id: id, added: pinHeader(pin) }),
      );
      setPinCount(id);
    },
    pins(id: string) {
      return (pinsById.get(id) ?? []).map((p) => p.title);
    },
    pinRequests,
    clipboard() {
      return clipboard;
    },
    listeners,
    stdinLog,
    stdinText(id?: string) {
      return stdinLog
        .filter((e) => id == null || e.id === id)
        .map((e) => e.text)
        .join('');
    },
    resetStdin() {
      stdinLog.length = 0;
    },
    replayLog,
    replayCount(id?: string) {
      return replayLog.filter((e) => id == null || e.id === id).length;
    },
    resetReplay() {
      replayLog.length = 0;
    },
    failNext(method: string, message = 'injected failure') {
      failures.set(method, message);
    },
    delayNext(method: string, ms = 250) {
      delays.set(method, ms);
    },
    phaseHold(ms = 250) {
      phaseHoldMs = ms;
    },
    // Spec 449. setMockFiles decides which candidates ResolveFilePaths
    // says exist, which is what the hover underline follows;
    // openFileCalls is what ⌘-click actually asked Go to do.
    setMockFiles(files: string[]) {
      __setMockFiles(files);
    },
    openFileCalls() {
      return [...openFileCalls];
    },
    bridgeCalls(method?: string) {
      return bridgeCalls.filter((c) => !method || c.method === method);
    },
    openedUrls() {
      return [...openedUrls];
    },
    resetOpenUrl() {
      openedUrls.length = 0;
      openFileCalls.length = 0;
    },
    // xterm caches its palette, so a theme change that reaches the CSS
    // is not proof it reached the terminals. This reads what the live
    // Terminal objects actually hold; nothing in the DOM shows it.
    // The sixteen ANSI slots as the live Terminal holds them — the CSS
    // being right proves nothing about what xterm was handed.
    termAnsi() {
      const first = [...appState.terms.values()][0];
      const t = (first?.term?.options?.theme ?? {}) as Record<string, string>;
      return [
        'black',
        'red',
        'green',
        'yellow',
        'blue',
        'magenta',
        'cyan',
        'white',
        'brightBlack',
        'brightRed',
        'brightGreen',
        'brightYellow',
        'brightBlue',
        'brightMagenta',
        'brightCyan',
        'brightWhite',
      ].map((k) => t[k] ?? '');
    },
    termThemeBg() {
      const first = [...appState.terms.values()][0];
      return first?.term?.options?.theme?.background ?? '';
    },
  };
}
