// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

// Real-daemon Wails bridge for Layer B Playwright tests.
//
// Mirrors the export surface of test/e2e/wails-mock.ts so the same
// Vite resolveId substitution can pick this module when
// VITE_WAILS_REAL=1 is set. Instead of running a fake state machine
// in the browser, each method round-trips a JSON-RPC call to
// hived-ws-bridge (cmd/hived-ws-bridge/), which translates to native
// wire frames against a real hived daemon and pushes events back.
//
// The WS URL is read from window.__WS_BRIDGE_URL — Playwright injects
// it via addInitScript before page.goto.

type Handler = (...args: unknown[]) => void;

// One in-flight JSON-RPC call. `result` is whatever the bridge sends back —
// each binding below narrows it (or ignores it).
interface Pending {
  resolve: (value: unknown) => void;
  reject: (reason: Error | Event) => void;
}

// Frames from cmd/hived-ws-bridge: either an event push or a call reply.
interface Frame {
  event?: string;
  args?: unknown[];
  id?: number;
  error?: string;
  result?: unknown;
}

const listeners = new Map<string, Handler[]>();
const pending = new Map<number, Pending>();
let nextId = 1;
let wsReady: Promise<WebSocket> | null = null;

function getWsUrl() {
  if (typeof window === 'undefined') return null;
  return window.__WS_BRIDGE_URL || `ws://${location.hostname}:5176/`;
}

// The bridge's HTTP origin: same host and port as its WebSocket.
function bridgeHTTPOrigin(): string {
  const ws = getWsUrl();
  return ws ? new URL(ws).origin.replace(/^ws/, 'http') : '';
}

function ensureWS() {
  if (wsReady) return wsReady;
  wsReady = new Promise<WebSocket>((resolve, reject) => {
    const url = getWsUrl();
    if (!url) {
      reject(new Error('no WS bridge URL'));
      return;
    }
    const sock = new WebSocket(url);
    sock.addEventListener('open', () => resolve(sock));
    sock.addEventListener('error', (e) => reject(e));
    sock.addEventListener('message', (m: MessageEvent) => {
      let msg: Frame;
      try {
        msg = JSON.parse(m.data);
      } catch {
        return;
      }
      if (msg.event) {
        const arr = listeners.get(msg.event) || [];
        for (const fn of arr) {
          try {
            fn(...(msg.args || []));
          } catch {
            /* swallow per Wails */
          }
        }
        return;
      }
      if (msg.id === undefined) return;
      const p = pending.get(msg.id);
      if (!p) return;
      pending.delete(msg.id);
      if (msg.error) p.reject(new Error(msg.error));
      else p.resolve(msg.result);
    });
    sock.addEventListener('close', () => {
      for (const [, p] of pending) p.reject(new Error('ws closed'));
      pending.clear();
    });
  });
  return wsReady;
}

async function call(method: string, params?: Record<string, unknown>) {
  const sock = await ensureWS();
  const id = nextId++;
  return new Promise<unknown>((resolve, reject) => {
    pending.set(id, { resolve, reject });
    sock.send(JSON.stringify({ id, method, params: params || {} }));
  });
}

// --- runtime surface (matches wails-mock.ts / wailsjs/runtime) ---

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

// --- App bindings (subset — covers what test specs exercise) ---

export async function ConnectControl() {
  return call('ConnectControl');
}
export async function OpenSession(id: string, cols: number, rows: number) {
  return call('OpenSession', { id, cols: cols || 0, rows: rows || 0 });
}
export async function CloseAttach(id: string) {
  return call('CloseAttach', { id });
}

const stdinLog: { id: string; b64: string; text: string }[] = [];
export async function WriteStdin(id: string, b64: string) {
  let text = '';
  try {
    const bin = atob(b64);
    const bytes = new Uint8Array(bin.length);
    for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);
    text = new TextDecoder('utf-8').decode(bytes);
  } catch {
    /* ignore decode errors — test hook only */
  }
  stdinLog.push({ id, b64, text });
  return call('WriteStdin', { id, b64 });
}
export async function ResizeSession(id: string, cols: number, rows: number) {
  return call('ResizeSession', { id, cols, rows });
}
export async function RequestScrollbackReplay(id: string) {
  return call('RequestScrollbackReplay', { id });
}
// Mirrors main.CreateSessionOpts, minus the fields this harness has no
// use for. Optional throughout: the helpers below build partial ones.
export interface CreateSessionOpts {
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
export async function CreateSession(o: Partial<CreateSessionOpts> = {}) {
  // camelCase in, snake_case out: the bridge speaks the wire's
  // CreateSpec shape, not the Wails binding's.
  return call('CreateSession', {
    agent: o.agent || '',
    project_id: o.project || '',
    name: o.name || '',
    color: o.color || '',
    cols: o.cols || 80,
    rows: o.rows || 24,
    // Resuming an existing worktree never creates one — the same
    // precedence the Go binding applies.
    use_worktree: o.worktreePath ? false : !!o.useWorktree,
    branch: o.branch || '',
    worktree_path: o.worktreePath || '',
    continue_conversation: !!o.continueConversation,
    kind: o.kind || '',
    insert_after_session_id: o.insertAfter || '',
    initial_prompt: o.initialPrompt || '',
    idea_id: o.ideaId || '',
    orchestrator: !!o.orchestrator,
    allow_untrusted_config: !!o.allowUntrustedConfig,
    req_id: o.reqId || 0,
  });
}
// Ideas. Forwarded for real — the daemon owns them, and the fan-out
// (idea:list / idea:event) already arrives through the generic control
// event path above.
export async function ListIdeas(projectID: string) {
  return call('ListIdeas', { project_id: projectID || '' });
}
export async function AddIdea(
  sessionID: string,
  projectID: string,
  kind: string,
  text: string,
) {
  return call('AddIdea', {
    session_id: sessionID || '',
    project_id: projectID || '',
    kind: kind || '',
    text,
  });
}
export async function UpdateIdea(
  id: string,
  text: string,
  status: string,
  sessionID: string,
  kind?: string,
  projectID?: string,
) {
  // Empty means "no change", the same convention the Go binding
  // applies before it fills the pointer fields.
  const params: Record<string, unknown> = { id };
  if (text) params.text = text;
  if (status) params.status = status;
  if (sessionID) params.session_id = sessionID;
  if (kind) params.kind = kind;
  if (projectID) params.project_id = projectID;
  return call('UpdateIdea', params);
}
// The user placing (or discarding) a session's pending opening prompt.
// The daemon owns the PTY write — the GUI never opens one.
export async function ResolvePrompt(sessionID: string, paste: boolean) {
  return call('ResolvePrompt', { session_id: sessionID, paste: !!paste });
}
// Answering a session parked on a worktree-setup failure.
export async function ResolveWorktreeChoice(
  sessionID: string,
  choice: string,
  parkID = '',
) {
  return call('ResolveWorktreeChoice', {
    session_id: sessionID,
    choice: choice,
    park_id: parkID,
  });
}
// Plan review (#457): the GUI half, forwarded to the real daemon.
export async function GetPlanReview(sessionID: string, reviewID: string) {
  return call('GetPlanReview', { session_id: sessionID, review_id: reviewID });
}
export async function ResolvePlanReview(ans: Record<string, unknown>) {
  return call('ResolvePlanReview', ans);
}
// Never the real ~/.claude: the ws-bridge answers none.
export async function GetExternalPlanReviewers() {
  return [];
}
export async function RemoveIdea(id: string) {
  return call('RemoveIdea', { id });
}
export async function ListPlugins() {
  return call('ListPlugins');
}
export async function InstallPlugin(source: string, nonce: string) {
  return call('InstallPlugin', { source, nonce });
}
export async function SetPluginEnabled(id: string, enabled: boolean) {
  return call('SetPluginEnabled', { id, enabled });
}
export async function SetPluginConfig(
  id: string,
  config: Record<string, unknown>,
) {
  return call('SetPluginConfig', { id, config });
}
export async function SendPluginMessage(
  pluginId: string,
  topic: string,
  dataJSON: string,
) {
  return call('SendPluginMessage', {
    plugin_id: pluginId,
    topic,
    ...(dataJSON ? { data: JSON.parse(dataJSON) } : {}),
  });
}
export async function SetClientUI(ids: string[]) {
  return call('SetClientUI', { plugin_uis: ids ?? [] });
}
// hived-ws-bridge serves the isolated state dir's plugin files at
// /plugins/<id>/ over plain HTTP, beside its WebSocket.
export async function PluginAssetBase() {
  return bridgeHTTPOrigin();
}
export async function RemovePlugin(id: string) {
  return call('RemovePlugin', { id });
}
export async function ListWorktrees(projectID: string) {
  return call('ListWorktrees', { project_id: projectID || '' });
}
export async function RemoveWorktree(
  projectID: string,
  path: string,
  force: boolean,
  deleteBranch: boolean,
) {
  return call('RemoveWorktree', {
    project_id: projectID || '',
    path,
    force: !!force,
    delete_branch: !!deleteBranch,
  });
}
export async function CreateWorktree(projectID: string, branch: string) {
  return call('CreateWorktree', { project_id: projectID || '', branch });
}
export async function DeleteBranch(
  projectID: string,
  branch: string,
  force: boolean,
) {
  return call('DeleteBranch', {
    project_id: projectID || '',
    branch,
    force: !!force,
  });
}
export async function SetWorktreeLabel(
  projectID: string,
  path: string,
  label: string,
) {
  return call('SetWorktreeLabel', {
    project_id: projectID || '',
    path,
    label,
  });
}

export async function RenameWorktree(
  projectID: string,
  path: string,
  newBranch: string,
) {
  return call('RenameWorktree', {
    project_id: projectID || '',
    path,
    new_branch: newBranch,
  });
}
export async function DuplicateSession(
  _agentID?: string,
  _projectID?: string,
  _cwd?: string,
  insertAfter?: string,
) {
  return CreateSession({ name: 'dup', insertAfter });
}
export async function KillSession(id: string, force: boolean) {
  return call('KillSession', { session_id: id, force: !!force });
}
export async function KillSessionAndWorktree(id: string) {
  return call('KillSession', {
    session_id: id,
    force: true,
    remove_worktree: true,
  });
}
export async function RestoreSession(id: string) {
  return call('RestoreSession', { session_id: id });
}
export async function ListClosedSessions() {
  return call('ListClosedSessions', {});
}
export async function ArchiveSession(id: string) {
  return call('ArchiveSession', { session_id: id });
}
export async function ListArchivedSessions() {
  return call('ListArchivedSessions', {});
}
export async function UnarchiveSession(id: string) {
  return call('UnarchiveSession', { session_id: id });
}
export async function DeleteArchivedSession(
  id: string,
  removeWorktree: boolean,
  force: boolean,
) {
  return call('DeleteArchivedSession', {
    session_id: id,
    remove_worktree: removeWorktree,
    force,
  });
}
export async function RestartSession(_id: string) {
  return '';
}
export async function UpdateSession(
  _id: string,
  _name: string,
  _color: string,
  _order: number,
) {
  return '';
}
export async function ListAgents() {
  return [];
}
export async function ListCustomAgents() {
  return [];
}
export async function SaveCustomAgents() {
  return undefined;
}
// agent-settings.json is a GUI-owned file, not a daemon verb, so there is
// nothing for the ws-bridge to forward; the defaults are what a fresh
// install reads.
export async function GetAgentSettings() {
  return {
    claude_task_tools: true,
    pi_todo_tool: true,
    pin_tool: true,
    plan_review: false,
    plan_reviewer: 'external',
  };
}
export async function SaveAgentSettings() {
  return undefined;
}
export async function TestLayaConnection() {
  return '';
}
export async function CreateProject() {
  return '';
}
export async function KillProject() {
  return '';
}
export async function UpdateProject() {
  return '';
}
export async function SetProjectWorktreeHooks() {
  return '';
}
export async function SetProjectFolderTrust() {
  return '';
}
export async function TrustWorktree(
  projectID: string,
  path: string,
  trust: boolean,
  head: string,
) {
  return call('TrustWorktree', {
    project_id: projectID || '',
    path,
    trust,
    head,
  });
}
export async function LaunchDir() {
  return '';
}
// Non-empty, or persistence of the collapse/minimize sets stays off
// (store.ts › hydratePersistedProjectSets). The real suite runs against
// an isolated HIVE_STATE_DIR, so any stable id will do.
export async function StateDirID() {
  return 'e2ereal1';
}
export async function PickDirectory() {
  return '';
}
export async function OpenNewWindow() {
  return '';
}
export async function CloseWindow() {
  return '';
}
export async function IsGitRepo() {
  return false;
}
export async function OpenURL() {
  return '';
}
// File opening is a GUI-owned local action with no daemon verb behind
// it; the real e2e harness must never launch anything, so these are
// inert stubs that still satisfy the import.
export async function ResolveFilePaths(_base: string, candidates: string[]) {
  return candidates.map(() => '');
}
export async function OpenFile() {
  return undefined;
}
export async function GetEditorSettings() {
  return { kind: '', command: '', app: '' };
}
export async function SaveEditorSettings() {
  return undefined;
}
export async function GetKeymap() {
  return {};
}
export async function SaveKeymap() {
  return undefined;
}
export async function ExportKeymap() {
  return false;
}
export async function PickKeymapFile() {
  return '';
}
export async function SuspendMenuAccelerators() {
  return undefined;
}
export async function SetMenuAccelerators() {
  return undefined;
}
export async function OpenTerminalAt() {
  return '';
}
export async function Notify() {
  return '';
}
export async function LogFrontend() {
  return '';
}
export async function SetDebugTrace() {
  return '';
}
export async function Confirm() {
  return true;
}
export async function RestartDaemon() {
  return '';
}

// Reload and menu-bar bindings. Stubs, like the block above: the
// reload is a process relaunch the browser has no equivalent for, and
// the login item is a macOS service call. They exist because this
// module must mirror the mock's export surface — a name bridge.ts
// re-exports but neither harness defines is a module-load error that
// stops the app booting, not a missing method.
export async function ReloadGUI() {
  return '';
}
export async function RequestReloadAllGUIs() {
  return '';
}
export async function GetActivity(id: string) {
  return call('GetActivity', { session_id: id });
}
// Pinned responses (spec 566). Answers arrive as `pins:*` events.
export async function GetPins(id: string) {
  return call('GetPins', { session_id: id });
}
export async function GetPinBody(id: string, pinId: string) {
  return call('GetPinBody', { session_id: id, id: pinId });
}
export async function Unpin(id: string, pinId: string) {
  return call('Unpin', { session_id: id, id: pinId });
}
export async function UnpinAll(id: string) {
  return call('UnpinAll', { session_id: id });
}
// ACP sessions (spec 496). Answers arrive as `acp:transcript` events.
export async function GetAcpTranscript(id: string) {
  return call('GetAcpTranscript', { session_id: id });
}
export async function PromptAcp(id: string, text: string) {
  return call('PromptAcp', { session_id: id, text });
}
export async function SetSessionKind(
  id: string,
  kind: string,
  allowUntrusted = false,
) {
  return call('SetSessionKind', {
    session_id: id,
    kind,
    allow_untrusted_config: allowUntrusted,
  });
}

export async function AnswerPermission(
  id: string,
  requestId: string,
  optionId: string,
) {
  return call('AnswerPermission', {
    session_id: id,
    request_id: requestId,
    option_id: optionId,
  });
}
// Transcript search (spec 431). The ws-bridge names these verbs
// exactly as the Wails methods, and the daemon answers on the control
// stream as transcript:matches / transcript:lines.
export async function SearchTranscript(
  id: string,
  query: string,
  maxMatches: number,
  reqID: number,
) {
  return call('SearchTranscript', {
    session_id: id,
    req_id: reqID,
    query,
    max_matches: maxMatches,
  });
}
export async function GetTranscriptLines(
  id: string,
  reqID: number,
  center: number,
  count: number,
  focusLine: number,
  focusCol: number,
) {
  return call('GetTranscriptLines', {
    session_id: id,
    req_id: reqID,
    center,
    count,
    ...(focusLine >= 0 ? { focus: { line: focusLine, col: focusCol } } : {}),
  });
}
export async function SetSessionAttention(id: string, want: boolean) {
  return call('SetSessionAttention', { session_id: id, want: !!want });
}
export async function SendToSession(id: string, text: string, queue: boolean) {
  return call('SendToSession', { session_id: id, text, queue: !!queue });
}
export async function SetSessionOrchestrator(id: string, want: boolean) {
  return call('SetSessionOrchestrator', { session_id: id, want: !!want });
}
export async function ReportFocusedSession(id: string) {
  return call('ReportFocusedSession', { session_id: id });
}

export async function SetGlobalHotkey(
  keyCode: number,
  modifiers: number,
  enabled: boolean,
) {
  return call('SetGlobalHotkey', {
    key_code: keyCode,
    modifiers,
    enabled: !!enabled,
  });
}

export async function SetHandyAutoStart(on: boolean) {
  return call('SetHandyAutoStart', { on: !!on });
}
// The real daemon runs on a CI box with no Handy to find.
export async function HandyInstalled() {
  return false;
}

export async function SetSessionNotifyWhenIdle(id: string, want: boolean) {
  return call('SetSessionNotifyWhenIdle', { session_id: id, want: !!want });
}
export async function MenuBarLoginItemStatus() {
  return 'not-registered';
}
export async function SetMenuBarLoginItem() {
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
export async function UpdateBuildLog() {
  return '';
}
export async function ApplyUpdateAndRestart() {
  return '';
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

// Clipboard bindings. main.ts imports ReadClipboard and
// SetClipboardText (App), both aliased to this bridge under
// VITE_WAILS_REAL=1; without these exports the ESM import throws at
// module load and the app never boots. In-memory is sufficient here.
let clipboard = '';
export async function ReadClipboard() {
  return { text: clipboard, image: false };
}
export async function SetClipboardText(text: unknown) {
  clipboard = String(text ?? '');
}

// Test hooks for Playwright. Smaller surface than the mock — there's
// no scripted state machine to poke; the daemon IS the state machine.
if (typeof window !== 'undefined') {
  window.__hive = {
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
    listeners,
    emit(name: string, ...args: unknown[]) {
      const arr = listeners.get(name) || [];
      for (const fn of arr) {
        try {
          fn(...args);
        } catch {
          /* */
        }
      }
    },
  };
}
